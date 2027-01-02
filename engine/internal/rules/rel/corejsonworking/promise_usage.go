package corejsonworking

import (
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// nativeArrayPredicateMember returns the receiver and method name, or nil where the TS returns undefined.
type arrayPredicateMember struct {
	receiver *ast.Node
	name     string
}

func nativeArrayPredicateMember(call *ast.Node, typeChecker *checker.Checker) *arrayPredicateMember {
	member := expressionOf(call)
	if !ast.IsPropertyAccessExpression(member) && !ast.IsElementAccessExpression(member) {
		return nil
	}
	name, hasName := coresyntaxast.StaticMemberName(member)
	if !hasName || name == "" || !predicates[name] {
		return nil
	}
	// Reject custom receivers before resolving the call. They can borrow an
	// array signature through an indexed access type.
	receiver := typeChecker.GetTypeAtLocation(expressionOf(member))
	types := []*checker.Type{receiver}
	if receiver.IsUnion() {
		types = receiver.Types()
	}
	if len(types) == 0 {
		return nil
	}
	for _, candidate := range types {
		if !typeChecker.IsArrayType(candidate) && !checker.IsTupleType(candidate) {
			return nil
		}
	}
	if !collections.IsStandardArrayCall(call, typeChecker) {
		return nil
	}
	return &arrayPredicateMember{receiver: expressionOf(member), name: name}
}

func declaredAsync(predicate *ast.Node, typeChecker *checker.Checker) bool {
	if isAsyncFunction(predicate) {
		return true
	}
	if !ast.IsIdentifier(predicate) {
		return false
	}
	initializer := sharedmisc.ConstInitializer(predicate, typeChecker)
	if initializer != nil {
		return isAsyncFunction(initializer)
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(predicate); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration != nil && ast.IsFunctionDeclaration(declaration) && isAsyncFunction(declaration)
}

// This cheap check runs before resolving array signatures in proof-only scans.
// The native method and any writes to it are checked by asyncArrayPredicate.
func directAsyncFilter(call *ast.Node, typeChecker *checker.Checker) bool {
	if name, _ := coresyntaxast.StaticMemberName(expressionOf(call)); name != "filter" {
		return false
	}
	switch tsx.Parent(sharedmisc.OutermostExpression(call)).Kind {
	case ast.KindReturnStatement, ast.KindVariableDeclaration, ast.KindPropertyAssignment,
		ast.KindArrowFunction, ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
	default:
		return false
	}
	predicate := unwrapped(argumentAt(call, 0))
	if predicate == nil {
		return false
	}
	if ast.IsIdentifier(predicate) {
		predicate = sharedmisc.ConstInitializer(predicate, typeChecker)
		if predicate == nil || ast.GetSourceFileOfNode(predicate) != ast.GetSourceFileOfNode(call) {
			return false
		}
	}
	return isAsyncFunction(predicate)
}

// An array type alone can hide a proxy or an overridden subclass method.
// A fresh result with no other uses cannot have its own filter replaced.
func freshFilterReceiver(call *ast.Node, typeChecker *checker.Checker, writes *sourceWrites) bool {
	if writes.arrayFilterPatched {
		return false
	}
	receiver := expressionOf(expressionOf(call))
	source := sharedmisc.SingleUseConstValue(receiver, typeChecker, nil)
	if source == nil {
		return false
	}
	if ast.IsArrayLiteralExpression(source) {
		return true
	}
	if !ast.IsAwaitExpression(source) || writes.globalPromiseProperty || writes.promiseAllPatched {
		return false
	}
	all := unwrapped(expressionOf(source))
	if !ast.IsCallExpression(all) {
		return false
	}
	callee := unwrapped(expressionOf(all))
	name, _ := coresyntaxast.StaticMemberName(callee)
	return name == "all" && coresyntaxast.IsUnshadowedGlobal(unwrapped(expressionOf(callee)), "Promise", typeChecker)
}

// asyncArrayPredicate returns nil where the TS returns undefined.
func asyncArrayPredicate(call *ast.Node, typeChecker *checker.Checker, getWrites getSourceWrites, strictNullChecks bool) *ast.Node {
	predicate := unwrapped(argumentAt(call, 0))
	if predicate == nil || ast.IsSpreadElement(predicate) {
		return nil
	}
	// Without strictNullChecks an optional `Promise<T> | undefined` field reads as `Promise<T>`, so
	// only an async function proves that every call returns a promise.
	if !strictNullChecks && !declaredAsync(predicate, typeChecker) {
		return nil
	}
	member := nativeArrayPredicateMember(call, typeChecker)
	if member == nil {
		return nil
	}
	signatures := typeChecker.GetCallSignatures(typeChecker.GetTypeAtLocation(predicate))
	if len(signatures) == 0 {
		return nil
	}
	for _, signature := range signatures {
		result := typeChecker.GetReturnTypeOfSignature(signature)
		if coresyntaxast.IsThenableType(result, typeChecker) {
			continue
		}
		// A contextual callback type can discard an async function's return type.
		// Only a direct const initializer establishes the runtime result here.
		const erased = checker.TypeFlagsVoid | checker.TypeFlagsUnknown | checker.TypeFlagsAny
		if len(signatures) != 1 || result.Flags()&erased == 0 || !ast.IsIdentifier(predicate) {
			return nil
		}
		initializer := sharedmisc.ConstInitializer(predicate, typeChecker)
		if initializer == nil || !isAsyncFunction(initializer) {
			return nil
		}
	}
	writes := getWrites(ast.GetSourceFileOfNode(call)).arrayMembers
	var key *arrayMemberKey
	if len(writes) > 0 {
		key = arrayMemberIdentity(member.receiver, member.name, typeChecker)
	}
	if key == nil || !writes[key.receiver][key.path] {
		return predicate
	}
	return nil
}

func isAsyncFunction(node *ast.Node) bool {
	if !ast.IsArrowFunction(node) && !ast.IsFunctionDeclaration(node) && !ast.IsFunctionExpression(node) {
		return false
	}
	// Calling an async generator returns an iterator rather than the promise this rule diagnoses.
	hasAsterisk := (ast.IsFunctionDeclaration(node) && node.AsFunctionDeclaration().AsteriskToken != nil) ||
		(ast.IsFunctionExpression(node) && node.AsFunctionExpression().AsteriskToken != nil)
	return !hasAsterisk && ast.GetCombinedModifierFlags(node)&ast.ModifierFlagsAsync != 0
}

// An executor is an ArrowFunction, FunctionDeclaration or FunctionExpression node.
func asyncExecutor(executor *ast.Node, typeChecker *checker.Checker, getWrites getSourceWrites) *ast.Node {
	definition := executor
	if ast.IsIdentifier(executor) {
		initializer := sharedmisc.ConstInitializer(executor, typeChecker)
		if initializer != nil {
			definition = initializer
		} else {
			binding := typeChecker.GetSymbolAtLocation(executor)
			var declaration *ast.Node
			if binding != nil {
				declaration = binding.ValueDeclaration
			}
			if binding == nil ||
				declaration == nil ||
				!ast.IsFunctionDeclaration(declaration) ||
				declaration.Body() == nil ||
				!isAsyncFunction(declaration) {
				return nil
			}
			if getWrites(ast.GetSourceFileOfNode(declaration)).bindings[binding] {
				return nil
			}
			return declaration
		}
	}
	if (ast.IsArrowFunction(definition) || ast.IsFunctionExpression(definition)) && isAsyncFunction(definition) {
		return definition
	}
	return nil
}

func containsAwait(node *ast.Node) bool {
	pending := []*ast.Node{node}
	for len(pending) > 0 {
		child := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsAwaitExpression(child) || (ast.IsForOfStatement(child) && child.AsForInOrOfStatement().AwaitModifier != nil) {
			return true
		}
		if !ast.IsFunctionLike(child) {
			tsx.ForEachChild(child, func(nested *ast.Node) {
				pending = append(pending, nested)
			})
		}
	}
	return false
}

func isCallTo(expression *ast.Node, binding *ast.Symbol, typeChecker *checker.Checker) bool {
	call := unwrapped(expression)
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := unwrapped(call.Expression())
	return ast.IsIdentifier(callee) && typeChecker.GetSymbolAtLocation(callee) == binding
}

func settlementCall(statement *ast.Node, scan *failureScan) *ast.Node {
	call := unwrapped(immediateExpression(statement))
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	// Reject accepts any reason. Resolve can adopt a still-pending promise, so require a known fallback.
	if (scan.reject != nil && isCallTo(call, scan.reject, scan.checker)) || definitelySettles(call, scan) {
		return call
	}
	return nil
}

// Every path must settle the caller first. Branch conditions and arguments can still fail before settlement.
func settlesFirst(statements []*ast.Node, scan *failureScan) ([]*ast.Node, bool) {
	pending := [][]*ast.Node{statements}
	evaluated := []*ast.Node{}
	for len(pending) > 0 {
		branch := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		settles := false
		for _, statement := range branch {
			call := settlementCall(statement, scan)
			if call != nil {
				evaluated = append(evaluated, tsx.Arguments(call)...)
				settles = true
				break
			}
			if ast.IsBlock(statement) {
				pending = append(pending, tsx.Statements(statement))
				settles = true
				break
			}
			if !ast.IsIfStatement(statement) {
				return nil, false
			}
			evaluated = append(evaluated, statement.Expression())
			pending = append(pending, []*ast.Node{statement.AsIfStatement().ThenStatement})
			if statement.AsIfStatement().ElseStatement != nil {
				pending = append(pending, []*ast.Node{statement.AsIfStatement().ElseStatement})
				settles = true
				break
			}
		}
		if !settles {
			return nil, false
		}
	}
	return evaluated, true
}

func executorParameter(executor *ast.Node, index int, typeChecker *checker.Checker) *ast.Symbol {
	parameters := tsx.Parameters(executor)
	if index >= len(parameters) {
		return nil
	}
	parameter := parameters[index]
	if parameter.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameter.Name()) {
		return nil
	}
	return typeChecker.GetSymbolAtLocation(parameter.Name())
}

type failureScan struct {
	checker      *checker.Checker
	writes       *sourceWrites
	resolve      *ast.Symbol
	reject       *ast.Symbol
	raceFallback bool
}

func returnsThenable(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := unwrapped(expression)
	if ast.IsAwaitExpression(value) {
		return false
	}
	valueType := typeChecker.GetTypeAtLocation(value)
	members := []*checker.Type{valueType}
	if valueType.IsUnion() {
		members = valueType.Types()
	}
	for _, member := range members {
		if coresyntaxast.IsThenableType(member, typeChecker) {
			return true
		}
	}
	return false
}

func failureLocation(node *ast.Node, executor *ast.Node) string {
	for current := node; current != executor && tsx.Parent(current) != nil; current = tsx.Parent(current) {
		parent := tsx.Parent(current)
		if ast.IsTryStatement(parent) && parent.AsTryStatement().FinallyBlock == current {
			return "finally"
		}
	}
	return "pending"
}

type failureEntry struct {
	node           *ast.Node
	catchesFailure bool
	settled        bool
}

// A direct settlement in the executor body runs before any later statement.
// Conditional calls and resolve(thenable) cannot establish that boundary.
func pendingUntil(executor *ast.Node, scan *failureScan) int {
	if body := executor.Body(); body != nil && ast.IsBlock(body) {
		for _, statement := range tsx.Statements(body) {
			if ast.IsExpressionStatement(statement) && definitelySettles(statement.Expression(), scan) {
				return statement.End()
			}
		}
	}
	return executor.End()
}

// The async executor adopts a returned thenable after leaving local try/catch. It can also reject after its catch
// settles the outer promise. Those rejections remain unhandled, even though they cannot strand callers. The result is
// "pending", "settled", "lateThrow", "finally" or "" for undefined.
func classifyEscapingFailure(executor *ast.Node, scan *failureScan, pendingEnd int) string {
	body := executor.Body()
	if body == nil {
		return ""
	}
	if !ast.IsBlock(body) && returnsThenable(body, scan.checker) {
		return "pending"
	}
	pending := []failureEntry{{node: body}}
	afterSettlement := ""
	for len(pending) > 0 {
		entry := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		node, catchesFailure, settled := entry.node, entry.catchesFailure, entry.settled
		if ast.IsFunctionLike(node) {
			continue
		}
		adopts := ast.IsReturnStatement(node) && node.Expression() != nil && returnsThenable(node.Expression(), scan.checker)
		raises := !catchesFailure &&
			(ast.IsThrowStatement(node) ||
				(ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil) ||
				(ast.IsAwaitExpression(node) && !relcore.AwaitsPlainDelay(node, scan.checker)))
		if adopts || raises {
			if !settled && node.Pos() < pendingEnd {
				return failureLocation(node, executor)
			}
			// An explicit throw rejects the ignored promise even when callers
			// already have their result. Keep it visible without claiming a hang.
			if ast.IsThrowStatement(node) && !settled {
				afterSettlement = "lateThrow"
			} else if afterSettlement == "" {
				afterSettlement = "settled"
			}
		}
		var evaluated []*ast.Node
		evaluatedKnown := false
		isTry := ast.IsTryStatement(node)
		var catchClause *ast.Node
		if isTry {
			catchClause = node.AsTryStatement().CatchClause
			evaluated, evaluatedKnown = catchSettlesFirst(node, scan)
		}
		if !isTry || catchClause == nil || (!evaluatedKnown && !settlesAfterRecovery(node, scan)) {
			tsx.ForEachChild(node, func(child *ast.Node) {
				pending = append(pending, failureEntry{node: child, catchesFailure: catchesFailure, settled: settled})
			})
			continue
		}
		pending = append(pending, failureEntry{node: node.AsTryStatement().TryBlock, catchesFailure: true, settled: settled})
		settles := evaluatedKnown
		for _, expression := range evaluated {
			if !relcore.EvaluatesSafely(expression, scan.checker) {
				settles = false
				break
			}
		}
		pending = append(pending, failureEntry{node: catchClause.AsCatchClause().Block, catchesFailure: catchesFailure, settled: settled || settles})
		// On a successful try path a finally can still fail before a subsequent resolve.
		if node.AsTryStatement().FinallyBlock != nil {
			pending = append(pending, failureEntry{node: node.AsTryStatement().FinallyBlock, catchesFailure: catchesFailure, settled: settled})
		}
	}
	return afterSettlement
}

// A straight-line catch can record a fallback and share the success path's settlement.
// Recovery still runs before settlement, so inspect its awaits and keep synchronous failures contextual.
func settlesAfterRecovery(statement *ast.Node, scan *failureScan) bool {
	guard := statement.AsTryStatement()
	handler := guard.CatchClause.AsCatchClause()
	block := tsx.Parent(statement)
	if guard.FinallyBlock != nil || !ast.IsBlock(block) ||
		(handler.VariableDeclaration != nil && !ast.IsIdentifier(handler.VariableDeclaration.Name())) {
		return false
	}
	for _, step := range tsx.Statements(handler.Block) {
		if !ast.IsExpressionStatement(step) && !ast.IsVariableStatement(step) {
			return false
		}
	}
	statements := tsx.Statements(block)
	for _, step := range statements[slices.Index(statements, statement)+1:] {
		value := immediateExpression(step)
		if value == nil {
			return false
		}
		if (scan.resolve != nil && isCallTo(value, scan.resolve, scan.checker)) ||
			(scan.reject != nil && isCallTo(value, scan.reject, scan.checker)) {
			return true
		}
		if ast.IsReturnStatement(step) {
			return false
		}
	}
	return false
}

// An await before the catch settles the outer promise can fail first.
func catchSettlesFirst(tryStatement *ast.Node, scan *failureScan) ([]*ast.Node, bool) {
	catchClause := tryStatement.AsTryStatement().CatchClause
	if catchClause == nil || (scan.reject == nil && scan.resolve == nil) {
		return nil, false
	}
	if declaration := catchClause.AsCatchClause().VariableDeclaration; declaration != nil && !ast.IsIdentifier(declaration.Name()) {
		return nil, false
	}
	evaluated, known := settlesFirst(tsx.Statements(catchClause.AsCatchClause().Block), scan)
	if !known {
		return nil, false
	}
	for _, expression := range evaluated {
		if containsAwait(expression) {
			return nil, false
		}
	}
	return evaluated, true
}

func newFailureScan(executor *ast.Node, typeChecker *checker.Checker, writes *sourceWrites) *failureScan {
	originalParameter := func(index int) *ast.Symbol {
		binding := executorParameter(executor, index, typeChecker)
		if binding != nil && !writes.bindings[binding] {
			return binding
		}
		return nil
	}
	return &failureScan{
		checker: typeChecker,
		writes:  writes,
		resolve: originalParameter(0),
		reject:  originalParameter(1),
	}
}

func settlesSafely(expression *ast.Node, scan *failureScan) bool {
	call := unwrapped(expression)
	if !ast.IsCallExpression(call) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if !relcore.EvaluatesSafely(argument, scan.checker) {
			return false
		}
	}
	for _, binding := range []*ast.Symbol{scan.resolve, scan.reject} {
		if binding != nil && isCallTo(call, binding, scan.checker) {
			return true
		}
	}
	return false
}

