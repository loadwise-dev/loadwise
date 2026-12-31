package analysis

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Reformatting changes white space and block braces, so both wrappers are
// recognised from the syntax tree after a cheap look at the start of the file.

// A note that somebody changed the file by hand after it was compiled.
var handEditedNotice = regexp.MustCompile(`(?i)\b(?:edited|modified|patched|customi[sz]ed|changed|altered|adapted|tweaked|fixed|forked|manually|by hand)\b`)

var sourceMapComment = regexp.MustCompile(`^//# sourceMappingURL=\S+$`)

// compilerWrapperEnd returns where the code emitted by Emscripten or Browserify
// ends, or 0 when the file holds anything else besides that code.
func compilerWrapperEnd(source *ast.SourceFile) int {
	if end := emscriptenFactoryEnd(source); end > 0 {
		return end
	}
	if browserifyBundle(source) {
		return len(source.Text())
	}
	return 0
}

func inCompilerWrapper(source *ast.SourceFile, finding *rule.Finding, end int) bool {
	if end == 0 {
		return false
	}
	switch finding.RuleID() {
	case "large-module", "deep-control-flow", "high-branch-complexity", "long-parameter-list",
		"var-declaration", "unused-local-variable", "unused-local-function", "arguments-object":
		_, pos := containingStatementIndex(source, finding)
		return pos < end
	}
	return false
}

// emscriptenFactoryEnd matches `var Factory = (() => {...})();` followed only by
// the export of Factory, which is all that Emscripten's MODULARIZE setting emits.
func emscriptenFactoryEnd(source *ast.SourceFile) int {
	text := source.Text()
	banner := leadingComments(text)
	body := strings.TrimSpace(text[len(banner):])
	if !strings.HasPrefix(body, "var ") || !strings.Contains(body[:min(len(body), generatedHeaderLength)], "currentScript") {
		return 0
	}
	statements := source.Statements.Nodes
	const factoryAndExport = 2
	if len(statements) != factoryAndExport {
		return 0
	}
	factory := onlyDeclaration(statements[0])
	if factory == nil || !exportsOnly(statements[1], factory.Name().Text()) ||
		!emscriptenFactory(source, factory.Initializer()) || !usesEmscriptenRuntime(factory.Initializer()) {
		return 0
	}
	// The note can stand above the wrapper, next to the export or at the end.
	end := statements[0].End()
	if handEditedNotice.MatchString(banner) || handEditedNotice.MatchString(text[end:]) {
		return 0
	}
	return end
}

func onlyDeclaration(statement *ast.Node) *ast.Node {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || !ast.IsIdentifier(declarations[0].Name()) {
		return nil
	}
	return declarations[0]
}

func functionStatements(function *ast.Node) []*ast.Node {
	if function == nil || function.Body() == nil || !ast.IsBlock(function.Body()) {
		return nil
	}
	return tsx.Statements(function.Body())
}

// invokedFunction returns the function of `(function () {...})()`.
func invokedFunction(expression *ast.Node) *ast.Node {
	if expression == nil {
		return nil
	}
	call := ast.SkipParentheses(expression)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 0 {
		return nil
	}
	function := ast.SkipParentheses(call.Expression())
	if !ast.IsFunctionExpressionOrArrowFunction(function) || len(tsx.Parameters(function)) != 0 {
		return nil
	}
	return function
}

