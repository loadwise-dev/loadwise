package coresignal

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Signal and reactive-property values mutated in place. Each framework compares the old and
// new value by reference, so nothing renders unless a fresh value is written or an update is requested.
type valuePathStep = ast.Node

var litDecoratorModule = jsre.MustCompile(`^(?:lit|lit-element|@lit\/reactive-element)(?:\/decorators(?:\.js|\/(?:state|property)\.js)?)?$`, "")

func collectionTypeNames(name string) bool {
	return name == "Map" || name == "Set" || name == "WeakMap" || name == "WeakSet"
}

func mutationMessage(ruleID MutationRule) string {
	switch ruleID {
	case angularMutation:
		return "mutates the value held by an Angular signal in place, and the signal compares values by reference, so nothing that reads it is notified. Write a new value with `.set()` or `.update(items => [...items, item])`."
	case litMutation:
		return "mutates a Lit reactive property in place, and Lit compares the old and new value by reference, so the element does not re-render. Assign a new value (`this.items = [...this.items, item]`) or call `this.requestUpdate()`."
	default:
		return "mutates the value held by a Solid signal in place, and the signal compares values by reference, so nothing that reads it updates. Set a new value (`setItems([...items(), item])`), or use a store."
	}
}

func mutationOuter(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(tsx.Unreparse(node), ast.OEKAll)
}

func mutationOf(node *ast.Node) *mutation {
	if ast.IsCallExpression(node) {
		if callee := tsx.Unreparse(node.Expression()); ast.IsPropertyAccessExpression(callee) {
			method := callee.Name().Text()
			if !coreboundary.MutatingMethods.Has(method) {
				return nil
			}
			return &mutation{site: node, receiver: tsx.Unreparse(callee.Expression()), method: method}
		}
	}
	var target *ast.Node
	switch {
	case ast.IsBinaryExpression(node) && coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind):
		target = node.AsBinaryExpression().Left
	case ast.IsDeleteExpression(node):
		target = node.Expression()
	case coreboundary.IsIncrementOrDecrement(node):
		if ast.IsPrefixUnaryExpression(node) {
			target = node.AsPrefixUnaryExpression().Operand
		} else {
			target = node.AsPostfixUnaryExpression().Operand
		}
	}
	if target != nil {
		if access := mutationOuter(target); coreresource.IsAccess(access) {
			return &mutation{site: node, receiver: tsx.Unreparse(access.Expression())}
		}
	}
	return nil
}

func firstSignalArgument(call *ast.Node) *ast.Node {
	if args := tsx.Arguments(call); len(args) > 0 {
		return tsx.Unreparse(args[0])
	}
	return nil
}

// Signals created with options may set equals: false (Solid) or a custom equal (Angular).
func solidTarget(receiver *ast.Node, typeChecker *checker.Checker) *ReactiveTarget {
	callee := coreboundary.GetterCallee(receiver)
	if callee == nil || !ast.IsIdentifier(callee) {
		return nil
	}
	binding := coreboundary.SolidSignalBinding(coreboundary.DeclarationOf(callee, typeChecker), typeChecker)
	if binding == nil || binding.Index != 0 || !coreboundary.KeepsDefaultEquality(binding.Call, "equals", typeChecker, 1) {
		return nil
	}
	elements := binding.Pattern.Elements()
	target := &ReactiveTarget{RuleID: solidMutation, Base: receiver, Declaration: elements[0], Initial: firstSignalArgument(binding.Call)}
	if len(elements) > 1 {
		target.Setter = elements[1]
	}
	return target
}

func angularTarget(receiver *ast.Node, typeChecker *checker.Checker) *ReactiveTarget {
	call := coreboundary.AngularSignalCall(receiver, typeChecker)
	callee := coreboundary.GetterCallee(receiver)
	if callee == nil {
		return nil
	}
	declaration := coreboundary.DeclarationOf(callee, typeChecker)
	if call == nil || declaration == nil {
		return nil
	}
	factory, _ := coreboundary.AngularFactory(call, typeChecker)
	if factory != "signal" || !coreboundary.KeepsDefaultEquality(call, "equal", typeChecker, 1) {
		return nil
	}
	return &ReactiveTarget{RuleID: angularMutation, Base: receiver, Declaration: declaration, Initial: firstSignalArgument(call)}
}