// Proves a statement cannot raise anything the outer promise would miss: it only settles with values that cannot
// throw, sits in a try whose catch settles first, or nests such statements under safe conditions.
func forwardsEveryFailure(body *ast.Node, scan *failureScan) bool {
	pending := []*ast.Node{body}
	safe := func(expression *ast.Node) bool { return relcore.EvaluatesSafely(expression, scan.checker) }
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsEmptyStatement(node) {
			continue
		}
		if ast.IsBlock(node) {
			pending = append(pending, tsx.Statements(node)...)
		} else if ast.IsExpressionStatement(node) || ast.IsReturnStatement(node) {
			if node.Expression() != nil && !settlesSafely(node.Expression(), scan) {
				return false
			}
		} else if ast.IsIfStatement(node) {
			if !safe(node.Expression()) {
				return false
			}
			pending = append(pending, node.AsIfStatement().ThenStatement)
			if node.AsIfStatement().ElseStatement != nil {
				pending = append(pending, node.AsIfStatement().ElseStatement)
			}
		} else if ast.IsTryStatement(node) {
			evaluated, known := catchSettlesFirst(node, scan)
			if !known {
				return false
			}
			if slices.ContainsFunc(evaluated, func(expression *ast.Node) bool { return !safe(expression) }) {
				return false
			}
			if node.AsTryStatement().FinallyBlock != nil {
				pending = append(pending, node.AsTryStatement().FinallyBlock)
			}
		} else {
			return false
		}
	}
	return true
}

