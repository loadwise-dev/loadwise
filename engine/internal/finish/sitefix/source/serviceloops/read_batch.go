package serviceloops

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type readPlan struct {
	itemIndex int
	listName  string
	lines     []string
	bare      bool
	single    bool
	needsIn   bool
	note      string
}

type splitRead struct {
	read   *ast.Node
	before []*ast.Node
	after  []*ast.Node
}

type statementQuery struct {
	isReturn bool
	call     *ast.Node
	name     string
}

type readShape struct {
	method      string
	batchMethod string
	options     *ast.Node
	byMethod    bool
	keyProperty *ast.Node
	key         string
	parameter   string
}

type keyEdit struct {
	edits []sitefix.Edit
	added bool
}

var (
	typeormBatchReads = map[string]string{
		"find":      "find",
		"findBy":    "findBy",
		"findOne":   "find",
		"findOneBy": "findBy",
	}
	prismaBatchReads = map[string]string{
		"findMany":   "findMany",
		"findFirst":  "findMany",
		"findUnique": "findMany",
	}
	singleReads = jskit.NewSet("findOne", "findOneBy", "findFirst", "findUnique")
	readOptions = jskit.NewSet("where", "select", "relations", "order", "orderBy", "include", "withDeleted")
	pluralYRe   = jsre.MustCompile(`[^aeiou]y$`, "")
)

func batchReadMethod(family, method string) string {
	if family == "typeorm" {
		return typeormBatchReads[method]
	}
	if family == "prisma" {
		return prismaBatchReads[method]
	}
	return ""
}

func splitAroundRead(statements []*ast.Node, family string) *splitRead {
	index := -1
	for i, statement := range statements {
		method := ""
		if q := queryStatement(statement); q != nil {
			method = q.call.Expression().AsPropertyAccessExpression().Name().Text()
		}
		if contains(statement, ast.IsAwaitExpression) || (method != "" && batchReadMethod(family, method) != "") {
			index = i
			break
		}
	}
	if index == -1 {
		return nil
	}
	read := statements[index]
	before := statements[:index]
	after := statements[index+1:]
	for _, statement := range before {
		if !ast.IsVariableStatement(statement) || (statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst) == 0 {
			return nil
		}
	}
	return &splitRead{read: read, before: before, after: after}
}

// The batch returns map() directly, without the caller's Promise.all. A
// post-query helper call or alias could therefore leak unresolved promises.
func resolvedReadResult(query *statementQuery, after []*ast.Node) bool {
	if query.isReturn {
		return len(after) == 0
	}
	if len(after) != 1 || !ast.IsReturnStatement(after[0]) || after[0].Expression() == nil {
		return false
	}
	result := unwrap(after[0].Expression())
	if ast.IsIdentifier(result) {
		return result.Text() == query.name
	}
	if singleReads.Has(query.call.Expression().Name().Text()) || !isMethodCall(result) ||
		result.Expression().Name().Text() != "map" || contains(result, ast.IsAwaitExpression) {
		return false
	}
	rows := unwrap(result.Expression().Expression())
	return ast.IsIdentifier(rows) && rows.Text() == query.name
}

func queryStatement(statement *ast.Node) *statementQuery {
	if ast.IsReturnStatement(statement) && statement.Expression() != nil {
		if call := queryCall(statement.Expression()); call != nil {
			return &statementQuery{isReturn: true, call: call}
		}
		return nil
	}
	if ast.IsVariableStatement(statement) {
		decls := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(decls) != 1 {
			return nil
		}
		decl := decls[0]
		if !ast.IsIdentifier(decl.Name()) || decl.Initializer() == nil {
			return nil
		}
		if call := queryCall(decl.Initializer()); call != nil {
			return &statementQuery{call: call, name: decl.Name().Text()}
		}
	}
	return nil
}