func isLitReactiveDecorator(decorator *ast.Node, typeChecker *checker.Checker) bool {
	expression := mutationOuter(decorator.Expression())
	if !ast.IsCallExpression(expression) {
		return false
	}
	binding := securitybindings.ImportedFrom(mutationOuter(expression.Expression()), typeChecker)
	if binding == nil || binding.Exported == nil || !litDecoratorModule.Test(binding.Module) || (*binding.Exported != "state" && *binding.Exported != "property") {
		return false
	}
	// A custom hasChanged may compare contents instead of references.
	return coreboundary.KeepsDefaultEquality(expression, "hasChanged", typeChecker, 0)
}

func litTarget(receiver *ast.Node, typeChecker *checker.Checker) *ReactiveTarget {
	field := mutationOuter(receiver)
	if !ast.IsPropertyAccessExpression(field) || tsx.Unreparse(field.Expression()).Kind != ast.KindThisKeyword {
		return nil
	}
	declaration := coreboundary.DeclarationOf(field.Name(), typeChecker)
	if declaration == nil || !ast.IsPropertyDeclaration(declaration) || !ast.CanHaveDecorators(declaration) {
		return nil
	}
	for _, decorator := range declaration.Decorators() {
		if isLitReactiveDecorator(decorator, typeChecker) {
			return &ReactiveTarget{RuleID: litMutation, Base: receiver, Declaration: declaration, Initial: tsx.Unreparse(declaration.Initializer())}
		}
	}
	return nil
}

// The type says array, Map or Set. An unknown type permits the initializer fallback.
func isCollectionType(receiver *ast.Node, typeChecker *checker.Checker) (collection, known bool) {
	valueType := typeChecker.GetTypeAtLocation(receiver)
	if valueType.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return false, false
	}
	symbol := valueType.Symbol()
	return typeChecker.IsArrayType(valueType) || checker.IsTupleType(valueType) || symbol != nil && collectionTypeNames(symbol.Name), true
}

func holdsCollection(receiver *ast.Node, target ReactiveTarget, typeChecker *checker.Checker) bool {
	if typed, known := isCollectionType(receiver, typeChecker); known {
		return typed
	}
	// The starting value says nothing about a value nested inside it.
	if receiver != target.Base || target.Initial == nil {
		return false
	}
	initial := mutationOuter(target.Initial)
	if ast.IsArrayLiteralExpression(initial) {
		return true
	}
	if !ast.IsNewExpression(initial) {
		return false
	}
	constructor := tsx.Unreparse(initial.Expression())
	return ast.IsIdentifier(constructor) && collectionTypeNames(constructor.Text())
}

// A step below a signal value or field counts only for plain data, excluding DOM and library objects.
func isPlainData(value *ast.Node, typeChecker *checker.Checker) bool {
	if collection, _ := isCollectionType(value, typeChecker); collection {
		return true
	}
	valueType := typeChecker.GetTypeAtLocation(value)
	if valueType.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return false
	}
	symbol := valueType.Symbol()
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

type mutationPath struct {
	base  *ast.Node
	steps []*valuePathStep
}

func valuePath(receiver *ast.Node, matches func(*ast.Node) bool) *mutationPath {
	var steps []*valuePathStep
	for base := mutationOuter(receiver); ; base = mutationOuter(base.Expression()) {
		if matches(base) {
			return &mutationPath{base: base, steps: steps}
		}
		if !coreresource.IsAccess(base) {
			return nil
		}
		steps = append(steps, base)
	}
}

