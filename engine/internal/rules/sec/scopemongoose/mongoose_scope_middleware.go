package scopemongoose

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// globalPluginCache is a `WeakMap<ProgramAdapter, boolean>` entry: the program's answer once computed.
type globalPluginCache struct {
	computed bool
	value    bool
}

var globalPluginEvidence = rule.NewKey[*globalPluginCache]("scopemongoose.global-plugin-evidence")

// assignments is `ReadonlyMap<Node, readonly Expression[]>`; only looked up, never iterated.
type assignments map[*ast.Node][]*ast.Node

func pluginReceiver(receiver *ast.Node, typeChecker *checker.Checker, assigned assignments, seen map[*ast.Node]bool) bool {
	expression := plain(receiver)
	binding := coresyntaxast.ResolveImportedBinding(expression, typeChecker, nil)
	if binding == nil {
		binding = coresyntaxast.ResolveRequiredModule(expression, typeChecker)
	}
	if binding != nil && binding.Module == "mongoose" {
		exported := ""
		if binding.Exported != nil {
			exported = *binding.Exported
		}
		if exported == "*" || exported == "default" || exported == "mongoose" || exported == "connection" {
			return true
		}
	}
	if perfanalysis.TypeFromPackage(typeChecker.GetTypeAtLocation(expression), mongoosePackages, []string{"Connection", "Mongoose"}) {
		return true
	}
	if !ast.IsIdentifier(expression) {
		return false
	}
	declaration := secmisc.ResolvedDeclaration(expression, typeChecker)
	if declaration == nil || (!ast.IsVariableDeclaration(declaration) && !ast.IsParameterDeclaration(declaration)) || seen[declaration] {
		return false
	}
	seen[declaration] = true
	if initializer := tsx.Unreparse(declaration.Initializer()); initializer != nil && pluginReceiver(initializer, typeChecker, assigned, seen) {
		return true
	}
	return someOf(assigned[declaration], func(value *ast.Node) bool { return pluginReceiver(value, typeChecker, assigned, seen) })
}

func pluginTarget(target *ast.Node, typeChecker *checker.Checker, assigned assignments) bool {
	binding := coresyntaxast.ResolveImportedBinding(target, typeChecker, nil)
	if binding != nil && binding.Module == "mongoose" && binding.Exported != nil && *binding.Exported == "plugin" {
		return true
	}
	if ast.IsPropertyAccessExpression(target) {
		return target.Name().Text() == "plugin" && pluginReceiver(expressionOf(target), typeChecker, assigned, map[*ast.Node]bool{})
	}
	if ast.IsElementAccessExpression(target) && pluginReceiver(expressionOf(target), typeChecker, assigned, map[*ast.Node]bool{}) {
		key := plain(tsx.Unreparse(target.AsElementAccessExpression().ArgumentExpression))
		method, found := coresyntaxast.StaticMemberName(target)
		if !found && ast.IsIdentifier(key) {
			method, found = stringValue(sharedmisc.ConstInitializer(key, typeChecker))
		}
		return !found || method == "plugin"
	}
	return false
}

func pluginAlias(target *ast.Node, typeChecker *checker.Checker, assigned assignments, seen map[*ast.Node]bool) bool {
	callee := plain(target)
	if pluginTarget(callee, typeChecker, assigned) {
		return true
	}
	if ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee) {
		method, _ := coresyntaxast.StaticMemberName(callee)
		return (method == "call" || method == "apply") && pluginAlias(expressionOf(callee), typeChecker, assigned, seen)
	}
	if ast.IsCallExpression(callee) {
		bound := plain(expressionOf(callee))
		if !ast.IsPropertyAccessExpression(bound) && !ast.IsElementAccessExpression(bound) {
			return false
		}
		method, _ := coresyntaxast.StaticMemberName(bound)
		return method == "bind" && pluginAlias(expressionOf(bound), typeChecker, assigned, seen)
	}
	if !ast.IsIdentifier(callee) {
		return false
	}
	declaration := secmisc.ResolvedDeclaration(callee, typeChecker)
	if declaration == nil || seen[declaration] {
		return false
	}
	seen[declaration] = true
	if ast.IsVariableDeclaration(declaration) || ast.IsParameterDeclaration(declaration) {
		values := assigned[declaration]
		if initializer := tsx.Unreparse(declaration.Initializer()); initializer != nil && pluginAlias(initializer, typeChecker, assigned, seen) {
			return true
		}
		return someOf(values, func(value *ast.Node) bool { return pluginAlias(value, typeChecker, assigned, seen) })
	}
	if !ast.IsBindingElement(declaration) || !ast.IsObjectBindingPattern(declaration.Parent) {
		return false
	}
	variable := declaration.Parent.Parent
	var name string
	var hasName bool
	if propertyName := declaration.PropertyName(); propertyName != nil {
		name, hasName = coresyntaxast.StaticPropertyName(propertyName, nil)
	} else if ast.IsIdentifier(declaration.Name()) {
		name, hasName = declaration.Name().Text(), true
	}
	return hasName && name == "plugin" &&
		ast.IsVariableDeclaration(variable) &&
		tsx.Unreparse(variable.Initializer()) != nil &&
		pluginReceiver(tsx.Unreparse(variable.Initializer()), typeChecker, assigned, map[*ast.Node]bool{})
}

