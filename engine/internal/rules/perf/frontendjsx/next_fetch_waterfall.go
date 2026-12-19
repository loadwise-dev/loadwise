// Port of lib/performance/frontend/next-fetch-waterfall.ts.
package frontendjsx

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/frontendlifecycle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// fetchRead is the TS interface FetchRead.
type fetchRead struct {
	call     *ast.Node
	url      string
	response *ast.Node
}

// Options that only tune caching or how the response is read; anything else (a body, a dynamic method) may make
// the request a write or tie it to the previous one.
var readOnlyOptions = jskit.NewSet("cache", "next", "headers")
var bodyReaders = jskit.NewSet("json", "text", "blob", "arrayBuffer", "formData")
var appRouterFile = jsre.MustCompile(`^(?:src\/)?app\/(?:.*\/)?(?:page|layout)\.[cm]?[jt]sx?$`, "i")
var pagesRouterFile = jsre.MustCompile(`^(?:src\/)?pages\/(?!api\/).+\.[cm]?[jt]sx?$`, "i")
var routeFileName = jsre.MustCompile(`\/(?:page|layout)\.[cm]?[jt]sx?$|\/pages\/.+\.[cm]?[jt]sx?$`, "i")

// Pages Router functions Next runs on the server before rendering: per request, or at build and revalidation time.
var pagesDataFunctions = jskit.NewSet("getServerSideProps", "getStaticProps")

var absoluteUrl = jsre.MustCompile(`^https?:\/\/`, "i")

// `/api/items`: a path on the app's own origin, which a framework's server-side `fetch` resolves.
var rootRelativeUrl = jsre.MustCompile(`^\/(?!\/)`, "")

// FetchShape is FetchShape: how one framework's server data functions issue requests, and which rule reports
// them. Exported because R-perf-frontend-seo builds one for CheckSequentialFetches.
type FetchShape struct {
	RuleID       string
	IsFetch      func(callee *ast.Node) bool
	RootRelative bool
}

func isModuleLevel(declaration *ast.Node) bool {
	if ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) || ast.IsNamespaceImport(declaration) {
		return true
	}
	if !ast.IsVariableDeclaration(declaration) {
		return false
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	return statement != nil && ast.IsSourceFile(tsx.Parent(statement))
}

// `${API}` or `${process.env.API_URL}`: a value from module scope (a top-level constant, an import or
// `process.env`) that configures a base URL. A page parameter such as `${params.slug}` may be a relative path.
func isConfiguredBase(expression *ast.Node, typeChecker *checker.Checker) bool {
	root := sharedmisc.UnwrapExpression(expression)
	for ast.IsPropertyAccessExpression(root) {
		root = sharedmisc.UnwrapExpression(root.Expression())
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	if coresyntaxast.IsUnshadowedGlobal(root, "process", typeChecker) {
		return true
	}
	symbol := typeChecker.GetSymbolAtLocation(root)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !isModuleLevel(declaration) {
			return false
		}
	}
	return true
}

// A GET whose URL is absolute: a string literal, or a template that is not built from a value this page computed
// and either starts with `http(s)://` or starts with a configured base URL. The second result is false for the TS
// undefined.
func readUrl(expression *ast.Node, typeChecker *checker.Checker, rootRelative bool) (string, bool) {
	url := sharedmisc.UnwrapExpression(expression)
	if url == nil {
		return "", false
	}
	isFixedBase := func(text string) bool {
		return absoluteUrl.Test(text) || (rootRelative && rootRelativeUrl.Test(text))
	}
	if ast.IsStringLiteralLike(url) {
		if isFixedBase(url.Text()) {
			return url.Text(), true
		}
		return "", false
	}
	if !ast.IsTemplateExpression(url) {
		return "", false
	}
	template := url.AsTemplateExpression()
	// `${'items'}` substitutions are text too, so the URL compares equal to the plain literal it spells.
	spans := template.TemplateSpans.Nodes
	literals := make([]*ast.Node, len(spans))
	allLiterals := true
	for index, span := range spans {
		literals[index] = sharedmisc.UnwrapExpression(span.Expression())
		if !ast.IsStringLiteralLike(literals[index]) {
			allLiterals = false
		}
	}
	if allLiterals {
		text := template.Head.Text()
		for index, span := range spans {
			text += literals[index].Text() + span.AsTemplateSpan().Literal.Text()
		}
		if isFixedBase(text) {
			return text, true
		}
		return "", false
	}
	absolute := isFixedBase(template.Head.Text()) ||
		(template.Head.Text() == "" && isConfiguredBase(spans[0].Expression(), typeChecker))
	if absolute {
		return nodeText(url), true
	}
	return "", false
}