// A getter can return a detached copy even when its declared type is ordinary data.
func isStoredPlainStep(step *valuePathStep, typeChecker *checker.Checker) bool {
	if !isPlainData(step, typeChecker) {
		return false
	}
	name, known := coresyntaxast.StaticMemberName(step)
	var property *ast.Symbol
	if ast.IsPropertyAccessExpression(step) {
		property = typeChecker.GetSymbolAtLocation(step.Name())
	} else if known {
		property = typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(tsx.Unreparse(step.Expression())), name)
	}
	return property == nil || !slices.ContainsFunc(property.Declarations, ast.IsGetAccessorDeclaration)
}

func isPlainValuePath(path *mutationPath, typeChecker *checker.Checker) bool {
	if len(path.steps) == 0 {
		return true
	}
	if !isPlainData(path.base, typeChecker) {
		return false
	}
	for _, step := range path.steps {
		if !isStoredPlainStep(step, typeChecker) {
			return false
		}
	}
	return true
}

// The receiver itself, or the signal value or Lit field it is nested in: items()[0].tags, this.user.profile.
func reactiveTarget(receiver *ast.Node, typeChecker *checker.Checker) *ReactiveTarget {
	var target *ReactiveTarget
	path := valuePath(receiver, func(base *ast.Node) bool {
		target = solidTarget(base, typeChecker)
		if target == nil {
			target = angularTarget(base, typeChecker)
		}
		if target == nil {
			target = litTarget(base, typeChecker)
		}
		return target != nil
	})
	if path != nil && isPlainValuePath(path, typeChecker) {
		return target
	}
	return nil
}

func isCallOf(node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	callee := coreboundary.GetterCallee(node)
	return callee != nil && coreboundary.DeclarationOf(callee, typeChecker) == declaration
}

// The member a call or access names on this or a plain identifier, resolved to its declaration.
func declarationNamed(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	target := mutationOuter(expression)
	if ast.IsIdentifier(target) {
		return coreboundary.DeclarationOf(target, typeChecker)
	}
	if ast.IsPropertyAccessExpression(target) && tsx.Unreparse(target.Expression()).Kind == ast.KindThisKeyword {
		return coreboundary.DeclarationOf(target.Name(), typeChecker)
	}
	return nil
}

func isPairedAccessor(argument *ast.Node, target ReactiveTarget, typeChecker *checker.Checker) bool {
	// A reassignment after this setter call does not change what the call already received.
	before := argument.Pos()
	accessor := coreboundary.UnwrapStableAlias(argument, typeChecker, &before)
	if !ast.IsIdentifier(accessor) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(accessor)
	before = accessor.Pos()
	return symbol != nil && symbol.ValueDeclaration == target.Declaration &&
		!taintpath.IsReassigned(ast.GetSourceFileOfNode(accessor).AsNode(), symbol, typeChecker, false, &before)
}

func isUpdaterParameterArgument(argument *ast.Node, state *coreboundary.NotificationState, typeChecker *checker.Checker) bool {
	unwrapped := coreboundary.UnwrapStableAlias(argument, typeChecker, nil)
	if !ast.IsIdentifier(unwrapped) {
		return false
	}
	declaration := coreboundary.DeclarationOf(unwrapped, typeChecker)
	if declaration == nil || !state.SameValueParameters.Has(declaration) {
		return false
	}
	// A parameter the helper reassigned before this call no longer holds the stored reference.
	symbol := typeChecker.GetSymbolAtLocation(unwrapped)
	before := argument.Pos()
	return symbol == nil || !taintpath.IsReassigned(ast.GetSourceFileOfNode(declaration).AsNode(), symbol, typeChecker, false, &before)
}

// A method handed to the setter loses its receiver. A closure nothing calls never runs,
// and a nested non-arrow function reads its own this.
func readsThis(node *ast.Node, running *jskit.Set[*ast.Node]) bool {
	if node.Kind == ast.KindThisKeyword {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		if ast.IsFunctionLike(child) && (!ast.IsArrowFunction(child) || !running.Has(child)) {
			return false
		}
		return readsThis(child, running)
	})
}