func executorParametersAreSafe(executor *ast.Node, typeChecker *checker.Checker) bool {
	const constructorArgumentCount = 2
	// Promise supplies resolve and reject. Destructuring can fail before the body begins, and later defaults do run.
	for index, parameter := range tsx.Parameters(executor) {
		if !ast.IsIdentifier(parameter.Name()) {
			return false
		}
		if index >= constructorArgumentCount && parameter.Initializer() != nil && !relcore.PrimitiveValue(parameter.Initializer(), typeChecker) {
			return false
		}
	}
	return true
}

func executorForwardsEveryFailure(executor *ast.Node, scan *failureScan) bool {
	body := executor.Body()
	if body == nil {
		return true
	}
	if !executorParametersAreSafe(executor, scan.checker) {
		return false
	}
	if ast.IsBlock(body) {
		return forwardsEveryFailure(body, scan)
	}
	return settlesSafely(body, scan)
}

func definitelySettles(expression *ast.Node, scan *failureScan) bool {
	call := unwrapped(expression)
	if call == nil || !ast.IsCallExpression(call) || !settlesSafely(call, scan) {
		return false
	}
	if scan.reject != nil && isCallTo(call, scan.reject, scan.checker) {
		return true
	}
	value := unwrapped(argumentAt(call, 0))
	if value == nil || relcore.PrimitiveValue(value, scan.checker) {
		return true
	}
	if !scan.raceFallback || !typedRacePayload(value, scan.checker) {
		return false
	}
	binding := scan.checker.GetSymbolAtLocation(value)
	return binding != nil && !scan.writes.thenTargets[binding] && !scan.writes.bindings[binding]
}

