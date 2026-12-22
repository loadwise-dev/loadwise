// Port of lib/reliability/callback-completion.ts.
// When a callback passed to a call, or an awaited async function, has finished running, and which members are built in.
package coreresource2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Built-in methods that run a callback before they return, and the default library interfaces that declare them that
// way. Lazy iterator helpers and look-alike methods declared on other types are not among them. The method sets of this
// file are only tested for membership.
var synchronousCallbackMethods = map[string]bool{
	"every":         true,
	"filter":        true,
	"find":          true,
	"findIndex":     true,
	"findLast":      true,
	"findLastIndex": true,
	"flatMap":       true,
	"forEach":       true,
	"from":          true,
	"map":           true,
	"reduce":        true,
	"reduceRight":   true,
	"replace":       true,
	"replaceAll":    true,
	"some":          true,
	"sort":          true,
	"toSorted":      true,
}
var synchronousCallbackOwner = jsre.MustCompile(`^(?:(?:Readonly)?(?:Array|Map|Set)|ArrayConstructor|String|(?:Big)?(?:Int|Uint|Float)\d+(?:Clamped)?Array)$`, "")
var groupingOwner = jsre.MustCompile(`^(?:Map|Object)Constructor$`, "")

// Methods whose callback results form the list they return.
var listMappingMethods = map[string]bool{"flatMap": true, "from": true, "map": true}

// Promise methods that run a callback before the promise they return settles.
var promiseStepMethods = map[string]bool{"catch": true, "finally": true, "then": true}
var promiseOwner = jsre.MustCompile(`^Promise(?:Like)?$`, "")
var promiseRejectMethods = map[string]bool{"reject": true}
var promiseResolveMethods = map[string]bool{"resolve": true}
var arrayForEachMethods = map[string]bool{"forEach": true}

// Which arguments a method calls, when it is not just the first. A function anywhere else, such as a `thisArg`, is
// only passed along.
var callbackPositions = map[string][]int{
	"from":       {1},
	"groupBy":    {1},
	"replace":    {1},
	"replaceAll": {1},
	"then":       {0, 1},
}

// `race` and `any` can settle while other work is still pending.
var promiseAggregationMethods = map[string]bool{"all": true, "allSettled": true}
var promiseAggregationOwner = jsre.MustCompile(`^PromiseConstructor$`, "")

// React functions that run a callback before they return, with the modules that export them.
var synchronousCallbackExports = []struct {
	name    string
	modules []string
}{
	{"startTransition", []string{"react", "preact/compat"}},
	{"flushSync", []string{"react-dom", "preact/compat"}},
	{"unstable_batchedUpdates", []string{"react-dom", "react-native", "preact/compat"}},
}

// PromiseStepSettlementResult is the object promiseStepSettlement returns. Evaluated holds Expression or
// VariableDeclaration nodes.
type PromiseStepSettlementResult struct {
	Receiver  *ast.Node
	Evaluated []*ast.Node
}

// The call an inline function is passed to, through any parentheses and type syntax around the function.
// Returns nil where the TS returns undefined.
func CallReceivingCallback(node *ast.Node) *ast.Node {
	if !isFunctionExpressionLike(node) {
		return nil
	}
	argument := OutermostWrapper(node)
	call := parentOf(argument)
	if !isKind(call, ast.KindCallExpression) || !slices.Contains(astkit.Arguments(call), argument) {
		return nil
	}
	return call
}

func IsCallbackArgument(node *ast.Node) bool {
	return CallReceivingCallback(node) != nil
}

func isGenerator(callback *ast.Node) bool {
	return callback.Kind == ast.KindFunctionExpression && callback.AsFunctionExpression().AsteriskToken != nil
}

func IsAsync(callback *ast.Node) bool {
	if !isFunctionExpressionLike(callback) {
		return false
	}
	return ast.HasSyntacticModifier(callback, ast.ModifierFlagsAsync)
}

func memberNode(access *ast.Node) *ast.Node {
	if access.Kind == ast.KindPropertyAccessExpression {
		return access.Name()
	}
	return access.AsElementAccessExpression().ArgumentExpression
}

func isConstVariable(identifier *ast.Node, checker *checker.Checker) bool {
	declaration := firstDeclaration(checker.GetSymbolAtLocation(identifier))
	return declaration != nil && declaration.Kind == ast.KindVariableDeclaration && declaration.Parent.Flags&ast.NodeFlagsConst != 0
}

// firstDeclaration is `symbol?.declarations?.[0]`.
func firstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// assignedMembers is AssignedMembers: each assigned path and the writes that might override it, keyed by
// JSON.stringify(path).
type assignedMembers map[string][]*ast.Node

