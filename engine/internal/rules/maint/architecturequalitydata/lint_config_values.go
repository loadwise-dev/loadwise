package architecturequalitydata

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A lint config is read into plain values: string, float64, bool, nil, []any and lintObject. What only running the
// config would tell is an unreadableValue.
type unreadableValue struct{}

type lintEntry struct {
	key   string
	value any
	// opaque entries, such as a spread, may set any key.
	opaque bool
}

// lintObject keeps the written order, because a later entry replaces an earlier one.
type lintObject []lintEntry

func (object lintObject) get(key string) (value any, stated bool) {
	for index := len(object) - 1; index >= 0; index-- {
		entry := object[index]
		if entry.opaque {
			return unreadableValue{}, true
		}
		if entry.key == key {
			return entry.value, true
		}
	}
	return nil, false
}

// parseLintScript reads a JavaScript, TypeScript or JSON config. JSON goes the same way because ESLint allows comments in it.
func parseLintScript(filename, text string, kind core.ScriptKind) any {
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: tspath.Path(filename)}, text, kind)
	if len(source.Diagnostics()) > 0 {
		return unreadableValue{}
	}
	if kind == core.ScriptKindJSON {
		statements := tsx.Statements(source.AsNode())
		if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
			return unreadableValue{}
		}
		return literalValue(statements[0].Expression(), nil)
	}
	exported := exportedConfig(source)
	if exported == nil {
		return unreadableValue{}
	}
	constants := scalarConstants(source)
	if ast.IsCallExpression(exported) {
		if !callsDefineConfig(source, exported) {
			return unreadableValue{}
		}
		return literalList(tsx.Arguments(exported), constants)
	}
	return literalValue(exported, constants)
}

func literalValue(expression *ast.Node, constants map[string]any) any {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil {
		return unreadableValue{}
	}
	switch {
	case ast.IsStringLiteralLike(node):
		return node.Text()
	case ast.IsNumericLiteral(node):
		if number, err := strconv.ParseFloat(node.Text(), 64); err == nil {
			return number
		}
	case node.Kind == ast.KindTrueKeyword:
		return true
	case node.Kind == ast.KindFalseKeyword:
		return false
	case node.Kind == ast.KindNullKeyword:
		return nil
	case ast.IsIdentifier(node):
		if value, known := constants[node.Text()]; known {
			return value
		}
	case ast.IsArrayLiteralExpression(node):
		return literalList(node.Elements(), constants)
	case ast.IsObjectLiteralExpression(node):
		return literalObject(node, constants)
	}
	return unreadableValue{}
}

func literalList(nodes []*ast.Node, constants map[string]any) []any {
	values := make([]any, len(nodes))
	for index, node := range nodes {
		values[index] = literalValue(node, constants)
	}
	return values
}

func literalObject(node *ast.Node, constants map[string]any) lintObject {
	object := lintObject{}
	for _, property := range node.Properties() {
		name := property.Name()
		if name == nil || !(ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) {
			object = append(object, lintEntry{opaque: true})
			continue
		}
		var value any = unreadableValue{}
		if ast.IsPropertyAssignment(property) {
			value = literalValue(property.Initializer(), constants)
		}
		object = append(object, lintEntry{key: name.Text(), value: value})
	}
	return object
}

// scalarConstants are named severities such as `const OFF = 0`. Nothing can change them later, unlike an object.
func scalarConstants(source *ast.SourceFile) map[string]any {
	constants := map[string]any{}
	eachTopLevelConstant(source, func(name string, initializer *ast.Node) {
		switch value := literalValue(initializer, nil).(type) {
		case string, float64:
			constants[name] = value
		}
	})
	return constants
}

func eachTopLevelConstant(source *ast.SourceFile, visit func(name string, initializer *ast.Node)) {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		list := statement.AsVariableStatement().DeclarationList
		if list.LoadFlags()&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
			continue
		}
		for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(declaration.Name()) && declaration.Initializer() != nil {
				visit(declaration.Name().Text(), declaration.Initializer())
			}
		}
	}
}

// exportedConfig is the expression the config file exports, or nil when other code of the file could still change it.
func exportedConfig(source *ast.SourceFile) *ast.Node {
	var exported *ast.Node
	for _, statement := range tsx.Statements(source.AsNode()) {
		value := exportedValue(source, statement)
		if value == nil {
			continue
		}
		if exported != nil {
			return nil
		}
		exported = sharedmisc.UnwrapExpression(value)
	}
	if exported == nil || !ast.IsIdentifier(exported) {
		return exported
	}
	name := exported.Text()
	if countReads(source, name) != 1 {
		return nil
	}
	var initializer *ast.Node
	eachTopLevelConstant(source, func(constant string, value *ast.Node) {
		if constant == name {
			initializer = sharedmisc.UnwrapExpression(value)
		}
	})
	return initializer
}

func exportedValue(source *ast.SourceFile, statement *ast.Node) *ast.Node {
	if ast.IsExportAssignment(statement) {
		return statement.Expression()
	}
	if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
		return nil
	}
	assignment := statement.Expression().AsBinaryExpression()
	target := assignment.Left
	if assignment.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsPropertyAccessExpression(target) ||
		!ast.IsIdentifier(target.Expression()) || target.Expression().Text() != "module" || target.Name().Text() != "exports" {
		return nil
	}
	// `module.exports.rules = ...` elsewhere would change what is exported here.
	if countReads(source, "module") != 1 || countReads(source, "exports") != 0 {
		return nil
	}
	return assignment.Right
}

// countReads counts the mentions of a name that are not themselves a declaration, a key or a member.
func countReads(source *ast.SourceFile, name string) int {
	reads := 0
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if !ast.IsIdentifier(node) || node.Text() != name {
			return
		}
		if parent := tsx.Parent(node); parent.Name() != node || ast.IsShorthandPropertyAssignment(parent) {
			reads++
		}
	})
	return reads
}

// callsDefineConfig matches ESLint's own helper, which returns its arguments as one list.
func callsDefineConfig(source *ast.SourceFile, call *ast.Node) bool {
	const helper = "defineConfig"
	if !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != helper {
		return false
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) || statement.ModuleSpecifier().Text() != "eslint/config" {
			continue
		}
		clause := statement.ImportClause()
		if clause == nil {
			continue
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, element := range bindings.Elements() {
			if element.Name().Text() == helper && element.AsImportSpecifier().PropertyName == nil {
				return true
			}
		}
	}
	return false
}