func timerSettles(expression *ast.Node, scan *failureScan) bool {
	if scan.writes.timerWritten {
		return false
	}
	call := unwrapped(expression)
	if call == nil ||
		!ast.IsCallExpression(call) ||
		len(tsx.Arguments(call)) > 2 ||
		!coresyntaxast.IsUnshadowedGlobal(unwrapped(call.Expression()), "setTimeout", scan.checker) ||
		!relcore.SafeTimerDelay(argumentAt(call, 1), scan.checker) {
		return false
	}
	callback := unwrapped(argumentAt(call, 0))
	// Invoking a generator only creates its iterator. The timer never advances it to resolve or reject.
	if callback == nil ||
		!(ast.IsArrowFunction(callback) || (ast.IsFunctionExpression(callback) && callback.AsFunctionExpression().AsteriskToken == nil)) ||
		len(tsx.Parameters(callback)) > 0 {
		return false
	}
	body := callback.Body()
	if !ast.IsBlock(body) {
		return definitelySettles(body, scan)
	}
	var first *ast.Node
	for _, statement := range tsx.Statements(body) {
		if !ast.IsEmptyStatement(statement) {
			first = statement
			break
		}
	}
	return definitelySettles(immediateExpression(first), scan)
}

func immediateExpression(statement *ast.Node) *ast.Node {
	if statement != nil && (ast.IsExpressionStatement(statement) || ast.IsReturnStatement(statement)) {
		return statement.Expression()
	}
	return nil
}

