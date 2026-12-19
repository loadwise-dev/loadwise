// Port of lib/performance/request/nest-route-prefixes.ts.
package requestframework

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var webhookSegment = jsre.MustCompile("webhook", "i")

const nestCore = "@nestjs/core"
const nestCommon = "@nestjs/common"

type MountedController struct {
	Controller *ast.Node
	Prefix     string
}

// MemberCallResult is the `{ call, callee }` object memberCall returns.
type MemberCallResult struct {
	Call   *ast.Node
	Callee *ast.Node
}

func trimSlashes(segment string) string {
	start := 0
	end := len(segment)
	for start < len(segment) && segment[start] == '/' {
		start++
	}
	for end > start && segment[end-1] == '/' {
		end--
	}
	return segment[start:end]
}

func JoinPaths(segments ...string) string {
	trimmed := make([]string, 0, len(segments))
	for _, segment := range segments {
		if segment = trimSlashes(segment); segment != "" {
			trimmed = append(trimmed, segment)
		}
	}
	return "/" + strings.Join(trimmed, "/")
}

// MemberCall returns nil where the TS returns undefined.
func MemberCall(node *ast.Node) *MemberCallResult {
	if !ast.IsCallExpression(node) {
		return nil
	}
	callee := callsyntax.SkipOuterExpressions(node.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return &MemberCallResult{Call: node, Callee: callee}
	}
	return nil
}

func literalProperty(object *ast.Node, name string) *ast.Node {
	property, unknown := coresyntaxast.EffectiveProperty(object, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	if ast.IsPropertyAssignment(property) {
		return callsyntax.SkipOuterExpressions(property.Initializer())
	}
	return nil
}

func nestModuleMetadata(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(node) || !ast.IsDecorator(tsx.Parent(node)) {
		return nil
	}
	binding := securitybindings.ImportedFrom(tsx.Unreparse(node.Expression()), typeChecker)
	if binding == nil || binding.Module != nestCommon || binding.Exported == nil || *binding.Exported != "Module" {
		return nil
	}
	arguments := node.Arguments()
	if len(arguments) == 0 {
		return nil
	}
	metadata := callsyntax.SkipOuterExpressions(arguments[0])
	if ast.IsObjectLiteralExpression(metadata) {
		return metadata
	}
	return nil
}

func controllerListBinding(identifier *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	parent := tsx.Parent(identifier)
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == identifier {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return perfanalysis.ResolvedSymbol(identifier, typeChecker)
}

// A decorator can retain the array reference until the app starts. A local constant is
// only evidence of the initial elements while other code cannot mutate or retain that array.
func staticControllerList(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if value == nil || !ast.IsIdentifier(value) {
		return value
	}
	controllers := sharedmisc.ConstInitializer(value, typeChecker)
	if controllers == nil || !ast.IsArrayLiteralExpression(controllers) {
		return nil
	}
	symbol := controllerListBinding(value, typeChecker)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	source := ast.GetSourceFileOfNode(value).AsNode()
	statement := tsx.Parent(tsx.Parent(declaration))
	if tsx.Parent(statement) != source || !ast.IsVariableStatement(statement) {
		return nil
	}
	if modifiers := statement.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if modifier.Kind == ast.KindExportKeyword {
				return nil
			}
		}
	}
	var referencedElsewhere func(node *ast.Node) bool
	referencedElsewhere = func(node *ast.Node) bool {
		if node != value &&
			node != declaration.Name() &&
			ast.IsIdentifier(node) &&
			node.Text() == value.Text() &&
			controllerListBinding(node, typeChecker) == symbol {
			return true
		}
		return tsx.ForEachChildUntil(node, referencedElsewhere)
	}
	if referencedElsewhere(source) {
		return nil
	}
	return controllers
}

