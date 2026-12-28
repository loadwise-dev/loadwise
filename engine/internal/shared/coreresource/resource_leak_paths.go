package coreresource

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormcartesian2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ReleaseCoverage is the TS `ReleaseCoverage` interface. The TS keeps it module-private, but the dependent unit
// R-rel-core-resource builds it to call ProtectedReleaseScope, so it is exported here.
type ReleaseCoverage struct {
	AcquisitionEnd    int
	ReleasedBranches  map[*ast.Node]bool
	ReleaseCalls      map[*ast.Node]bool
	CatchReleaseCalls map[*ast.Node]bool
	References        []*ast.Node
	Checker           *checker.Checker
}

func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// A function that uses the resource may run any time later, so it owns the resource from then on.
func InsideNestedFunction(node *ast.Node, container *ast.Node) bool {
	for current := tsx.Parent(node); current != nil && current != container; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) {
			return true
		}
	}
	return false
}

func isCaughtThrow(node *ast.Node, container *ast.Node) bool {
	child, parent := node, tsx.Parent(node)
	for parent != nil && parent != container {
		if ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == child && parent.AsTryStatement().CatchClause != nil {
			return true
		}
		child, parent = parent, tsx.Parent(parent)
	}
	return false
}

func releasedBeforeExit(exit *ast.Node, cleanup []*ast.Node, container *ast.Node) bool {
	for child := exit; child != container && tsx.Parent(child) != nil; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if !ast.IsBlock(parent) {
			continue
		}
		childStart := tsx.Start(ast.GetSourceFileOfNode(child), child)
		for _, release := range cleanup {
			if tsx.Parent(release) == parent && release.End() <= childStart {
				return true
			}
		}
	}
	return false
}

// An exit in the other branch of an if that holds the acquisition runs only when no checkout happened.
func inSiblingBranch(exit *ast.Node, statement *ast.Node) bool {
	child, parent := exit, tsx.Parent(exit)
	for parent != nil {
		if ast.IsIfStatement(parent) && heldByOtherBranch(parent.AsIfStatement(), child, statement) {
			return true
		}
		child, parent = parent, tsx.Parent(parent)
	}
	return false
}

// heldByOtherBranch reports whether branch is one branch of the if and statement sits inside the other one.
func heldByOtherBranch(ifStatement *ast.IfStatement, branch *ast.Node, statement *ast.Node) bool {
	thenStatement, elseStatement := ifStatement.ThenStatement, ifStatement.ElseStatement
	if branch != thenStatement && branch != elseStatement {
		return false
	}
	other := thenStatement
	if branch == thenStatement {
		other = elseStatement
	}
	return other != nil && statement.Pos() >= other.Pos() && statement.End() <= other.End()
}

func jumpsPastRelease(node *ast.Node, container *ast.Node) bool {
	if !ast.IsBreakStatement(node) && !ast.IsContinueStatement(node) {
		return false
	}
	label := node.Label()
	for owner := tsx.Parent(node); owner != nil; owner = tsx.Parent(owner) {
		if owner == container {
			return true
		}
		var matches bool
		if label != nil {
			matches = ast.IsLabeledStatement(owner) && owner.Label().Text() == label.Text()
		} else {
			matches = ast.IsIterationStatement(owner, false) || (ast.IsBreakStatement(node) && ast.IsSwitchStatement(owner))
		}
		if matches {
			return false
		}
	}
	return false
}

func ExitsBeforeRelease(statement *ast.Node, release *ast.Node, container *ast.Node, alternateCleanups []*ast.Node) bool {
	start := statement.End()
	end := tsx.Start(ast.GetSourceFileOfNode(release), release)
	exits := false
	relmisc.WalkNodes(container, func(node *ast.Node) bool {
		if exits || node.Pos() < start || node.End() > end {
			return false
		}
		abrupt := jumpsPastRelease(node, container) ||
			ast.IsReturnStatement(node) ||
			(ast.IsThrowStatement(node) && !isCaughtThrow(node, container))
		if abrupt &&
			!InsideNestedFunction(node, container) &&
			!inSiblingBranch(node, statement) &&
			!releasedBeforeExit(node, alternateCleanups, container) {
			exits = true
		}
		return false
	}, nil)
	return exits
}