func timerSurvivesFailure(name *ast.Node, statements []*ast.Node, scan *failureScan) bool {
	binding := scan.checker.GetSymbolAtLocation(name)
	if binding == nil {
		return false
	}
	safeClears := map[*ast.Node]bool{}
	for index, statement := range statements {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		call := unwrapped(statement.Expression())
		if !ast.IsCallExpression(call) ||
			len(tsx.Arguments(call)) != 1 ||
			!coresyntaxast.IsUnshadowedGlobal(unwrapped(call.Expression()), "clearTimeout", scan.checker) {
			continue
		}
		handle := unwrapped(tsx.Arguments(call)[0])
		// A cancellation reached through normal control flow can safely precede its settlement.
		var following *ast.Node
		if index+1 < len(statements) {
			following = statements[index+1]
		}
		if ast.IsIdentifier(handle) && definitelySettles(immediateExpression(following), scan) {
			safeClears[handle] = true
		}
	}
	for _, statement := range statements {
		handleEscapes := false
		relmisc.WalkNodes(statement, func(node *ast.Node) bool {
			if !ast.IsIdentifier(node) || safeClears[node] || scan.checker.GetSymbolAtLocation(node) != binding {
				return false
			}
			handleEscapes = true
			return true
		}, nil)
		if handleEscapes {
			return false
		}
	}
	return true
}