// expandControllerList: visited is the optional set (nil starts a fresh one).
func expandControllerList(list *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) []*ast.Node {
	if visited == nil {
		visited = map[*ast.Node]bool{}
	}
	resolved := staticControllerList(list, typeChecker)
	if resolved == nil || !ast.IsArrayLiteralExpression(resolved) || visited[resolved] {
		return nil
	}
	visited[resolved] = true
	var controllers []*ast.Node
	for _, element := range resolved.Elements() {
		if ast.IsSpreadElement(element) {
			controllers = append(controllers, expandControllerList(callsyntax.SkipOuterExpressions(element.Expression()), typeChecker, visited)...)
			continue
		}
		controller := perfanalysis.InitializerOf(element, typeChecker)
		if controller != nil && ast.IsClassDeclaration(controller) {
			controllers = append(controllers, controller)
		}
	}
	return controllers
}

func nestModuleControllers(module *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	modifiers := module.Modifiers()
	if modifiers == nil {
		return nil
	}
	for _, modifier := range modifiers.Nodes {
		if !ast.IsDecorator(modifier) {
			continue
		}
		metadata := nestModuleMetadata(tsx.Unreparse(modifier.Expression()), typeChecker)
		var controllers *ast.Node
		if metadata != nil {
			controllers = staticControllerList(literalProperty(metadata, "controllers"), typeChecker)
		}
		if controllers == nil || !ast.IsArrayLiteralExpression(controllers) {
			continue
		}
		return expandControllerList(controllers, typeChecker, nil)
	}
	return nil
}

func isNestRouterImport(call *ast.Node, typeChecker *checker.Checker) bool {
	imports := tsx.Parent(call)
	if !ast.IsArrayLiteralExpression(imports) || !ast.IsPropertyAssignment(tsx.Parent(imports)) {
		return false
	}
	property := tsx.Parent(imports)
	if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); !ok || name != "imports" {
		return false
	}
	metadata := nestModuleMetadata(tsx.Parent(tsx.Parent(property)), typeChecker)
	return metadata != nil && metadata == tsx.Parent(property) && literalProperty(metadata, "imports") == imports
}

func isNestRouterModule(expression *ast.Node, typeChecker *checker.Checker) bool {
	receiver := callsyntax.SkipOuterExpressions(expression)
	if ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "RouterModule" {
		namespace := securitybindings.ImportedFrom(tsx.Unreparse(receiver.Expression()), typeChecker)
		return namespace != nil && namespace.Module == nestCore && namespace.Exported != nil && *namespace.Exported == "*"
	}
	binding := securitybindings.ImportedFrom(receiver, typeChecker)
	return binding != nil && binding.Module == nestCore && binding.Exported != nil && *binding.Exported == "RouterModule"
}

func targetModuleClass(target *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if target == nil {
		return nil
	}
	if ast.IsIdentifier(target) && ast.IsShorthandPropertyAssignment(tsx.Parent(target)) && tsx.Parent(target).Name() == target {
		symbol := typeChecker.GetShorthandAssignmentValueSymbol(tsx.Parent(target))
		if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
			symbol = typeChecker.GetAliasedSymbol(symbol)
		}
		var declaration *ast.Node
		if symbol != nil {
			declaration = symbol.ValueDeclaration
			if declaration == nil && len(symbol.Declarations) > 0 {
				declaration = symbol.Declarations[0]
			}
		}
		if declaration == nil {
			return nil
		}
		if ast.IsClassDeclaration(declaration) {
			return declaration
		}
		if ast.IsVariableDeclaration(declaration) &&
			declaration.Initializer() != nil &&
			declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
			value := callsyntax.SkipOuterExpressions(declaration.Initializer())
			resolved := value
			if ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) {
				resolved = perfanalysis.InitializerOf(value, typeChecker)
			}
			if resolved != nil && ast.IsClassDeclaration(resolved) {
				return resolved
			}
			return nil
		}
		return nil
	}
	module := perfanalysis.InitializerOf(target, typeChecker)
	if module != nil && ast.IsClassDeclaration(module) {
		return module
	}
	return nil
}

// pendingRoute is the `{ route, prefix }` entry of nestModulePrefixes; a nil prefix is the TS `undefined`.
type pendingRoute struct {
	route  *ast.Node
	prefix *string
}

