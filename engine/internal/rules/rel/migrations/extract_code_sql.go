package migrations

import (
	"encoding/json"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Port of extract-code-sql.ts: SQL text built from a migration module's expressions, the positions it maps back to,
// and the helpers the builder extractors share. Offsets kept here are UTF-16, as in the TypeScript.

var mikroOrmSQLMethods = map[string]bool{"addSql": true, "execute": true}

var (
	clientSideDefaults = jsre.MustCompile(`\b(?:UUIDV4|UUIDV1)\b`, "")
	nowName            = jsre.MustCompile(`\bNOW\b`, "")
)

// helperBinding is a helper parameter bound to the call-site argument, read in the caller's bindings. A nil node is
// a parameter the call passed nothing for.
type helperBinding struct {
	node     *ast.Node
	bindings map[string]helperBinding
}

// sqlSegment is a run of the built SQL text and where it comes from in the file.
type sqlSegment struct {
	sqlStart  int
	length    int
	fileStart int
	exact     bool
}

type sqlBuilder struct {
	sql         string
	sqlLength   int // the UTF-16 length of sql
	segments    []sqlSegment
	dynamic     bool
	holes       int
	literalText string
}

// codeSource is the parsed module with its text indexed for UTF-16 offsets.
type codeSource struct {
	file *ast.SourceFile
	text *sourceText
}

func (s *codeSource) start(node *ast.Node) int {
	return s.text.charOffset(tsx.Start(s.file, node))
}

func (s *codeSource) nodeText(node *ast.Node) string {
	return tsx.Text(s.file, node)
}

// positionAt is sourceFile.getLineAndCharacterOfPosition at a UTF-16 offset, one-based.
func (s *codeSource) positionAt(charOffset int) sourcePosition {
	line, character := tsx.ECMALineAndCharacter(s.file, s.text.byteOffset(charOffset))
	return sourcePosition{line: float64(line + 1), column: float64(character + 1)}
}

func (s *codeSource) positionOf(node *ast.Node) sourcePosition {
	line, character := tsx.ECMALineAndCharacter(s.file, tsx.Start(s.file, node))
	return sourcePosition{line: float64(line + 1), column: float64(character + 1)}
}

// templateRawText is the rawText TypeScript records for a no-substitution template literal, which tsgo omits: the
// source between the backticks.
func (s *codeSource) templateRawText(literal *ast.Node) string {
	end := literal.End()
	if literal.AsNoSubstitutionTemplateLiteral().TemplateFlags&ast.TokenFlagsUnterminated == 0 {
		end--
	}
	return s.file.Text()[tsx.Start(s.file, literal)+1 : end]
}

// resolveIdentifierSQL: a helper parameter resolves to its call-site argument; any other name to its `const`
// declaration.
func (s *codeSource) resolveIdentifierSQL(identifier *ast.Node, depth int, bindings map[string]helperBinding) *sqlBuilder {
	if bound, ok := bindings[identifier.Text()]; ok {
		if bound.node == nil {
			return nil
		}
		return s.sqlFromExpression(bound.node, depth+1, bound.bindings)
	}
	declared := findDeclaration(identifier, identifier.Text())
	if declared == nil || isFunctionLike(declared) {
		return nil
	}
	return s.sqlFromExpression(declared, depth+1, bindings)
}

// sqlFromExpression builds SQL text plus segments mapping SQL offsets back to the file. Holes become placeholders.
func (s *codeSource) sqlFromExpression(node *ast.Node, depth int, bindings map[string]helperBinding) *sqlBuilder {
	expression := unwrapExpression(node)
	builder := &sqlBuilder{segments: []sqlSegment{}}
	appendText := func(text string, fileStart int, exact bool) {
		length := jskit.Length(text)
		builder.segments = append(builder.segments, sqlSegment{sqlStart: builder.sqlLength, length: length, fileStart: fileStart, exact: exact})
		builder.sql += text
		builder.sqlLength += length
	}
	appendLiteral := func(cooked string, raw string, fileStart int) {
		builder.literalText += cooked
		appendText(cooked, fileStart, cooked == raw)
	}
	appendHole := func(hole *ast.Node) {
		placeholder := dynamicPlaceholderPrefix + jskit.NumberToString(float64(builder.holes))
		builder.holes++
		appendText(placeholder, s.start(hole), false)
		builder.dynamic = true
	}
	// `${name}` naming a constant string (or a helper parameter given one) is spliced in, placed at the hole.
	appendTemplateHole := func(hole *ast.Node) {
		value := unwrapExpression(hole)
		var resolved *sqlBuilder
		if value.Kind == ast.KindIdentifier && depth < 3 {
			resolved = s.resolveIdentifierSQL(value, depth, bindings)
		}
		if resolved == nil || resolved.dynamic {
			appendHole(hole)
			return
		}
		builder.literalText += resolved.sql
		appendText(resolved.sql, s.start(hole), false)
	}
	templatePart := func(part *ast.Node) {
		appendLiteral(part.Text(), part.RawText(), s.start(part)+1)
	}
	var appendPart func(part *ast.Node)
	appendPart = func(part *ast.Node) {
		value := unwrapExpression(part)
		switch {
		case value.Kind == ast.KindStringLiteral:
			start := tsx.Start(s.file, value) + 1
			// An unterminated quote before a line break or the end of the file has nothing after it.
			appendLiteral(value.Text(), s.file.Text()[start:max(start, value.End()-1)], s.text.charOffset(start))
		case value.Kind == ast.KindNoSubstitutionTemplateLiteral:
			appendLiteral(value.Text(), s.templateRawText(value), s.start(value)+1)
		case value.Kind == ast.KindNumericLiteral:
			appendLiteral(value.Text(), s.nodeText(value), s.start(value))
		case value.Kind == ast.KindTemplateExpression:
			template := value.AsTemplateExpression()
			templatePart(template.Head)
			for _, span := range template.TemplateSpans.Nodes {
				appendTemplateHole(span.Expression())
				templatePart(span.AsTemplateSpan().Literal)
			}
		case value.Kind == ast.KindBinaryExpression && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken:
			appendPart(value.AsBinaryExpression().Left)
			appendPart(value.AsBinaryExpression().Right)
		case value.Kind == ast.KindIdentifier && depth < 3:
			resolved := s.resolveIdentifierSQL(value, depth, bindings)
			if resolved == nil {
				appendHole(value)
				return
			}
			offset := builder.sqlLength
			for _, segment := range resolved.segments {
				segment.sqlStart += offset
				builder.segments = append(builder.segments, segment)
			}
			builder.sql += resolved.sql
			builder.sqlLength += resolved.sqlLength
			builder.dynamic = builder.dynamic || resolved.dynamic
			builder.literalText += resolved.literalText
		default:
			appendHole(value)
		}
	}
	appendPart(expression)
	// A call whose text is entirely interpolated says nothing about its statement.
	if jskit.Trim(builder.literalText) == "" {
		return nil
	}
	return builder
}

func (s *codeSource) offsetMapper(builder *sqlBuilder) offsetMapper {
	return func(sqlOffset int) sourcePosition {
		segment := builder.segments[0]
		for _, candidate := range builder.segments {
			if candidate.sqlStart > sqlOffset {
				break
			}
			segment = candidate
		}
		fileOffset := segment.fileStart
		if segment.exact {
			fileOffset += min(sqlOffset-segment.sqlStart, segment.length)
		}
		return s.positionAt(fileOffset)
	}
}

type callParts struct {
	method   string
	receiver *ast.Node
}

func calleeParts(call *ast.Node) *callParts {
	callee := call.Expression()
	if callee.Kind != ast.KindPropertyAccessExpression {
		return nil
	}
	return &callParts{method: callee.AsPropertyAccessExpression().Name().Text(), receiver: callee.Expression()}
}

// stringArgument is the text of a string literal, or of the `tableName` of an object literal; null is a null text.
func stringArgument(node *ast.Node) text {
	value := unwrapExpression(node)
	if value == nil {
		return nullValue
	}
	switch value.Kind {
	case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral:
		return someText(value.Text())
	case ast.KindObjectLiteralExpression:
		if tableName := propertyInitializer(value, "tableName"); tableName != nil {
			return stringArgument(tableName)
		}
	}
	return nullValue
}

func firstArgument(node *ast.Node) *ast.Node {
	return argumentAt(node, 0)
}

func argumentAt(call *ast.Node, index int) *ast.Node {
	if call == nil || call.ArgumentList() == nil {
		return nil
	}
	arguments := call.Arguments()
	if index < len(arguments) {
		return arguments[index]
	}
	return nil
}

func tableArgument(node *ast.Node) text {
	value := unwrapExpression(node)
	if value != nil && value.Kind == ast.KindNewExpression {
		return stringArgument(propertyInitializer(firstArgument(value), "name"))
	}
	return stringArgument(value)
}

// transactionScopes are the transaction callbacks around a call: the innermost, the connection's, and the ones in
// between.
type transactionScopes struct {
	scope      number
	connection number
	ancestors  []float64
}

func (s *codeSource) transactionCallbackScope(node *ast.Node, upFunction *ast.Node, framework string) *transactionScopes {
	scopes := []float64{}
	nestedReceiver := ""
	for current := node.Parent; current != nil && current != upFunction; current = current.Parent {
		if !isFunctionLike(current) || current.Parent == nil || current.Parent.Kind != ast.KindCallExpression {
			continue
		}
		parts := calleeParts(current.Parent)
		if parts == nil || parts.method != "transaction" {
			continue
		}
		var parameter *ast.Node
		if parameters := tsx.Parameters(current); len(parameters) > 0 {
			parameter = parameters[0].Name()
		}
		if len(scopes) > 0 && !isNamedIdentifier(parameter, nestedReceiver) {
			break
		}
		scopes = append(scopes, float64(s.start(current)))
		receiver, isIdentifier := identifierText(parts.receiver)
		if framework != "knex" || !isIdentifier {
			break
		}
		nestedReceiver = receiver
	}
	if len(scopes) == 0 {
		return nil
	}
	return &transactionScopes{
		scope:      number{set: true, value: scopes[0]},
		connection: number{set: true, value: scopes[len(scopes)-1]},
		ancestors:  slices.Clone(scopes[1:]),
	}
}

// parseDefaultSQL parses a raw SQL default (TypeORM `default`, `Sequelize.literal`, `knex.raw`) into an expression.
func parseDefaultSQL(value text) *defaultExpression {
	if !value.isString() || jskit.Trim(value.value) == "" {
		return nil
	}
	statements, err := parsePostgresStatements(newSourceText("SELECT " + value.value))
	if err != nil || len(statements) == 0 {
		return nil
	}
	targets, _ := field(statements[0].node, "SelectStmt", "targetList").([]any)
	if len(targets) == 0 {
		return nil
	}
	expression := field(targets[0], "ResTarget", "val")
	if expression == nil {
		return nil
	}
	return newDefaultExpression(expression)
}

func functionCallDefault(name string) *defaultExpression {
	encoded, _ := json.Marshal(name)
	tree, _ := jskit.JSONParse(`{"FuncCall":{"funcname":[{"String":{"sval":` + string(encoded) + `}}]}}`)
	return newDefaultExpression(tree)
}

// describeBuilderDefault is the default a schema-builder value describes.
func (s *codeSource) describeBuilderDefault(node *ast.Node, dialect string) (bool, *defaultExpression) {
	value := unwrapExpression(node)
	if value == nil {
		return false, nil
	}
	valueText := s.nodeText(value)
	if clientSideDefaults.Test(valueText) {
		return false, nil
	}
	if value.Kind == ast.KindCallExpression {
		parts := calleeParts(value)
		first := stringArgument(firstArgument(value))
		if parts != nil && (parts.method == "literal" || parts.method == "raw") && first.isString() {
			if dialect == "postgres" {
				return true, parseDefaultSQL(first)
			}
			return true, nil
		}
		if parts != nil {
			switch {
			case parts.method == "fn" && first.truthy():
				return true, functionCallDefault(first.value)
			case parts.method == "now":
				return true, functionCallDefault("now")
			case parts.method == "uuid":
				return true, functionCallDefault("gen_random_uuid")
			}
		}
	}
	if nowName.Test(valueText) && value.Kind == ast.KindPropertyAccessExpression {
		return true, functionCallDefault("now")
	}
	return true, nil
}

// builderOperation is an operation read from a schema-builder call, placed at the call.
func (s *codeSource) builderOperation(call *ast.Node, kind string, table text) *migrationOperation {
	operation := createOperation(kind, "")
	operation.place(s.positionOf(call))
	operation.SQL = someText(s.nodeText(call))
	operation.Builder = true
	operation.Table = table
	return operation
}