// completionState is what the TypeScript keeps in the WeakMaps keyed by a checker: originsByChecker,
// assignedMembersByChecker and the two cachedPerNode wrappers.
type completionState struct {
	origins         map[*ast.Symbol]*ast.Symbol
	assigned        map[*ast.SourceFile]map[*ast.Symbol]assignedMembers
	awaitedLists    map[*ast.Node]bool
	awaitedPromises map[*ast.Node]bool
}

var completionStates = rule.NewKey[*completionState]("coreresource2.callback-completion")

func completionStateOf(typeChecker *checker.Checker) *completionState {
	return completionStates.InChecker(typeChecker, func() *completionState {
		return &completionState{
			origins:         map[*ast.Symbol]*ast.Symbol{},
			assigned:        map[*ast.SourceFile]map[*ast.Symbol]assignedMembers{},
			awaitedLists:    map[*ast.Node]bool{},
			awaitedPromises: map[*ast.Node]bool{},
		}
	})
}

// `const alias = queue` names the same object when `queue` is a `const` too, so both lead to one binding. A binding
// that may be reassigned is not followed.
func originSymbol(identifier *ast.Node, checker *checker.Checker) *ast.Symbol {
	origins := completionStateOf(checker).origins
	aliases := []*ast.Symbol{}
	seen := map[*ast.Symbol]bool{}
	current := identifier
	symbol := checker.GetSymbolAtLocation(current)
	for symbol != nil && origins[symbol] == nil && !seen[symbol] {
		seen[symbol] = true
		aliases = append(aliases, symbol)
		initializer := sharedmisc.ConstInitializer(current, checker)
		if initializer == nil || initializer.Kind != ast.KindIdentifier || !isConstVariable(initializer, checker) {
			break
		}
		current = initializer
		symbol = checker.GetSymbolAtLocation(current)
	}
	var origin *ast.Symbol
	if symbol != nil {
		origin = origins[symbol]
		if origin == nil {
			origin = symbol
		}
	}
	if origin != nil {
		for _, alias := range aliases {
			origins[alias] = origin
		}
	}
	return origin
}

func constValue(symbol *ast.Symbol) *ast.Node {
	declaration := firstDeclaration(symbol)
	if declaration == nil || declaration.Kind != ast.KindVariableDeclaration || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	return sharedmisc.UnwrapExpression(declaration.Initializer())
}

// Only own data from a local const object literal identifies a nested receiver. A getter can return a different
// object each time, and a computed or inherited field is not known here. ok is false where the TS returns undefined;
// value is nil where the TS value is undefined.
func ownDataPath(root *ast.Symbol, fields []string, checker *checker.Checker) (value *ast.Node, ok bool) {
	value = constValue(root)
	for _, field := range fields {
		if value == nil || value.Kind != ast.KindObjectLiteralExpression {
			return nil, false
		}
		property, _ := coresyntaxast.EffectiveProperty(value, field, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		if property == nil {
			return nil, false
		}
		switch property.Kind {
		case ast.KindPropertyAssignment:
			value = sharedmisc.UnwrapExpression(property.Initializer())
		case ast.KindShorthandPropertyAssignment:
			value = constValue(checker.GetShorthandAssignmentValueSymbol(property))
		default:
			return nil, false
		}
	}
	return value, true
}

type memberPathResult struct {
	root *ast.Symbol
	path []string
}

func memberPath(access *ast.Node, checker *checker.Checker) (result memberPathResult, ok bool) {
	member, ok := coresyntaxast.StaticMemberName(access)
	if !ok {
		return memberPathResult{}, false
	}
	fields := []string{}
	receiver := sharedmisc.UnwrapExpression(access.Expression())
	for coreresource.IsAccess(receiver) {
		field, ok := coresyntaxast.StaticMemberName(receiver)
		if !ok {
			return memberPathResult{}, false
		}
		fields = append(fields, field)
		receiver = sharedmisc.UnwrapExpression(receiver.Expression())
	}
	if receiver.Kind != ast.KindIdentifier {
		return memberPathResult{}, false
	}
	root := originSymbol(receiver, checker)
	if root == nil {
		return memberPathResult{}, false
	}
	slices.Reverse(fields)
	if len(fields) > 0 {
		if _, known := ownDataPath(root, fields, checker); !known {
			return memberPathResult{}, false
		}
	}
	return memberPathResult{root: root, path: append(fields, member)}, true
}

// pathKey is JSON.stringify(path).
func pathKey(path []string) string {
	return jskit.JSONStringify(path)
}

// Preserve each assigned path and the writes that might override it.
func assignedMembersOf(sourceFile *ast.SourceFile, checker *checker.Checker) map[*ast.Symbol]assignedMembers {
	state := completionStateOf(checker)
	if cached, ok := state.assigned[sourceFile]; ok {
		return cached
	}
	assigned := map[*ast.Symbol]assignedMembers{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if node.Kind != ast.KindBinaryExpression || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			return false
		}
		target := sharedmisc.UnwrapExpression(tsx.Unreparse(node.AsBinaryExpression().Left))
		if !coreresource.IsAccess(target) {
			return false
		}
		member, ok := memberPath(target, checker)
		if !ok {
			return false
		}
		members := assigned[member.root]
		if members == nil {
			members = assignedMembers{}
			assigned[member.root] = members
		}
		key := pathKey(member.path)
		members[key] = append(members[key], node)
		return false
	}, nil)
	state.assigned[sourceFile] = assigned
	return assigned
}

