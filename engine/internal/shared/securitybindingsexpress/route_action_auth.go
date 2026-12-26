// server-action-missing-auth for file-routed form actions: Remix / React Router `action` exports and
// SvelteKit `actions` objects that update or delete data without any sign of an auth check.
package securitybindingsexpress

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopstransaction"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxHelperDepth = 16
const maxHelperVisits = 64

// knownArgument is an expression, 'unknown' or undefined. The zero value is undefined.
type knownArgument struct {
	unknown bool
	node    *ast.Node
}

var unknownArgument = knownArgument{unknown: true}

// isUndefined is `actual === undefined`.
func (argument knownArgument) isUndefined() bool {
	return !argument.unknown && argument.node == nil
}

// objectPrototypeOwnProperties are the own property names of Object.prototype (`Object.hasOwn(Object.prototype, key)`).
var objectPrototypeOwnProperties = map[string]bool{
	"constructor": true, "toString": true, "toLocaleString": true, "valueOf": true, "hasOwnProperty": true,
	"isPrototypeOf": true, "propertyIsEnumerable": true, "__proto__": true, "__defineGetter__": true,
	"__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

// closureLoopWalk is the LoopWalk object literal of hasUnguardedWrite.
type closureLoopWalk struct {
	visitNode            func(node *ast.Node) bool
	branchOf             func(node *ast.Node) walkBranch
	intersectCallbacksOf func(callbacks map[*ast.Node]ActionFunction)
	readAuthSeen         func() bool
	writeAuthSeen        func(value bool)
}

func (walk closureLoopWalk) visit(node *ast.Node) bool { return walk.visitNode(node) }

func (walk closureLoopWalk) branch(node *ast.Node) walkBranch { return walk.branchOf(node) }

func (walk closureLoopWalk) intersectCallbacks(callbacks map[*ast.Node]ActionFunction) {
	walk.intersectCallbacksOf(callbacks)
}

func (walk closureLoopWalk) authSeen() bool { return walk.readAuthSeen() }

func (walk closureLoopWalk) setAuthSeen(value bool) { walk.writeAuthSeen(value) }

// copyCallbacks is `new Map(callbacks)`.
func copyCallbacks(callbacks map[*ast.Node]ActionFunction) map[*ast.Node]ActionFunction {
	copied := make(map[*ast.Node]ActionFunction, len(callbacks))
	for key, callback := range callbacks {
		copied[key] = callback
	}
	return copied
}

// providedProperty is what an object literal argument hands to the binding element of a key.
func providedProperty(object *ast.Node, key string) knownArgument {
	property, unknownProperty := coresyntaxast.EffectiveProperty(object, key, nil, 0)
	if property == nil && !unknownProperty && !objectPrototypeOwnProperties[key] {
		return knownArgument{}
	}
	if property == nil {
		return unknownArgument
	}
	if ast.IsPropertyAssignment(property) {
		return knownArgument{node: sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))}
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return knownArgument{node: property.Name()}
	}
	return unknownArgument
}

// bindCallbackArguments records the functions a helper call passes to the helper's parameters.
func bindCallbackArguments(bound map[*ast.Node]ActionFunction, parameters []*ast.Node, arguments []knownArgument, typeChecker *checker.Checker) {
	for index, parameter := range parameters {
		actual := arguments[index]
		if actual.isUndefined() || actual.unknown {
			continue
		}
		callback := ResolveRouteValue(actual.node, typeChecker, false, nil)
		if RouteActionValuesActionFunction(callback) {
			bound[parameter] = callback
		}
	}
}

// localsCaller is what decides whether an argument of a helper call is the request's locals.
type localsCaller struct {
	// locals are the parameters of the calling helper that hold the locals, nil in the action itself.
	locals      localParameters
	action      ActionFunction
	typeChecker *checker.Checker
	noteBudget  func()
}

