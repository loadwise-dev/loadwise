package ormcartesian2

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const drainRuleID = "array-shift-in-fifo-drain"

func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookCall,
		Name:  "collections/collections#checkCollectionCall:shift",
		Unit:  "R-perf-orm-cartesian-2",
		Rules: []string{drainRuleID},
		Node: func(context *rule.Context, call *ast.Node) {
			if coresyntaxast.IsMemberCall(call) && !ast.IsOptionalChain(call) && tsx.Unreparse(call.Expression()).Name().Text() == "shift" {
				CheckArrayDrain(context, call)
			}
		},
	})
}

// `0 < queue.length` reads as `queue.length > 0` once the operands swap sides.
func mirroredComparison(operator ast.Kind) ast.Kind {
	switch operator {
	case ast.KindLessThanToken:
		return ast.KindGreaterThanToken
	case ast.KindLessThanEqualsToken:
		return ast.KindGreaterThanEqualsToken
	case ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken:
		return operator
	default:
		return ast.KindUnknown
	}
}

func drainedLength(condition *ast.Node) *ast.Node {
	test := ast.SkipOuterExpressions(condition, ast.OEKAll)
	if !ast.IsBinaryExpression(test) {
		return test
	}
	binary := test.AsBinaryExpression()
	measured := ast.SkipOuterExpressions(binary.Left, ast.OEKAll)
	threshold := ast.SkipOuterExpressions(binary.Right, ast.OEKAll)
	operator := binary.OperatorToken.Kind
	if ast.IsNumericLiteral(measured) {
		measured, threshold = threshold, measured
		operator = mirroredComparison(operator)
	}
	if !ast.IsNumericLiteral(threshold) {
		return nil
	}
	minimum, valid := jskit.ToNumber(threshold.Text())
	if valid && ((minimum == 0 && (operator == ast.KindGreaterThanToken ||
		operator == ast.KindExclamationEqualsEqualsToken || operator == ast.KindExclamationEqualsToken)) ||
		(minimum == 1 && operator == ast.KindGreaterThanEqualsToken)) {
		return measured
	}
	return nil
}

// Optional calls, branch expressions and callbacks can leave the queue untouched.
func consumesShift(parent, value *ast.Node, receiverName string) bool {
	switch {
	case ast.IsAwaitExpression(parent):
		return true
	case ast.IsCallExpression(parent):
		return !ast.IsOptionalChain(parent) && tsx.Unreparse(parent.Expression()) != value
	case ast.IsBinaryExpression(parent):
		assignment := parent.AsBinaryExpression()
		return assignment.OperatorToken.Kind == ast.KindEqualsToken && tsx.Unreparse(assignment.Right) == value &&
			ast.IsIdentifier(assignment.Left) && assignment.Left.Text() != receiverName
	}
	return false
}

func shiftStatement(call model.MethodCall, receiverName string) *ast.Node {
	value := sharedmisc.OutermostExpression(call)
	parent := tsx.Parent(value)
	for consumesShift(parent, value, receiverName) {
		value = sharedmisc.OutermostExpression(parent)
		parent = tsx.Parent(value)
	}
	if ast.IsExpressionStatement(parent) {
		return parent
	}
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == value {
		statement := tsx.Parent(tsx.Parent(parent))
		if ast.IsVariableStatement(statement) {
			return statement
		}
	}
	return nil
}

func isReadIndex(access *ast.Node) bool {
	value := sharedmisc.OutermostExpression(access)
	parent := tsx.Parent(value)
	if ast.IsAssignmentTarget(value) || ast.IsDeleteExpression(parent) {
		return false
	}
	if ast.IsCallExpression(parent) || ast.IsNewExpression(parent) {
		return tsx.Unreparse(parent.Expression()) != value
	}
	return !ast.IsTaggedTemplateExpression(parent) || tsx.Unreparse(parent.AsTaggedTemplateExpression().Tag) != value
}