func isGetOptions(expression *ast.Node) bool {
	options := sharedmisc.UnwrapExpression(expression)
	if options == nil {
		return true
	}
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		name, hasName := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if hasName && name == "method" {
			value := sharedmisc.UnwrapExpression(property.Initializer())
			if !(ast.IsStringLiteralLike(value) && jskit.ToUpperCase(value.Text()) == "GET") {
				return false
			}
			continue
		}
		if !hasName || !readOnlyOptions.Has(name) {
			return false
		}
	}
	return true
}

// The variable or object an assignment or `++`/`--` writes, or the function or receiver a call may change
// (`tokens.set(value)`, `setToken(value)`), if the node is one. Nil is the TS undefined.
func writeTarget(node *ast.Node) *ast.Node {
	if ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		return node.AsBinaryExpression().Left
	}
	if ast.IsCallExpression(node) || ast.IsDeleteExpression(node) {
		return node.Expression()
	}
	if ast.IsPrefixUnaryExpression(node) {
		unary := node.AsPrefixUnaryExpression()
		if unary.Operator == ast.KindPlusPlusToken || unary.Operator == ast.KindMinusMinusToken {
			return unary.Operand
		}
		return nil
	}
	if ast.IsPostfixUnaryExpression(node) {
		unary := node.AsPostfixUnaryExpression()
		if unary.Operator == ast.KindPlusPlusToken || unary.Operator == ast.KindMinusMinusToken {
			return unary.Operand
		}
	}
	return nil
}

func declaredOutside(declaration *ast.Node, callback *ast.Node) bool {
	return ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(callback) ||
		declaration.Pos() < callback.Pos() ||
		declaration.End() > callback.End()
}

// Bounds how far a chain of callback-local aliases is followed; a longer one counts as reaching outer state.
const maxAliasDepth = 8

// One `.then` callback being checked, with each callback-local declaration's answer kept so a binding that many others
// read is resolved once.
type aliasScope struct {
	callback     *ast.Node
	checker      *checker.Checker
	aliasesOuter map[*ast.Node]bool
}

// `new Headers()` builds a fresh object from a library class; a class this project declares may hand back anything.
func isLibraryConstructor(node *ast.Node, declarations []*ast.Node) bool {
	parent := tsx.Parent(node)
	if !ast.IsNewExpression(parent) || tsx.Unreparse(parent.Expression()) != node {
		return false
	}
	if len(declarations) == 0 {
		return false
	}
	for _, declaration := range declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

// isPropertyNameOf is the TS `isPropertyName` of the visitors: the node names a property assignment or access.
func isPropertyNameOf(node *ast.Node) bool {
	parent := tsx.Parent(node)
	return (ast.IsPropertyAssignment(parent) || ast.IsPropertyAccessExpression(parent)) && parent.Name() == node
}

// True when `expression` reads a name declared outside the callback, one it cannot resolve, or a callback-local alias
// of outer state (`const a = request; const b = a;`). Only arguments can carry outer state into a library `new`.
func readsOuterName(expression *ast.Node, scope *aliasScope, depth int) bool {
	reads := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if reads || ast.IsTypeNode(node) {
			return
		}
		if ast.IsIdentifier(node) && !isPropertyNameOf(node) && !coresyntaxast.IsUnshadowedGlobal(node, "undefined", scope.checker) {
			var declarations []*ast.Node
			if symbol := sharedmisc.SymbolOf(node, scope.checker); symbol != nil {
				declarations = symbol.Declarations
			}
			reads = !isLibraryConstructor(node, declarations) && (len(declarations) == 0 || anyDeclarationReachesOuter(declarations, scope, depth))
		}
		tsx.ForEachChild(node, visit)
	}
	visit(expression)
	return reads
}