func (caller localsCaller) trustedParameters(parameters []*ast.Node, arguments []knownArgument) localParameters {
	trusted := localParameters{}
	for index, parameter := range parameters {
		actual := arguments[index]
		if actual.isUndefined() || actual.unknown {
			continue
		}
		if caller.passesLocals(actual.node) {
			trusted[parameter] = true
		}
	}
	return trusted
}

func (caller localsCaller) passesLocals(argument *ast.Node) bool {
	if caller.locals == nil {
		return routeLocalsArgument(argument, caller.action, caller.typeChecker)
	}
	return ast.IsIdentifier(argument) &&
		chainMentionsLocals(argument, caller.typeChecker, caller.locals, caller.action, caller.noteBudget)
}

// mayBePending reports whether an auth call that is not awaited may still be running at the next statement.
func mayBePending(call *ast.Node, signature *ast.Node, typeChecker *checker.Checker) bool {
	for _, entry := range typeCases(typeChecker.GetTypeAtLocation(call)) {
		if entry.Flags()&checker.TypeFlagsUnknown != 0 ||
			(signature != nil && entry.Flags()&checker.TypeFlagsAny != 0) ||
			typeChecker.GetPropertyOfType(entry, "then") != nil {
			return true
		}
	}
	return false
}

// implementedConstructor is the constructor of the class, nil where the first one has no body or there is none.
func implementedConstructor(class *ast.Node) *ast.Node {
	for _, member := range class.Members() {
		if !ast.IsConstructorDeclaration(member) {
			continue
		}
		if member.Body() != nil {
			return member
		}
		return nil
	}
	return nil
}

// isProjectSource is `!file.isDeclarationFile && !/(?:^|[\\/])node_modules[\\/]/.test(file.fileName)` of a node.
func isProjectSource(node *ast.Node) bool {
	file := ast.GetSourceFileOfNode(node)
	return !file.IsDeclarationFile && !nodeModulesPath.Test(file.FileName())
}

// HasUnguardedWriteResult is the { unguarded, budgetExhausted } object of hasUnguardedWrite.
type HasUnguardedWriteResult struct {
	Unguarded       bool
	BudgetExhausted bool
}