func recordAssignment(assigned assignments, binding *ast.Node, value *ast.Node) {
	assigned[binding] = append(assigned[binding], value)
}

func collectPluginArguments(call *ast.Node, typeChecker *checker.Checker, assigned assignments) {
	callee := expressionOf(call)
	if !ast.IsIdentifier(callee) {
		return
	}
	declaration := secmisc.ResolvedDeclaration(callee, typeChecker)
	initializer := sharedmisc.ConstInitializer(callee, typeChecker)
	wrapper := initializer
	if declaration != nil && ast.IsFunctionDeclaration(declaration) {
		wrapper = declaration
	}
	if wrapper == nil || (!ast.IsFunctionDeclaration(wrapper) && !ast.IsFunctionExpression(wrapper) && !ast.IsArrowFunction(wrapper)) {
		return
	}
	arguments := tsx.Arguments(call)
	for index, parameter := range tsx.Parameters(wrapper) {
		argument := argumentAt(arguments, index)
		if argument == nil || parameter.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameter.Name()) {
			continue
		}
		recordAssignment(assigned, parameter, argument)
	}
}

func hasGlobalPlugin(context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	cache := globalPluginEvidence.InProgram(context.Program, func() *globalPluginCache { return &globalPluginCache{} })
	if cache.computed {
		return cache.value
	}
	var sources []*ast.SourceFile
	for _, source := range context.Program.TS.GetSourceFiles() {
		if !source.IsDeclarationFile {
			sources = append(sources, source)
		}
	}
	assigned := assignments{}
	var collect func(node *ast.Node)
	collect = func(node *ast.Node) {
		if ast.IsBinaryExpression(node) &&
			node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
			ast.IsIdentifier(node.AsBinaryExpression().Left) {
			declaration := secmisc.ResolvedDeclaration(node.AsBinaryExpression().Left, typeChecker)
			if declaration != nil && ast.IsVariableDeclaration(declaration) {
				recordAssignment(assigned, declaration, node.AsBinaryExpression().Right)
			}
		}
		if ast.IsCallExpression(node) {
			collectPluginArguments(node, typeChecker, assigned)
		}
		tsx.ForEachChild(node, collect)
	}
	for _, source := range sources {
		collect(source.AsNode())
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && pluginAlias(expressionOf(node), typeChecker, assigned, map[*ast.Node]bool{}) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	hasPlugin := someOf(sources, func(source *ast.SourceFile) bool { return visit(source.AsNode()) })
	cache.computed, cache.value = true, hasPlugin
	return hasPlugin
}

// hookCovers reports whether a hook registered for `argument` (a name, a pattern or a list of them) runs for the
// operation; known is false when some event cannot be read.
func hookCovers(argument *ast.Node, operation string) (covers bool, known bool) {
	if argument == nil {
		return false, false
	}
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	events := []*ast.Node{value}
	if ast.IsArrayLiteralExpression(value) {
		events = value.Elements()
	}
	for _, event := range events {
		matches, readable := eventMatches(ast.SkipOuterExpressions(event, ast.OEKAll), operation)
		if !readable {
			return false, false
		}
		covers = covers || matches
	}
	return covers, true
}

func eventMatches(event *ast.Node, operation string) (matches bool, readable bool) {
	if !ast.IsRegularExpressionLiteral(event) {
		name, found := stringValue(event)
		return name == operation, found
	}
	literal := event.Text()
	end := strings.LastIndex(literal, "/")
	// Mongoose tests each operation name on its own, so a remembered position (`g`, `y`) does not apply.
	flags := strings.NewReplacer("g", "", "y", "").Replace(literal[end+1:])
	pattern, err := jsre.Compile(literal[1:end], flags)
	if err != nil {
		return false, false
	}
	return pattern.Test(operation), true
}

// scalarPathName is /^[a-zA-Z_][a-zA-Z0-9_]*$/ (explicit classes, no \w or \s, so Go's regexp matches the same text).
var scalarPathName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func addsUnrelatedScalarPaths(call *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	paths := plain(argumentAt(arguments, 0))
	if len(arguments) != 1 || paths == nil || !ast.IsObjectLiteralExpression(paths) {
		return false
	}
	return everyOf(paths.Properties(), func(property *ast.Node) bool {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		path, found := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !found || path == "" || !scalarPathName.MatchString(path) || path == scope.Field || strings.HasPrefix(scope.Field, path+".") {
			return false
		}
		if path == "__proto__" || path == "constructor" || path == "prototype" {
			return false
		}
		definition := plain(tsx.Unreparse(property.Initializer()))
		var typeProperty *ast.Node
		if ast.IsObjectLiteralExpression(definition) && len(definition.Properties()) == 1 {
			typeProperty, _ = effectiveProperty(definition, "type")
		}
		constructor := definition
		if typeProperty != nil && ast.IsPropertyAssignment(typeProperty) {
			constructor = plain(tsx.Unreparse(typeProperty.Initializer()))
		}
		return someOf([]string{"String", "Number", "Boolean", "Date"}, func(typeName string) bool {
			return coresyntaxast.IsUnshadowedGlobal(constructor, typeName, typeChecker)
		})
	})
}

// HookEvidence is 'trusted' | HookEffect | undefined; "" is undefined.
type HookEvidence string

const hookEvidenceTrusted HookEvidence = "trusted"

var modelHookEvidence = rule.NewKey[map[*ast.Node]map[string]HookEvidence]("scopemongoose.model-hook-evidence")

func cachedScopeHook(fileSystem vfs.FS, compilation *ast.Node, operation string, scope *scopePolicy, context *model.SecurityRuleContext) HookEvidence {
	program := modelHookEvidence.InProgram(context.Program, func() map[*ast.Node]map[string]HookEvidence {
		return map[*ast.Node]map[string]HookEvidence{}
	})
	hooks := program[compilation]
	if hooks == nil {
		hooks = map[string]HookEvidence{}
		program[compilation] = hooks
	}
	key := operation + "\x00" + scope.cacheKey
	if _, found := hooks[key]; !found {
		hooks[key] = scopeHookEvidence(fileSystem, compilation, operation, scope, context.Checker)
	}
	return hooks[key]
}

// localModelSchemaInfo is LocalModelSchema. Renamed because the function localModelSchema takes the TypeScript name.
type localModelSchemaInfo struct {
	name        *ast.Node
	declaration *ast.Node
	statement   *ast.Node
	block       *ast.Node
	source      *ast.SourceFile
}

// isCommonJsExport reports whether the statement is `module.exports… = value` or `exports.name = value`.
func isCommonJsExport(statement *ast.Node) bool {
	if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
		return false
	}
	assignment := statement.Expression().AsBinaryExpression()
	if assignment.OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	target := assignment.Left
	for ast.IsPropertyAccessExpression(target) {
		if ast.IsIdentifier(target.Expression()) && target.Expression().Text() == "module" && target.Name().Text() == "exports" {
			return true
		}
		target = target.Expression()
	}
	return ast.IsIdentifier(target) && target.Text() == "exports" && target != assignment.Left
}

