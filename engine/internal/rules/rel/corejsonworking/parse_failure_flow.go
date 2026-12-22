// Decide whether an identified write can run after the parse fallback.
package corejsonworking

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// canUseCall: readCall is the optional second argument; nil when omitted.
type canUseCall func(call *ast.Node, readCall *ast.Node) bool

func guardedWrite(site *model.Site, write *ast.Node, typeChecker *checker.Checker) bool {
	if site.Guards.Len() == 0 || coreboundary.ExecutedOwner(write) != site.Owner || startOf(write) < site.Fallback.End() {
		return false
	}
	for node := write; tsx.Parent(node) != nil && !coreboundary.IsFunctionNode(tsx.Parent(node)); node = tsx.Parent(node) {
		branch := tsx.Parent(node)
		if !ast.IsIfStatement(branch) ||
			(tsx.Unreparse(branch.AsIfStatement().ThenStatement) != node && tsx.Unreparse(branch.AsIfStatement().ElseStatement) != node) {
			continue
		}
		condition := unwrapped(branch.Expression())
		negated := ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
		flag := condition
		if negated {
			flag = unwrapped(condition.AsPrefixUnaryExpression().Operand)
		}
		if !ast.IsIdentifier(flag) {
			continue
		}
		declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(flag))
		if declaration == nil {
			continue
		}
		if failure, hasFailure := site.Guards.Get(declaration); hasFailure &&
			(failure != negated) != (branch.AsIfStatement().ThenStatement == node) {
			return true
		}
	}
	return false
}

func runsUnconditionally(read *ast.Node, boundary *ast.Node) bool {
	for node := read; node != boundary; node = tsx.Parent(node) {
		parent := tsx.Parent(node)
		if parent == nil || ast.IsOptionalChain(node) {
			return false
		}
		if coreboundary.IsFunctionNode(node) && ast.HasSyntacticModifier(node, ast.ModifierFlagsAsync) {
			return false
		}
		if ast.IsConditionalExpression(parent) && tsx.Unreparse(parent.AsConditionalExpression().Condition) != node {
			return false
		}
		if ast.IsBinaryExpression(parent) &&
			tsx.Unreparse(parent.AsBinaryExpression().Right) == node &&
			isShortCircuitOperator(parent.AsBinaryExpression().OperatorToken.Kind) {
			return false
		}
	}
	return true
}

func isShortCircuitOperator(kind ast.Kind) bool {
	return kind == ast.KindAmpersandAmpersandToken ||
		kind == ast.KindBarBarToken ||
		kind == ast.KindQuestionQuestionToken ||
		kind == ast.KindAmpersandAmpersandEqualsToken ||
		kind == ast.KindBarBarEqualsToken ||
		kind == ast.KindQuestionQuestionEqualsToken
}

// isStatementContainer is `ts.isBlock(node) || ts.isSourceFile(node) || ts.isModuleBlock(node)`.
func isStatementContainer(node *ast.Node) bool {
	return ast.IsBlock(node) || ast.IsSourceFile(node) || ast.IsModuleBlock(node)
}

func hasContinuation(start *ast.Node, write *ast.Node, typeChecker *checker.Checker) bool {
	for node := start; tsx.Parent(node) != nil && !coreboundary.IsFunctionNode(node); node = tsx.Parent(node) {
		if ast.IsTryStatement(node) && node.AsTryStatement().FinallyBlock != nil &&
			!coreresource.Within(write, node) && mayExit(node.AsTryStatement().FinallyBlock, typeChecker, nil) {
			return false
		}
		container := tsx.Parent(node)
		if !ast.IsStatement(node) || !isStatementContainer(container) {
			continue
		}
		statements := tsx.Statements(container)
		var next *ast.Node
		for _, statement := range statements {
			if coreresource.Within(write, statement) {
				next = statement
				break
			}
		}
		if next == node {
			continue
		}
		if next != nil && next.Pos() < node.End() {
			return false
		}
		for _, sibling := range statements {
			if sibling.Pos() >= node.End() && (next == nil || sibling.End() <= next.Pos()) && mayExit(sibling, typeChecker, nil) {
				return false
			}
		}
		if next != nil {
			return !mayExit(next, typeChecker, write)
		}
	}
	return false
}