func cleanupScope(release *ast.Node, container *ast.Node) *ast.Node {
	protection := release
	child, parent := release, tsx.Parent(release)
	for parent != nil && parent != container {
		if ast.IsTryStatement(parent) && parent.AsTryStatement().FinallyBlock == child {
			protection = parent
		}
		child, parent = parent, tsx.Parent(parent)
	}
	return protection
}

func checksOwnedCheckout(expression *ast.Node, references []*ast.Node) bool {
	condition := skipOuterExpressions(expression)
	return ast.IsIdentifier(condition) && slices.Contains(references, condition)
}

func shortCircuitSkipsRelease(parent *ast.Node, child *ast.Node, typeChecker *checker.Checker, references []*ast.Node) bool {
	if !ast.IsBinaryExpression(parent) || child != tsx.Unreparse(parent.AsBinaryExpression().Right) {
		return false
	}
	left, operatorToken := parent.AsBinaryExpression().Left, parent.AsBinaryExpression().OperatorToken
	switch operatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return !coresyntaxast.StaticTruthy(left, typeChecker) && !checksOwnedCheckout(left, references)
	case ast.KindBarBarToken:
		return !coresyntaxast.StaticFalsy(left, typeChecker)
	case ast.KindQuestionQuestionToken:
		return !coresyntaxast.StaticNullish(left, typeChecker)
	default:
		return false
	}
}

func plainNumericLiteral(expression *ast.Node) bool {
	value := skipOuterExpressions(expression)
	if !ast.IsPrefixUnaryExpression(value) {
		return false
	}
	prefix := value.AsPrefixUnaryExpression()
	return (prefix.Operator == ast.KindPlusToken || prefix.Operator == ast.KindMinusToken) &&
		ast.IsNumericLiteral(skipOuterExpressions(prefix.Operand))
}

func mayBePromise(typ *checker.Type, typeChecker *checker.Checker) bool {
	if typ.IsUnion() {
		return slices.ContainsFunc(typ.Types(), func(member *checker.Type) bool {
			return mayBePromise(member, typeChecker)
		})
	}
	return ormcartesian2.HasPromiseType(typ, typeChecker)
}

func expressionAwaitsPotentialRejection(expression *ast.Node, typeChecker *checker.Checker) bool {
	if expression == nil {
		return false
	}
	awaited := skipOuterExpressions(expression)
	if !ast.IsAwaitExpression(awaited) {
		return false
	}
	operation := skipOuterExpressions(awaited.Expression())
	if ast.IsCallExpression(operation) && requestsql.IsGlobalMethodCall(operation, "Promise", "resolve", typeChecker) {
		arguments := operation.Arguments()
		if len(arguments) == 0 ||
			(len(arguments) == 1 && (relcore.PrimitiveValue(arguments[0], typeChecker) || plainNumericLiteral(arguments[0]))) {
			return false
		}
	}
	return mayBePromise(typeChecker.GetTypeAtLocation(operation), typeChecker)
}

func awaitsPotentialRejection(statement *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsExpressionStatement(statement) {
		return expressionAwaitsPotentialRejection(statement.Expression(), typeChecker)
	}
	if !ast.IsVariableStatement(statement) {
		return false
	}
	return slices.ContainsFunc(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes,
		func(declaration *ast.Node) bool {
			return expressionAwaitsPotentialRejection(declaration.Initializer(), typeChecker)
		})
}