func isAssignedMember(access *ast.Node, checker *checker.Checker) bool {
	member, ok := memberPath(access, checker)
	if !ok {
		return false
	}
	root, path := member.root, member.path
	members := assignedMembersOf(sourceFileOf(access), checker)[root]
	if members == nil {
		return false
	}
	writes, known := members[pathKey(path)]
	if !known {
		return false
	}
	callee := OutermostWrapper(access)
	call := parentOf(callee)
	isCall := isKind(call, ast.KindCallExpression)
	// The callee is already resolved when an argument writes the member.
	overrides := writes
	if isCall && expressionOf(call) == callee {
		overrides = []*ast.Node{}
		for _, write := range writes {
			if write.Pos() < callee.End() || write.End() > call.End() {
				overrides = append(overrides, write)
			}
		}
	}
	hasPriorOverride := func() bool {
		if len(overrides) > 0 {
			return true
		}
		if len(overrides) < len(writes) && isCall {
			initial, _ := ownDataPath(root, path[:len(path)-1], checker)
			return argumentOverridePersists(parentOf(OutermostWrapper(call)), writes, initial, checker)
		}
		return false
	}
	if len(path) == 1 {
		return hasPriorOverride()
	}
	var use *ast.Node
	for current := access; current != nil; current = parentOf(current) {
		if ast.IsFunctionLike(current) {
			break
		}
		if ast.IsStatement(current) {
			use = current
			break
		}
	}
	if use == nil {
		return hasPriorOverride()
	}
	var replacement *ast.Node
	for index := 1; index < len(path); index++ {
		for _, write := range members[pathKey(path[:index])] {
			statement := parentOf(OutermostWrapper(write))
			if isKind(statement, ast.KindExpressionStatement) &&
				parentOf(statement) == parentOf(use) &&
				statement.End() <= use.Pos() &&
				(replacement == nil || statement.End() > replacement.End()) {
				replacement = statement
			}
		}
	}
	if replacement == nil {
		return hasPriorOverride()
	}
	// A standalone replacement before this use clears earlier overrides on this execution path, including conditional
	// ones. An assignment in another function does not share that source order.
	owner := tsx.FindAncestor(use, ast.IsFunctionLike)
	replacementEnd := replacement.End()
	return slices.ContainsFunc(overrides, func(write *ast.Node) bool {
		return (write.Pos() >= replacementEnd && write.Pos() < use.End()) || tsx.FindAncestor(write, ast.IsFunctionLike) != owner
	})
}

// The checker resolves a bracket key only when the literal itself is the argument, so a wrapped key such as
// `['push' as const]` is looked up on the receiver's type. Returns nil where the TS returns undefined.
func MemberSymbol(access *ast.Node, checker *checker.Checker) *ast.Symbol {
	member := memberNode(access)
	name, hasName := coresyntaxast.StaticMemberName(access)
	if access.Kind == ast.KindPropertyAccessExpression || sharedmisc.UnwrapExpression(member) == member || !hasName {
		return checker.GetSymbolAtLocation(member)
	}
	receiver := checker.GetNonNullableType(checker.GetTypeAtLocation(expressionOf(access)))
	return checker.GetPropertyOfType(receiver, name)
}

// A member that the default library declares on `owner`, unless the file assigns that member itself: a typed receiver
// still resolves to the library declaration after the replacement. Untyped code gives a member no declaration, so its
// name is trusted unless the caller requires library evidence; a member declared anywhere else is not.
// requiresDeclaration defaults to false in the TS.
func IsBuiltInMember(access *ast.Node, owner *jsre.Regexp, checker *checker.Checker, requiresDeclaration bool) bool {
	if isAssignedMember(access, checker) {
		return false
	}
	var declarations []*ast.Node
	if symbol := MemberSymbol(access, checker); symbol != nil {
		declarations = symbol.Declarations
	}
	if requiresDeclaration && len(declarations) == 0 {
		return false
	}
	return !slices.ContainsFunc(declarations, func(declaration *ast.Node) bool {
		return !(isKind(declaration.Parent, ast.KindInterfaceDeclaration) &&
			owner.Test(declaration.Parent.Name().Text()) &&
			rule.IsDefaultLibrary(checker, sourceFileOf(declaration)))
	})
}

