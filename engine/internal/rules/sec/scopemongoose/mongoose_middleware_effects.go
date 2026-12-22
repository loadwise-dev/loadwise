// Port of lib/security/scope/mongoose-middleware-effects.ts.
package scopemongoose

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// HookEffect is 'replaced' | 'opaque'; "" is undefined.
type HookEffect string

const (
	hookEffectReplaced HookEffect = "replaced"
	hookEffectOpaque   HookEffect = "opaque"
)

// queryReceiver is QueryReceiver; it takes nil for undefined.
type queryReceiver func(expression *ast.Node) bool

// middlewareBindings is MiddlewareBindings: sets that are only tested for membership.
type middlewareBindings struct {
	queries map[*ast.Node]bool
	filters map[*ast.Node]bool
}

func referencesBinding(node *ast.Node, binding *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(node) && secmisc.ResolvedDeclaration(node, typeChecker) == binding {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return referencesBinding(child, binding, typeChecker) })
}

// precedingReferenceResult is the `{ statement }` of precedingReference; statement is nil when undefined.
type precedingReferenceResult struct {
	statement *ast.Node
}

func precedingReference(identifier *ast.Node, block *ast.Node, typeChecker *checker.Checker, start int) *precedingReferenceResult {
	use := tsx.FindAncestor(identifier, func(node *ast.Node) bool { return tsx.Parent(node) == block })
	statements := tsx.Statements(block)
	useIndex := indexOfNode(statements, use)
	binding := secmisc.ResolvedDeclaration(identifier, typeChecker)
	if useIndex < start || binding == nil {
		return nil
	}
	preceding := findLastIndexOf(statements[start:useIndex], func(statement *ast.Node) bool {
		return referencesBinding(statement, binding, typeChecker)
	})
	if preceding < 0 {
		return &precedingReferenceResult{}
	}
	return &precedingReferenceResult{statement: statements[start:useIndex][preceding]}
}

func sameBlockInitializer(identifier *ast.Node, binding *ast.Node, typeChecker *checker.Checker) *ast.Node {
	declarationList := tsx.Parent(binding)
	if !ast.IsVariableDeclaration(binding) || !ast.IsVariableDeclarationList(declarationList) {
		return nil
	}
	if !coresyntaxast.HasBitFlag(declarationList.Flags, ast.NodeFlagsLet) {
		return nil
	}
	definition := tsx.Parent(declarationList)
	if !ast.IsVariableStatement(definition) || !ast.IsBlock(tsx.Parent(definition)) {
		return nil
	}
	definitionBlock := tsx.Parent(definition)
	preceding := precedingReference(identifier, definitionBlock, typeChecker, indexOfNode(tsx.Statements(definitionBlock), definition)+1)
	if preceding == nil {
		return nil
	}
	if preceding.statement == nil {
		return tsx.Unreparse(binding.Initializer())
	}
	if !ast.IsExpressionStatement(preceding.statement) {
		return nil
	}
	expression := plain(tsx.Unreparse(preceding.statement.Expression()))
	if !ast.IsBinaryExpression(expression) || expression.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil
	}
	left := expression.AsBinaryExpression().Left
	if ast.IsIdentifier(left) && secmisc.ResolvedDeclaration(left, typeChecker) == binding {
		return expression.AsBinaryExpression().Right
	}
	return nil
}

func filterSelection(fileSystem vfs.FS, value *ast.Node, isQuery queryReceiver, typeChecker *checker.Checker) bool {
	filter := plain(value)
	return ast.IsCallExpression(filter) &&
		methodName(filter) == "getFilter" &&
		isQuery(secmisc.ReceiverOf(filter)) &&
		declaredQueryMethod(fileSystem, filter, typeChecker)
}