// A declaration whose values cannot throw, so it cannot stop the timer from being armed.
func isInertSetup(statement *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsVariableStatement(statement) || statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsUsing != 0 {
		return false
	}
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if !ast.IsIdentifier(declaration.Name()) {
			return false
		}
		if initializer := declaration.Initializer(); initializer != nil && !relcore.EvaluatesSafely(initializer, typeChecker) {
			return false
		}
	}
	return true
}

// Require the first executable statement after any inert setup to register the fallback. No callback or earlier code can
// fail before it is armed, and a statement on a rejection path cannot cancel it without settling.
func armsSettlingTimer(executor *ast.Node, scan *failureScan) bool {
	body := executor.Body()
	if body == nil || !ast.IsBlock(body) || !executorParametersAreSafe(executor, scan.checker) {
		return false
	}
	statements := []*ast.Node{}
	for _, statement := range tsx.Statements(body) {
		if !ast.IsEmptyStatement(statement) {
			statements = append(statements, statement)
		}
	}
	firstTimerIndex := -1
	for index, statement := range statements {
		if !isInertSetup(statement, scan.checker) {
			firstTimerIndex = index
			break
		}
	}
	if firstTimerIndex < 0 {
		return false
	}
	first, remaining := statements[firstTimerIndex], statements[firstTimerIndex+1:]
	if ast.IsExpressionStatement(first) {
		return timerSettles(first.Expression(), scan)
	}
	if !ast.IsVariableStatement(first) {
		return false
	}
	declarations := first.AsVariableStatement().DeclarationList
	if len(declarations.AsVariableDeclarationList().Declarations.Nodes) != 1 || declarations.Flags&ast.NodeFlagsUsing != 0 {
		return false
	}
	declaration := declarations.AsVariableDeclarationList().Declarations.Nodes[0]
	return ast.IsIdentifier(declaration.Name()) &&
		timerSettles(declaration.Initializer(), scan) &&
		timerSurvivesFailure(declaration.Name(), remaining, scan)
}