func planReadShape(source *ast.SourceFile, call *ast.Node, family string, parameterNames *jskit.Set[string]) *readShape {
	method := call.Expression().AsPropertyAccessExpression().Name().Text()
	batchMethod := batchReadMethod(family, method)
	if batchMethod == "" || len(call.Arguments()) != 1 {
		return nil
	}
	options := unwrap(call.Arguments()[0])
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	byMethod := strings.HasSuffix(method, "By")
	where := options
	if !byMethod {
		for _, property := range options.AsObjectLiteralExpression().Properties.Nodes {
			target := property
			if property.Name() != nil {
				target = property.Name()
			}
			if !readOptions.Has(fixkit.TextOf(source, target)) {
				return nil
			}
		}
		whereProp := objectProperty(options, "where")
		if whereProp == nil || !ast.IsPropertyAssignment(whereProp) {
			return nil
		}
		whereValue := unwrap(whereProp.Initializer())
		if !ast.IsObjectLiteralExpression(whereValue) {
			return nil
		}
		where = whereValue
	}
	var keyProperties []*ast.Node
	for _, property := range where.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsShorthandPropertyAssignment(property) {
			if parameterNames.Has(property.Name().Text()) {
				keyProperties = append(keyProperties, property)
			}
		} else if ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Initializer()) &&
			parameterNames.Has(property.Initializer().Text()) {
			keyProperties = append(keyProperties, property)
		}
	}
	if len(keyProperties) != 1 || !ast.IsIdentifier(keyProperties[0].Name()) {
		return nil
	}
	keyProperty := keyProperties[0]
	var parameter string
	if ast.IsShorthandPropertyAssignment(keyProperty) {
		parameter = keyProperty.Name().Text()
	} else if ast.IsIdentifier(keyProperty.Initializer()) {
		parameter = keyProperty.Initializer().Text()
	} else {
		return nil
	}
	return &readShape{
		method:      method,
		batchMethod: batchMethod,
		options:     options,
		byMethod:    byMethod,
		keyProperty: keyProperty,
		key:         keyProperty.Name().Text(),
		parameter:   parameter,
	}
}

type textEdit struct {
	start, end int
	text       string
}

func batchOptionsText(source *ast.SourceFile, shape *readShape, family, listName string, edits []textEdit) string {
	base := fixkit.Start(source, shape.options)
	inExpr := "{ in: " + listName + " }"
	if family == "typeorm" {
		inExpr = "In(" + listName + ")"
	}
	replacements := make([]textEdit, 0, len(edits)+1)
	replacements = append(replacements, textEdit{
		start: fixkit.Start(source, shape.keyProperty),
		end:   shape.keyProperty.End(),
		text:  shape.key + ": " + inExpr,
	})
	replacements = append(replacements, edits...)
	slices.SortStableFunc(replacements, func(left, right textEdit) int {
		return right.start - left.start
	})
	result := fixkit.TextOf(source, shape.options)
	for _, r := range replacements {
		s := r.start - base
		e := r.end - base
		if s < 0 {
			s = 0
		}
		if e > len(result) {
			e = len(result)
		}
		if s <= e {
			result = result[:s] + r.text + result[e:]
		}
	}
	return result
}

func selectKeyEdit(source *ast.SourceFile, shape *readShape) ([]textEdit, bool, bool) {
	if shape.byMethod {
		return nil, false, true
	}
	selectProperty := objectProperty(shape.options, "select")
	if selectProperty == nil {
		return nil, false, true
	}
	if !ast.IsPropertyAssignment(selectProperty) {
		return nil, false, false
	}
	sel := unwrap(selectProperty.Initializer())
	if ast.IsArrayLiteralExpression(sel) {
		elements := sel.AsArrayLiteralExpression().Elements.Nodes
		selected := false
		for _, element := range elements {
			if !ast.IsStringLiteralLike(element) {
				return nil, false, false
			}
			selected = selected || element.Text() == shape.key
		}
		if selected {
			return nil, false, true
		}
		quote := "'"
		if len(elements) > 0 && strings.HasPrefix(fixkit.TextOf(source, elements[0]), "\"") {
			quote = "\""
		}
		separator := ""
		insertAt := sel.End() - 1
		if len(elements) > 0 {
			separator = ", "
			insertAt = elements[len(elements)-1].End()
		}
		return []textEdit{{start: insertAt, end: insertAt, text: separator + quote + shape.key + quote}}, true, true
	}
	if !ast.IsObjectLiteralExpression(sel) {
		return nil, false, false
	}
	if objectProperty(sel, shape.key) != nil {
		return nil, false, true
	}
	opening := fixkit.Start(source, sel) + 1
	return []textEdit{{start: opening, end: opening, text: " " + shape.key + ": true,"}}, true, true
}