func loopSkipsBody(parent *ast.Node, child *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIterationStatement(parent, false) || child != parent.Statement() {
		return false
	}
	if ast.IsForOfStatement(parent) {
		iterable := skipOuterExpressions(parent.Expression())
		if ast.IsStringLiteralLike(iterable) {
			return len(iterable.Text()) == 0
		}
		return !ast.IsArrayLiteralExpression(iterable) ||
			!slices.ContainsFunc(iterable.AsArrayLiteralExpression().Elements.Nodes, func(element *ast.Node) bool {
				return !ast.IsSpreadElement(element)
			})
	}
	if ast.IsForInStatement(parent) {
		object := skipOuterExpressions(parent.Expression())
		return !ast.IsObjectLiteralExpression(object) ||
			!slices.ContainsFunc(object.AsObjectLiteralExpression().Properties.Nodes, func(property *ast.Node) bool {
				name := property.Name()
				return name != nil && !ast.IsComputedPropertyName(name) && name.Text() != "__proto__"
			})
	}
	if ast.IsWhileStatement(parent) {
		return !coresyntaxast.StaticTruthy(parent.Expression(), typeChecker)
	}
	if !ast.IsForStatement(parent) {
		return false
	}
	condition := parent.AsForStatement().Condition
	return condition != nil && !coresyntaxast.StaticTruthy(condition, typeChecker)
}

type cleanupResult string

const (
	cleanupContinues   cleanupResult = "continues"
	cleanupReleased    cleanupResult = "released"
	cleanupInterrupted cleanupResult = "interrupted"
)

// ownedGuardValue returns the guard's static value and whether it has one (the TS `undefined` is known == false).
func ownedGuardValue(expression *ast.Node, coverage *ReleaseCoverage) (value bool, known bool) {
	condition := skipOuterExpressions(expression)
	if checksOwnedCheckout(condition, coverage.References) {
		return true, true
	}
	if ast.IsPrefixUnaryExpression(condition) &&
		condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
		checksOwnedCheckout(condition.AsPrefixUnaryExpression().Operand, coverage.References) {
		return false, true
	}
	if coresyntaxast.StaticTruthy(condition, coverage.Checker) {
		return true, true
	}
	if coresyntaxast.StaticFalsy(condition, coverage.Checker) {
		return false, true
	}
	return false, false
}

func branchCleanupOutcome(statement *ast.Node, coverage *ReleaseCoverage, catchesRejection bool) cleanupResult {
	ifStatement := statement.AsIfStatement()
	expression, thenStatement, elseStatement := ifStatement.Expression, ifStatement.ThenStatement, ifStatement.ElseStatement
	if !catchesRejection && expressionAwaitsPotentialRejection(expression, coverage.Checker) {
		return cleanupInterrupted
	}
	guard, guardKnown := ownedGuardValue(expression, coverage)
	alternate := func() cleanupResult {
		if elseStatement != nil {
			return cleanupOutcome(elseStatement, coverage, catchesRejection)
		}
		return cleanupContinues
	}
	if guardKnown && !guard {
		return alternate()
	}
	whenTrue := cleanupOutcome(thenStatement, coverage, catchesRejection)
	if (guardKnown && guard) || whenTrue == cleanupInterrupted {
		return whenTrue
	}
	whenFalse := alternate()
	if whenFalse == cleanupInterrupted {
		return whenFalse
	}
	if whenTrue == cleanupReleased && whenFalse == cleanupReleased {
		return cleanupReleased
	}
	return cleanupContinues
}

func cleanupOutcome(statement *ast.Node, coverage *ReleaseCoverage, catchesRejection bool) cleanupResult {
	if statement.End() <= coverage.AcquisitionEnd {
		return cleanupContinues
	}
	if singleRelease(statement, coverage.ReleaseCalls, coverage.Checker) {
		return cleanupReleased
	}
	if ast.IsReturnStatement(statement) {
		return cleanupInterrupted
	}
	if ast.IsThrowStatement(statement) {
		if catchesRejection {
			return cleanupReleased
		}
		return cleanupInterrupted
	}
	if !catchesRejection && awaitsPotentialRejection(statement, coverage.Checker) {
		return cleanupInterrupted
	}
	if ast.IsBlock(statement) {
		return precedingCleanup(tsx.Statements(statement), coverage, catchesRejection, nil)
	}
	if ast.IsIfStatement(statement) {
		return branchCleanupOutcome(statement, coverage, catchesRejection)
	}
	// An empty nested finally does not change the exit from its try body.
	if ast.IsTryStatement(statement) {
		tryStatement := statement.AsTryStatement()
		if tryStatement.CatchClause == nil && tryStatement.FinallyBlock != nil && len(tsx.Statements(tryStatement.FinallyBlock)) == 0 {
			return precedingCleanup(tsx.Statements(tryStatement.TryBlock), coverage, catchesRejection, nil)
		}
	}
	return cleanupContinues
}