// A call of one of `methods` that is a built-in member of `owner`.
func isBuiltInMethodCall(call *ast.Node, methods map[string]bool, owner *jsre.Regexp, checker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !coreresource.IsAccess(callee) {
		return false
	}
	method, _ := coresyntaxast.StaticMemberName(callee)
	if !methods[method] {
		return false
	}
	return IsBuiltInMember(callee, owner, checker, false)
}

// A call of one of `methods` on the built-in `Promise` constructor.
func IsPromiseConstructorCall(call *ast.Node, methods map[string]bool, checker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !coreresource.IsAccess(callee) {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if receiver.Kind != ast.KindIdentifier || receiver.Text() != "Promise" {
		return false
	}
	return isBuiltInMethodCall(call, methods, promiseAggregationOwner, checker)
}

func IsPromiseAggregation(call *ast.Node, checker *checker.Checker) bool {
	return IsPromiseConstructorCall(call, promiseAggregationMethods, checker)
}

// A spread can shift every argument after it, so their positions are unknown. Returns nil where the TS returns
// undefined.
func fixedArgumentAt(call *ast.Node, position int) *ast.Node {
	arguments := astkit.Arguments(call)
	for index := 0; index <= position; index++ {
		argument := elementAt(arguments, index)
		if argument == nil || argument.Kind == ast.KindSpreadElement {
			return nil
		}
		if index == position {
			return sharedmisc.UnwrapExpression(argument)
		}
	}
	return nil
}

func isInvokedArgument(callback *ast.Node, call *ast.Node) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	method := ""
	if coreresource.IsAccess(callee) {
		method, _ = coresyntaxast.StaticMemberName(callee)
	}
	positions, known := callbackPositions[method]
	if !known {
		positions = []int{0}
	}
	return slices.ContainsFunc(positions, func(position int) bool {
		return fixedArgumentAt(call, position) == callback
	})
}

// The `.then`, `.catch` or `.finally` call a callback is passed to.
// Returns nil where the TS returns undefined.
func PromiseStepOf(callback *ast.Node, checker *checker.Checker) *ast.Node {
	call := CallReceivingCallback(callback)
	if call == nil || !isInvokedArgument(callback, call) {
		return nil
	}
	if isBuiltInMethodCall(call, promiseStepMethods, promiseOwner, checker) {
		return call
	}
	return nil
}