func localModelSchema(compilation *ast.Node, typeChecker *checker.Checker) *localModelSchemaInfo {
	schema := plain(argumentAt(tsx.Arguments(compilation), 1))
	if schema == nil || !ast.IsIdentifier(schema) {
		return nil
	}
	declaration := secmisc.ResolvedDeclaration(schema, typeChecker)
	source := ast.GetSourceFileOfNode(compilation)
	statement := tsx.FindAncestor(compilation, func(node *ast.Node) bool {
		return ast.IsVariableStatement(node) || ast.IsExportAssignment(node) || isCommonJsExport(node)
	})
	var block *ast.Node
	if statement != nil {
		block = tsx.Parent(statement)
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		ast.GetSourceFileOfNode(declaration) != source ||
		statement == nil ||
		(ast.IsVariableStatement(statement) && !coresyntaxast.HasBitFlag(statement.AsVariableStatement().DeclarationList.Flags, ast.NodeFlagsConst)) ||
		block == nil ||
		(!ast.IsSourceFile(block) && !ast.IsBlock(block)) {
		return nil
	}
	declarationStatement := tsx.FindAncestor(declaration, ast.IsVariableStatement)
	if declarationStatement == nil || tsx.Parent(declarationStatement) != block {
		return nil
	}
	return &localModelSchemaInfo{name: schema, declaration: declaration, statement: statement, block: block, source: source}
}

// registeredHook is RegisteredHook.
type registeredHook struct {
	callback    *ast.Node
	directProof bool
}

// schemaCallKind is the variants of SchemaCallResult: 'opaque', 'skip', a RegisteredHook, or undefined ("").
type schemaCallKind string

const (
	schemaCallOpaque schemaCallKind = "opaque"
	schemaCallSkip   schemaCallKind = "skip"
	schemaCallHook   schemaCallKind = "hook"
)

// schemaCallResult is SchemaCallResult; hook is set only for the schemaCallHook kind.
type schemaCallResult struct {
	kind schemaCallKind
	hook registeredHook
}

// queryHookOptionsResult is the `{ literal, queryDisabled }` of queryHookOptions.
type queryHookOptionsResult struct {
	literal       bool
	queryDisabled bool
}

func queryHookOptions(expression *ast.Node) queryHookOptionsResult {
	options := plain(expression)
	if !ast.IsObjectLiteralExpression(options) {
		return queryHookOptionsResult{}
	}
	literal := everyOf(options.Properties(), func(property *ast.Node) bool {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		name, _ := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if name != "query" && name != "document" {
			return false
		}
		kind := plain(tsx.Unreparse(property.Initializer())).Kind
		return kind == ast.KindTrueKeyword || kind == ast.KindFalseKeyword
	})
	query, _ := effectiveProperty(options, "query")
	queryDisabled := query != nil &&
		ast.IsPropertyAssignment(query) &&
		plain(tsx.Unreparse(query.Initializer())).Kind == ast.KindFalseKeyword
	return queryHookOptionsResult{literal: literal, queryDisabled: queryDisabled}
}

func preHookRegistration(call *ast.Node, operation string, direct bool) schemaCallResult {
	arguments := tsx.Arguments(call)
	covers, known := hookCovers(argumentAt(arguments, 0), operation)
	if !known {
		return schemaCallResult{kind: schemaCallOpaque}
	}
	if !covers {
		return schemaCallResult{}
	}
	optionsOrCallback := argumentAt(arguments, 1)
	specifiedCallback := argumentAt(arguments, 2)
	var options *queryHookOptionsResult
	if specifiedCallback != nil && optionsOrCallback != nil {
		parsed := queryHookOptions(optionsOrCallback)
		options = &parsed
	}
	if options != nil && options.queryDisabled {
		return schemaCallResult{kind: schemaCallSkip}
	}
	callback := specifiedCallback
	if callback == nil {
		callback = optionsOrCallback
	}
	if !direct || ast.IsOptionalChain(call) || callback == nil || len(arguments) > 3 {
		return schemaCallResult{kind: schemaCallOpaque}
	}
	return schemaCallResult{
		kind: schemaCallHook,
		hook: registeredHook{callback: callback, directProof: specifiedCallback == nil || (options != nil && options.literal)},
	}
}

// hookSearch is what each call on a schema is read against while looking for the hooks of one operation.
type hookSearch struct {
	fileSystem  vfs.FS
	schemaModel *localModelSchemaInfo
	operation   string
	scope       *scopePolicy
	typeChecker *checker.Checker
}

func schemaCall(search *hookSearch, candidate *ast.Node) schemaCallResult {
	fileSystem, schemaModel, typeChecker := search.fileSystem, search.schemaModel, search.typeChecker
	operation, scope := search.operation, search.scope
	receiver := secmisc.ReceiverOf(candidate)
	if receiver == nil || !ast.IsIdentifier(receiver) || secmisc.ResolvedDeclaration(receiver, typeChecker) != schemaModel.declaration {
		return schemaCallResult{}
	}
	candidateParent := tsx.Parent(candidate)
	direct := ast.IsExpressionStatement(candidateParent) && tsx.Parent(candidateParent) == schemaModel.block
	if direct && candidate.Pos() >= schemaModel.statement.Pos() {
		return schemaCallResult{kind: schemaCallSkip}
	}
	method := methodName(candidate)
	if !perfanalysis.DeclaredInPackage(fileSystem, expressionOf(candidate), typeChecker, mongoosePackages) {
		return schemaCallResult{kind: schemaCallOpaque}
	}
	if method == "pre" {
		return preHookRegistration(candidate, operation, direct)
	}
	if method != "index" && !(method == "add" && addsUnrelatedScalarPaths(candidate, scope, typeChecker)) {
		return schemaCallResult{kind: schemaCallOpaque}
	}
	return schemaCallResult{}
}

func opaqueSchemaReference(candidate *ast.Node, schemaModel *localModelSchemaInfo, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(candidate) ||
		candidate.Text() != schemaModel.name.Text() ||
		candidate == schemaModel.name ||
		tsx.Parent(candidate) == schemaModel.declaration ||
		secmisc.ResolvedDeclaration(candidate, typeChecker) != schemaModel.declaration {
		return false
	}
	access := tsx.Parent(candidate)
	return !ast.IsPropertyAccessExpression(access) ||
		expressionOf(access) != candidate ||
		!ast.IsCallExpression(tsx.Parent(access)) ||
		expressionOf(tsx.Parent(access)) != access
}

func registeredHooks(fileSystem vfs.FS, schemaModel *localModelSchemaInfo, operation string, scope *scopePolicy, typeChecker *checker.Checker) ([]registeredHook, bool) {
	var hooks []registeredHook
	opaque := false
	search := hookSearch{fileSystem: fileSystem, schemaModel: schemaModel, operation: operation, scope: scope, typeChecker: typeChecker}
	var visit func(candidate *ast.Node)
	visit = func(candidate *ast.Node) {
		if opaque {
			return
		}
		if opaqueSchemaReference(candidate, schemaModel, typeChecker) {
			opaque = true
			return
		}
		var result schemaCallResult
		if ast.IsCallExpression(candidate) {
			result = schemaCall(&search, candidate)
		}
		if result.kind == schemaCallOpaque {
			opaque = true
			return
		}
		if result.kind == schemaCallSkip {
			return
		}
		if result.kind == schemaCallHook {
			hooks = append(hooks, result.hook)
		}
		tsx.ForEachChild(candidate, visit)
	}
	tsx.ForEachChild(schemaModel.source.AsNode(), visit)
	return hooks, opaque
}

func directlyScopesQuery(fileSystem vfs.FS, callback *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) bool {
	if callback == nil || callback.Body() == nil || ast.IsArrowFunction(callback) {
		return false
	}
	if callback.Kind == ast.KindFunctionExpression && callback.AsFunctionExpression().AsteriskToken != nil {
		return false
	}
	if callback.Kind == ast.KindFunctionDeclaration && callback.AsFunctionDeclaration().AsteriskToken != nil {
		return false
	}
	statements := tsx.Statements(callback.Body())
	if len(statements) != 1 {
		return false
	}
	statement := statements[0]
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	predicate := plain(tsx.Unreparse(statement.Expression()))
	if !ast.IsCallExpression(predicate) || methodName(predicate) != "where" {
		return false
	}
	receiver := secmisc.ReceiverOf(predicate)
	arguments := tsx.Arguments(predicate)
	return receiver != nil && receiver.Kind == ast.KindThisKeyword &&
		len(arguments) == 1 &&
		perfanalysis.DeclaredInPackage(fileSystem, expressionOf(predicate), typeChecker, mongoosePackages) &&
		secmisc.ScopedFilter(arguments[0], scope.policy, typeChecker, secmisc.MongoSyntax(scope.Field))
}

// scopeHookEvidence: only unconditional hooks in the same statement block and registered before compilation can prove scope.
func scopeHookEvidence(fileSystem vfs.FS, compilation *ast.Node, operation string, scope *scopePolicy, typeChecker *checker.Checker) HookEvidence {
	schemaModel := localModelSchema(compilation, typeChecker)
	if schemaModel == nil {
		return ""
	}
	hooks, opaque := registeredHooks(fileSystem, schemaModel, operation, scope, typeChecker)
	context := hookContext{fileSystem: fileSystem, typeChecker: typeChecker, scope: scope, source: schemaModel.source}
	for _, hook := range hooks {
		callback := localCallback(hook.callback, schemaModel.source, typeChecker)
		if callback == nil || callback.Body() == nil {
			continue
		}
		if effect := filterEffect(callback.Body(), context, nil, map[*ast.Node]bool{}); effect != "" {
			return HookEvidence(effect)
		}
	}
	if opaque || len(hooks) != 1 || !hooks[0].directProof {
		return ""
	}
	callback := localCallback(hooks[0].callback, schemaModel.source, typeChecker)
	if directlyScopesQuery(fileSystem, callback, scope, typeChecker) {
		return hookEvidenceTrusted
	}
	return ""
}