func middlewareFilter(fileSystem vfs.FS, expression *ast.Node, isQuery queryReceiver, filters map[*ast.Node]bool, typeChecker *checker.Checker) bool {
	value := plain(expression)
	if !ast.IsIdentifier(value) {
		return filterSelection(fileSystem, value, isQuery, typeChecker)
	}
	binding := secmisc.ResolvedDeclaration(value, typeChecker)
	if binding == nil {
		return false
	}
	if filters[binding] && ast.IsParameterDeclaration(binding) && ast.IsFunctionLike(tsx.Parent(binding)) {
		owner := tsx.Parent(binding)
		if body := owner.Body(); body != nil && ast.IsBlock(body) {
			preceding := precedingReference(value, body, typeChecker, 0)
			return preceding != nil && preceding.statement == nil
		}
		return true
	}
	selection := sharedmisc.ConstInitializer(value, typeChecker)
	if selection == nil {
		selection = sameBlockInitializer(value, binding, typeChecker)
	}
	return selection != nil && filterSelection(fileSystem, selection, isQuery, typeChecker)
}

func middlewareScopeProperty(expression *ast.Node, field string, isFilter queryReceiver) bool {
	property := plain(expression)
	if !ast.IsPropertyAccessExpression(property) && !ast.IsElementAccessExpression(property) {
		return false
	}
	name, found := coresyntaxast.StaticMemberName(property)
	return (!found || name == field) && isFilter(expressionOf(property))
}

func assignsMiddlewareFilter(call *ast.Node, field string, isFilter queryReceiver, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	target := argumentAt(arguments, 0)
	receiver := secmisc.ReceiverOf(call)
	if target == nil || receiver == nil || methodName(call) != "assign" || !coresyntaxast.IsUnshadowedGlobal(receiver, "Object", typeChecker) {
		return false
	}
	if !isFilter(target) {
		return false
	}
	return someOf(sliceFrom(arguments, 1), func(addition *ast.Node) bool {
		value := plain(addition)
		return !ast.IsObjectLiteralExpression(value) || hasEffectiveProperty(value, field)
	})
}

// middlewareQueryPositionState is MiddlewareQueryPosition; activePath and step are nil when undefined. Renamed because
// the function middlewareQueryPosition takes the TypeScript name.
type middlewareQueryPositionState struct {
	activePath *string
	step       *QueryStep
}

func middlewareQueryPosition(fileSystem vfs.FS, isQuery queryReceiver, typeChecker *checker.Checker) func(call *ast.Node) *middlewareQueryPositionState {
	observed := map[*ast.Node]*middlewareQueryPositionState{}
	var position func(call *ast.Node) *middlewareQueryPositionState
	position = func(call *ast.Node) *middlewareQueryPositionState {
		if known, found := observed[call]; found {
			return known
		}
		receiver := secmisc.ReceiverOf(call)
		parent := plain(receiver)
		var prior *middlewareQueryPositionState
		if parent != nil {
			if isQuery(parent) {
				prior = &middlewareQueryPositionState{}
			} else if ast.IsCallExpression(parent) {
				prior = position(parent)
			}
		}
		name := methodName(call)
		var step *QueryStep
		if prior != nil && name != "" && declaredQueryMethod(fileSystem, call, typeChecker) {
			step = &QueryStep{Name: name, Call: call}
		}
		var activePath *string
		if prior != nil {
			activePath = prior.activePath
		}
		if name == "where" {
			if path, found := stringValue(argumentAt(tsx.Arguments(call), 0)); found {
				activePath = &path
			}
		}
		var result *middlewareQueryPositionState
		if step != nil {
			result = &middlewareQueryPositionState{activePath: activePath, step: step}
		}
		observed[call] = result
		return result
	}
	return position
}

func middlewareQueryChange(call *ast.Node, upstream *middlewareQueryPositionState, scope *scopePolicy, typeChecker *checker.Checker) bool {
	name := methodName(call)
	if name == "" {
		return false
	}
	if name == "setQuery" {
		return !secmisc.ScopedFilter(argumentAt(tsx.Arguments(call), 0), scope.policy, typeChecker, secmisc.MongoSyntax(scope.Field))
	}
	change := scopeChange(QueryStep{Name: name, Call: call}, scope, typeChecker, queryScopePosition{
		activePath: upstream.activePath,
		priorStep:  upstream.step,
	})
	if change == scopeChangeUnscoped {
		return true
	}
	if change != scopeChangeOpaque {
		return false
	}
	// Selecting a path with where(path) does not apply a predicate by itself.
	_, found := stringValue(argumentAt(tsx.Arguments(call), 0))
	return name != "where" || !found
}