func readBeforeWrite(read *ast.Node, write *ast.Node, typeChecker *checker.Checker) bool {
	if coreboundary.ExecutedOwner(read) != coreboundary.ExecutedOwner(write) {
		return false
	}
	for _, argument := range tsx.Arguments(write) {
		if coreresource.Within(read, argument) {
			return runsUnconditionally(read, write)
		}
	}
	statement := tsx.FindAncestor(read, ast.IsStatement)
	if statement == nil || (!ast.IsVariableStatement(statement) && !ast.IsExpressionStatement(statement)) {
		return false
	}
	block := tsx.Parent(statement)
	return isStatementContainer(block) &&
		statement.End() <= startOf(write) &&
		coreresource.Within(write, block) &&
		runsUnconditionally(read, statement) &&
		!mayExit(statement, typeChecker, nil) &&
		hasContinuation(statement, write, typeChecker)
}

func argumentsMayExit(call *ast.Node, typeChecker *checker.Checker) bool {
	// Argument evaluation can stop execution before the callee is invoked.
	for _, argument := range tsx.Arguments(call) {
		if mayExit(argument, typeChecker, nil) {
			return true
		}
	}
	return false
}

// Follow called write helpers up to a call site where the read ran first.
func feeds(write *ast.Node, reads []*ast.Node, scan *model.Scan, canUse canUseCall, depth int) bool {
	if argumentsMayExit(write, scan.Checker) {
		return false
	}
	for _, read := range reads {
		if readBeforeWrite(read, write, scan.Checker) && canUse(write, read) {
			return true
		}
	}
	if !canUse(write, nil) {
		return false
	}
	owner := coreboundary.ExecutedOwner(write)
	if owner == nil || !directBodyCall(write, owner, scan.Checker) || depth >= coreboundary.MaxCallerDepth {
		return false
	}
	for _, call := range coreboundary.CallSites(owner, scan) {
		if feeds(call, reads, scan, canUse, depth+1) {
			return true
		}
	}
	return false
}

func opposedBranches(read *ast.Node, write *ast.Node) bool {
	for branch := tsx.Parent(read); branch != nil && !coreboundary.IsFunctionNode(branch); branch = tsx.Parent(branch) {
		if !ast.IsIfStatement(branch) || branch.AsIfStatement().ElseStatement == nil {
			continue
		}
		thenStatement := branch.AsIfStatement().ThenStatement
		elseStatement := branch.AsIfStatement().ElseStatement
		if (coreresource.Within(read, thenStatement) && coreresource.Within(write, elseStatement)) ||
			(coreresource.Within(read, elseStatement) && coreresource.Within(write, thenStatement)) {
			return true
		}
	}
	return false
}

type controllingFlagResult struct {
	declaration *ast.Node
	when        bool
}

func controllingFlag(node *ast.Node, scan *model.Scan) *controllingFlagResult {
	for branch := tsx.Parent(node); branch != nil && !coreboundary.IsFunctionNode(branch); node, branch = branch, tsx.Parent(branch) {
		if !ast.IsIfStatement(branch) ||
			(tsx.Unreparse(branch.AsIfStatement().ThenStatement) != node && tsx.Unreparse(branch.AsIfStatement().ElseStatement) != node) {
			continue
		}
		condition := unwrapped(branch.Expression())
		negated := ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
		flag := condition
		if negated {
			flag = unwrapped(condition.AsPrefixUnaryExpression().Operand)
		}
		if !ast.IsIdentifier(flag) {
			continue
		}
		declaration := firstDeclaration(scan.Checker.GetSymbolAtLocation(flag))
		if declaration == nil {
			continue
		}
		if (ast.IsParameterDeclaration(declaration) && coreboundary.StableParameter(declaration, scan)) ||
			(ast.IsVariableDeclaration(declaration) && coresyntaxast.IsConstDeclaration(declaration)) {
			return &controllingFlagResult{declaration: declaration, when: (branch.AsIfStatement().ThenStatement == node) != negated}
		}
	}
	return nil
}

func opposingFlags(read *ast.Node, write *ast.Node, scan *model.Scan) bool {
	readFlag := controllingFlag(read, scan)
	if readFlag == nil {
		return false
	}
	writeFlag := controllingFlag(write, scan)
	return writeFlag != nil && writeFlag.declaration == readFlag.declaration && writeFlag.when != readFlag.when
}