// Nest assigns module-path metadata in flattened declaration order. Later entries for the
// same class replace earlier paths, including a later path that cannot be resolved statically.
// The result maps a module class to its path (nil for the TS `undefined`); the result is nil where the TS
// returns undefined.
func nestModulePrefixes(routes *ast.Node, typeChecker *checker.Checker) *jskit.Map[*ast.Node, *string] {
	elements := routes.Elements()
	pending := make([]pendingRoute, 0, len(elements))
	for index := len(elements) - 1; index >= 0; index-- {
		empty := ""
		pending = append(pending, pendingRoute{route: elements[index], prefix: &empty})
	}
	prefixes := jskit.NewMap[*ast.Node, *string]()
	for len(pending) > 0 {
		entry := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		route, prefix := entry.route, entry.prefix
		if !ast.IsObjectLiteralExpression(route) {
			return nil
		}
		for _, key := range []string{"path", "module", "children"} {
			if _, unknown := coresyntaxast.EffectiveProperty(route, key, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0); unknown {
				return nil
			}
		}
		pathNode := literalProperty(route, "path")
		var constant *ast.Node
		if pathNode != nil && ast.IsIdentifier(pathNode) {
			constant = perfanalysis.InitializerOf(pathNode, typeChecker)
		}
		pathSource := constant
		if pathSource == nil {
			pathSource = pathNode
		}
		path, hasPath := perfanalysis.StringValue(pathSource)
		var combined *string
		if prefix != nil && hasPath {
			joined := JoinPaths(*prefix, path)
			combined = &joined
		}
		childPrefix := combined
		if hasPath && path == "" && (prefix == nil || *prefix != "") {
			childPrefix = nil
		}
		moduleProperty, moduleUnknown := coresyntaxast.EffectiveProperty(route, "module", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		moduleExpression := literalProperty(route, "module")
		module := targetModuleClass(moduleExpression, typeChecker)
		if (moduleProperty != nil || moduleUnknown) && module == nil {
			return nil
		}
		if module != nil && !(hasPath && path == "") {
			prefixes.Set(module, combined)
		}
		children := literalProperty(route, "children")
		if children == nil {
			continue
		}
		if !ast.IsArrayLiteralExpression(children) {
			return nil
		}
		childElements := children.Elements()
		for index := len(childElements) - 1; index >= 0; index-- {
			pending = append(pending, pendingRoute{route: childElements[index], prefix: childPrefix})
		}
	}
	return prefixes
}

func isNestRouterRegisterCall(node *ast.Node, typeChecker *checker.Checker) bool {
	register := MemberCall(node)
	return register != nil &&
		register.Callee.Name().Text() == "register" &&
		isNestRouterModule(tsx.Unreparse(register.Callee.Expression()), typeChecker)
}

func nestRouterPrefixes(call *ast.Node, typeChecker *checker.Checker) *jskit.Map[*ast.Node, *string] {
	arguments := call.Arguments()
	if len(arguments) == 0 {
		return nil
	}
	routes := callsyntax.SkipOuterExpressions(arguments[0])
	if ast.IsArrayLiteralExpression(routes) {
		return nestModulePrefixes(routes, typeChecker)
	}
	return nil
}

func nestModuleImportsArray(metadata *ast.Node, typeChecker *checker.Checker) *ast.Node {
	imports := staticControllerList(literalProperty(metadata, "imports"), typeChecker)
	if imports != nil && ast.IsArrayLiteralExpression(imports) {
		return imports
	}
	return nil
}

func enqueueNestModuleMetadata(imported *ast.Node, typeChecker *checker.Checker, visitedMetadata map[*ast.Node]bool, pending *[]*ast.Node) {
	modifiers := imported.Modifiers()
	if modifiers == nil {
		return
	}
	for _, modifier := range modifiers.Nodes {
		if !ast.IsDecorator(modifier) {
			continue
		}
		childMeta := nestModuleMetadata(tsx.Unreparse(modifier.Expression()), typeChecker)
		if childMeta == nil || visitedMetadata[childMeta] {
			continue
		}
		visitedMetadata[childMeta] = true
		*pending = append(*pending, childMeta)
	}
}

// A dynamic module supplies the module Nest actually loads: the class its returned object names, not
// the static-method receiver. The returned object can also add controllers to that module. Only a
// statically visible object-literal return is evidence; an unresolved return supplies nothing, so the
// modules it might load are never assumed loaded (the documented single-file, static-only limit).
type dynamicModuleEntry struct {
	module      *ast.Node
	controllers []*ast.Node
}

func staticMethodReturn(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := perfanalysis.InitializerOf(tsx.Unreparse(callee.Expression()), typeChecker)
	if receiver == nil || !ast.IsClassDeclaration(receiver) {
		return nil
	}
	var method *ast.Node
	for _, member := range receiver.Members() {
		if !ast.IsMethodDeclaration(member) {
			continue
		}
		name := member.Name()
		if (ast.IsIdentifier(name) || ast.IsStringLiteral(name)) && name.Text() == callee.Name().Text() {
			method = member
			break
		}
	}
	if method == nil || method.Body() == nil || !ast.IsBlock(method.Body()) {
		return nil
	}
	body := method.Body()
	var returns []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) {
			if node.Expression() != nil {
				returns = append(returns, callsyntax.SkipOuterExpressions(node.Expression()))
			}
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	// Exactly one literal return is evidence; branches, helpers and absent values are not.
	if len(returns) == 1 {
		return returns[0]
	}
	return nil
}

func dynamicModule(element *ast.Node, typeChecker *checker.Checker) *dynamicModuleEntry {
	call := callsyntax.SkipOuterExpressions(element)
	if !ast.IsCallExpression(call) {
		return nil
	}
	returned := staticMethodReturn(call, typeChecker)
	if returned == nil || !ast.IsObjectLiteralExpression(returned) {
		return nil
	}
	module := targetModuleClass(literalProperty(returned, "module"), typeChecker)
	if module == nil {
		return nil
	}
	controllers := literalProperty(returned, "controllers")
	entry := &dynamicModuleEntry{module: module}
	if controllers != nil {
		entry.controllers = expandControllerList(controllers, typeChecker, nil)
	}
	return entry
}

// One entry of an `imports` array and the modules it loads: a class, the module a dynamic-module call
// returns, or every module of a statically resolvable spread array. An unresolved spread contributes
// nothing, so a module it might hold is never assumed loaded.
func importedModules(element *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) []*dynamicModuleEntry {
	if ast.IsSpreadElement(element) {
		spread := staticControllerList(callsyntax.SkipOuterExpressions(element.Expression()), typeChecker)
		if spread == nil || !ast.IsArrayLiteralExpression(spread) || visited[spread] {
			return nil
		}
		visited[spread] = true
		var modules []*dynamicModuleEntry
		for _, nested := range spread.Elements() {
			modules = append(modules, importedModules(nested, typeChecker, visited)...)
		}
		return modules
	}
	if isNestRouterRegisterCall(element, typeChecker) {
		return nil
	}
	if dynamic := dynamicModule(element, typeChecker); dynamic != nil {
		return []*dynamicModuleEntry{dynamic}
	}
	imported := perfanalysis.InitializerOf(element, typeChecker)
	if imported != nil && ast.IsClassDeclaration(imported) {
		return []*dynamicModuleEntry{{module: imported}}
	}
	return nil
}

func enqueueImportedModule(imported *dynamicModuleEntry, typeChecker *checker.Checker, loaded *jskit.Map[*ast.Node, []*ast.Node], visitedMetadata map[*ast.Node]bool, pending *[]*ast.Node) {
	if controllers, found := loaded.Get(imported.module); found {
		for _, controller := range imported.controllers {
			if indexOfNode(controllers, controller) < 0 {
				controllers = append(controllers, controller)
			}
		}
		loaded.Set(imported.module, controllers)
		return
	}
	loaded.Set(imported.module, append([]*ast.Node{}, imported.controllers...))
	enqueueNestModuleMetadata(imported.module, typeChecker, visitedMetadata, pending)
}

func nestLoadedModules(metadata *ast.Node, typeChecker *checker.Checker) *jskit.Map[*ast.Node, []*ast.Node] {
	loaded := jskit.NewMap[*ast.Node, []*ast.Node]()
	pending := []*ast.Node{metadata}
	visitedMetadata := map[*ast.Node]bool{metadata: true}
	visitedSpreads := map[*ast.Node]bool{}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		imports := nestModuleImportsArray(current, typeChecker)
		if imports == nil {
			continue
		}
		for _, element := range imports.Elements() {
			for _, imported := range importedModules(element, typeChecker, visitedSpreads) {
				enqueueImportedModule(imported, typeChecker, loaded, visitedMetadata, &pending)
			}
		}
	}
	return loaded
}