// The outer function may only save the script's address and return the factory.
func emscriptenFactory(source *ast.SourceFile, initializer *ast.Node) bool {
	statements := functionStatements(invokedFunction(initializer))
	const addressAndReturn = 2
	if len(statements) < addressAndReturn || len(statements) > addressAndReturn+1 {
		return false
	}
	address := onlyDeclaration(statements[0])
	if address == nil || address.Initializer() == nil || !strings.Contains(tsx.Text(source, address.Initializer()), "currentScript") {
		return false
	}
	name := address.Name().Text()
	if name != "_scriptDir" && name != "_scriptName" {
		return false
	}
	if len(statements) > addressAndReturn && !savesNodeFilename(statements[1], name) {
		return false
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil {
		return false
	}
	return startsWithModuleObject(ast.SkipParentheses(last.Expression()))
}

// savesNodeFilename matches `if (typeof __filename != "undefined") _scriptDir = _scriptDir || __filename;`.
func savesNodeFilename(statement *ast.Node, name string) bool {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil || !environmentCheck(statement.Expression()) {
		return false
	}
	target, value := plainAssignment(onlyStatement(statement.AsIfStatement().ThenStatement))
	if target == nil || !isNamed(target, name) {
		return false
	}
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken && isNamed(value.AsBinaryExpression().Left, name) {
		value = value.AsBinaryExpression().Right
	}
	return isNamed(value, "__filename")
}

// Only the default of the factory's argument and an empty declaration can come
// before `var Module = ...`.
func startsWithModuleObject(factory *ast.Node) bool {
	if !ast.IsFunctionExpressionOrArrowFunction(factory) || len(tsx.Parameters(factory)) != 1 {
		return false
	}
	argument := tsx.Parameters(factory)[0].Name()
	if !ast.IsIdentifier(argument) {
		return false
	}
	for _, statement := range functionStatements(factory) {
		if declaration := onlyDeclaration(statement); declaration != nil {
			if declaration.Name().Text() == "Module" {
				return declaration.Initializer() != nil
			}
			if declaration.Initializer() != nil {
				return false
			}
			continue
		}
		if target, _ := plainAssignment(statement); target == nil || !isNamed(target, argument.Text()) {
			return false
		}
	}
	return false
}

// usesEmscriptenRuntime reads names from the tree, so a comment or a message
// that mentions the runtime does not count.
func usesEmscriptenRuntime(factory *ast.Node) bool {
	const requiredNames = 3
	found := map[string]bool{}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if name := emscriptenRuntimeName(node); name != "" {
			found[name] = true
		}
		return len(found) >= requiredNames || tsx.ForEachChildUntil(node, visit)
	}
	return visit(factory)
}

func emscriptenRuntimeName(node *ast.Node) string {
	if ast.IsIdentifier(node) {
		switch node.Text() {
		case "wasmMemory", "wasmExports", "wasmTable", "___wasm_call_ctors":
			return node.Text()
		}
		return ""
	}
	if ast.IsAccessExpression(node) && isNamed(node.Expression(), "Module") {
		if name := accessedName(node); name == "preRun" || name == "preInit" {
			return name
		}
	}
	return ""
}

func isNamed(node *ast.Node, name string) bool {
	return ast.IsIdentifier(node) && node.Text() == name
}

// accessedName reads both `object.name` and `object["name"]`.
func accessedName(access *ast.Node) string {
	if ast.IsPropertyAccessExpression(access) {
		return access.Name().Text()
	}
	if argument := access.AsElementAccessExpression().ArgumentExpression; ast.IsStringLiteralLike(argument) {
		return argument.Text()
	}
	return ""
}

// onlyStatement removes the braces a formatter can add around one statement.
func onlyStatement(statement *ast.Node) *ast.Node {
	if ast.IsBlock(statement) && len(tsx.Statements(statement)) == 1 {
		return tsx.Statements(statement)[0]
	}
	return statement
}

func plainAssignment(statement *ast.Node) (target, value *ast.Node) {
	if !ast.IsExpressionStatement(statement) {
		return nil, nil
	}
	expression := ast.SkipParentheses(statement.Expression())
	if !ast.IsBinaryExpression(expression) || expression.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil, nil
	}
	return expression.AsBinaryExpression().Left, ast.SkipParentheses(expression.AsBinaryExpression().Right)
}

