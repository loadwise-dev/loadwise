// Port of lib/security/taint/original-string-validation.ts.
package taintcall

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// priorValidationStatement is nil when undefined.
func priorValidationStatement(use *ast.Node) *ast.Node {
	statement := tsx.FindAncestor(use, ast.IsStatement)
	if statement == nil || !ast.IsBlock(tsx.Parent(statement)) {
		return nil
	}
	block := tsx.Parent(statement)
	statements := tsx.Statements(block)
	index := slices.Index(statements, statement)
	if index > 0 {
		return statements[index-1]
	}
	// A rejecting validation before a try block must still succeed before the query inside it runs.
	owner := tsx.Parent(block)
	if index == 0 && ast.IsTryStatement(owner) && owner.AsTryStatement().TryBlock == block && ast.IsBlock(tsx.Parent(owner)) {
		siblings := tsx.Statements(tsx.Parent(owner))
		if ownerIndex := slices.Index(siblings, owner); ownerIndex >= 1 {
			return siblings[ownerIndex-1]
		}
	}
	return nil
}

// propertyCall is the `{ call, member }` object ordinaryPropertyCall returns.
type propertyCall struct {
	call   *ast.Node
	member *ast.Node
}

// ordinaryPropertyCall is nil when undefined.
func ordinaryPropertyCall(node *ast.Node) *propertyCall {
	if node == nil || !ast.IsCallExpression(node) || node.AsCallExpression().QuestionDotToken != nil {
		return nil
	}
	member := skipOuterExpressions(node.Expression())
	if ast.IsPropertyAccessExpression(member) && member.AsPropertyAccessExpression().QuestionDotToken == nil {
		return &propertyCall{call: node, member: member}
	}
	return nil
}

func plainStringModifier(call *ast.Node, name string, library string) bool {
	arguments := tsx.Arguments(call)
	if library == "joi" && name == "required" {
		return len(arguments) == 0
	}
	return (name == "min" || name == "max" || name == "length") && len(arguments) == 1 && ast.IsNumericLiteral(arguments[0])
}

func plainStringSchema(node *ast.Node, library string, typeChecker *checker.Checker) bool {
	current := skipOuterExpressions(node)
	for depth := 0; depth < MaxSchemaDepth; depth++ {
		method := ordinaryPropertyCall(current)
		if method == nil {
			return false
		}
		call, member := method.call, method.member
		owner := skipOuterExpressions(member.Expression())
		name := member.Name().Text()
		if ast.IsIdentifier(owner) && originalSchemaLibrary(owner, typeChecker) == library {
			return name == "string" && len(tsx.Arguments(call)) == 0
		}
		if !plainStringModifier(call, name, library) {
			return false
		}
		current = owner
	}
	return false
}

// originalSchemaLibrary is "" for the TS undefined.
func originalSchemaLibrary(root *ast.Node, typeChecker *checker.Checker) string {
	declaration := LocalDeclaration(root, typeChecker)
	if declaration != nil && queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return ""
	}
	binding := securitybindings.ImportedFrom(root, typeChecker)
	if binding == nil {
		return ""
	}
	namespace := binding.Exported != nil && (*binding.Exported == "*" || *binding.Exported == "default")
	if binding.Module == "joi" && namespace {
		return "joi"
	}
	if binding.Module == "zod" && (namespace || (binding.Exported != nil && *binding.Exported == "z")) {
		return "zod"
	}
	return ""
}

var directValidationMethods = membershipOf([]string{
	"parse",
	"parseAsync",
	"safeParse",
	"safeParseAsync",
	"validate",
	"validateAsync",
})

func namedImportAliases(source *ast.SourceFile) map[string]string {
	imports := map[string]string{}
	for _, statement := range source.Statements.Nodes {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		importClause := statement.AsImportDeclaration().ImportClause
		if importClause == nil {
			continue
		}
		bindings := importClause.AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, specifier := range bindings.Elements() {
			if propertyName := specifier.AsImportSpecifier().PropertyName; propertyName != nil {
				imports[specifier.Name().Text()] = propertyName.Text()
			}
		}
	}
	return imports
}