// anyDeclarationReachesOuter is the `declarations.some(...)` of readsOuterName.
func anyDeclarationReachesOuter(declarations []*ast.Node, scope *aliasScope, depth int) bool {
	for _, declaration := range declarations {
		if declaredOutside(declaration, scope.callback) || mayAliasOuterState(declaration, scope, depth+1) {
			return true
		}
	}
	return false
}

// `const headers = context.req.headers` inside the callback still points at the page's object, so a write through
// it changes outer state. Only a `const` whose value reads nothing from outside the callback is its own. An answer
// being worked out counts as outer, so a binding that refers to itself does not loop.
func mayAliasOuterState(declaration *ast.Node, scope *aliasScope, depth int) bool {
	if depth > maxAliasDepth {
		return true
	}
	if known, found := scope.aliasesOuter[declaration]; found {
		return known
	}
	scope.aliasesOuter[declaration] = true
	aliasesOuter := declarationMayAliasOuterState(declaration, scope, depth)
	scope.aliasesOuter[declaration] = aliasesOuter
	return aliasesOuter
}

func declarationMayAliasOuterState(declaration *ast.Node, scope *aliasScope, depth int) bool {
	// `function pick() { return request.headers; }` declared in the callback returns what its body reads.
	if ast.IsFunctionDeclaration(declaration) {
		return declaration.Body() == nil || readsOuterName(declaration.Body(), scope, depth)
	}
	variable := declaration
	defaults := []*ast.Node{}
	for ast.IsBindingElement(variable) || ast.IsObjectBindingPattern(variable) || ast.IsArrayBindingPattern(variable) {
		if ast.IsBindingElement(variable) && variable.Initializer() != nil {
			defaults = append(defaults, variable.Initializer())
		}
		variable = tsx.Parent(variable)
	}
	// `{ headers = request.headers }` or `(response, extra = request) => ...`: a default may supply an outer object.
	if ast.IsParameterDeclaration(variable) && variable.Initializer() != nil {
		defaults = append(defaults, variable.Initializer())
	}
	for _, value := range defaults {
		if readsOuterName(value, scope, depth) {
			return true
		}
	}
	if !ast.IsVariableDeclaration(variable) {
		return false
	}
	list := tsx.Parent(variable)
	if !ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsConst == 0 {
		return true
	}
	loop := tsx.Parent(list)
	var value *ast.Node
	if ast.IsForOfStatement(loop) || ast.IsForInStatement(loop) {
		value = loop.Expression()
	} else {
		value = variable.Initializer()
	}
	return value == nil || readsOuterName(value, scope, depth)
}

// `.then(saveToken)`: a named callback is read through its declaration in this file. Any other value's effect is
// unknown. Nil is the TS undefined.
func callbackFunction(argument *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callback := sharedmisc.UnwrapExpression(argument)
	if isFunctionExpressionLike(callback) {
		return callback
	}
	if !ast.IsIdentifier(callback) {
		return nil
	}
	var declarations []*ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(callback); symbol != nil {
		declarations = symbol.Declarations
	}
	if len(declarations) != 1 {
		return nil
	}
	declaration := declarations[0]
	if ast.IsFunctionDeclaration(declaration) {
		if declaration.Body() != nil {
			return declaration
		}
		return nil
	}
	initializer := sharedmisc.ConstInitializer(callback, typeChecker)
	if initializer != nil && isFunctionExpressionLike(initializer) {
		return initializer
	}
	return nil
}