// exportsOnly accepts the UMD tail: checks of the module system whose branches
// do nothing but hand over the factory.
func exportsOnly(statement *ast.Node, factory string) bool {
	if ast.IsBlock(statement) {
		for _, child := range tsx.Statements(statement) {
			if !exportsOnly(child, factory) {
				return false
			}
		}
		return true
	}
	if ast.IsIfStatement(statement) {
		branches := statement.AsIfStatement()
		return environmentCheck(branches.Expression) && exportsOnly(branches.ThenStatement, factory) &&
			(branches.ElseStatement == nil || exportsOnly(branches.ElseStatement, factory))
	}
	if target, value := plainAssignment(statement); target != nil {
		return isNamed(value, factory) && exportTarget(target)
	}
	return ast.IsExpressionStatement(statement) && definesFactory(statement.Expression(), factory)
}

func exportTarget(target *ast.Node) bool {
	for ast.IsAccessExpression(target) && accessedName(target) != "" {
		target = target.Expression()
		if isNamed(target, "module") || isNamed(target, "exports") {
			return true
		}
	}
	return false
}

// definesFactory matches `define([], () => Factory)`.
func definesFactory(call *ast.Node, factory string) bool {
	if !ast.IsCallExpression(call) || !isNamed(call.Expression(), "define") {
		return false
	}
	arguments := tsx.Arguments(call)
	const dependenciesAndCallback = 2
	if len(arguments) != dependenciesAndCallback || !ast.IsArrayLiteralExpression(arguments[0]) ||
		len(arguments[0].Elements()) != 0 || !ast.IsFunctionExpressionOrArrowFunction(arguments[1]) {
		return false
	}
	body := arguments[1].Body()
	if !ast.IsBlock(body) {
		return isNamed(ast.SkipParentheses(body), factory)
	}
	statement := onlyStatement(body)
	return ast.IsReturnStatement(statement) && statement.Expression() != nil && isNamed(statement.Expression(), factory)
}

// environmentCheck accepts `typeof name === "..."`, `define.amd` and their conjunction.
func environmentCheck(condition *ast.Node) bool {
	condition = ast.SkipParentheses(condition)
	if ast.IsAccessExpression(condition) {
		return isNamed(condition.Expression(), "define") && accessedName(condition) == "amd"
	}
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return environmentCheck(binary.Left) && environmentCheck(binary.Right)
	case ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken:
		return typeofName(binary.Left) && ast.IsStringLiteralLike(binary.Right) ||
			typeofName(binary.Right) && ast.IsStringLiteralLike(binary.Left)
	}
	return false
}

func typeofName(node *ast.Node) bool {
	return ast.IsTypeOfExpression(node) && ast.IsIdentifier(node.Expression())
}

// browserifyBundle matches `loader({1: [function (require, module, exports) {...}, {...}]}, {}, [1])`
// as the only code of a file. A comment around it keeps the file visible:
// Browserify writes only the source map's address, and a project can use a
// comment to say that it edited the bundle.
func browserifyBundle(source *ast.SourceFile) bool {
	start := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(source.Text()), ";"))
	if !strings.HasPrefix(start, "(") || !strings.Contains(start[:min(len(start), generatedHeaderLength)], "MODULE_NOT_FOUND") ||
		!singleScriptExpression(source) {
		return false
	}
	statements := source.Statements.Nodes
	bundle := statements[len(statements)-1]
	call := ast.SkipParentheses(bundle.Expression())
	trailer := strings.TrimSpace(source.Text()[bundle.End():])
	if !ast.IsCallExpression(call) || trailer != "" && !sourceMapComment.MatchString(trailer) {
		return false
	}
	arguments := tsx.Arguments(call)
	const tableCacheAndEntries = 3
	return len(arguments) == tableCacheAndEntries && numberedModules(arguments[0]) &&
		ast.IsObjectLiteralExpression(arguments[1]) && len(arguments[1].Properties()) == 0 &&
		moduleNumbers(arguments[2]) && browserifyLoader(source, call.Expression())
}