// The library test needs the program even inside nested notification callbacks.
type mutationAnalysis struct{ context *rule.Context }

func (analysis mutationAnalysis) flow(updater *ast.Node, target ReactiveTarget, typeChecker *checker.Checker, state *coreboundary.NotificationState) coreboundary.UpdaterFlowContext {
	return coreboundary.UpdaterFlowContext{
		Updater: updater, Target: target, Checker: typeChecker, State: state,
		Notifies: analysis.notifies, ResolveCallable: coreboundary.ResolveCallable, IsKnownSafeCall: analysis.isKnownSafeCall,
	}
}

// A write after the mutation that hands the framework a new value, or asks it to render anyway.
// Reassigning the same reference passes Lit's identity check and renders nothing.
func (analysis mutationAnalysis) notifies(node *ast.Node, target ReactiveTarget, typeChecker *checker.Checker, state *coreboundary.NotificationState) bool {
	if target.RuleID == litMutation {
		if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			binary := node.AsBinaryExpression()
			return declarationNamed(binary.Left, typeChecker) == target.Declaration && declarationNamed(binary.Right, typeChecker) != target.Declaration
		}
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := tsx.Unreparse(node.Expression())
		return ast.IsPropertyAccessExpression(callee) && tsx.Unreparse(callee.Expression()).Kind == ast.KindThisKeyword && callee.Name().Text() == "requestUpdate"
	}
	if !ast.IsCallExpression(node) {
		return false
	}
	argument := firstSignalArgument(node)
	if argument == nil || isCallOf(argument, target.Declaration, typeChecker) {
		return false
	}
	// A stable local that holds the getter's value is the stored reference, exactly like a direct getter call.
	if isCallOf(coreboundary.UnwrapStableAlias(argument, typeChecker, nil), target.Declaration, typeChecker) {
		return false
	}
	if state != nil && isUpdaterParameterArgument(argument, state, typeChecker) {
		return false
	}
	updater := coreboundary.ResolveUpdater(argument, typeChecker)
	// A method handed straight to the setter loses its receiver, so an executed read of this throws.
	if updater != nil && ast.IsMethodDeclaration(updater) && updater.Body() != nil &&
		readsThis(updater.Body(), coreboundary.SynchronousCallables(updater.Body(), typeChecker)) {
		return false
	}
	keepsValue := func() bool {
		if updater == nil || coreboundary.SameValueUpdater(updater, typeChecker) == nil {
			return false
		}
		nestedState := coreboundary.WithSameValueUpdater(state, updater)
		// Suppressing the current mutation needs a proven notification. An unknown helper is not proof.
		return updater.Body() == nil || coreboundary.UpdaterNotifies(analysis.flow(updater, target, typeChecker, &nestedState), nil) != coreboundary.NotificationStatusNotified
	}
	if target.Setter != nil {
		return declarationNamed(node.Expression(), typeChecker) == target.Setter && !isPairedAccessor(argument, target, typeChecker) && !keepsValue()
	}
	callee := mutationOuter(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) || declarationNamed(callee.Expression(), typeChecker) != target.Declaration {
		return false
	}
	return callee.Name().Text() == "set" || callee.Name().Text() == "update" && !keepsValue()
}

// A return or throw between the mutation and the node in an enclosing block prevents the node from running.
func isUnreachableAfter(node, owner *ast.Node, position int) bool {
	for child, parent := node, tsx.Parent(node); parent != nil && child != owner; child, parent = parent, tsx.Parent(parent) {
		if !ast.IsBlock(parent) {
			continue
		}
		for _, statement := range tsx.Statements(parent) {
			if statement.Pos() >= position && statement.End() <= child.Pos() && (ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement)) {
				return true
			}
		}
	}
	return false
}