func keepsArrayBound(reference *ast.Node, typeChecker *checker.Checker) bool {
	parent := tsx.Parent(reference)
	if ast.IsVariableDeclaration(parent) && parent.Name() == reference {
		return true
	}
	value := sharedmisc.OutermostExpression(reference)
	member := tsx.Parent(value)
	if ast.IsElementAccessExpression(member) && tsx.Unreparse(member.Expression()) == value {
		return isReadIndex(member)
	}
	if !ast.IsPropertyAccessExpression(member) || tsx.Unreparse(member.Expression()) != value {
		return false
	}
	if member.Name().Text() == "length" {
		return !ast.IsAssignmentTarget(sharedmisc.OutermostExpression(member))
	}
	call := tsx.Parent(member)
	return member.Name().Text() == "shift" && ast.IsCallExpression(call) &&
		tsx.Unreparse(call.Expression()) == member && collections.IsStandardArrayCall(call, typeChecker)
}

var smallDrainBounds = rule.NewKey[map[*ast.Symbol]bool]("ormcartesian2.smallDrainBounds")

func isSmallLocalDrain(context *rule.Context, receiver *ast.Node, binding *ast.Symbol) bool {
	bounds := smallDrainBounds.InProgram(context.Program, func() map[*ast.Symbol]bool { return make(map[*ast.Symbol]bool) })
	if cached, found := bounds[binding]; found {
		return cached
	}
	small := proveSmallLocalDrain(context, receiver, binding)
	bounds[binding] = small
	return small
}

func proveSmallLocalDrain(context *rule.Context, receiver *ast.Node, binding *ast.Symbol) bool {
	// The general bound analysis rejects mutations, including the shift that only shrinks this array.
	initializer := sharedmisc.ConstInitializer(receiver, context.Checker)
	if collections.ArraySizeBound(initializer, context.Checker, 0, false) > collections.SmallLiteralLimit {
		return false
	}
	declaration := binding.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return false
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableStatement(statement) {
		return false
	}
	scope := tsx.Parent(statement)
	if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) {
		return false
	}
	references := referencesBySymbol(context, ast.GetSourceFileOfNode(scope), receiver.Text())[binding]
	for index := firstReferenceInScope(references, scope); index < len(references); index++ {
		reference := references[index]
		if reference.End() > scope.End() {
			break
		}
		if !keepsArrayBound(reference, context.Checker) {
			return false
		}
	}
	return true
}

func typeMembers(typ *checker.Type) []*checker.Type {
	if typ.IsUnion() {
		return typ.Types()
	}
	return []*checker.Type{typ}
}

func couldBeUnbounded(receiver, length *ast.Node, typeChecker *checker.Checker) bool {
	types := typeMembers(typeChecker.GetTypeAtLocation(receiver))
	if len(types) == 0 {
		return false
	}
	for _, member := range types {
		if !typeChecker.IsArrayType(member) && !checker.IsTupleType(member) {
			return false
		}
	}
	for _, member := range types {
		if typeChecker.IsArrayType(member) {
			return true
		}
	}
	lengths := typeMembers(typeChecker.GetTypeAtLocation(length))
	for _, member := range lengths {
		if !member.IsNumberLiteral() {
			return true
		}
	}
	return len(lengths) == 0
}

func isWholeArraySplice(call *ast.Node, binding *ast.Symbol, typeChecker *checker.Checker) bool {
	method := tsx.Unreparse(call.Expression())
	arguments := tsx.Arguments(call)
	if ast.IsOptionalChain(call) || !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "splice" || len(arguments) != 1 {
		return false
	}
	index, valid := literalInteger(arguments[0])
	return valid && index == 0 && typeChecker.GetSymbolAtLocation(ast.SkipOuterExpressions(method.Expression(), ast.OEKAll)) == binding &&
		collections.IsStandardArrayCall(call, typeChecker)
}