func moduleNumbers(entries *ast.Node) bool {
	if !ast.IsArrayLiteralExpression(entries) {
		return false
	}
	for _, entry := range entries.Elements() {
		if !ast.IsNumericLiteral(entry) {
			return false
		}
	}
	return true
}

func numberedModules(table *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(table) || len(table.Properties()) == 0 {
		return false
	}
	for _, property := range table.Properties() {
		if !ast.IsPropertyAssignment(property) || !ast.IsNumericLiteral(property.Name()) || !bundledModule(property.Initializer()) {
			return false
		}
	}
	return true
}

func bundledModule(entry *ast.Node) bool {
	const functionAndDependencies = 2
	if !ast.IsArrayLiteralExpression(entry) || len(entry.Elements()) != functionAndDependencies ||
		!ast.IsFunctionExpression(entry.Elements()[0]) || !ast.IsObjectLiteralExpression(entry.Elements()[1]) {
		return false
	}
	names := [...]string{"require", "module", "exports"}
	parameters := tsx.Parameters(entry.Elements()[0])
	if len(parameters) != len(names) {
		return false
	}
	for index, parameter := range parameters {
		if !isNamed(parameter.Name(), names[index]) {
			return false
		}
	}
	return true
}

// Older versions call the loader directly, newer ones return it from a wrapper.
func browserifyLoader(source *ast.SourceFile, callee *ast.Node) bool {
	loader := ast.SkipParentheses(callee)
	if wrapper := invokedFunction(loader); wrapper != nil {
		statements := functionStatements(wrapper)
		const loaderAndReturn = 2
		if len(statements) != loaderAndReturn || !ast.IsFunctionDeclaration(statements[0]) || !returnsFunction(statements[1], statements[0]) {
			return false
		}
		loader = statements[0]
	}
	const tableCacheAndEntries = 3
	if !ast.IsFunctionLike(loader) || len(tsx.Parameters(loader)) != tableCacheAndEntries || !loadsEntries(loader) {
		return false
	}
	table := tsx.Parameters(loader)[0].Name()
	return ast.IsIdentifier(table) && callsModuleTable(functionStatements(loader)[0], table.Text()) &&
		strings.Contains(tsx.Text(source, loader), "Cannot find module")
}

func returnsFunction(statement, function *ast.Node) bool {
	return ast.IsReturnStatement(statement) && statement.Expression() != nil && function.Name() != nil &&
		isNamed(statement.Expression(), function.Name().Text())
}

// loadsEntries allows only the inner require function, the loop over the entry
// modules and, in older versions, the variable that keeps an outer require.
func loadsEntries(loader *ast.Node) bool {
	statements := functionStatements(loader)
	const requireLoopAndReturn = 3
	if len(statements) == requireLoopAndReturn+1 && onlyDeclaration(statements[1]) != nil {
		statements = append([]*ast.Node{statements[0]}, statements[2:]...)
	}
	return len(statements) == requireLoopAndReturn && ast.IsFunctionDeclaration(statements[0]) &&
		ast.IsForStatement(statements[1]) && returnsFunction(statements[2], statements[0])
}

// callsModuleTable finds `table[id][0].call(...)`.
func callsModuleTable(function *ast.Node, table string) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		return ast.IsCallExpression(node) && moduleCall(node.Expression(), table) || tsx.ForEachChildUntil(node, visit)
	}
	return visit(function)
}

func moduleCall(callee *ast.Node, table string) bool {
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "call" || !ast.IsElementAccessExpression(callee.Expression()) {
		return false
	}
	function := callee.Expression().AsElementAccessExpression()
	return ast.IsNumericLiteral(function.ArgumentExpression) && function.ArgumentExpression.Text() == "0" &&
		ast.IsElementAccessExpression(function.Expression) && isNamed(function.Expression.Expression(), table)
}