// For a hoisted helper consisting of one notification, the invocation orders the write relative to the mutation.
func hoistedNotificationFollows(notification, site, owner *ast.Node, typeChecker *checker.Checker) bool {
	helper := coresyntaxast.EnclosingFunction(notification)
	if helper == nil || !ast.IsFunctionDeclaration(helper) || helper.Name() == nil || helper.Body() == nil || helper.AsFunctionDeclaration().AsteriskToken != nil {
		return false
	}
	if coresyntaxast.IsAsyncFunction(helper) || coresyntaxast.EnclosingFunction(helper) != owner {
		return false
	}
	block := tsx.Parent(helper)
	if !ast.IsBlock(block) || !ast.IsExpressionStatement(tsx.Parent(site)) || tsx.Parent(tsx.Parent(site)) != block {
		return false
	}
	statement := tsx.Parent(notification)
	statements := tsx.Statements(helper.Body())
	if (!ast.IsExpressionStatement(statement) && !ast.IsReturnStatement(statement)) || tsx.Unreparse(statement.Expression()) != notification || len(statements) != 1 || statements[0] != statement {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(helper.Name())
	if symbol == nil || taintpath.IsReassigned(block, symbol, typeChecker, false, nil) {
		return false
	}
	for _, candidate := range tsx.Statements(block) {
		if !ast.IsExpressionStatement(candidate) || candidate.Pos() < site.End() {
			continue
		}
		call := mutationOuter(candidate.Expression())
		if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 0 {
			continue
		}
		callee := tsx.Unreparse(call.Expression())
		if ast.IsIdentifier(callee) && typeChecker.GetSymbolAtLocation(callee) == symbol && !isUnreachableAfter(call, owner, site.End()) {
			return true
		}
	}
	return false
}

func inOppositeBranch(site, notification, owner *ast.Node) bool {
	for child := site; child != owner; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		var first, second *ast.Node
		switch parent.Kind {
		case ast.KindIfStatement:
			first, second = parent.AsIfStatement().ThenStatement, parent.AsIfStatement().ElseStatement
		case ast.KindConditionalExpression:
			conditional := parent.AsConditionalExpression()
			first, second = tsx.Unreparse(conditional.WhenTrue), tsx.Unreparse(conditional.WhenFalse)
		default:
			continue
		}
		if child == first && second != nil && second.Pos() <= notification.Pos() && notification.End() <= second.End() {
			return true
		}
	}
	return false
}

