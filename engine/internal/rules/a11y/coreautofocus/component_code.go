package coreautofocus

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// componentCode is what the script of one component declares.
type componentCode struct {
	// variables are all declarations of a name outside classes: variables, functions and parameters.
	variables map[string][]*ast.Node
	// members are the class members, and the `methods` of a Vue options object.
	members map[string][]*ast.Node
	// assigned are the values written to `this.name`, as a constructor binds its methods.
	assigned map[string][]*ast.Node
	imports  map[string]importedComponent
	classes  int
	// folder is where an imported module stands, "" for the component itself.
	folder string
	// parsed is false for a script with a syntax error, whose names say nothing.
	parsed bool
	root   *ast.Node
}

type importedComponent struct{ module, name string }

const defaultExport = "default"

type componentCodeKey struct{}

// codeOf parses the component's script once per document, and only when a click handler mentions focus.
func codeOf(context *RuleContext) *componentCode {
	return context.Document.Memo(componentCodeKey{}, func() any {
		code := newComponentCode()
		if file := componentFile(context); file != nil {
			code.parsed, code.root = true, file.AsNode()
			tsx.ForEachDescendant(file.AsNode(), code.declare)
		}
		return code
	}).(*componentCode)
}

func newComponentCode() *componentCode {
	return &componentCode{variables: map[string][]*ast.Node{}, members: map[string][]*ast.Node{}, assigned: map[string][]*ast.Node{}, imports: map[string]importedComponent{}}
}

func componentFile(context *RuleContext) *ast.SourceFile {
	name, source, kind := context.Document.File, context.Document.Text, core.ScriptKindTSX
	switch {
	// A type assertion such as `<T>value` is a syntax error when read as TSX.
	case strings.HasSuffix(name, ".ts"):
		kind = core.ScriptKindTS
	case strings.HasSuffix(name, ".html"):
		source, kind = ComponentScript(context), core.ScriptKindTS
	case !isScriptFile(name):
		script, err := sharedmisc.ExtractImporterScript(name, source)
		if err != nil {
			return nil
		}
		source, kind = script.Text, core.ScriptKindTS
		if script.TSX {
			kind = core.ScriptKindTSX
		}
	}
	return parseCode(source, kind)
}

// parseCode is nil for code with a syntax error, which would read as something else than what runs.
func parseCode(source string, kind core.ScriptKind) *ast.SourceFile {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/component.tsx", Path: "/component.tsx"}, source, kind)
	if file == nil || len(file.Diagnostics()) > 0 {
		return nil
	}
	return file
}

func (code *componentCode) declare(node *ast.Node) {
	switch {
	case ast.IsImportDeclaration(node):
		code.declareImports(node)
	case ast.IsVariableDeclaration(node) || ast.IsFunctionDeclaration(node) || ast.IsParameterDeclaration(node) || ast.IsBindingElement(node):
		addDeclaration(code.variables, node)
	case ast.IsClassLike(node):
		code.classes++
		for _, member := range node.Members() {
			addDeclaration(code.members, member)
		}
	case ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken:
		code.declareAssigned(node.AsBinaryExpression())
	case ast.IsPropertyAssignment(node) && declaredIdentifier(node) == "methods" && ast.IsObjectLiteralExpression(node.Initializer()):
		for _, method := range node.Initializer().Properties() {
			addDeclaration(code.members, method)
		}
	}
}

func (code *componentCode) declareAssigned(assignment *ast.BinaryExpression) {
	target := assignment.Left
	if ast.IsPropertyAccessExpression(target) && target.Expression().Kind == ast.KindThisKeyword {
		name := target.Name().Text()
		code.assigned[name] = append(code.assigned[name], assignment.Right)
	}
}

// method is the function `this.name` calls: a class member, or the one function ever assigned to that name.
func (code *componentCode) method(name string) *ast.Node {
	if len(code.members[name]) == 0 && len(code.assigned[name]) == 1 {
		return memoizedFunction(bareExpression(code.assigned[name][0]))
	}
	return functionOf(code.members[name])
}

func addDeclaration(declarations map[string][]*ast.Node, node *ast.Node) {
	if name := declaredIdentifier(node); name != "" {
		declarations[name] = append(declarations[name], node)
	}
}

func declaredIdentifier(node *ast.Node) string {
	if name := node.Name(); name != nil && ast.IsIdentifier(name) {
		return name.Text()
	}
	return ""
}

func (code *componentCode) declareImports(declaration *ast.Node) {
	clause := declaration.ImportClause()
	if clause == nil || !ast.IsStringLiteral(declaration.ModuleSpecifier()) {
		return
	}
	module := declaration.ModuleSpecifier().Text()
	if clause.Name() != nil {
		code.imports[clause.Name().Text()] = importedComponent{module, defaultExport}
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings == nil || !ast.IsNamedImports(bindings) {
		return
	}
	for _, binding := range bindings.Elements() {
		code.imports[binding.Name().Text()] = importedComponent{module, binding.PropertyNameOrName().Text()}
	}
}

// valueOf is what the only declaration of a name holds, nil when several components in the file declare it.
func valueOf(declarations []*ast.Node) *ast.Node {
	if len(declarations) != 1 {
		return nil
	}
	declaration := declarations[0]
	if ast.IsVariableDeclaration(declaration) || ast.IsPropertyDeclaration(declaration) || ast.IsPropertyAssignment(declaration) {
		return bareExpression(declaration.Initializer())
	}
	return nil
}

// functionOf is the function that the only declaration of a name declares or holds, also inside `useCallback`. A `let`
// can hold another one by the time of the click, as `export let onPick = () => {}` does when the parent passes its own.
func functionOf(declarations []*ast.Node) *ast.Node {
	if len(declarations) == 1 && (ast.IsFunctionDeclaration(declarations[0]) || ast.IsMethodDeclaration(declarations[0])) {
		return declarations[0]
	}
	if len(declarations) == 1 && ast.IsVariableDeclaration(declarations[0]) && !ast.IsVarConst(declarations[0]) {
		return nil
	}
	return memoizedFunction(valueOf(declarations))
}

func memoizedFunction(value *ast.Node) *ast.Node {
	if value == nil {
		return nil
	}
	if ast.IsCallExpression(value) && calledName(value) == "useCallback" && len(tsx.Arguments(value)) > 0 {
		value = bareExpression(tsx.Arguments(value)[0])
	}
	if ast.IsFunctionExpressionOrArrowFunction(value) {
		return value
	}
	return nil
}

// bareExpression steps over parentheses, type assertions and `!`.
func bareExpression(expression *ast.Node) *ast.Node {
	if expression == nil {
		return nil
	}
	return ast.SkipOuterExpressions(expression, ast.OEKAll)
}

// calledName is the last name of what a call calls, "" for any other callee.
func calledName(call *ast.Node) string {
	callee := bareExpression(call.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	return ""
}