// HasUnguardedWrite walks the executed expressions in order. Auth found solely on an optional path must not carry
// forward to unrelated writes. A resolved helper is visited where it is called.
func HasUnguardedWrite(action ActionFunction, typeChecker *checker.Checker) HasUnguardedWriteResult {
	authSeen := false
	unguarded := false
	budgetExhausted := false
	returnedWithoutAuth := false
	active := map[*ast.Node]bool{}
	helperVisits := 0
	var trustedLocals localParameters
	boundCallbacks := map[*ast.Node]ActionFunction{}
	var exceptionalCallbacks map[*ast.Node]ActionFunction
	var invalidatedCallbacks map[*ast.Node]bool
	var visit func(node *ast.Node) bool
	var visitBranch func(node *ast.Node) walkBranch
	var intersectCallbacks func(branch map[*ast.Node]ActionFunction)
	loops := newRouteActionLoops(closureLoopWalk{
		visitNode:            func(node *ast.Node) bool { return visit(node) },
		branchOf:             func(node *ast.Node) walkBranch { return visitBranch(node) },
		intersectCallbacksOf: func(callbacks map[*ast.Node]ActionFunction) { intersectCallbacks(callbacks) },
		readAuthSeen:         func() bool { return authSeen },
		writeAuthSeen:        func(value bool) { authSeen = value },
	})

	noteBudgetExhausted := func() {
		if !authSeen {
			budgetExhausted = true
		}
	}

	argumentAt := func(call *ast.Node, index int) knownArgument {
		if call == nil || index < 0 {
			return unknownArgument
		}
		if call.ArgumentList() == nil {
			if ast.IsNewExpression(call) {
				return knownArgument{}
			}
			return unknownArgument
		}
		arguments := tsx.Arguments(call)
		for position := 0; position <= index && position < len(arguments); position++ {
			if ast.IsSpreadElement(tsx.Unreparse(arguments[position])) {
				return unknownArgument
			}
		}
		if index >= len(arguments) {
			return knownArgument{}
		}
		return knownArgument{node: sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[index]))}
	}

	visitDefault := func(initializer *ast.Node, actual knownArgument) {
		if initializer == nil {
			return
		}
		if actual.isUndefined() ||
			(!actual.unknown && (ast.IsVoidExpression(actual.node) || coresyntaxast.IsUnshadowedGlobal(actual.node, "undefined", typeChecker))) {
			visit(initializer)
		} else if actual.unknown ||
			(!coresyntaxast.StaticTruthy(actual.node, typeChecker) && !coresyntaxast.StaticFalsy(actual.node, typeChecker) && !coresyntaxast.StaticNullish(actual.node, typeChecker)) {
			intersectCallbacks(visitBranch(initializer).callbacks)
		}
	}

	visitBinding := func(element *ast.Node, actual knownArgument) bool {
		if isLocalsAuthRead(element, typeChecker, trustedLocals, action, noteBudgetExhausted) {
			authSeen = true
		}
		if element.PropertyName() != nil {
			visit(element.PropertyName())
		}
		visitDefault(tsx.Unreparse(element.Initializer()), actual)
		return visit(element.Name())
	}

	inspectParameter := func(parameter *ast.Node, actual knownArgument) {
		if ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == "this" {
			return
		}
		visitDefault(tsx.Unreparse(parameter.Initializer()), actual)
		binding := parameter.Name()
		if !ast.IsObjectBindingPattern(binding) ||
			actual.isUndefined() ||
			actual.unknown ||
			!ast.IsObjectLiteralExpression(actual.node) {
			visit(binding)
			return
		}
		for _, property := range actual.node.Properties() {
			if ast.IsSpreadAssignment(property) || ast.IsGetAccessorDeclaration(property) {
				visit(binding)
				return
			}
			if ast.IsPropertyAssignment(property) {
				if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); ok && name == "__proto__" {
					visit(binding)
					return
				}
			}
		}
		for _, element := range binding.Elements() {
			name := element.PropertyName()
			if name == nil && ast.IsIdentifier(element.Name()) {
				name = element.Name()
			}
			key, hasKey := coresyntaxast.StaticPropertyName(name, nil)
			provided := unknownArgument
			if hasKey {
				provided = providedProperty(actual.node, key)
			}
			visitBinding(element, provided)
		}
	}

	retainCallbacks := func(target map[*ast.Node]ActionFunction, branch map[*ast.Node]ActionFunction) {
		for key := range target {
			if _, kept := branch[key]; !kept {
				delete(target, key)
			}
		}
	}

	intersectCallbacks = func(branch map[*ast.Node]ActionFunction) {
		retainCallbacks(boundCallbacks, branch)
	}

	inspectFunction := func(handler ActionFunction, propagate bool, call *ast.Node, preserveLocals bool) {
		if active[handler] {
			return
		}
		if len(active) >= maxHelperDepth || helperVisits >= maxHelperVisits {
			noteBudgetExhausted()
			return
		}
		helperVisits++
		before := authSeen
		previousReturn := returnedWithoutAuth
		previousIgnoreBooleanAuthCalls := loops.ignoreBooleanAuthCalls
		ignoreBooleanAuth := loops.ignoreBooleanAuthCalls
		returnedWithoutAuth = false
		loops.ignoreBooleanAuthCalls = false
		active[handler] = true
		previousLocals := trustedLocals
		previousCallbacks := boundCallbacks
		previousExceptional := exceptionalCallbacks
		previousInvalidated := invalidatedCallbacks
		exceptionalCallbacks = nil
		if !propagate {
			invalidatedCallbacks = nil
		}
		parameters := tsx.Parameters(handler)
		typeOnlyReceiverOffset := 0
		if len(parameters) > 0 && nodeText(parameters[0].Name()) == "this" {
			typeOnlyReceiverOffset = 1
		}
		argumentsByParameter := make([]knownArgument, len(parameters))
		for index, parameter := range parameters {
			if parameter.AsParameterDeclaration().DotDotDotToken != nil {
				argumentsByParameter[index] = unknownArgument
			} else {
				argumentsByParameter[index] = argumentAt(call, index-typeOnlyReceiverOffset)
			}
		}
		if call != nil || !propagate {
			boundCallbacks = copyCallbacks(previousCallbacks)
			if call != nil {
				bindCallbackArguments(boundCallbacks, parameters, argumentsByParameter, typeChecker)
			}
		}
		if !preserveLocals {
			if call != nil {
				caller := localsCaller{locals: previousLocals, action: action, typeChecker: typeChecker, noteBudget: noteBudgetExhausted}
				trustedLocals = caller.trustedParameters(parameters, argumentsByParameter)
			} else {
				trustedLocals = nil
			}
		}
		for index, parameter := range parameters {
			inspectParameter(parameter, argumentsByParameter[index])
		}
		if ast.IsConstructorDeclaration(handler) && ast.IsClassLike(handler.Parent) {
			for _, member := range handler.Parent.Members() {
				if ast.IsPropertyDeclaration(member) && member.Initializer() != nil && !hasStaticModifier(member) {
					visit(member.Initializer())
				}
			}
		}
		if body := handler.Body(); body != nil {
			loops.withIgnoredBooleanAuth(ignoreBooleanAuth, func() { visit(body) })
		}
		delete(active, handler)
		trustedLocals = previousLocals
		if call != nil && propagate {
			retainCallbacks(previousCallbacks, boundCallbacks)
		}
		boundCallbacks = previousCallbacks
		exceptionalCallbacks = previousExceptional
		invalidatedCallbacks = previousInvalidated
		if !(propagate && !returnedWithoutAuth) {
			authSeen = before
		}
		returnedWithoutAuth = previousReturn
		loops.ignoreBooleanAuthCalls = previousIgnoreBooleanAuthCalls
	}

	inspectInvokedCallbacks := func(call *ast.Node) {
		indexes := invokedCallbackIndexes(call, typeChecker)
		if indexes == nil {
			return
		}
		arguments := tsx.Arguments(call)
		for _, index := range indexes {
			if index >= len(arguments) {
				continue
			}
			argument := tsx.Unreparse(arguments[index])
			if ast.IsSpreadElement(argument) {
				continue
			}
			callback := ResolveRouteValue(argument, typeChecker, false, noteBudgetExhausted)
			if RouteActionValuesActionFunction(callback) && !hasAsteriskToken(callback) {
				inspectFunction(callback, false, nil, true)
			}
		}
	}

	visitCall := func(call *ast.Node) {
		visit(call.Expression())
		for _, argument := range tsx.Arguments(call) {
			visit(argument)
		}
		if isDataWrite(call, typeChecker) {
			unguarded = unguarded || !authSeen
			return
		}
		if opener := queryloopstransaction.TransactionOpener(call, typeChecker); opener != nil {
			inspectFunction(opener.Callback, isAwaited(call), nil, true)
			return
		}
		var resolvedSignature *ast.Node
		if callName(call) == "$transaction" {
			if signature := typeChecker.GetResolvedSignature(call); signature != nil {
				resolvedSignature = signature.Declaration()
			}
		}
		var projectTransactionMethod *ast.Node
		if resolvedSignature != nil &&
			RouteActionValuesActionFunction(resolvedSignature) &&
			resolvedSignature.Body() != nil &&
			isProjectSource(resolvedSignature) {
			projectTransactionMethod = resolvedSignature
		}
		if callName(call) == "$transaction" && projectTransactionMethod == nil {
			var resolvedArguments []*ast.Node
			for _, argument := range tsx.Arguments(call) {
				resolvedArguments = append(resolvedArguments, ResolveRouteValue(argument, typeChecker, false, noteBudgetExhausted))
			}
			for _, callback := range resolvedArguments {
				if RouteActionValuesActionFunction(callback) {
					inspectFunction(callback, isAwaited(call), nil, true)
					return
				}
			}
		}
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
		var boundCallback *ast.Node
		if ast.IsIdentifier(callee) {
			key := callee
			if symbol := sharedmisc.SymbolOf(callee, typeChecker); symbol != nil && symbol.ValueDeclaration != nil {
				key = symbol.ValueDeclaration
			}
			boundCallback = boundCallbacks[key]
		}
		helper := boundCallback
		if helper == nil {
			helper = projectTransactionMethod
		}
		if helper == nil {
			helper = ResolveRouteValue(tsx.Unreparse(call.Expression()), typeChecker, false, noteBudgetExhausted)
		}
		optional := isOptionalCall(call)
		if RouteActionValuesActionFunction(helper) {
			if hasAsteriskToken(helper) {
				return
			}
			isAsync := coresyntaxast.IsAsyncFunction(helper)
			required := !optional && (!isAsync || isAwaited(call))
			inspectFunction(helper, required, call, false)
			if !authSeen {
				authSeen = required && localAuthGuard.Test(callName(call)) && declaresFailureBranch(helper, typeChecker)
			}
		} else if isAuthCall(call) {
			if optional {
				return
			}
			if loops.ignoreBooleanAuthCalls && isBooleanAuthCall(call, typeChecker) {
				return
			}
			var signature *ast.Node
			if resolved := typeChecker.GetResolvedSignature(call); resolved != nil {
				signature = resolved.Declaration()
			}
			if !authSeen {
				authSeen = isAwaited(call) || !mayBePending(call, signature, typeChecker)
			}
		} else {
			inspectInvokedCallbacks(call)
		}
	}

	visitNew := func(node *ast.Node) {
		visit(node.Expression())
		for _, argument := range tsx.Arguments(node) {
			visit(argument)
		}
		var signatureDeclaration *ast.Node
		if signature := typeChecker.GetResolvedSignature(node); signature != nil {
			signatureDeclaration = signature.Declaration()
		}
		var constructor ActionFunction
		if signatureDeclaration != nil &&
			ast.IsConstructorDeclaration(signatureDeclaration) &&
			signatureDeclaration.Body() != nil &&
			isProjectSource(signatureDeclaration) {
			constructor = signatureDeclaration
		} else {
			target := ResolveRouteValue(tsx.Unreparse(node.Expression()), typeChecker, false, noteBudgetExhausted)
			if ast.IsClassDeclaration(target) || ast.IsClassExpression(target) {
				constructor = implementedConstructor(target)
			} else if RouteActionValuesActionFunction(target) && target.Body() != nil && !hasAsteriskToken(target) {
				constructor = target
			}
		}
		if constructor != nil {
			inspectFunction(constructor, true, node, false)
		}
	}

	recordExceptionalExit := func() {
		if exceptionalCallbacks != nil {
			retainCallbacks(exceptionalCallbacks, boundCallbacks)
		}
	}

	invalidateBoundCallback := func(node *ast.Node) {
		if (len(boundCallbacks) == 0 && invalidatedCallbacks == nil) ||
			!ast.IsIdentifier(node) ||
			!isAssignmentOrDestructuringTarget(node) {
			return
		}
		symbol := sharedmisc.SymbolOf(node, typeChecker)
		if symbol != nil && symbol.ValueDeclaration != nil {
			delete(boundCallbacks, symbol.ValueDeclaration)
			if invalidatedCallbacks != nil {
				invalidatedCallbacks[symbol.ValueDeclaration] = true
			}
		}
	}

	visitBranch = func(node *ast.Node) walkBranch {
		before := authSeen
		beforeCallbacks := copyCallbacks(boundCallbacks)
		exits := false
		if node != nil {
			exits = visit(node)
		}
		checked := authSeen
		callbacks := boundCallbacks
		authSeen = before
		boundCallbacks = beforeCallbacks
		return walkBranch{exits: exits, checked: checked, callbacks: callbacks}
	}

	visitSwitch := func(node *ast.Node) {
		visit(tsx.Unreparse(node.Expression()))
		before := authSeen
		searchCallbacks := copyCallbacks(boundCallbacks)
		survivingCallbacks := copyCallbacks(boundCallbacks)
		clauses := node.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes
		hasDefault := false
		for _, clause := range clauses {
			if ast.IsDefaultClause(clause) {
				hasDefault = true
				break
			}
		}
		allPathsChecked := hasDefault
		canFallThrough := false
		fallThroughChecked := false
		for _, clause := range clauses {
			fallThroughCallbacks := boundCallbacks
			boundCallbacks = searchCallbacks
			var direct walkBranch
			if ast.IsCaseClause(clause) {
				direct = visitBranch(tsx.Unreparse(clause.Expression()))
			} else {
				direct = walkBranch{exits: false, checked: before, callbacks: searchCallbacks}
			}
			retainCallbacks(searchCallbacks, direct.callbacks)
			if canFallThrough {
				boundCallbacks = fallThroughCallbacks
				intersectCallbacks(searchCallbacks)
			} else {
				boundCallbacks = copyCallbacks(searchCallbacks)
			}
			if canFallThrough {
				authSeen = direct.checked && fallThroughChecked
			} else {
				authSeen = direct.checked
			}
			exits := false
			breaksOut := false
			canJumpUnchecked := false
			for _, statement := range tsx.Statements(clause) {
				if ast.IsBreakStatement(statement) || ast.IsContinueStatement(statement) {
					breaksOut = true
					break
				}
				if !authSeen &&
					requestsql.ContainsMatchingNode(statement, func(jump *ast.Node) bool {
						return ast.IsBreakStatement(jump) || ast.IsContinueStatement(jump)
					}, true) {
					canJumpUnchecked = true
				}
				exits = visit(statement)
				if exits {
					break
				}
			}
			canFallThrough = !exits && !breaksOut
			fallThroughChecked = authSeen
			allPathsChecked = allPathsChecked && !canJumpUnchecked && (exits || authSeen)
			if !exits {
				retainCallbacks(survivingCallbacks, boundCallbacks)
			}
			authSeen = before
		}
		if !hasDefault {
			retainCallbacks(survivingCallbacks, searchCallbacks)
		}
		boundCallbacks = survivingCallbacks
		authSeen = authSeen || allPathsChecked
	}

	visitShortCircuit := func(node *ast.Node) {
		binary := node.AsBinaryExpression()
		left, right := tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)
		visit(left)
		if coresyntaxast.NeverEvaluatesRight(node, typeChecker) {
			return
		}
		operator := binary.OperatorToken.Kind
		required := (operator == ast.KindAmpersandAmpersandToken && coresyntaxast.StaticTruthy(left, typeChecker)) ||
			(operator == ast.KindBarBarToken && coresyntaxast.StaticFalsy(left, typeChecker)) ||
			(operator == ast.KindQuestionQuestionToken && coresyntaxast.StaticNullish(left, typeChecker))
		if required {
			visit(right)
		} else {
			intersectCallbacks(visitBranch(right).callbacks)
		}
	}

	visitTryStatement := func(node *ast.Node) bool {
		tryStatement := node.AsTryStatement()
		previousReturned := returnedWithoutAuth
		if tryStatement.FinallyBlock != nil {
			returnedWithoutAuth = false
		}
		preTryCallbacks := copyCallbacks(boundCallbacks)
		previousExceptional := exceptionalCallbacks
		if tryStatement.CatchClause != nil {
			exceptionalCallbacks = copyCallbacks(preTryCallbacks)
		}
		attempt := visitBranch(tryStatement.TryBlock)
		catchEntryCallbacks := exceptionalCallbacks
		exceptionalCallbacks = previousExceptional
		var recovered *walkBranch
		if tryStatement.CatchClause != nil {
			if catchEntryCallbacks != nil {
				boundCallbacks = catchEntryCallbacks
			} else {
				boundCallbacks = copyCallbacks(preTryCallbacks)
			}
			recoveredBranch := visitBranch(tryStatement.CatchClause)
			recovered = &recoveredBranch
		}
		postTryCallbacks := copyCallbacks(preTryCallbacks)
		if !attempt.exits {
			retainCallbacks(postTryCallbacks, attempt.callbacks)
		}
		if recovered != nil && !recovered.exits {
			retainCallbacks(postTryCallbacks, recovered.callbacks)
		}
		checked := (attempt.exits || attempt.checked) && (recovered == nil || recovered.exits || recovered.checked)
		tryOrCatchReturnedWithoutAuth := returnedWithoutAuth
		if tryStatement.FinallyBlock != nil {
			returnedWithoutAuth = previousReturned
		}
		// A finally block can also run after an exception before a guard in the try block.
		finallyExits := false
		if tryStatement.FinallyBlock != nil {
			boundCallbacks = copyCallbacks(preTryCallbacks)
			intersectCallbacks(attempt.callbacks)
			if recovered != nil {
				intersectCallbacks(recovered.callbacks)
			}
			previousInvalidated := invalidatedCallbacks
			finallyInvalidated := map[*ast.Node]bool{}
			invalidatedCallbacks = finallyInvalidated
			finallyExits = visit(tryStatement.FinallyBlock)
			finallyContinuation := boundCallbacks
			invalidatedCallbacks = previousInvalidated
			for key := range finallyInvalidated {
				if _, continues := finallyContinuation[key]; !finallyExits && continues {
					continue
				}
				delete(postTryCallbacks, key)
				if previousInvalidated != nil {
					previousInvalidated[key] = true
				}
			}
		}
		boundCallbacks = postTryCallbacks
		if tryStatement.FinallyBlock != nil && tryOrCatchReturnedWithoutAuth && !authSeen {
			returnedWithoutAuth = true
		}
		authSeen = authSeen || checked
		return finallyExits || (attempt.exits && (recovered == nil || recovered.exits))
	}

	// visitBranches returns the TypeScript boolean | undefined as (exits, handled).
	visitBranches := func(node *ast.Node) (bool, bool) {
		if ast.IsIfStatement(node) {
			ifStatement := node.AsIfStatement()
			failureBranch := loops.ignoreBooleanAuthCalls && (isThrowBranch(ifStatement.ThenStatement) || isThrowBranch(ifStatement.ElseStatement))
			ignoreInCondition := loops.ignoreBooleanAuthCalls
			if failureBranch {
				ignoreInCondition = false
			}
			loops.withIgnoredBooleanAuth(ignoreInCondition, func() { visit(tsx.Unreparse(ifStatement.Expression)) })
			yes := visitBranch(ifStatement.ThenStatement)
			no := visitBranch(ifStatement.ElseStatement)
			if !yes.exits {
				intersectCallbacks(yes.callbacks)
			}
			if !no.exits {
				intersectCallbacks(no.callbacks)
			}
			authSeen = (yes.exits || yes.checked) && (no.exits || no.checked)
			return yes.exits && no.exits, true
		}
		if ast.IsConditionalExpression(node) {
			conditional := node.AsConditionalExpression()
			visit(tsx.Unreparse(conditional.Condition))
			yes := visitBranch(tsx.Unreparse(conditional.WhenTrue))
			no := visitBranch(tsx.Unreparse(conditional.WhenFalse))
			intersectCallbacks(yes.callbacks)
			intersectCallbacks(no.callbacks)
			authSeen = yes.checked && no.checked
			return false, true
		}
		if ast.IsBinaryExpression(node) && shortCircuits(node.AsBinaryExpression().OperatorToken.Kind) {
			visitShortCircuit(node)
			return false, true
		}
		if ast.IsBinaryExpression(node) && isLogicalAssignment(node.AsBinaryExpression().OperatorToken.Kind) {
			binary := node.AsBinaryExpression()
			left, right := tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)
			if ast.IsIdentifier(sharedmisc.UnwrapExpression(left)) {
				intersectCallbacks(visitBranch(right).callbacks)
				visit(left)
			} else {
				visit(left)
				intersectCallbacks(visitBranch(right).callbacks)
			}
			return false, true
		}
		if loops.visitLoop(node) {
			return false, true
		}
		if ast.IsSwitchStatement(node) {
			visitSwitch(node)
			return false, true
		}
		if ast.IsTryStatement(node) {
			return visitTryStatement(node), true
		}
		return false, false
	}

	visitAssignment := func(node *ast.Node) bool {
		if !ast.IsBinaryExpression(node) ||
			!ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) ||
			!ast.IsIdentifier(sharedmisc.UnwrapExpression(tsx.Unreparse(node.AsBinaryExpression().Left))) {
			return false
		}
		visit(tsx.Unreparse(node.AsBinaryExpression().Right))
		visit(tsx.Unreparse(node.AsBinaryExpression().Left))
		return true
	}

	// visitExitStatement returns the TypeScript boolean | undefined as (exits, handled).
	visitExitStatement := func(node *ast.Node) (bool, bool) {
		if ast.IsContinueStatement(node) || ast.IsBreakStatement(node) {
			loops.noteJump(node)
			return true, true
		}
		if ast.IsReturnStatement(node) || ast.IsThrowStatement(node) {
			if expression := node.Expression(); expression != nil {
				visit(tsx.Unreparse(expression))
			}
			if ast.IsThrowStatement(node) {
				recordExceptionalExit()
			}
			if ast.IsReturnStatement(node) && !authSeen {
				returnedWithoutAuth = true
			}
			return true, true
		}
		return false, false
	}

	visit = func(node *ast.Node) bool {
		if unguarded || ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsBindingElement(node) {
			// An array hole is a nameless binding element here; the TypeScript's OmittedExpression visits nothing.
			if node.Name() == nil {
				return false
			}
			return visitBinding(node, unknownArgument)
		}
		invalidateBoundCallback(node)
		if isLocalsAuthRead(node, typeChecker, trustedLocals, action, noteBudgetExhausted) {
			authSeen = true
		}
		if ast.IsCallExpression(node) {
			visitCall(node)
			recordExceptionalExit()
			return false
		}

		if ast.IsBlock(node) {
			for _, statement := range tsx.Statements(node) {
				if visit(statement) {
					return true
				}
			}
			return false
		}
		if ast.IsCatchClause(node) {
			catchClause := node.AsCatchClause()
			intersectCallbacks(visitBranch(catchClause.VariableDeclaration).callbacks)
			return visit(catchClause.Block)
		}
		if exits, handled := visitExitStatement(node); handled {
			return exits
		}
		if exits, handled := visitBranches(node); handled {
			return exits
		}
		if visitAssignment(node) {
			return false
		}
		if ast.IsNewExpression(node) {
			visitNew(node)
			recordExceptionalExit()
			return false
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			visit(child)
		})
		return false
	}

	inspectFunction(action, true, nil, false)
	return HasUnguardedWriteResult{Unguarded: unguarded, BudgetExhausted: budgetExhausted}
}

// hasStaticModifier is `ts.getModifiers(member)?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword)`.
func hasStaticModifier(member *ast.Node) bool {
	modifiers := member.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == ast.KindStaticKeyword {
			return true
		}
	}
	return false
}