// escapeIndex is what indexPossibleEscapes returns.
type escapeIndex struct {
	candidates map[string][]*ast.Node
	escaped    map[*ast.Node]bool
}

func indexPossibleEscapes(sources []*ast.SourceFile) *escapeIndex {
	candidates := map[string][]*ast.Node{}
	for _, source := range sources {
		if !queryloopsguard.IsProjectSource(source) {
			continue
		}
		imports := namedImportAliases(source)
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if !ast.IsIdentifier(node) {
				tsx.ForEachChild(node, visit)
				return
			}
			parent := tsx.Parent(node)
			if ast.IsImportSpecifier(parent) || (ast.IsVariableDeclaration(parent) && node == parent.Name()) {
				return
			}
			if ast.IsPropertyAccessExpression(parent) &&
				tsx.Unreparse(parent.Expression()) == node &&
				directValidationMethods[parent.Name().Text()] &&
				ast.IsCallExpression(tsx.Parent(parent)) &&
				tsx.Unreparse(tsx.Parent(parent).Expression()) == parent {
				return
			}
			// A nested declaration may shadow an imported alias with the same spelling.
			names := []string{node.Text()}
			if imported, aliased := imports[node.Text()]; aliased && imported != node.Text() {
				names = append(names, imported)
			}
			for _, name := range names {
				candidates[name] = append(candidates[name], node)
			}
		}
		tsx.ForEachChild(source.AsNode(), visit)
	}
	return &escapeIndex{candidates: candidates, escaped: map[*ast.Node]bool{}}
}

// schemaEscapesKey is the `WeakMap` of escape indexes by checker; its value is nil until the index was built.
var schemaEscapesKey = rule.NewKey[*escapeIndexSlot]("taintcall.schemaEscapes")

type escapeIndexSlot struct {
	index *escapeIndex
}

func schemaUsesAreDirect(receiver *ast.Node, typeChecker *checker.Checker, program *compiler.Program) bool {
	declaration := LocalDeclaration(receiver, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	slot := schemaEscapesKey.InChecker(typeChecker, func() *escapeIndexSlot { return &escapeIndexSlot{} })
	if slot.index == nil {
		if program == nil {
			return false
		}
		slot.index = indexPossibleEscapes(program.GetSourceFiles())
	}
	index := slot.index
	// Resolve only the spellings of schemas reaching a query, once for each spelling.
	name := declaration.Name().Text()
	for _, candidate := range index.candidates[name] {
		symbol := sharedmisc.SymbolOf(candidate, typeChecker)
		if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
			symbol = typeChecker.GetAliasedSymbol(symbol)
		}
		if symbol != nil && symbol.ValueDeclaration != nil {
			index.escaped[symbol.ValueDeclaration] = true
		}
	}
	delete(index.candidates, name)
	return !index.escaped[declaration]
}

// constantDestructuredBinding is nil when undefined.
func constantDestructuredBinding(value *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := sharedmisc.SymbolOf(value, typeChecker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	binding := symbol.ValueDeclaration
	if !ast.IsBindingElement(binding) || !ast.IsObjectBindingPattern(binding.Parent) {
		return nil
	}
	declaration := binding.Parent.Parent
	if ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		return symbol
	}
	return nil
}

// priorValidation is the object priorValidationCall returns.
type priorValidation struct {
	input      *ast.Node
	receiver   *ast.Node
	awaited    bool
	methodName string
}