type ignoredExecutor struct {
	executor         *ast.Node
	failureInFinally bool
	lateThrow        bool
	contextualReason string
	// pending is the executor whose failure can leave its callers waiting; nil when something else settles them.
	pending    *ast.Node
	pendingEnd int
}

func racesTimeout(node *ast.Node, typeChecker *checker.Checker, writes *sourceWrites) bool {
	if writes.raceWritten {
		return false
	}
	fallback := raceTimeoutExecutor(node, typeChecker)
	if fallback == nil || !executorParametersAreSafe(fallback, typeChecker) {
		return false
	}
	scan := newFailureScan(fallback, typeChecker, writes)
	scan.raceFallback = true
	if ast.IsBlock(fallback.Body()) {
		return armsSettlingTimer(fallback, scan)
	}
	return timerSettles(fallback.Body(), scan)
}

func ignoredAsyncExecutor(node *ast.Node, typeChecker *checker.Checker, getWrites getSourceWrites) *ignoredExecutor {
	executor := unwrapped(astkit.RawArgument(node, 0))
	constructor := unwrapped(node.Expression())
	if executor == nil || !coresyntaxast.IsUnshadowedGlobal(constructor, "Promise", typeChecker) {
		return nil
	}
	resolved := typeChecker.GetResolvedSignature(node)
	if resolved == nil || resolved.Declaration() == nil {
		return nil
	}
	declaration := resolved.Declaration()
	if !(ast.IsInterfaceDeclaration(declaration.Parent) &&
		declaration.Parent.Name().Text() == "PromiseConstructor" &&
		rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration))) {
		return nil
	}
	definition := asyncExecutor(executor, typeChecker, getWrites)
	if definition == nil {
		return nil
	}
	writes := getWrites(ast.GetSourceFileOfNode(node))
	binding := typeChecker.GetSymbolAtLocation(constructor)
	if writes.globalPromiseProperty || (binding != nil && writes.bindings[binding]) {
		return nil
	}
	scan := newFailureScan(definition, typeChecker, getWrites(ast.GetSourceFileOfNode(definition)))
	pendingEnd := pendingUntil(definition, scan)
	failure := classifyEscapingFailure(definition, scan, pendingEnd)
	if failure == "lateThrow" {
		return &ignoredExecutor{executor: executor, lateThrow: true}
	}
	if failure == "settled" {
		return &ignoredExecutor{
			executor:         executor,
			contextualReason: "A failure after callers are settled can still reject the ignored executor promise.",
		}
	}
	if failure == "" {
		if executorForwardsEveryFailure(definition, scan) {
			return nil
		}
		return &ignoredExecutor{
			executor:         executor,
			contextualReason: "The executor has no unforwarded await or throw, so only an unexpected synchronous error would be lost.",
		}
	}
	if racesTimeout(node, typeChecker, writes) {
		return &ignoredExecutor{
			executor:         executor,
			contextualReason: "Only Promise.race consumes this promise. A separate timer provides a fallback unless it adopts a pending thenable. An executor rejection is still unhandled.",
		}
	}
	if !armsSettlingTimer(definition, scan) {
		ignored := &ignoredExecutor{executor: executor, failureInFinally: failure == "finally"}
		if failure == "pending" {
			ignored.pending = definition
			ignored.pendingEnd = pendingEnd
		}
		return ignored
	}
	return &ignoredExecutor{
		executor:         executor,
		contextualReason: "A timer armed before the first await settles the outer promise, so callers cannot stay pending. A failure in the awaited work is still an unhandled rejection.",
	}
}