// stopAt is nil where the TS omits it.
func precedingCleanup(statements []*ast.Node, coverage *ReleaseCoverage, catchesRejection bool, stopAt *ast.Node) cleanupResult {
	for _, statement := range statements {
		if statement == stopAt {
			break
		}
		outcome := cleanupOutcome(statement, coverage, catchesRejection)
		if outcome != cleanupContinues {
			return outcome
		}
	}
	return cleanupContinues
}

func siblingCatchReleases(block *ast.Node, coverage *ReleaseCoverage) bool {
	owner := tsx.Parent(block)
	if !ast.IsTryStatement(owner) || owner.AsTryStatement().TryBlock != block || owner.AsTryStatement().CatchClause == nil {
		return false
	}
	return singleRelease(owner.AsTryStatement().CatchClause.AsCatchClause().Block, coverage.CatchReleaseCalls, coverage.Checker)
}

type parameterGuardResult struct {
	declaration *ast.Node
	negated     bool
}

// Returns nil where the TS returns undefined.
func parameterGuard(expression *ast.Node, typeChecker *checker.Checker) *parameterGuardResult {
	condition := skipOuterExpressions(expression)
	negated := ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	subject := condition
	if negated {
		subject = skipOuterExpressions(condition.AsPrefixUnaryExpression().Operand)
	}
	if !ast.IsIdentifier(subject) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(subject)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) {
		return nil
	}
	return &parameterGuardResult{declaration: symbol.ValueDeclaration, negated: negated}
}

func IsRequiredReleaseCall(call *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) {
		return false
	}
	arguments := call.Arguments()
	if len(arguments) == 0 {
		return true
	}
	if len(arguments) != 1 {
		return false
	}
	flag := skipOuterExpressions(arguments[0])
	return flag.Kind == ast.KindTrueKeyword ||
		flag.Kind == ast.KindFalseKeyword ||
		coresyntaxast.IsUnshadowedGlobal(flag, "undefined", typeChecker)
}

func singleRelease(statement *ast.Node, releaseCalls map[*ast.Node]bool, typeChecker *checker.Checker) bool {
	direct := statement
	if ast.IsBlock(statement) {
		direct = nil
		if statements := tsx.Statements(statement); len(statements) == 1 {
			direct = statements[0]
		}
	}
	if direct == nil || !releaseCalls[direct] || (!ast.IsExpressionStatement(direct) && !ast.IsReturnStatement(direct)) {
		return false
	}
	var directExpression *ast.Node
	if ast.IsExpressionStatement(direct) {
		directExpression = direct.AsExpressionStatement().Expression
	} else {
		directExpression = direct.AsReturnStatement().Expression
	}
	if directExpression == nil {
		return false
	}
	expression := skipOuterExpressions(directExpression)
	if ast.IsAwaitExpression(expression) {
		expression = skipOuterExpressions(expression.Expression())
	}
	return IsRequiredReleaseCall(expression, typeChecker)
}

func completesPreviousGuard(statement *ast.Node, coverage *ReleaseCoverage) bool {
	parent := tsx.Parent(statement)
	if statement.AsIfStatement().ElseStatement != nil || !ast.IsBlock(parent) {
		return false
	}
	statements := tsx.Statements(parent)
	index := slices.Index(statements, statement) - 1
	if index < 0 || index >= len(statements) {
		return false
	}
	previous := statements[index]
	if previous.End() <= coverage.AcquisitionEnd || !ast.IsIfStatement(previous) || previous.AsIfStatement().ElseStatement != nil {
		return false
	}
	if !singleRelease(previous.AsIfStatement().ThenStatement, coverage.ReleaseCalls, coverage.Checker) ||
		!singleRelease(statement.AsIfStatement().ThenStatement, coverage.ReleaseCalls, coverage.Checker) {
		return false
	}
	earlier := parameterGuard(previous.AsIfStatement().Expression, coverage.Checker)
	current := parameterGuard(statement.AsIfStatement().Expression, coverage.Checker)
	// On the path that skips the first release, nothing executes between these two reads.
	return earlier != nil && current != nil && earlier.declaration == current.declaration && earlier.negated != current.negated
}