// priorValidationCall is nil when undefined.
func priorValidationCall(value *ast.Node) *priorValidation {
	statement := priorValidationStatement(value)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	expression := skipOuterExpressions(statement.Expression())
	awaited := ast.IsAwaitExpression(expression)
	callee := expression
	if awaited {
		callee = skipOuterExpressions(expression.Expression())
	}
	method := ordinaryPropertyCall(callee)
	if method == nil || len(tsx.Arguments(method.call)) != 1 {
		return nil
	}
	input := skipOuterExpressions(tsx.Arguments(method.call)[0])
	receiver := skipOuterExpressions(method.member.Expression())
	if ast.IsObjectLiteralExpression(input) && ast.IsIdentifier(receiver) {
		return &priorValidation{input: input, receiver: receiver, awaited: awaited, methodName: method.member.Name().Text()}
	}
	return nil
}

// plainStringSchemaFields is the `{ fields, library }` object plainStringFields returns.
type plainStringSchemaFields struct {
	fields  *jskit.Map[string, *ast.Node]
	library string
}

// plainStringFields is nil when undefined.
func plainStringFields(receiver *ast.Node, typeChecker *checker.Checker) *plainStringSchemaFields {
	declaration := LocalDeclaration(receiver, typeChecker)
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 ||
		declaration.Initializer() == nil {
		return nil
	}
	// Only the receiver's own uses are checked for escapes. Following another local alias would
	// leave the original schema's uses unaccounted for.
	factory := ordinaryPropertyCall(skipOuterExpressions(declaration.Initializer()))
	if factory == nil || factory.member.Name().Text() != "object" || len(tsx.Arguments(factory.call)) != 1 {
		return nil
	}
	root := skipOuterExpressions(factory.member.Expression())
	if !ast.IsIdentifier(root) {
		return nil
	}
	library := originalSchemaLibrary(root, typeChecker)
	if library != "joi" && library != "zod" {
		return nil
	}
	shape := skipOuterExpressions(tsx.Arguments(factory.call)[0])
	if !ast.IsObjectLiteralExpression(shape) {
		return nil
	}
	fields := ObjectFields(shape, typeChecker)
	if fields == nil {
		return nil
	}
	// Sibling custom callbacks could rewrite the temporary object before the target is checked.
	invalid := false
	fields.Each(func(name string, field *ast.Node) {
		if !invalid && (name == "__proto__" || !plainStringSchema(field, library, typeChecker)) {
			invalid = true
		}
	})
	if invalid {
		return nil
	}
	return &plainStringSchemaFields{fields: fields, library: library}
}

func isThrowingValidation(method string, awaited bool, library string) bool {
	if library == "joi" {
		return awaited && method == "validateAsync"
	}
	return method == "parse" || (awaited && method == "parseAsync")
}

func matchesOriginalInput(input *ast.Node, fields *jskit.Map[string, *ast.Node], binding *ast.Symbol, typeChecker *checker.Checker) bool {
	actual := ObjectFields(input, typeChecker)
	if actual == nil {
		return false
	}
	matched := false
	for _, name := range actual.Keys() {
		original, _ := actual.Get(name)
		if name == "__proto__" || !ast.IsIdentifier(original) {
			return false
		}
		if fields.Has(name) && sharedmisc.SymbolOf(original, typeChecker) == binding {
			matched = true
		}
	}
	return matched
}

// ValidatesOriginalString reports whether throwing validation of a fresh object proves one original const binding is a
// string before MongoDB sees it. It does not constrain the string's alphabet for any other type of sink. program is nil
// when undefined.
func ValidatesOriginalString(value *ast.Node, typeChecker *checker.Checker, program *compiler.Program) bool {
	binding := constantDestructuredBinding(value, typeChecker)
	if binding == nil {
		return false
	}
	validation := priorValidationCall(value)
	if validation == nil {
		return false
	}
	schema := plainStringFields(validation.receiver, typeChecker)
	if schema == nil || !isThrowingValidation(validation.methodName, validation.awaited, schema.library) {
		return false
	}
	return matchesOriginalInput(validation.input, schema.fields, binding, typeChecker) &&
		schemaUsesAreDirect(validation.receiver, typeChecker, program)
}