func clearsArray(statement *ast.Node, binding *ast.Symbol, typeChecker *checker.Checker) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	assignment := ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
	if ast.IsCallExpression(assignment) {
		return isWholeArraySplice(assignment, binding, typeChecker)
	}
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	left := ast.SkipOuterExpressions(assignment.AsBinaryExpression().Left, ast.OEKAll)
	right := ast.SkipOuterExpressions(assignment.AsBinaryExpression().Right, ast.OEKAll)
	if ast.IsIdentifier(left) {
		return typeChecker.GetSymbolAtLocation(left) == binding && ast.IsArrayLiteralExpression(right) && len(right.AsArrayLiteralExpression().Elements.Nodes) == 0
	}
	if !ast.IsPropertyAccessExpression(left) || left.Name().Text() != "length" || !ast.IsNumericLiteral(right) {
		return false
	}
	length, valid := jskit.ToNumber(right.Text())
	return valid && length == 0 && typeChecker.GetSymbolAtLocation(ast.SkipOuterExpressions(left.Expression(), ast.OEKAll)) == binding
}

type drainBodyInfo struct {
	statements  []*ast.Node
	positions   map[*ast.Node]int
	hasExit     bool
	lastControl int
}

var drainBodies = rule.NewKey[map[*ast.Node]*drainBodyInfo]("ormcartesian2.drainBodies")

func drainBody(context *rule.Context, owner *ast.Node) *drainBodyInfo {
	bodies := drainBodies.InFile(context, func() map[*ast.Node]*drainBodyInfo { return make(map[*ast.Node]*drainBodyInfo) })
	if cached := bodies[owner]; cached != nil {
		return cached
	}
	statement := owner.Statement()
	statements := []*ast.Node{statement}
	if ast.IsBlock(statement) {
		statements = tsx.Statements(statement)
	}
	body := &drainBodyInfo{statements: statements, positions: make(map[*ast.Node]int), lastControl: -1}
	for index, statement := range statements {
		body.positions[statement] = index
		if ast.IsExpressionStatement(statement) || ast.IsVariableStatement(statement) {
			continue
		}
		body.lastControl = index
		body.hasExit = body.hasExit || ast.IsBreakStatement(statement) || ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement)
	}
	bodies[owner] = body
	return body
}

func hasTerminalClear(body *drainBodyInfo, shiftIndex int, binding *ast.Symbol, typeChecker *checker.Checker) bool {
	// Straight-line expressions and declarations cannot continue this loop before the final clear.
	last := len(body.statements) - 1
	return shiftIndex < last && body.lastControl <= shiftIndex && clearsArray(body.statements[last], binding, typeChecker)
}

func hasAdjacentLeadingClear(body []*ast.Node, shiftIndex int, binding *ast.Symbol, typeChecker *checker.Checker) bool {
	if shiftIndex == 0 {
		return false
	}
	shift := body[shiftIndex]
	// An earlier initializer in the same declaration can refill the array before the shift.
	if ast.IsVariableStatement(shift) && len(shift.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return false
	}
	return clearsArray(body[shiftIndex-1], binding, typeChecker)
}

func literalInteger(expression *ast.Node) (float64, bool) {
	if expression == nil {
		return 0, false
	}
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsNumericLiteral(value) {
		return 0, false
	}
	const maxSafeInteger = 1<<53 - 1
	number, valid := jskit.ToNumber(value.Text())
	return number, valid && math.Abs(number) <= maxSafeInteger && number == math.Trunc(number)
}

var counterPredecessors = rule.NewKey[map[*ast.Node]map[*ast.Node]*ast.Node]("ormcartesian2.counterPredecessors")

func adjacentCounterDeclarations(context *rule.Context, scope *ast.Node) map[*ast.Node]*ast.Node {
	predecessors := counterPredecessors.InFile(context, func() map[*ast.Node]map[*ast.Node]*ast.Node { return make(map[*ast.Node]map[*ast.Node]*ast.Node) })
	if cached := predecessors[scope]; cached != nil {
		return cached
	}
	declarations := make(map[*ast.Node]*ast.Node)
	var previous *ast.Node
	for _, statement := range tsx.Statements(scope) {
		if previous != nil && ast.IsVariableStatement(previous) && ast.IsWhileStatement(statement) {
			declarations[statement] = previous
		}
		previous = statement
	}
	predecessors[scope] = declarations
	return declarations
}