func pluralOf(name string) string {
	if strings.HasSuffix(name, "s") {
		return name + "List"
	}
	if pluralYRe.Test(name) {
		return name[:len(name)-1] + "ies"
	}
	return name + "s"
}

func promisedType(source *ast.SourceFile, declaration *ast.Node) *ast.Node {
	typeNode := declaration.Type()
	if typeNode == nil {
		return nil
	}
	if ast.IsTypeReferenceNode(typeNode) {
		ref := typeNode.AsTypeReferenceNode()
		if fixkit.TextOf(source, ref.TypeName) == "Promise" && ref.TypeArguments != nil && len(ref.TypeArguments.Nodes) == 1 {
			return ref.TypeArguments.Nodes[0]
		}
	}
	return nil
}

func reindented(source *ast.SourceFile, statement *ast.Node, from, to string) []string {
	raw := strings.Split(fixkit.TextOf(source, statement), "\n")
	out := make([]string, len(raw))
	for i, line := range raw {
		if i == 0 {
			out[i] = to + line
		} else if strings.HasPrefix(line, from) {
			out[i] = to + line[len(from):]
		} else {
			out[i] = line
		}
	}
	return out
}

// lookupNames are the names a lookup over the batch rows uses: the rows, one row, its key column and the value sought.
type lookupNames struct {
	rows, row, key, parameter string
}

func rowLookup(single bool, names lookupNames, typed bool, taken func(string) bool) ([]string, string, bool) {
	rowsName, rowName, key, parameter := names.rows, names.row, names.key, names.parameter
	_, firstLength := utf8.DecodeRuneInString(key)
	mapName := rowsName + "By" + jskit.ToUpperCase(key[:firstLength]) + key[firstLength:]
	if taken(mapName) {
		return nil, "", false
	}
	if !single {
		mapType := ""
		if typed {
			mapType = "<unknown, typeof " + rowsName + ">"
		}
		rowKey := rowName + "." + key
		lines := []string{
			"const " + mapName + " = new Map" + mapType + "();",
			"for (const " + rowName + " of " + rowsName + ") { const group = " + mapName + ".get(" + rowKey + "); if (group) group.push(" + rowName + "); else " + mapName + ".set(" + rowKey + ", [" + rowName + "]); }",
		}
		match := "[...(" + mapName + ".get(" + parameter + ") ?? [])]"
		return lines, match, true
	}
	asConst := ""
	if typed {
		asConst = " as const"
	}
	entry := "[" + rowName + "." + key + ", " + rowName + "]" + asConst
	lines := []string{
		"const " + mapName + " = new Map(" + rowsName + ".map((" + rowName + ") => " + entry + ").reverse());",
	}
	return lines, mapName + ".get(" + parameter + ") ?? null", true
}