const (
	asyncExecutorRule       = "async-promise-executor"
	asyncArrayPredicateRule = "async-array-predicate"
)

// strictNullChecks is read from context.StrictNullChecks() by the caller in TS; the parameter is kept for the final
// signature of the TS function.
func CheckPromiseUsage(context *rule.Context, file string, strictNullChecks bool) []*rule.Finding {
	sourceFile := context.File
	typeChecker := context.Checker
	if coreresource.IsVendoredOrGenerated(sourceFile, file) {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	skipPredicates := context.Scan.SkipRules[asyncArrayPredicateRule]
	skipExecutors := context.Scan.SkipRules[asyncExecutorRule]
	filterOnly := context.Scan.ProofOnly(asyncArrayPredicateRule)
	// Escapes can hide identifiers or computed string keys from a raw text check.
	text := sourceFile.Text()
	if (skipPredicates || filterOnly) && !strings.Contains(text, "\\") {
		// Only the filter proof requires an async callback in this same file.
		if filterOnly && (!strings.Contains(text, "filter") || !strings.Contains(text, "async")) {
			skipPredicates = true
		}
		if !strings.Contains(text, "new") || !strings.Contains(text, "Promise") {
			skipExecutors = true
		}
	}
	if skipPredicates && skipExecutors {
		return findings
	}
	getWrites := sourceWriteLookup(typeChecker)
	proofOnly := context.Scan.ProofOnly(asyncExecutorRule)
	// A test fails on a rejection or a timeout, so only shipped code can strand a caller.
	testSource := sync.OnceValue(func() bool {
		return seccore.IsTestSource(context.FS(), context.Scan.CurrentDirectory, context.FileName())
	})
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			if skipPredicates || (filterOnly && !directAsyncFilter(node, typeChecker)) {
				return false
			}
			predicate := asyncArrayPredicate(node, typeChecker, getWrites, strictNullChecks)
			if predicate != nil {
				proven := (filterOnly || directAsyncFilter(node, typeChecker)) &&
					!testSource() && freshFilterReceiver(node, typeChecker, getWrites(sourceFile))
				if filterOnly && !proven {
					return false
				}
				finding := coreresource.FindingAt(
					sourceFile,
					file,
					predicate,
					asyncArrayPredicateRule,
					"This array method tests each result immediately. A promise object is truthy even when it fulfills with false.",
				)
				if proven {
					finding.Set("confidence", "confirmed")
					finding.Set("confidenceReason", evidence.TruthyFilter)
				}
				findings = append(findings, finding)
			}
		} else if !skipExecutors && ast.IsNewExpression(node) {
			ignored := ignoredAsyncExecutor(node, typeChecker, getWrites)
			if ignored == nil {
				return false
			}
			pending := ignored.pending != nil && !testSource()
			awaitsLibrary := pending && awaitsUnguardedLibraryCall(ignored.pending, ignored.pendingEnd, context)
			writesFile := pending && !awaitsLibrary && writesBeforeResolve(ignored.pending, typeChecker)
			proven := awaitsLibrary || writesFile
			if proofOnly && !proven {
				return false
			}
			message := "The Promise constructor ignores the promise returned by its async executor. If that executor rejects without forwarding the error, callers can stay pending."
			if writesFile {
				message = "A synchronous file write can throw before resolve runs. The Promise constructor ignores the async executor's rejection, leaving callers waiting."
			} else if ignored.lateThrow {
				message = "Throwing after settling the outer promise rejects the async executor's ignored promise. Handle the error explicitly or reject before settling."
			} else if ignored.failureInFinally {
				message = "A failure in finally can reject the ignored executor promise. That rejection can go unhandled even if a separate callback settles the outer promise. Handle cleanup failures explicitly."
			}
			finding := coreresource.FindingAt(sourceFile, file, ignored.executor, asyncExecutorRule, message)
			if proven {
				finding.Set("confidence", "confirmed")
				finding.Set("confidenceReason", evidence.StrandedExecutor)
			}
			if ignored.contextualReason != "" {
				finding.Set("contextualReason", ignored.contextualReason)
			}
			findings = append(findings, finding)
		}
		return false
	}, nil)
	return findings
}