// `.then(async (response) => { token = await response.text(); })` can set state the next request reads, so a
// callback that writes or calls anything declared outside itself, directly or through a local alias, ties the
// requests together. `.then(onFulfilled, undefined)` passes no second callback.
func writesOuterState(argument *ast.Node, typeChecker *checker.Checker) bool {
	if coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(argument), "undefined", typeChecker) {
		return false
	}
	callback := callbackFunction(argument, typeChecker)
	if callback == nil {
		return true
	}
	scope := &aliasScope{callback: callback, checker: typeChecker, aliasesOuter: map[*ast.Node]bool{}}
	writes := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if writes {
			return
		}
		if target := writeTarget(node); target != nil {
			written := sharedmisc.UnwrapExpression(target)
			root := written
			for ast.IsPropertyAccessExpression(root) || ast.IsElementAccessExpression(root) {
				root = sharedmisc.UnwrapExpression(root.Expression())
			}
			var declarations []*ast.Node
			if ast.IsIdentifier(root) {
				if symbol := typeChecker.GetSymbolAtLocation(root); symbol != nil {
					declarations = symbol.Declarations
				}
			}
			// Reassigning a local name changes nothing outside; writing through it changes what it points at.
			throughAlias := root != written
			writes = len(declarations) == 0
			for _, declaration := range declarations {
				if declaredOutside(declaration, callback) || (throughAlias && mayAliasOuterState(declaration, scope, 0)) {
					writes = true
					break
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(callback)
	return writes
}

// `fetch(url)`, `fetch(url).then(...)` or `(await fetch(url)).json()`: the fetch call the statement waits on. Nil is
// the TS undefined.
func awaitedFetch(expression *ast.Node, shape *FetchShape, typeChecker *checker.Checker) *ast.Node {
	call := sharedmisc.UnwrapExpression(expression)
	if !ast.IsCallExpression(call) {
		return nil
	}
	if shape.IsFetch(sharedmisc.UnwrapExpression(call.Expression())) {
		return call
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if callee.Name().Text() == "then" {
		for _, argument := range tsx.Arguments(call) {
			if writesOuterState(argument, typeChecker) {
				return nil
			}
		}
		return awaitedFetch(receiver, shape, typeChecker)
	}
	if bodyReaders.Has(callee.Name().Text()) && ast.IsAwaitExpression(receiver) {
		return awaitedFetch(receiver.Expression(), shape, typeChecker)
	}
	return nil
}

// True when an argument reads a value declared inside the page body, so the request may need an earlier result.
func readsPageLocal(call *ast.Node, body *ast.Node, typeChecker *checker.Checker) bool {
	reads := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if reads {
			return
		}
		if ast.IsIdentifier(node) && !isPropertyNameOf(node) {
			if symbol := typeChecker.GetSymbolAtLocation(node); symbol != nil {
				for _, declaration := range symbol.Declarations {
					if !declaredOutside(declaration, body) {
						reads = true
						break
					}
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	for _, argument := range tsx.Arguments(call) {
		visit(argument)
	}
	return reads
}

// awaitedGet returns nil for the TS undefined.
func awaitedGet(statement *ast.Node, body *ast.Node, shape *FetchShape, typeChecker *checker.Checker) *fetchRead {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return nil
	}
	binding := declarations[0]
	if !ast.IsIdentifier(binding.Name()) {
		return nil
	}
	awaited := sharedmisc.UnwrapExpression(binding.Initializer())
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	call := awaitedFetch(awaited.Expression(), shape, typeChecker)
	if call == nil {
		return nil
	}
	arguments := tsx.Arguments(call)
	if len(arguments) > 2 {
		return nil
	}
	var options *ast.Node
	if len(arguments) > 1 {
		options = arguments[1]
	}
	if !isGetOptions(options) {
		return nil
	}
	var urlArgument *ast.Node
	if len(arguments) > 0 {
		urlArgument = arguments[0]
	}
	url, ok := readUrl(urlArgument, typeChecker, shape.RootRelative)
	if !ok || url == "" || readsPageLocal(call, body, typeChecker) {
		return nil
	}
	return &fetchRead{call: call, url: url, response: binding}
}

// `const { token = (authorization = fallback) } = ...`: a default or computed key in the pattern may write, call or
// wait, which can change what the next request reads.
func bindingHasEffects(name *ast.Node) bool {
	effects := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if effects {
			return
		}
		effects = writeTarget(node) != nil ||
			ast.IsNewExpression(node) ||
			ast.IsDeleteExpression(node) ||
			ast.IsAwaitExpression(node) ||
			ast.IsYieldExpression(node) ||
			ast.IsTaggedTemplateExpression(node)
		tsx.ForEachChild(node, visit)
	}
	visit(name)
	return effects
}

// `const body = await response.json()` on the previous response only reads it, so the next request is still
// independent of everything but that response.
func readsPreviousBody(statement *ast.Node, previous *fetchRead, typeChecker *checker.Checker) bool {
	if !ast.IsVariableStatement(statement) {
		return false
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return false
	}
	declaration := declarations[0]
	if bindingHasEffects(declaration.Name()) {
		return false
	}
	awaited := sharedmisc.UnwrapExpression(declaration.Initializer())
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return false
	}
	call := sharedmisc.UnwrapExpression(awaited.Expression())
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) > 0 {
		return false
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !bodyReaders.Has(callee.Name().Text()) {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	return symbol != nil && len(symbol.Declarations) > 0 && symbol.Declarations[0] == previous.response
}

// asyncArrowBody returns the Block body, or nil for the TS undefined.
func asyncArrowBody(expression *ast.Node) *ast.Node {
	arrow := sharedmisc.UnwrapExpression(expression)
	if arrow == nil || !ast.IsArrowFunction(arrow) || !ast.IsBlock(arrow.Body()) {
		return nil
	}
	if ast.GetCombinedModifierFlags(arrow)&ast.ModifierFlagsAsync != 0 {
		return arrow.Body()
	}
	return nil
}

// A default export names the page through an exported function, an inline arrow, a top-level const arrow or a
// top-level async function declaration. Nil is the TS undefined.
func defaultAsyncPageBody(sourceFile *ast.SourceFile) *ast.Node {
	// Read per call: the native engine swaps `ts` after modules load.
	defaultAsync := ast.ModifierFlagsDefault | ast.ModifierFlagsAsync
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsFunctionDeclaration(statement) {
			flags := ast.GetCombinedModifierFlags(statement)
			if flags&defaultAsync == defaultAsync {
				return statement.Body()
			}
			continue
		}
		if !ast.IsExportAssignment(statement) || statement.AsExportAssignment().IsExportEquals {
			continue
		}
		exported := sharedmisc.UnwrapExpression(statement.Expression())
		if !ast.IsIdentifier(exported) {
			return asyncArrowBody(exported)
		}
		if body := asyncArrowBody(topLevelConstInitializer(sourceFile, exported.Text())); body != nil {
			return body
		}
		return topLevelAsyncFunctionBody(sourceFile, exported.Text())
	}
	return nil
}

func topLevelAsyncFunctionBody(sourceFile *ast.SourceFile, name string) *ast.Node {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsFunctionDeclaration(statement) || statement.Name() == nil || statement.Name().Text() != name || statement.Body() == nil {
			continue
		}
		if ast.GetCombinedModifierFlags(statement)&ast.ModifierFlagsAsync != 0 {
			return statement.Body()
		}
		return nil
	}
	return nil
}

func topLevelConstInitializer(sourceFile *ast.SourceFile, name string) *ast.Node {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) || statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == name {
				return declaration.Initializer()
			}
		}
	}
	return nil
}