// hookContext is HookContext; it also carries the file system declaredQueryMethod reads through.
type hookContext struct {
	fileSystem  vfs.FS
	typeChecker *checker.Checker
	scope       *scopePolicy
	source      *ast.SourceFile
}

// localCallback returns the arrow function, function expression or function declaration (HookCallback) in the
// source file, nil when undefined.
func localCallback(value *ast.Node, source *ast.SourceFile, typeChecker *checker.Checker) *ast.Node {
	expression := plain(value)
	var declaration *ast.Node
	if ast.IsIdentifier(expression) {
		declaration = secmisc.ResolvedDeclaration(expression, typeChecker)
	}
	if declaration != nil && ast.IsFunctionDeclaration(declaration) && ast.GetSourceFileOfNode(declaration) == source {
		return declaration
	}
	callback := expression
	if ast.IsIdentifier(expression) {
		callback = sharedmisc.ConstInitializer(expression, typeChecker)
	}
	if callback != nil &&
		(ast.IsFunctionExpression(callback) || ast.IsArrowFunction(callback)) &&
		ast.GetSourceFileOfNode(callback) == source {
		return callback
	}
	return nil
}

func hookQueryReceiver(value *ast.Node, incoming map[*ast.Node]bool, typeChecker *checker.Checker) bool {
	if value == nil {
		return false
	}
	receiver := plain(value)
	if receiver.Kind == ast.KindThisKeyword {
		return true
	}
	if !ast.IsIdentifier(receiver) {
		return false
	}
	declaration := secmisc.ResolvedDeclaration(receiver, typeChecker)
	if declaration != nil && incoming[declaration] {
		return true
	}
	initializer := sharedmisc.ConstInitializer(receiver, typeChecker)
	return initializer != nil && initializer.Kind == ast.KindThisKeyword
}

// middlewareReceivers is MiddlewareReceivers.
type middlewareReceivers struct {
	query         queryReceiver
	filter        queryReceiver
	queryPosition func(call *ast.Node) *middlewareQueryPositionState
}

var consoleOutputs = jskit.SetOf("debug", "dir", "error", "info", "log", "table", "warn")
var objectReaders = jskit.SetOf("hasOwn", "is", "isExtensible", "isFrozen", "isSealed", "keys")

func knownNonOpaqueCall(node *ast.Node, typeChecker *checker.Checker) bool {
	owner := secmisc.ReceiverOf(node)
	name := methodName(node)
	if owner == nil || name == "" {
		return false
	}
	return (consoleOutputs[name] && coresyntaxast.IsUnshadowedGlobal(owner, "console", typeChecker)) ||
		((name == "assign" || objectReaders[name]) && coresyntaxast.IsUnshadowedGlobal(owner, "Object", typeChecker))
}

func opaqueMiddlewareCall(node *ast.Node, receivers middlewareReceivers, typeChecker *checker.Checker) bool {
	if knownNonOpaqueCall(node, typeChecker) {
		return false
	}
	return someOf(tsx.Arguments(node), func(argument *ast.Node) bool { return receivers.query(argument) || receivers.filter(argument) })
}