type drainReferencesByName map[string]map[*ast.Symbol][]*ast.Node

var drainReferences = rule.NewKey[map[*ast.SourceFile]drainReferencesByName]("ormcartesian2.drainReferences")

func referencesBySymbol(context *rule.Context, source *ast.SourceFile, name string) map[*ast.Symbol][]*ast.Node {
	bySource := drainReferences.InProgram(context.Program, func() map[*ast.SourceFile]drainReferencesByName {
		return make(map[*ast.SourceFile]drainReferencesByName)
	})
	byName := bySource[source]
	if byName == nil {
		byName = make(drainReferencesByName)
		bySource[source] = byName
	}
	if cached := byName[name]; cached != nil {
		return cached
	}

	// Resolve each requested name once, including same-name identifiers in nested scopes.
	bySymbol := make(map[*ast.Symbol][]*ast.Node)
	identifiers, _ := sharedmisc.IdentifiersByName(source.AsNode()).Get(name)
	for _, identifier := range identifiers {
		symbol := requestsql.ValueSymbol(identifier, context.Checker)
		if symbol != nil {
			bySymbol[symbol] = append(bySymbol[symbol], identifier)
		}
	}
	byName[name] = bySymbol
	return bySymbol
}

func firstReferenceInScope(references []*ast.Node, scope *ast.Node) int {
	// The syntax walk records references in source order, including those outside this scope.
	start, end := 0, len(references)
	for start < end {
		middle := (start + end) / 2
		if references[middle].Pos() < scope.Pos() {
			start = middle + 1
		} else {
			end = middle
		}
	}
	return start
}

func hasAdditionalCounterReference(references []*ast.Node, scope *ast.Node) bool {
	if len(references) <= 2 {
		return false
	}
	third := firstReferenceInScope(references, scope) + 2
	return third < len(references) && references[third].End() <= scope.End()
}

func counterStart(context *rule.Context, operand, owner *ast.Node) (float64, bool) {
	scope := tsx.Parent(owner)
	if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) {
		return 0, false
	}
	previous := adjacentCounterDeclarations(context, scope)[owner]
	if previous == nil {
		return 0, false
	}
	declarations := previous.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return 0, false
	}
	declaration := declarations[0]
	if !ast.IsIdentifier(declaration.Name()) {
		return 0, false
	}
	binding := context.Checker.GetSymbolAtLocation(declaration.Name())
	if binding == nil || context.Checker.GetSymbolAtLocation(operand) != binding {
		return 0, false
	}
	start, valid := literalInteger(tsx.Unreparse(declaration.Initializer()))
	if !valid {
		return 0, false
	}
	references := referencesBySymbol(context, ast.GetSourceFileOfNode(scope), operand.Text())[binding]
	return start, !hasAdditionalCounterReference(references, scope)
}

func breakCondition(statement *ast.Node) *ast.Node {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return nil
	}
	branch := statement.AsIfStatement().ThenStatement
	body := []*ast.Node{branch}
	if ast.IsBlock(branch) {
		body = tsx.Statements(branch)
	}
	if len(body) == 1 && ast.IsBreakStatement(body[0]) && body[0].Label() == nil {
		return ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
	}
	return nil
}