func (analysis mutationAnalysis) isReported(change mutation, target ReactiveTarget, typeChecker *checker.Checker) bool {
	if change.method != "" && !holdsCollection(change.receiver, target, typeChecker) {
		return false
	}
	owner := coresyntaxast.EnclosingFunction(change.site)
	if owner == nil || isBeforeRender(owner, target, change) {
		return false
	}
	if target.RuleID == litMutation && completesFreshValue(change.site, owner, target, typeChecker) {
		return false
	}
	notified := false
	followsMutation := func(site *ast.Node) bool {
		return site.Pos() >= change.site.End() && !inOppositeBranch(change.site, site, owner) && !isUnreachableAfter(site, owner, change.site.End())
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if notified {
			return
		}
		if node != owner && coreboundary.IsSignalUpdater(node) {
			if invoked := coreboundary.ImmediatelyInvokedCall(node); invoked != nil && !coreboundary.IsGeneratorCallable(node) {
				// An immediately invoked function protects the mutation only if it runs afterwards
				// and writes on every path.
				if followsMutation(invoked) {
					state := coreboundary.CreateNotificationState(nil)
					notified = coreboundary.UpdaterNotifies(analysis.flow(node, target, typeChecker, &state), nil) == coreboundary.NotificationStatusNotified
				}
				return
			}
		}
		if node != owner && ast.IsFunctionLike(node) && !ast.IsFunctionDeclaration(node) {
			return
		}
		if analysis.notifies(node, target, typeChecker, nil) {
			notified = coresyntaxast.EnclosingFunction(node) == owner && followsMutation(node) || hoistedNotificationFollows(node, change.site, owner, typeChecker)
		}
		if !notified {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(owner)
	return !notified
}

// The writable signal an updater call writes: a Solid setter setItems(updater) or Angular items.update(updater).
func updaterTarget(call *ast.Node, typeChecker *checker.Checker) *ReactiveTarget {
	callee := mutationOuter(call.Expression())
	if ast.IsIdentifier(callee) {
		setter := coreboundary.SolidSignalBinding(coreboundary.DeclarationOf(callee, typeChecker), typeChecker)
		if setter != nil {
			if setter.Index != 1 || !coreboundary.KeepsDefaultEquality(setter.Call, "equals", typeChecker, 1) {
				return nil
			}
			elements := setter.Pattern.Elements()
			return &ReactiveTarget{RuleID: solidMutation, Base: callee, Declaration: elements[0], Setter: elements[1]}
		}
	}
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "update" {
		return nil
	}
	base := tsx.Unreparse(callee.Expression())
	declaration := declarationNamed(base, typeChecker)
	signalCall := coreboundary.InitializerCall(declaration)
	if declaration == nil || signalCall == nil {
		return nil
	}
	factory, _ := coreboundary.AngularFactory(signalCall, typeChecker)
	if factory != "signal" || !coreboundary.KeepsDefaultEquality(signalCall, "equal", typeChecker, 1) {
		return nil
	}
	return &ReactiveTarget{RuleID: angularMutation, Base: base, Declaration: declaration}
}

func (analysis mutationAnalysis) hasUnsafeCallbackArg(call *ast.Node, target ReactiveTarget, typeChecker *checker.Checker, state *coreboundary.NotificationState) bool {
	for _, argument := range tsx.Arguments(call) {
		argument = tsx.Unreparse(argument)
		callback := coreboundary.ResolveCallable(argument, typeChecker)
		if callback == nil {
			if ast.IsFunctionLike(mutationOuter(argument)) {
				return true
			}
			continue
		}
		if !coreboundary.IsAnalyzableCallable(callback) || callback.Body() == nil {
			return true
		}
		status := coreboundary.UpdaterNotifies(analysis.flow(callback, target, typeChecker, state), nil)
		if status != coreboundary.NotificationStatusQuiet {
			return true
		}
	}
	return false
}

func (analysis mutationAnalysis) isKnownSafeCall(call *ast.Node, target ReactiveTarget, updater *coreboundary.CallableBody, typeChecker *checker.Checker, state *coreboundary.NotificationState) bool {
	if isCallOf(call, target.Declaration, typeChecker) {
		return true
	}
	callee := mutationOuter(call.Expression())
	if target.Setter != nil && declarationNamed(callee, typeChecker) == target.Setter {
		return true
	}
	if ast.IsPropertyAccessExpression(callee) && declarationNamed(callee.Expression(), typeChecker) == target.Declaration &&
		(callee.Name().Text() == "set" || callee.Name().Text() == "update") {
		return true
	}
	var symbol *ast.Symbol
	if ast.IsIdentifier(callee) {
		symbol = typeChecker.GetSymbolAtLocation(callee)
	} else if ast.IsPropertyAccessExpression(callee) {
		symbol = typeChecker.GetSymbolAtLocation(callee.Name())
	}
	// A dependency's declarations describe an API that cannot reach project signals.
	// A project's own declaration file can describe JavaScript that calls the setter.
	if symbol != nil && symbol.ValueDeclaration != nil {
		declared := symbol.ValueDeclaration
		file := ast.GetSourceFileOfNode(declared)
		if file.IsDeclarationFile {
			library := reportcontextunit.IsDefaultLibrary(analysis.context, file)
			if !library {
				_, library = coresyntaxast.ModulePathOf(declared)
			}
			if library {
				return !analysis.hasUnsafeCallbackArg(call, target, typeChecker, state)
			}
		}
	}
	if ast.IsPropertyAccessExpression(callee) && coreboundary.MutatingMethods.Has(callee.Name().Text()) {
		return valuePath(callee.Expression(), func(base *ast.Node) bool {
			return ast.IsIdentifier(base) && slices.ContainsFunc(tsx.Parameters(updater), func(parameter *ast.Node) bool {
				return coreboundary.DeclarationOf(base, typeChecker) == parameter
			})
		}) != nil
	}
	return false
}

type updaterMutation struct {
	site     *ast.Node
	rule     MutationRule
	receiver *ast.Node
}

// setItems((items) => { items.push(item); return items; }): the updater hands back the same reference,
// so the signal sees no change.
func (analysis mutationAnalysis) updaterMutations(call *ast.Node, typeChecker *checker.Checker) []updaterMutation {
	arguments := tsx.Arguments(call)
	if len(arguments) != 1 {
		return nil
	}
	argument := mutationOuter(arguments[0])
	updater := coreboundary.ResolveUpdater(argument, typeChecker)
	if updater == nil || updater.Body() == nil {
		return nil
	}
	body := tsx.Unreparse(updater.Body())
	parameter := coreboundary.SameValueUpdater(updater, typeChecker)
	if parameter == nil {
		return nil
	}
	target := updaterTarget(call, typeChecker)
	owner := coresyntaxast.EnclosingFunction(call)
	// Lifecycle and later writes apply at the setter call site, outside the updater body.
	if target == nil || owner == nil || isUnreachableAfter(call, owner, owner.Pos()) {
		return nil
	}
	if !analysis.isReported(mutation{site: call, receiver: target.Base}, *target, typeChecker) {
		return nil
	}
	state := coreboundary.CreateNotificationState(updater)
	var found []updaterMutation

	reportMutation := func(change mutation) {
		if isUnreachableAfter(change.site, updater, body.Pos()) {
			return
		}
		nested := state
		nested.Seen = jskit.NewSet[*ast.Node]()
		notifications := coreboundary.UpdaterNotifies(analysis.flow(updater, *target, typeChecker, &nested), change.site)
		if notifications != coreboundary.NotificationStatusQuiet {
			return
		}
		path := valuePath(change.receiver, func(base *ast.Node) bool {
			return ast.IsIdentifier(base) && coreboundary.DeclarationOf(base, typeChecker) == parameter
		})
		if path == nil || !isPlainValuePath(path, typeChecker) {
			return
		}
		if change.method != "" {
			if collection, _ := isCollectionType(change.receiver, typeChecker); !collection {
				return
			}
		}
		site := change.site
		if ast.IsIdentifier(argument) || ast.IsPropertyAccessExpression(argument) {
			site = call
		}
		found = append(found, updaterMutation{site: site, rule: target.RuleID, receiver: change.receiver})
	}

	// rewrote is true once every path through the visited code has replaced the stored value.
	// A write inside one branch does not make the following statement rewritten.
	var visit func(*ast.Node, bool) bool
	visitStatements := func(statements []*ast.Node, rewrote bool) bool {
		next := rewrote
		for _, statement := range statements {
			if next {
				return true
			}
			next = visit(statement, next)
		}
		return next
	}

	// A for initializer and a loop condition run on every path. A do body runs at least once,
	// but a jump inside it can leave before a later write.
	leavesEarly := func(node *ast.Node) bool {
		var inspect func(*ast.Node) bool
		inspect = func(child *ast.Node) bool {
			if ast.IsBreakStatement(child) || ast.IsContinueStatement(child) || ast.IsReturnStatement(child) || ast.IsThrowStatement(child) {
				return true
			}
			if ast.IsFunctionLike(child) || ast.IsIterationStatement(child, false) || ast.IsSwitchStatement(child) {
				return false
			}
			return tsx.ForEachChildUntil(child, inspect)
		}
		return tsx.ForEachChildUntil(node, inspect)
	}

	visitLoop := func(node *ast.Node, rewrote bool) bool {
		if ast.IsDoStatement(node) {
			bodyRewrote := visit(node.Statement(), rewrote)
			condition := visit(node.Expression(), rewrote)
			// Both completions are definite unless a jump leaves early.
			if leavesEarly(node.Statement()) {
				return rewrote
			}
			return bodyRewrote || condition
		}
		next := rewrote
		tsx.ForEachChild(node, func(child *ast.Node) {
			var definite bool
			if ast.IsSwitchStatement(node) {
				definite = child == tsx.Unreparse(node.Expression())
			} else {
				definite = child != node.Statement() && !(ast.IsForStatement(node) && child == tsx.Unreparse(node.AsForStatement().Incrementor))
			}
			after := visit(child, next)
			if definite {
				next = after
			}
		})
		return next
	}

	visitStructure := func(node *ast.Node, rewrote bool) bool {
		if ast.IsBlock(node) || ast.IsSourceFile(node) {
			return visitStatements(tsx.Statements(node), rewrote)
		}
		if ast.IsIfStatement(node) {
			if visit(node.Expression(), rewrote) {
				return true
			}
			branch := node.AsIfStatement()
			thenRewrote := visit(branch.ThenStatement, rewrote)
			if branch.ElseStatement != nil {
				return thenRewrote && visit(branch.ElseStatement, rewrote)
			}
			return rewrote
		}
		if ast.IsConditionalExpression(node) {
			conditional := node.AsConditionalExpression()
			if visit(conditional.Condition, rewrote) {
				return true
			}
			return visit(conditional.WhenTrue, rewrote) && visit(conditional.WhenFalse, rewrote)
		}
		if ast.IsBinaryExpression(node) && coreboundary.ShortCircuitOperators[node.AsBinaryExpression().OperatorToken.Kind] {
			if visit(node.AsBinaryExpression().Left, rewrote) {
				return true
			}
			// The right operand runs only when the left one is not short-circuited.
			visit(node.AsBinaryExpression().Right, rewrote)
			return rewrote
		}
		if ast.IsIterationStatement(node, false) || ast.IsSwitchStatement(node) {
			return visitLoop(node, rewrote)
		}
		next := rewrote
		tsx.ForEachChild(node, func(child *ast.Node) { next = visit(child, next) })
		return next
	}

	visit = func(node *ast.Node, rewrote bool) bool {
		node = tsx.Unreparse(node)
		if rewrote || ast.IsFunctionLike(node) {
			return rewrote
		}
		if change := mutationOf(node); change != nil {
			reportMutation(*change)
		}
		// The node's own write happens after its operands are evaluated.
		after := visitStructure(node, rewrote)
		return analysis.notifies(node, *target, typeChecker, &state) || after
	}
	visit(body, false)
	return found
}

// A bare lit (split, literal) is not a marker, the import specifier is.
var signalMutationFrameworkMarkers = jsre.MustCompile(`solid-js|@angular\/core|['"](?:lit|lit-element|@lit\/[\w-]+)(?:\/[\w./-]*)?['"]`, "")

func hasMutationFrameworkMarker(text string) bool {
	return (strings.Contains(text, "solid-js") || strings.Contains(text, "@angular/core") ||
		strings.Contains(text, "'lit") || strings.Contains(text, "\"lit") || strings.Contains(text, "@lit/")) &&
		signalMutationFrameworkMarkers.Test(text)
}

func CheckSignalMutations(context *rule.Context, file string) []*rule.Finding {
	if !hasMutationFrameworkMarker(context.File.Text()) {
		return nil
	}
	analysis := mutationAnalysis{context: context}
	var findings []*rule.Finding
	report := func(site, receiver *ast.Node, ruleID MutationRule) {
		message := "`" + context.NodeText(receiver) + "` " + mutationMessage(ruleID)
		findings = append(findings, coreresource.FindingAt(context.File, file, site, string(ruleID), message))
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if change := mutationOf(node); change != nil {
			target := reactiveTarget(change.receiver, context.Checker)
			if target != nil && analysis.isReported(*change, *target, context.Checker) {
				report(change.site, change.receiver, target.RuleID)
			}
		}
		if ast.IsCallExpression(node) {
			for _, found := range analysis.updaterMutations(node, context.Checker) {
				report(found.site, found.receiver, found.rule)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(context.File.AsNode())
	return findings
}