func switchSkipsRelease(parent *ast.Node, releasedBranches map[*ast.Node]bool) bool {
	if parent.Kind != ast.KindCaseClause && parent.Kind != ast.KindDefaultClause {
		return false
	}
	releasedBranches[parent] = true
	clauses := tsx.Parent(parent).AsCaseBlock().Clauses.Nodes
	hasDefault := slices.ContainsFunc(clauses, ast.IsDefaultClause)
	allReleased := !slices.ContainsFunc(clauses, func(clause *ast.Node) bool { return !releasedBranches[clause] })
	return !hasDefault || !allReleased
}

// releaseBranches returns the condition, the branch taken when it is true and the other branch (nil when absent), and
// false where the TS returns undefined.
func releaseBranches(parent *ast.Node) (condition *ast.Node, whenTrue *ast.Node, whenFalse *ast.Node, ok bool) {
	if ast.IsIfStatement(parent) {
		ifStatement := parent.AsIfStatement()
		return tsx.Unreparse(ifStatement.Expression), ifStatement.ThenStatement, ifStatement.ElseStatement, true
	}
	if ast.IsConditionalExpression(parent) {
		conditional := parent.AsConditionalExpression()
		return tsx.Unreparse(conditional.Condition), tsx.Unreparse(conditional.WhenTrue), tsx.Unreparse(conditional.WhenFalse), true
	}
	return nil, nil, nil, false
}

// On a normal path or in a finally block, a release in one branch still needs a release in the other. Returns nil
// where the TS returns undefined.
func ProtectedReleaseScope(release *ast.Node, container *ast.Node, coverage *ReleaseCoverage) *ast.Node {
	releasedBranches, references, typeChecker := coverage.ReleasedBranches, coverage.References, coverage.Checker
	protection := cleanupScope(release, container)
	inFinally := protection != release
	boundary := container
	if inFinally {
		boundary = protection
	}
	for child := release; child != boundary; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if inFinally &&
			ast.IsBlock(parent) &&
			precedingCleanup(tsx.Statements(parent), coverage, siblingCatchReleases(parent, coverage), child) == cleanupInterrupted {
			return nil
		}
		if switchSkipsRelease(parent, releasedBranches) {
			return nil
		}
		if shortCircuitSkipsRelease(parent, child, typeChecker, references) || loopSkipsBody(parent, child, typeChecker) {
			return nil
		}
		conditionExpression, whenTrue, whenFalse, ok := releaseBranches(parent)
		if !ok || child == conditionExpression {
			continue
		}
		inTruthyBranch := child == whenTrue
		condition := skipOuterExpressions(conditionExpression)
		// Testing the connection itself covers a nullable checkout whenever it exists.
		if inTruthyBranch && checksOwnedCheckout(condition, references) {
			continue
		}
		if inTruthyBranch && coresyntaxast.StaticTruthy(condition, typeChecker) {
			continue
		}
		if !inTruthyBranch && coresyntaxast.StaticFalsy(condition, typeChecker) {
			continue
		}
		if inTruthyBranch && ast.IsIfStatement(parent) && completesPreviousGuard(parent, coverage) {
			continue
		}
		alternate := whenTrue
		if inTruthyBranch {
			alternate = whenFalse
		}
		releasedBranches[child] = true
		if alternate == nil || !releasedBranches[alternate] {
			return nil
		}
	}
	return protection
}

func ResourceScope(statement *ast.Node) *ast.Node {
	if !coresyntaxast.HasBitMask(statement.AsVariableStatement().DeclarationList.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsNone) {
		return tsx.Parent(statement)
	}
	owner := coresyntaxast.EnclosingFunction(statement)
	if owner != nil && ast.IsFunctionLike(owner) {
		if body := owner.Body(); body != nil && ast.IsBlock(body) {
			return body
		}
	}
	return ast.GetSourceFileOfNode(statement).AsNode()
}