// Limit the proof to an adjacent counter guard whose counter is initialized immediately before this loop.
func breaksWithinCount(context *rule.Context, statement, owner *ast.Node, iterationLimit float64) bool {
	condition := breakCondition(statement)
	if condition == nil || !ast.IsBinaryExpression(condition) {
		return false
	}
	comparison := condition.AsBinaryExpression()
	increment := ast.SkipOuterExpressions(comparison.Left, ast.OEKAll)
	var operator ast.Kind
	var operand *ast.Node
	switch increment.Kind {
	case ast.KindPrefixUnaryExpression:
		prefix := increment.AsPrefixUnaryExpression()
		operator, operand = prefix.Operator, tsx.Unreparse(prefix.Operand)
	case ast.KindPostfixUnaryExpression:
		postfix := increment.AsPostfixUnaryExpression()
		operator, operand = postfix.Operator, tsx.Unreparse(postfix.Operand)
	default:
		return false
	}
	if operator != ast.KindPlusPlusToken || !ast.IsIdentifier(operand) {
		return false
	}
	threshold, hasThreshold := literalInteger(comparison.Right)
	start, hasStart := counterStart(context, operand, owner)
	if !hasThreshold || !hasStart {
		return false
	}
	first := start
	if ast.IsPrefixUnaryExpression(increment) {
		first++
	}
	switch comparison.OperatorToken.Kind {
	case ast.KindGreaterThanToken:
		return math.Max(1, threshold-first+2) <= iterationLimit
	case ast.KindGreaterThanEqualsToken:
		return math.Max(1, threshold-first+1) <= iterationLimit
	case ast.KindEqualsEqualsEqualsToken:
		return threshold >= first && threshold-first+1 <= iterationLimit
	default:
		return false
	}
}

func hasSmallCounterGuard(context *rule.Context, body []*ast.Node, shiftIndex int, owner *ast.Node) bool {
	// A leading guard exits before the shift on its final iteration.
	if shiftIndex > 0 && breaksWithinCount(context, body[shiftIndex-1], owner, collections.SmallLiteralLimit+1) {
		return true
	}
	return shiftIndex+1 < len(body) && breaksWithinCount(context, body[shiftIndex+1], owner, collections.SmallLiteralLimit)
}

// CheckArrayDrain is checkArrayDrain (rule array-shift-in-fifo-drain).
func CheckArrayDrain(context *rule.Context, call model.MethodCall) {
	typeChecker := context.Checker
	if len(tsx.Arguments(call)) != 0 || !collections.IsStandardArrayCall(call, typeChecker) {
		return
	}
	owner := collections.FindRepeatOwner(call, typeChecker)
	if owner == nil || !ast.IsWhileStatement(owner) {
		return
	}
	method := tsx.Unreparse(call.Expression())
	receiver := ast.SkipOuterExpressions(method.Expression(), ast.OEKAll)
	if !ast.IsIdentifier(receiver) {
		return
	}
	statement := shiftStatement(call, receiver.Text())
	if statement == nil {
		return
	}
	body := drainBody(context, owner)
	shiftIndex, found := body.positions[statement]
	if !found || body.hasExit {
		return
	}
	length := drainedLength(owner.Expression())
	if length == nil || !ast.IsPropertyAccessExpression(length) || length.Name().Text() != "length" {
		return
	}
	conditionReceiver := ast.SkipOuterExpressions(length.Expression(), ast.OEKAll)
	array := typeChecker.GetSymbolAtLocation(receiver)
	if !ast.IsIdentifier(conditionReceiver) ||
		array == nil ||
		array != typeChecker.GetSymbolAtLocation(conditionReceiver) ||
		!couldBeUnbounded(receiver, length, typeChecker) ||
		collections.ArraySizeBound(receiver, typeChecker, 0, true) <= collections.SmallLiteralLimit ||
		isSmallLocalDrain(context, receiver, array) ||
		hasTerminalClear(body, shiftIndex, array, typeChecker) ||
		hasAdjacentLeadingClear(body.statements, shiftIndex, array, typeChecker) ||
		hasSmallCounterGuard(context, body.statements, shiftIndex, owner) {
		return
	}
	context.Report(method.Name(), drainRuleID,
		"Removing the first item repeatedly can move the remaining indexed elements on every iteration.",
		"Measure with realistic queue sizes. An alternate queue or head index changes when items are removed and released.", nil)
}