func collectOtherNestRouterCalls(sources *jskit.Set[*ast.SourceFile], ownImports *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	var calls []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if isNestRouterRegisterCall(node, typeChecker) && tsx.Parent(node) != ownImports && isNestRouterImport(node, typeChecker) {
			calls = append(calls, node)
		}
		tsx.ForEachChild(node, visit)
	}
	for _, source := range sources.Values() {
		visit(source.AsNode())
	}
	return calls
}

// sameOptionalPath is `left === right` for two `string | undefined` values.
func sameOptionalPath(left *string, right *string) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

// NestMountedControllers: only consider registrations in effective Nest @Module imports.
func NestMountedControllers(call *ast.Node, typeChecker *checker.Checker) []MountedController {
	if !isNestRouterRegisterCall(call, typeChecker) || !isNestRouterImport(call, typeChecker) {
		return nil
	}
	prefixes := nestRouterPrefixes(call, typeChecker)
	if prefixes == nil {
		return nil
	}
	imports := tsx.Parent(call)
	if !ast.IsArrayLiteralExpression(imports) || !ast.IsPropertyAssignment(tsx.Parent(imports)) {
		return nil
	}
	metadata := tsx.Parent(tsx.Parent(imports))
	if !ast.IsObjectLiteralExpression(metadata) {
		return nil
	}
	loadedModules := nestLoadedModules(metadata, typeChecker)
	importElements := imports.Elements()
	callIndex := indexOfNode(importElements, call)
	overridden := map[*ast.Node]bool{}
	for _, element := range importElements[callIndex+1:] {
		if !isNestRouterRegisterCall(element, typeChecker) {
			continue
		}
		laterPrefixes := nestRouterPrefixes(element, typeChecker)
		if laterPrefixes == nil {
			return nil
		}
		for _, module := range laterPrefixes.Keys() {
			overridden[module] = true
		}
	}
	relevantSources := jskit.NewSet(ast.GetSourceFileOfNode(call))
	for _, module := range loadedModules.Keys() {
		relevantSources.Add(ast.GetSourceFileOfNode(module))
	}
	for _, otherCall := range collectOtherNestRouterCalls(relevantSources, imports, typeChecker) {
		otherPrefixes := nestRouterPrefixes(otherCall, typeChecker)
		if otherPrefixes == nil {
			return nil
		}
		otherPrefixes.Each(func(module *ast.Node, otherPrefix *string) {
			if existing, found := prefixes.Get(module); found && !sameOptionalPath(existing, otherPrefix) {
				overridden[module] = true
			}
		})
	}
	var mounted []MountedController
	prefixes.Each(func(module *ast.Node, prefix *string) {
		if prefix == nil || *prefix == "" || !webhookSegment.Test(*prefix) || !loadedModules.Has(module) || overridden[module] {
			return
		}
		// The registered module's @Module controllers plus the controllers a dynamic-module return added.
		controllers := append([]*ast.Node{}, nestModuleControllers(module, typeChecker)...)
		added, _ := loadedModules.Get(module)
		for _, controller := range added {
			if indexOfNode(controllers, controller) < 0 {
				controllers = append(controllers, controller)
			}
		}
		for _, controller := range controllers {
			mounted = append(mounted, MountedController{Controller: controller, Prefix: *prefix})
		}
	})
	return mounted
}