// The promise a callback runs after on success. A rejection handler, or `finally`, may run before that work has.
// Returns nil where the TS returns undefined.
func FulfilledReceiverOf(callback *ast.Node, checker *checker.Checker) *ast.Node {
	step := PromiseStepOf(callback, checker)
	if step == nil {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(step.Expression())
	if !coreresource.IsAccess(callee) {
		return nil
	}
	method, _ := coresyntaxast.StaticMemberName(callee)
	if method != "then" || fixedArgumentAt(step, 0) != callback {
		return nil
	}
	return sharedmisc.UnwrapExpression(callee.Expression())
}

// The promise whose rejection invokes this handler.
// Returns nil where the TS returns undefined.
func RejectedReceiverOf(callback *ast.Node, checker *checker.Checker) *ast.Node {
	step := PromiseStepOf(callback, checker)
	if step == nil {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(step.Expression())
	if !coreresource.IsAccess(callee) {
		return nil
	}
	method, _ := coresyntaxast.StaticMemberName(callee)
	var handler *ast.Node
	switch method {
	case "catch":
		handler = fixedArgumentAt(step, 0)
	case "then":
		handler = fixedArgumentAt(step, 1)
	}
	if handler != callback {
		return nil
	}
	return sharedmisc.UnwrapExpression(callee.Expression())
}

// Array methods that run their callback only for elements of the array they are called on.
var elementCallbackMethods = map[string]bool{
	"every":         true,
	"filter":        true,
	"find":          true,
	"findIndex":     true,
	"findLast":      true,
	"findLastIndex": true,
	"flatMap":       true,
	"forEach":       true,
	"map":           true,
	"reduce":        true,
	"reduceRight":   true,
	"some":          true,
	"sort":          true,
	"toSorted":      true,
}

var replacementMethods = map[string]bool{"replace": true, "replaceAll": true}
var stringOwner = jsre.MustCompile(`^String$`, "")

// A literal search that its literal string does not contain has no match to call a replacement for.
func searchCannotMatch(call *ast.Node, receiver *ast.Node, checker *checker.Checker) bool {
	search := sharedmisc.UnwrapExpression(astkit.Argument(call, 0))
	if !ast.IsStringLiteralLike(receiver) || search == nil || !ast.IsStringLiteralLike(search) {
		return false
	}
	if strings.Contains(receiver.Text(), search.Text()) {
		return false
	}
	return isBuiltInMethodCall(call, replacementMethods, stringOwner, checker)
}

// A callback of a method called on a literal `[]` has no element to run for. Any other list may have one. A string
// replacement runs only for a match.
func IsNeverCalled(callback *ast.Node, checker *checker.Checker) bool {
	fulfilled := FulfilledReceiverOf(callback, checker)
	if fulfilled != nil && fulfilled.Kind == ast.KindCallExpression && IsPromiseConstructorCall(fulfilled, promiseRejectMethods, checker) {
		return true
	}
	call := CallReceivingCallback(callback)
	if call == nil || !isInvokedArgument(callback, call) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !coreresource.IsAccess(callee) {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if receiver.Kind != ast.KindArrayLiteralExpression {
		return searchCannotMatch(call, receiver, checker)
	}
	if len(receiver.Elements()) > 0 {
		return false
	}
	return isBuiltInMethodCall(call, elementCallbackMethods, synchronousCallbackOwner, checker)
}

// Returns nil where the TS returns undefined.
func literalForEachReceiver(call *ast.Node, checker *checker.Checker) *ast.Node {
	if call.Flags&ast.NodeFlagsOptionalChain != 0 {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !coreresource.IsAccess(callee) || callee.Flags&ast.NodeFlagsOptionalChain != 0 {
		return nil
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if receiver.Kind == ast.KindArrayLiteralExpression && isBuiltInMethodCall(call, arrayForEachMethods, synchronousCallbackOwner, checker) {
		return receiver
	}
	return nil
}

func isPresentElement(element *ast.Node) bool {
	return element.Kind != ast.KindOmittedExpression && element.Kind != ast.KindSpreadElement
}

// A built-in forEach over a literal containing an element calls its first argument before returning normally.
func IsCertainSynchronousCallback(callback *ast.Node, checker *checker.Checker) bool {
	call := CallReceivingCallback(callback)
	if call == nil || !isInvokedArgument(callback, call) {
		return false
	}
	receiver := literalForEachReceiver(call, checker)
	return receiver != nil && slices.ContainsFunc(receiver.Elements(), isPresentElement)
}

// Once the only callback returns, this forEach has no more elements to read or callbacks to invoke.
func FinishesAfterSingleForEachCallback(node *ast.Node, checker *checker.Checker) bool {
	if node.Kind != ast.KindCallExpression {
		return false
	}
	callback := sharedmisc.UnwrapExpression(astkit.Argument(node, 0))
	if callback == nil || !isFunctionExpressionLike(callback) {
		return false
	}
	receiver := literalForEachReceiver(node, checker)
	return receiver != nil &&
		len(receiver.Elements()) == 1 &&
		isPresentElement(receiver.Elements()[0]) &&
		!isGenerator(callback) &&
		!IsAsync(callback)
}

// A promise reaction or an `async` function may not have run when the code written after it does.
func MayRunAfterSiblings(callback *ast.Node, checker *checker.Checker) bool {
	return IsAsync(callback) || PromiseStepOf(callback, checker) != nil
}

func suspends(node *ast.Node) bool {
	if node.Kind == ast.KindAwaitExpression {
		return true
	}
	return !ast.IsFunctionLike(node) && tsx.ForEachChildUntil(node, suspends)
}

// The leading expression, variable and `return` statements that run before anything can suspend. A branch, loop, block
// or `throw` ends this prefix instead of being interpreted.
func plainPrefix(body *ast.Node) []*ast.Node {
	prefix := []*ast.Node{}
	for _, statement := range statementsOf(body) {
		isPlain := statement.Kind == ast.KindExpressionStatement || statement.Kind == ast.KindVariableStatement || statement.Kind == ast.KindReturnStatement
		if !isPlain || suspends(statement) {
			break
		}
		prefix = append(prefix, statement)
		if statement.Kind == ast.KindReturnStatement {
			break
		}
	}
	return prefix
}

// The end of what an `async` function surely runs before its caller continues: a concise body, or its plain prefix.
// A promise reaction runs nothing before its caller continues.
// Returns nil where the TS returns undefined.
func SynchronousPrefixEnd(callback *ast.Node, checker *checker.Checker) *ast.Node {
	if !isFunctionExpressionLike(callback) {
		return nil
	}
	if !IsAsync(callback) || PromiseStepOf(callback, checker) != nil {
		return nil
	}
	body := tsx.Unreparse(callback.Body())
	if body.Kind != ast.KindBlock {
		if suspends(body) {
			return nil
		}
		return body
	}
	return lastNode(plainPrefix(body))
}

// What an expression surely reaches, in order, before it first waits: the operands of a comma, up to and including
// what the first `await` waits for.
func evaluatedBeforeWaiting(expression *ast.Node) []*ast.Node {
	operation := sharedmisc.UnwrapExpression(expression)
	if operation.Kind == ast.KindBinaryExpression && operation.AsBinaryExpression().OperatorToken.Kind == ast.KindCommaToken {
		left := evaluatedBeforeWaiting(operation.AsBinaryExpression().Left)
		if suspends(tsx.Unreparse(operation.AsBinaryExpression().Left)) {
			return left
		}
		return append(left, evaluatedBeforeWaiting(operation.AsBinaryExpression().Right)...)
	}
	if operation.Kind == ast.KindAwaitExpression {
		return evaluatedBeforeWaiting(operation.Expression())
	}
	if suspends(operation) {
		return []*ast.Node{}
	}
	return []*ast.Node{operation}
}

// The plain prefix, and the statement after it, which runs up to its first suspension.
func statementsUntilWaiting(body *ast.Node) []*ast.Node {
	prefix := plainPrefix(body)
	next := elementAt(statementsOf(body), len(prefix))
	returned := slices.ContainsFunc(prefix, func(statement *ast.Node) bool { return statement.Kind == ast.KindReturnStatement })
	if next != nil && !returned && suspends(next) {
		return append(prefix, next)
	}
	return prefix
}

// Keep initializer operands up to the first wait or binding pattern.
func declarationPrefix(declarations []*ast.Node) []*ast.Node {
	boundary := slices.IndexFunc(declarations, func(declaration *ast.Node) bool {
		return declaration.Name().Kind != ast.KindIdentifier || suspends(declaration)
	})
	if boundary < 0 {
		return slices.Clone(declarations)
	}
	declaration := declarations[boundary]
	initializer, name := declaration.Initializer(), declaration.Name()
	prefix := slices.Clone(declarations[:boundary])
	if initializer != nil {
		prefix = append(prefix, evaluatedBeforeWaiting(initializer)...)
	}
	// The pattern remains a barrier to later declarations and statements.
	if name.Kind != ast.KindIdentifier {
		prefix = append(prefix, declaration)
	}
	return prefix
}

// The expressions and declarations an inline callback evaluates, in order, for as long as none of them throws.
func leadingEvaluations(argument *ast.Node) []*ast.Node {
	var callback *ast.Node
	if argument != nil {
		callback = sharedmisc.UnwrapExpression(argument)
	}
	if callback == nil || !isFunctionExpressionLike(callback) {
		return []*ast.Node{}
	}
	if isGenerator(callback) {
		return []*ast.Node{}
	}
	// A default or pattern parameter runs before the body, where it can write or throw.
	if slices.ContainsFunc(tsx.Parameters(callback), func(parameter *ast.Node) bool {
		return parameter.Initializer() != nil || parameter.Name().Kind != ast.KindIdentifier
	}) {
		return []*ast.Node{}
	}
	body := tsx.Unreparse(callback.Body())
	if body.Kind != ast.KindBlock {
		return evaluatedBeforeWaiting(body)
	}
	evaluations := []*ast.Node{}
	for _, statement := range statementsUntilWaiting(body) {
		if statement.Kind == ast.KindVariableStatement {
			evaluations = append(evaluations, declarationPrefix(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes)...)
			continue
		}
		if statement.Kind != ast.KindExpressionStatement && statement.Kind != ast.KindReturnStatement {
			continue
		}
		if expression := statement.Expression(); expression != nil {
			evaluations = append(evaluations, evaluatedBeforeWaiting(expression)...)
		}
	}
	return evaluations
}

func isEmptyResolve(promise *ast.Node, checker *checker.Checker) bool {
	if promise.Kind != ast.KindCallExpression || len(astkit.Arguments(promise)) > 0 {
		return false
	}
	return IsPromiseConstructorCall(promise, promiseResolveMethods, checker)
}

// The promise a `.then`, `.catch` or `.finally` call is chained on, and what it surely evaluates before it settles:
// a `finally` callback, or a `then` callback straight after `Promise.resolve()`. Any other callback may be skipped.
// Returns nil where the TS returns undefined.
func PromiseStepSettlement(promise *ast.Node, checker *checker.Checker) *PromiseStepSettlementResult {
	if promise.Kind != ast.KindCallExpression || !isBuiltInMethodCall(promise, promiseStepMethods, promiseOwner, checker) {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(promise.Expression())
	if !coreresource.IsAccess(callee) {
		return nil
	}
	method, _ := coresyntaxast.StaticMemberName(callee)
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	alwaysRuns := method == "finally" || (method == "then" && isEmptyResolve(receiver, checker))
	evaluated := []*ast.Node{}
	if alwaysRuns {
		evaluated = leadingEvaluations(astkit.Argument(promise, 0))
	}
	return &PromiseStepSettlementResult{Receiver: receiver, Evaluated: evaluated}
}

// The promise a `.then`, `.catch` or `.finally` callback is chained on.
// Returns nil where the TS returns undefined.
func ChainedReceiverOf(callback *ast.Node, checker *checker.Checker) *ast.Node {
	step := PromiseStepOf(callback, checker)
	if step == nil {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(step.Expression())
	if !coreresource.IsAccess(callee) {
		return nil
	}
	return sharedmisc.UnwrapExpression(callee.Expression())
}

// Whether `node` is what a member is read from, as in `load().then`.
func IsMemberReceiver(node *ast.Node) bool {
	value := OutermostWrapper(node)
	parent := parentOf(value)
	return parent != nil && coreresource.IsAccess(parent) && expressionOf(parent) == value
}

// `node` together with the parentheses and type syntax around it.
func OutermostWrapper(node *ast.Node) *ast.Node {
	current := node
	for {
		parent := parentOf(current)
		if parent == nil || sharedmisc.UnwrapExpression(parent) != node {
			return current
		}
		current = parent
	}
}

// The function whose result is `value`, either as a concise arrow body or through `return`.
// Returns nil where the TS returns undefined.
func functionReturning(value *ast.Node) *ast.Node {
	parent := parentOf(value)
	if parent.Kind == ast.KindArrowFunction {
		if tsx.Unreparse(parent.Body()) == value {
			return parent
		}
		return nil
	}
	if parent.Kind == ast.KindReturnStatement {
		return tsx.FindAncestor(parent, ast.IsFunctionLike)
	}
	return nil
}

// Returns nil where the TS returns undefined.
func StatementAwait(statement *ast.Node) *ast.Node {
	switch statement.Kind {
	case ast.KindVariableStatement:
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 0 {
			return nil
		}
		return sharedmisc.UnwrapExpression(declarations[0].Initializer())
	case ast.KindExpressionStatement, ast.KindReturnStatement:
		return sharedmisc.UnwrapExpression(statement.Expression())
	}
	return nil
}

// `const tasks = ...; await Promise.all(tasks);`. Only the very next statement is accepted, so no other statement runs
// between creating the promises and waiting for them.
func isAwaitedByNextStatement(declaration *ast.Node, checker *checker.Checker) bool {
	if declaration.Kind != ast.KindVariableDeclaration || declaration.Name().Kind != ast.KindIdentifier {
		return false
	}
	list := declaration.Parent
	if list.Kind != ast.KindVariableDeclarationList || list.Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return false
	}
	// A later declarator of the same statement would run before the wait.
	if lastNode(list.AsVariableDeclarationList().Declarations.Nodes) != declaration {
		return false
	}
	statement := list.Parent
	block := statement.Parent
	if statement.Kind != ast.KindVariableStatement || block.Kind != ast.KindBlock {
		return false
	}
	statements := statementsOf(block)
	next := elementAt(statements, indexOf(statements, statement)+1)
	if next == nil {
		return false
	}
	awaited := StatementAwait(next)
	if awaited == nil || awaited.Kind != ast.KindAwaitExpression {
		return false
	}
	aggregation := sharedmisc.UnwrapExpression(awaited.Expression())
	if aggregation.Kind != ast.KindCallExpression || !IsPromiseAggregation(aggregation, checker) {
		return false
	}
	argument := sharedmisc.UnwrapExpression(astkit.Argument(aggregation, 0))
	if argument == nil || argument.Kind != ast.KindIdentifier {
		return false
	}
	symbol := checker.GetSymbolAtLocation(argument)
	return symbol != nil && symbol == checker.GetSymbolAtLocation(declaration.Name())
}

// Whether the code reaches an `await` that cannot finish before this list of promises has.
// The TS wraps it in cachedPerNode: every callback in a promise chain or list asks about the same ancestors, so each
// node is classified once.
func isAwaitedList(list *ast.Node, checker *checker.Checker) bool {
	answers := completionStateOf(checker).awaitedLists
	if answer, known := answers[list]; known {
		return answer
	}
	answer := classifyAwaitedList(list, checker)
	answers[list] = answer
	return answer
}

func classifyAwaitedList(list *ast.Node, checker *checker.Checker) bool {
	value := OutermostWrapper(list)
	parent := parentOf(value)
	if parent.Kind == ast.KindVariableDeclaration && tsx.Unreparse(parent.Initializer()) == value {
		return isAwaitedByNextStatement(parent, checker)
	}
	if parent.Kind == ast.KindSpreadElement {
		return isKind(parentOf(parent), ast.KindArrayLiteralExpression) && isAwaitedList(parentOf(parent), checker)
	}
	if parent.Kind != ast.KindCallExpression || astkit.Argument(parent, 0) != value {
		return false
	}
	return IsPromiseAggregation(parent, checker) && isAwaitedPromise(parent, checker)
}

// Whether the code waits for this promise: directly, through `.then`, or as one of an awaited `Promise.all`. A promise
// handed to any other function may be ignored by it.
func isAwaitedPromise(promise *ast.Node, checker *checker.Checker) bool {
	answers := completionStateOf(checker).awaitedPromises
	if answer, known := answers[promise]; known {
		return answer
	}
	answer := classifyAwaitedPromise(promise, checker)
	answers[promise] = answer
	return answer
}

func classifyAwaitedPromise(promise *ast.Node, checker *checker.Checker) bool {
	value := OutermostWrapper(promise)
	parent := parentOf(value)
	if parent.Kind == ast.KindAwaitExpression {
		return true
	}
	if parent.Kind == ast.KindArrayLiteralExpression {
		return isAwaitedList(parent, checker)
	}
	if coreresource.IsAccess(parent) && expressionOf(parent) == value {
		method := OutermostWrapper(parent)
		step := parentOf(method)
		if !isKind(step, ast.KindCallExpression) || expressionOf(step) != method {
			return false
		}
		return isBuiltInMethodCall(step, promiseStepMethods, promiseOwner, checker) && isAwaitedPromise(step, checker)
	}
	// `ids.map((id) => load(id).then(...))` puts the promise in the mapped list, and `.then(() => load())` waits for the
	// promise its callback returns.
	callback := functionReturning(value)
	// A generator's `return` ends its iterator; the call it was passed to never receives the value.
	if callback == nil || isGenerator(callback) {
		return false
	}
	call := CallReceivingCallback(callback)
	if call == nil || !isInvokedArgument(callback, call) {
		return false
	}
	if isBuiltInMethodCall(call, promiseStepMethods, promiseOwner, checker) {
		return isAwaitedPromise(call, checker)
	}
	return isAwaitedMapping(call, checker)
}

func isAwaitedMapping(call *ast.Node, checker *checker.Checker) bool {
	return isBuiltInMethodCall(call, listMappingMethods, synchronousCallbackOwner, checker) && isAwaitedList(call, checker)
}

// `await (async () => {})()` finishes the function before the caller continues.
func IsAwaitedAsyncInvocation(node *ast.Node, checker *checker.Checker) bool {
	if !IsAsync(node) || isGenerator(node) {
		return false
	}
	invocation := coresyntaxast.ImmediateInvocation(node)
	return invocation != nil && invocation.Kind == ast.KindCallExpression && isAwaitedPromise(invocation, checker)
}

// `const [pending, startTransition] = useTransition()` runs its callback at once, like the `react` export.
func isTransitionStarter(callee *ast.Node, checker *checker.Checker) bool {
	if callee.Kind != ast.KindIdentifier {
		return false
	}
	element := firstDeclaration(checker.GetSymbolAtLocation(callee))
	if element == nil || element.Kind != ast.KindBindingElement || !isKind(element.Parent, ast.KindArrayBindingPattern) {
		return false
	}
	declaration := element.Parent.Parent
	if elementAt(element.Parent.AsBindingPattern().Elements.Nodes, 1) != element || declaration.Kind != ast.KindVariableDeclaration {
		return false
	}
	if declaration.Parent.Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return false
	}
	var initializer *ast.Node
	if declaration.Initializer() != nil {
		initializer = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	if initializer == nil || initializer.Kind != ast.KindCallExpression {
		return false
	}
	name, ok := collections.ImportedName(expressionOf(initializer), checker, collections.REACT_MODULES)
	return ok && name == "useTransition"
}

// Whether the callback has finished when the caller continues. Only built-in and React functions are known to do that:
// a local `startTransition` or a stream's own `map` may keep the callback for later.
func FinishesBeforeCallerContinues(callback *ast.Node, checker *checker.Checker) bool {
	call := CallReceivingCallback(callback)
	// Calling a generator runs none of its body.
	if call == nil || isGenerator(callback) || !isInvokedArgument(callback, call) {
		return false
	}
	if isBuiltInMethodCall(call, promiseStepMethods, promiseOwner, checker) {
		return isAwaitedPromise(call, checker)
	}
	// An async callback returns at its first `await`; only waiting for the mapped promises finishes it.
	if IsAsync(callback) {
		return isAwaitedMapping(call, checker)
	}
	if isBuiltInMethodCall(call, synchronousCallbackMethods, synchronousCallbackOwner, checker) {
		return true
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if coreresource.IsAccess(callee) {
		if method, _ := coresyntaxast.StaticMemberName(callee); method == "groupBy" && IsBuiltInMember(callee, groupingOwner, checker, true) {
			return true
		}
	}
	if isTransitionStarter(callee, checker) {
		return true
	}
	return slices.ContainsFunc(synchronousCallbackExports, func(entry struct {
		name    string
		modules []string
	}) bool {
		name, ok := collections.ImportedName(callee, checker, entry.modules)
		return ok && name == entry.name
	})
}