func followsContinuingFallback(site *model.Site, call *ast.Node, scan *model.Scan, canUse canUseCall, depth int) bool {
	if !canUse(call, nil) || argumentsMayExit(call, scan.Checker) {
		return false
	}
	if coreboundary.ExecutedOwner(call) == site.Owner {
		continuation := site.Report
		if ast.IsCatchClause(site.Fallback.Parent) {
			continuation = site.Fallback
		}
		return startOf(call) >= site.Fallback.End() &&
			!opposedBranches(site.Report, call) &&
			!opposingFlags(site.Report, call, scan) &&
			hasContinuation(continuation, call, scan.Checker) &&
			!guardedWrite(site, call, scan.Checker)
	}
	owner := coreboundary.ExecutedOwner(call)
	if owner == nil || !directBodyCall(call, owner, scan.Checker) || depth >= coreboundary.MaxCallerDepth {
		return false
	}
	for _, caller := range coreboundary.CallSites(owner, scan) {
		if followsContinuingFallback(site, caller, scan, canUse, depth+1) {
			return true
		}
	}
	return false
}

func writesDuringFallback(site *model.Site, call *ast.Node, scan *model.Scan, canUse canUseCall, depth int) bool {
	if !canUse(call, nil) || argumentsMayExit(call, scan.Checker) {
		return false
	}
	if coreresource.Within(call, site.Fallback) {
		executed := false
		coresyntaxast.ForEachExecutedNode(site.Fallback, func(node *ast.Node) {
			if node == call {
				executed = true
			}
		})
		if executed {
			return !mayExit(site.Fallback, scan.Checker, call)
		}
	}
	owner := coreboundary.ExecutedOwner(call)
	if owner == nil || depth >= coreboundary.MaxCallerDepth || !directBodyCall(call, owner, scan.Checker) {
		return false
	}
	for _, caller := range coreboundary.CallSites(owner, scan) {
		if writesDuringFallback(site, caller, scan, canUse, depth+1) {
			return true
		}
	}
	return false
}

// awaitedCalls keeps the calls whose result is awaited.
func awaitedCalls(calls []*ast.Node) []*ast.Node {
	awaited := []*ast.Node{}
	for _, call := range calls {
		if ast.IsAwaitExpression(tsx.Parent(coreboundary.Outermost(call))) {
			awaited = append(awaited, call)
		}
	}
	return awaited
}

// canUse is the optional fourth argument; nil stands for `() => true`.
func followsFailure(site *model.Site, write *model.Write, scan *model.Scan, canUse canUseCall) bool {
	if canUse == nil {
		canUse = func(*ast.Node, *ast.Node) bool { return true }
	}
	call := write.Call
	if coreresource.Within(call, site.Region) || !coreboundary.IsLive(call, scan) {
		return false
	}
	if writesDuringFallback(site, call, scan, canUse, 0) {
		return true
	}
	if coreresource.Within(call, site.Fallback) {
		return false
	}
	if coreboundary.ExecutedOwner(call) == site.Owner || (site.Owner != nil && coreresource.Within(call, site.Owner)) {
		return site.Continues && followsContinuingFallback(site, call, scan, canUse, 0)
	}
	if (!site.ReturnsDefault && !site.ModuleState) || site.Owner == nil {
		return false
	}
	var attempt *ast.Node
	if site.Fallback.Parent != nil {
		attempt = site.Fallback.Parent.Parent
	}
	if attempt != nil && ast.IsTryStatement(attempt) && attempt.AsTryStatement().FinallyBlock != nil &&
		mayExit(attempt.AsTryStatement().FinallyBlock, scan.Checker, nil) {
		return false
	}
	owner := site.Owner
	reads := coreboundary.CallSites(owner, scan)
	if len(reads) > 0 {
		completedReads := reads
		if site.AsyncFallback {
			completedReads = awaitedCalls(reads)
		}
		return feeds(call, completedReads, scan, canUse, 0)
	}
	if !site.ReturnsDefault || site.AsyncFallback || !canUse(call, nil) || argumentsMayExit(call, scan.Checker) ||
		!coreboundary.IsPublic(owner, scan) {
		return false
	}
	for _, enclosing := range coreboundary.EnclosingFunctions(call) {
		if coreboundary.IsPublic(enclosing, scan) {
			return true
		}
	}
	return false
}