// pagesDataFunction is one value `{ name, body }` the TS generator pagesDataFunctionBodies yields.
type pagesDataFunction struct {
	name string
	body *ast.Node
}

// `export async function getServerSideProps() {}` or `export const getStaticProps = async () => {}`.
func pagesDataFunctionBodies(sourceFile *ast.SourceFile) []pagesDataFunction {
	exportedAsync := ast.ModifierFlagsExport | ast.ModifierFlagsAsync
	found := []pagesDataFunction{}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsFunctionDeclaration(statement) {
			name := ""
			if statement.Name() != nil {
				name = statement.Name().Text()
			}
			isExportedAsync := ast.GetCombinedModifierFlags(statement)&exportedAsync == exportedAsync
			if name != "" && pagesDataFunctions.Has(name) && isExportedAsync && statement.Body() != nil {
				found = append(found, pagesDataFunction{name: name, body: statement.Body()})
			}
			continue
		}
		if !ast.IsVariableStatement(statement) || !hasExportModifier(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if !ast.IsIdentifier(declaration.Name()) || !pagesDataFunctions.Has(declaration.Name().Text()) {
				continue
			}
			if body := asyncArrowBody(declaration.Initializer()); body != nil {
				found = append(found, pagesDataFunction{name: declaration.Name().Text(), body: body})
			}
		}
	}
	return found
}