func middlewareCallEffect(node *ast.Node, receivers middlewareReceivers, visited map[*ast.Node]bool, context hookContext) HookEffect {
	typeChecker, scope, source := context.typeChecker, context.scope, context.source
	if assignsMiddlewareFilter(node, scope.Field, receivers.filter, typeChecker) {
		return hookEffectReplaced
	}
	receiver := secmisc.ReceiverOf(node)
	owner := plain(receiver)
	var upstream *middlewareQueryPositionState
	if receivers.query(owner) {
		upstream = &middlewareQueryPositionState{}
	} else if owner != nil && ast.IsCallExpression(owner) {
		upstream = receivers.queryPosition(owner)
	}
	if upstream != nil && declaredQueryMethod(context.fileSystem, node, typeChecker) {
		if middlewareQueryChange(node, upstream, scope, typeChecker) {
			return hookEffectReplaced
		}
		return ""
	}
	if upstream != nil && owner != nil &&
		perfanalysis.TypeFromPackage(typeChecker.GetTypeAtLocation(owner), mongoosePackages, []string{"Query"}) {
		return hookEffectOpaque
	}
	helper := localCallback(expressionOf(node), source, typeChecker)
	if helper == nil || helper.Body() == nil {
		if opaqueMiddlewareCall(node, receivers, typeChecker) {
			return hookEffectOpaque
		}
		return ""
	}
	arguments := tsx.Arguments(node)
	queries := map[*ast.Node]bool{}
	filters := map[*ast.Node]bool{}
	for index, parameter := range tsx.Parameters(helper) {
		if receivers.query(argumentAt(arguments, index)) {
			queries[parameter] = true
		}
	}
	for index, parameter := range tsx.Parameters(helper) {
		if receivers.filter(argumentAt(arguments, index)) {
			filters[parameter] = true
		}
	}
	if ast.IsArrowFunction(helper) || len(queries) > 0 || len(filters) > 0 {
		return filterEffect(helper.Body(), context, &middlewareBindings{queries: queries, filters: filters}, visited)
	}
	return ""
}

func directlyMutatesFilter(node *ast.Node, scope *scopePolicy, filter queryReceiver, typeChecker *checker.Checker) bool {
	if ast.IsDeleteExpression(node) {
		return middlewareScopeProperty(tsx.Unreparse(node.Expression()), scope.Field, filter)
	}
	if ast.IsPrefixUnaryExpression(node) || ast.IsPostfixUnaryExpression(node) {
		var operator ast.Kind
		var operand *ast.Node
		if ast.IsPrefixUnaryExpression(node) {
			operator, operand = node.AsPrefixUnaryExpression().Operator, node.AsPrefixUnaryExpression().Operand
		} else {
			operator, operand = node.AsPostfixUnaryExpression().Operator, node.AsPostfixUnaryExpression().Operand
		}
		return (operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken) &&
			middlewareScopeProperty(operand, scope.Field, filter)
	}
	if !ast.IsBinaryExpression(node) {
		return false
	}
	binary := node.AsBinaryExpression()
	operation := binary.OperatorToken.Kind
	if !ast.IsAssignmentOperator(operation) {
		return false
	}
	return middlewareScopeProperty(binary.Left, scope.Field, filter) &&
		(operation != ast.KindEqualsToken || !trustedValue(binary.Right, scope, typeChecker))
}

// filterEffect returns the effect on the filter of the hook body; incoming is nil when undefined, and visited is
// the `new Set()` default the caller passes.
func filterEffect(body *ast.Node, context hookContext, incoming *middlewareBindings, visited map[*ast.Node]bool) HookEffect {
	if visited[body] {
		return ""
	}
	visited[body] = true
	bindings := incoming
	if bindings == nil {
		bindings = &middlewareBindings{queries: map[*ast.Node]bool{}, filters: map[*ast.Node]bool{}}
	}
	scope, typeChecker := context.scope, context.typeChecker
	query := func(value *ast.Node) bool { return hookQueryReceiver(value, bindings.queries, typeChecker) }
	filter := func(value *ast.Node) bool {
		return value != nil && middlewareFilter(context.fileSystem, value, query, bindings.filters, typeChecker)
	}
	receivers := middlewareReceivers{query: query, filter: filter, queryPosition: middlewareQueryPosition(context.fileSystem, query, typeChecker)}
	var visit func(node *ast.Node) HookEffect
	visit = func(node *ast.Node) HookEffect {
		if ast.IsFunctionLike(node) {
			return ""
		}
		if directlyMutatesFilter(node, scope, filter, typeChecker) {
			return hookEffectReplaced
		}
		if ast.IsCallExpression(node) {
			if direct := middlewareCallEffect(node, receivers, visited, context); direct != "" {
				return direct
			}
		}
		var found HookEffect
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
			found = visit(child)
			return found != ""
		})
		return found
	}
	found := visit(body)
	delete(visited, body)
	return found
}