func planReadBatch(callee calleeHelper, family string, typed bool) *readPlan {
	declaration := callee.declaration
	source := callee.file.Source
	parameterNames := simpleParameterNames(declaration)
	if !ast.IsBlock(declaration.Body()) || parameterNames == nil {
		return nil
	}
	statements := tsx.Statements(declaration.Body())
	parts := splitAroundRead(statements, family)
	if parts == nil {
		return nil
	}
	query := queryStatement(parts.read)
	if query == nil || !resolvedReadResult(query, parts.after) {
		return nil
	}
	shape := planReadShape(source, query.call, family, jskit.NewSet(parameterNames...))
	if shape == nil {
		return nil
	}
	itemIndex := slices.Index(parameterNames, shape.parameter)
	itemParameter := tsx.Parameters(declaration)[itemIndex]
	if typed {
		paramType := itemParameter.Type()
		if paramType == nil {
			return nil
		}
		typeText := fixkit.TextOf(source, paramType)
		if typeText != "string" && typeText != "number" {
			return nil
		}
	}
	paramSet := jskit.NewSet(shape.parameter)
	for _, statement := range statements {
		if statement != parts.read && references(statement, paramSet) {
			return nil
		}
	}
	keyUses := 0
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Text() == shape.parameter && !isPropertyName(node) {
			keyUses++
		}
		tsx.ForEachChild(node, visit)
	}
	visit(query.call.Arguments()[0])
	if keyUses != 1 {
		return nil
	}
	selEdits, selAdded, selOK := selectKeyEdit(source, shape)
	if !selOK {
		return nil
	}
	taken := func(name string) bool {
		return contains(declaration, func(node *ast.Node) bool {
			return ast.IsIdentifier(node) && node.Text() == name
		})
	}
	listName := pluralOf(shape.parameter)
	rowsName := "rows"
	if taken("rows") {
		rowsName = "batchRows"
	}
	rowName := "row"
	if taken("row") {
		rowName = "batchRow"
	}
	if taken(listName) || taken(rowsName) || taken(rowName) {
		return nil
	}
	single := singleReads.Has(shape.method)
	receiver := fixkit.TextOf(source, query.call.Expression().Expression())
	options := batchOptionsText(source, shape, family, listName, selEdits)
	lookupLines, match, ok := rowLookup(single, lookupNames{rows: rowsName, row: rowName, key: shape.key, parameter: shape.parameter}, typed, taken)
	if !ok {
		return nil
	}
	returnType := ""
	if returned := promisedType(source, declaration); returned != nil {
		text := fixkit.TextOf(source, returned)
		if ast.IsUnionTypeNode(returned) {
			returnType = "(" + text + ")[]"
		} else {
			returnType = text + "[]"
		}
	}
	indentation := fixkit.IndentationAt(source.Text(), fixkit.Start(source, declaration))
	bodyIndentation := fixkit.IndentationAt(source.Text(), fixkit.Start(source, statements[0]))
	step := "  "
	if len(bodyIndentation) > len(indentation) {
		step = bodyIndentation[len(indentation):]
	}
	lines := []string{
		indentation + signatureText(source, declaration, batchSignature{"BATCH_NAME", itemIndex, listName, typed, returnType}),
		bodyIndentation + "if (!" + listName + ".length) return [];",
	}
	for _, statement := range parts.before {
		lines = append(lines, reindented(source, statement, bodyIndentation, bodyIndentation)...)
	}
	lines = append(lines, bodyIndentation+"const "+rowsName+" = await "+receiver+"."+shape.batchMethod+"("+options+");")
	for _, line := range lookupLines {
		lines = append(lines, bodyIndentation+line)
	}
	if query.isReturn {
		lines = append(lines, bodyIndentation+"return "+listName+".map(("+shape.parameter+") => "+match+");")
	} else {
		lines = append(lines,
			bodyIndentation+"return "+listName+".map(("+shape.parameter+") => {",
			bodyIndentation+step+"const "+query.name+" = "+match+";",
		)
		for _, statement := range parts.after {
			lines = append(lines, reindented(source, statement, bodyIndentation, bodyIndentation+step)...)
		}
		lines = append(lines, bodyIndentation+"});")
	}
	lines = append(lines, indentation+"}")
	note := shape.method + "() per item becomes one " + shape.batchMethod + "() over all keys, "
	if single {
		note += "looked up by `" + shape.key + "` in a Map (first match, null when missing)."
	} else {
		note += "matched back with === on `" + shape.key + "`."
	}
	if selAdded {
		note += " The rows now also select `" + shape.key + "`."
	}
	if len(parts.before) > 0 {
		note += " The lines before the query run once per batch instead of once per item."
	}
	return &readPlan{
		itemIndex: itemIndex,
		listName:  listName,
		lines:     lines,
		bare:      len(parts.after) == 0,
		single:    single,
		needsIn:   family == "typeorm",
		note:      note,
	}
}