// hasExportModifier is `statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)`.
func hasExportModifier(statement *ast.Node) bool {
	modifiers := statement.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

// serverBody is one `{ label, body }` of the TS serverBodies.
type serverBody struct {
	label string
	body  *ast.Node
}

// The server-side function bodies of a route file, with how a finding names each one.
func serverBodies(fileSystem vfs.FS, sourceFile *ast.SourceFile) []serverBody {
	relative := frontendlifecycle.PackagePath(fileSystem, sourceFile.FileName())
	if appRouterFile.Test(relative) {
		if body := defaultAsyncPageBody(sourceFile); body != nil {
			return []serverBody{{label: "This Server Component", body: body}}
		}
		return []serverBody{}
	}
	if !pagesRouterFile.Test(relative) {
		return []serverBody{}
	}
	bodies := []serverBody{}
	for _, function := range pagesDataFunctionBodies(sourceFile) {
		bodies = append(bodies, serverBody{label: "`" + function.name + "`", body: function.body})
	}
	return bodies
}

// An App Router page or layout without `'use client'` is a Server Component, so its imports never reach the browser.
func IsNextServerComponentRoute(fileSystem vfs.FS, sourceFile *ast.SourceFile) bool {
	return routeFileName.Test(system.NormalizeSlashes(sourceFile.FileName())) &&
		!sharedmisc.HasUseClientDirective(sourceFile) &&
		appRouterFile.Test(frontendlifecycle.PackagePath(fileSystem, sourceFile.FileName())) &&
		sharedmisc.PackageUsesNext(fileSystem, sourceFile.FileName())
}

func CheckNextPageFetches(sourceFile *ast.SourceFile, context *rule.Context) {
	if !routeFileName.Test(system.NormalizeSlashes(sourceFile.FileName())) || sharedmisc.HasUseClientDirective(sourceFile) {
		return
	}
	bodies := serverBodies(context.FS(), sourceFile)
	if len(bodies) == 0 || !sharedmisc.PackageUsesNext(context.FS(), sourceFile.FileName()) {
		return
	}
	shape := &FetchShape{
		RuleID: "next-server-fetch-waterfall",
		IsFetch: func(callee *ast.Node) bool {
			return coresyntaxast.IsUnshadowedGlobal(callee, "fetch", context.Checker)
		},
		RootRelative: false,
	}
	for _, entry := range bodies {
		CheckSequentialFetches(entry.label, entry.body, context, shape)
	}
}

// CheckSequentialFetches is checkSequentialFetches; body is a Block.
func CheckSequentialFetches(label string, body *ast.Node, context *rule.Context, shape *FetchShape) {
	var previous *fetchRead
	for _, statement := range tsx.Statements(body) {
		if previous != nil && readsPreviousBody(statement, previous, context.Checker) {
			continue
		}
		read := awaitedGet(statement, body, shape, context.Checker)
		if read != nil && previous != nil && read.url != previous.url {
			context.Report(
				read.call,
				shape.RuleID,
				label+" waits for one GET before starting another request with an independent URL.",
				"Check ordering, abort and error-handling requirements before starting the requests concurrently.",
				nil,
			)
		}
		previous = read
	}
}
