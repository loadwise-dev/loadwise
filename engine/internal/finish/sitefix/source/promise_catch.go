package source

// Fixes promise-return-escapes-catch and floating-promise.

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	backgroundWorkNameRe = jsre.MustCompile(`^(?:publish|emit|notify|track|log|send|dispatch|enqueue|schedule|trigger|broadcast|warm|prefetch|refresh|report)`, "i")
	listenerMethods      = jskit.NewSet("on", "once", "addListener", "addEventListener", "prependListener", "prependOnceListener")
	callbackTimers       = jskit.NewSet("setTimeout", "setInterval", "setImmediate", "queueMicrotask")
)

func isGeneratorFunction(owner *ast.Node) bool {
	if owner == nil {
		return false
	}
	switch owner.Kind {
	case ast.KindFunctionDeclaration:
		return owner.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindFunctionExpression:
		return owner.AsFunctionExpression().AsteriskToken != nil
	case ast.KindMethodDeclaration:
		return owner.AsMethodDeclaration().AsteriskToken != nil
	}
	return false
}

func callsTimer(identifier *ast.Node) bool {
	binding := importedBindingInFile(identifier)
	if binding == nil || binding.Exported == nil {
		return callbackTimers.Has(identifier.Text())
	}
	switch binding.Module {
	case "timers", "node:timers":
		return callbackTimers.Has(*binding.Exported)
	case "process", "node:process":
		return *binding.Exported == "nextTick"
	}
	return false
}

// Awaiting a dropped call only moves its rejection to the callback's own promise.
func callbackPromiseIgnored(owner *ast.Node) bool {
	if !ast.IsArrowFunction(owner) && !ast.IsFunctionExpression(owner) {
		return false
	}
	callback := sharedmisc.OutermostExpression(owner)
	call := tsx.Parent(callback)
	if call == nil || (!ast.IsCallExpression(call) && !ast.IsNewExpression(call)) {
		return false
	}
	arguments := call.Arguments()
	if !slices.Contains(arguments, callback) {
		return false
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsNewExpression(call) {
		return arguments[0] == callback && ast.IsIdentifier(callee) && callee.Text() == "Promise"
	}
	if ast.IsIdentifier(callee) {
		return arguments[0] == callback && callsTimer(callee)
	}
	method, known := coresyntaxast.StaticMemberName(callee)
	if !known {
		return false
	}
	if method == "schedule" && len(arguments) > 1 && arguments[1] == callback {
		receiver := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
		return ast.IsIdentifier(receiver) && (receiver.Text() == "cron" || receiver.Text() == "nodeCron")
	}
	return listenerMethods.Has(method) ||
		(arguments[0] == callback && (callbackTimers.Has(method) || method == "nextTick" || method == "forEach"))
}

func guardingCatchOf(statement *ast.Node) *ast.Node {
	child := statement
	for parent := tsx.Parent(child); parent != nil && !ast.IsFunctionLike(parent); child, parent = parent, tsx.Parent(parent) {
		if ast.IsTryStatement(parent) {
			ts := parent.AsTryStatement()
			if child == ts.TryBlock && ts.CatchClause != nil {
				return ts.CatchClause
			}
		}
	}
	return nil
}

func containsCallMatching(node *ast.Node, matches func(*ast.Node) bool) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsCallExpression(node) && matches(node) {
		return true
	}
	found := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if found || ast.IsFunctionLike(child) {
			return
		}
		if ast.IsCallExpression(child) && matches(child) {
			found = true
			return
		}
		tsx.ForEachChild(child, visit)
	}
	tsx.ForEachChild(node, visit)
	return found
}

func catchRepeatsEscapedCall(source *ast.SourceFile, statement *ast.Node) bool {
	if statement.Expression() == nil {
		return false
	}
	value := ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
	guard := guardingCatchOf(statement)
	if guard == nil || !ast.IsCallExpression(value) {
		return false
	}
	repeatedCallees := jskit.NewSet(nodeText(source, value.Expression()))
	for _, arg := range value.Arguments() {
		if ast.IsIdentifier(arg) {
			repeatedCallees.Add(arg.Text())
		}
	}
	return containsCallMatching(guard.AsCatchClause().Block, func(call *ast.Node) bool {
		return repeatedCallees.Has(nodeText(source, ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)))
	})
}

func switchAlwaysThrows(statement *ast.Node, tailThrows bool) bool {
	clauses := statement.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes
	hasDefault := false
	for _, c := range clauses {
		if ast.IsDefaultClause(c) {
			hasDefault = true
			break
		}
	}
	if !tailThrows && !hasDefault {
		return false
	}
	for i := len(clauses) - 1; i >= 0; i-- {
		if !statementsAlwaysThrow(tsx.Statements(clauses[i]), tailThrows) {
			return false
		}
		tailThrows = true
	}
	return true
}

func statementsAlwaysThrow(steps []*ast.Node, tailThrows bool) bool {
	for i := len(steps) - 1; i >= 0; i-- {
		step := steps[i]
		switch {
		case ast.IsThrowStatement(step):
			tailThrows = true
		case ast.IsBlock(step):
			tailThrows = statementsAlwaysThrow(tsx.Statements(step), tailThrows)
		case ast.IsIfStatement(step):
			ifs := step.AsIfStatement()
			elseThrows := tailThrows
			if ifs.ElseStatement != nil {
				elseThrows = statementsAlwaysThrow([]*ast.Node{ifs.ElseStatement}, tailThrows)
			}
			tailThrows = statementsAlwaysThrow([]*ast.Node{ifs.ThenStatement}, tailThrows) && elseThrows
		case ast.IsSwitchStatement(step):
			tailThrows = switchAlwaysThrows(step, tailThrows)
		case !ast.IsExpressionStatement(step) && !ast.IsVariableStatement(step) && !ast.IsEmptyStatement(step):
			tailThrows = false
		}
	}
	return tailThrows
}

func mayRecoverLocally(statement *ast.Node) bool {
	child := statement
	for parent := tsx.Parent(child); parent != nil && !ast.IsFunctionLike(parent); child, parent = parent, tsx.Parent(parent) {
		if !ast.IsTryStatement(parent) {
			continue
		}
		ts := parent.AsTryStatement()
		if ts.FinallyBlock != nil {
			return true
		}
		if child != ts.TryBlock || ts.CatchClause == nil {
			continue
		}
		if !statementsAlwaysThrow(tsx.Statements(ts.CatchClause.AsCatchClause().Block), false) {
			return true
		}
	}
	return false
}

func outermostExpr(node *ast.Node) *ast.Node {
	current := node
	for parent := tsx.Parent(current); parent != nil && ast.IsOuterExpression(parent, ast.OEKAll) && tsx.Unreparse(parent.Expression()) == current; parent = tsx.Parent(current) {
		current = parent
	}
	return current
}

func hasDownstreamRecovery(statement *ast.Node) bool {
	enclosing := fixkit.Ancestor(tsx.Parent(statement), ast.IsFunctionLike)
	if enclosing == nil {
		return false
	}
	handler := outermostExpr(enclosing)
	thenCall := tsx.Parent(handler)
	if thenCall == nil || !ast.IsCallExpression(thenCall) || len(thenCall.Arguments()) == 0 ||
		thenCall.Arguments()[0] != handler || !ast.IsPropertyAccessExpression(thenCall.Expression()) ||
		propertyName(thenCall.Expression()) != "then" {
		return false
	}
	chain := outermostExpr(thenCall)
	member := tsx.Parent(chain)
	if member == nil || !ast.IsPropertyAccessExpression(member) || member.Expression() != chain ||
		propertyName(member) != "catch" {
		return false
	}
	catcher := tsx.Parent(member)
	if catcher == nil || !ast.IsCallExpression(catcher) || catcher.Expression() != member || len(catcher.Arguments()) == 0 {
		return false
	}
	fallback := sharedmisc.UnwrapExpression(catcher.Arguments()[0])
	if fallback == nil || (!ast.IsArrowFunction(fallback) && !ast.IsFunctionExpression(fallback)) {
		return false
	}
	return containsCallMatching(fallback.Body(), func(*ast.Node) bool { return true }) && mayRecoverLocally(statement)
}

func returnAwaitFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	statement := enclosingStatement(input.Node)
	if statement == nil || !ast.IsReturnStatement(statement) || statement.Expression() == nil {
		return nil
	}
	value := tsx.Unreparse(statement.Expression())
	if !ast.IsCallExpression(value) && !ast.IsIdentifier(value) {
		return nil
	}
	// Awaiting a stored promise after a transaction commit is too late,
	// even when the catch has a contextual reason for handling other errors.
	if ast.IsIdentifier(value) && ast.IsBlock(statement.Parent) {
		steps := tsx.Statements(statement.Parent)
		index := slices.Index(steps, statement)
		if index > 0 && containsCallMatching(steps[index-1], func(call *ast.Node) bool {
			name, ok := coresyntaxast.StaticMemberName(call.Expression())
			return ok && name == "commitTransaction" && ast.IsAwaitExpression(call.Parent)
		}) {
			return nil
		}
	}
	if hasDownstreamRecovery(statement) || catchRepeatsEscapedCall(source, statement) {
		return nil
	}
	guarded := false
	closesIterator := false
	child := statement
	for parent := tsx.Parent(child); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			if !guarded || isGeneratorFunction(parent) || !hasAsyncModifier(parent) {
				return nil
			}
			note := "Rejected promises will now run this catch handler. Verify its recovery, response-writing, logging and retry behavior."
			if closesIterator {
				note += " The surrounding for...of loop now closes its iterator after the promise settles, which matters only for generators with cleanup."
			}
			at := nodeStart(source, value)
			insert := "await "
			if at == nodeStart(source, statement)+len("return") {
				insert = " await "
			}
			return &sitefix.Result{
				Edits:          []sitefix.Edit{{Start: at, End: at, NewText: insert}},
				RequiresReview: true,
				Note:           note,
			}
		}
		if ast.IsForOfStatement(parent) {
			closesIterator = true
		}
		if ast.IsBlock(parent) && declaresDisposable(parent) {
			return nil
		}
		if ast.IsTryStatement(parent) {
			ts := parent.AsTryStatement()
			if ts.FinallyBlock != nil {
				return nil
			}
			if ts.CatchClause != nil && child == ts.TryBlock {
				guarded = true
			}
		}
	}
	return nil
}

func isAssignmentToName(node *ast.Node, name string) bool {
	if ast.IsForOfStatement(node) || ast.IsForInStatement(node) {
		return coresyntaxast.AssignmentTargetNames(node.AsForInOrOfStatement().Initializer, nil, nil).Has(name)
	}
	var target *ast.Node
	if ast.IsBinaryExpression(node) {
		bin := node.AsBinaryExpression()
		if bin.OperatorToken.Kind >= ast.KindFirstAssignment && bin.OperatorToken.Kind <= ast.KindLastAssignment {
			target = bin.Left
		}
	} else if ast.IsPrefixUnaryExpression(node) {
		target = node.AsPrefixUnaryExpression().Operand
	} else if ast.IsPostfixUnaryExpression(node) {
		target = node.AsPostfixUnaryExpression().Operand
	}
	return target != nil && coresyntaxast.AssignmentTargetNames(target, nil, nil).Has(name)
}

func changesMeaningInLoop(callback *ast.Node, parameterName string) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if found {
			return
		}
		if ast.IsReturnStatement(child) || child.Kind == ast.KindThisKeyword {
			found = true
		} else if ast.IsIdentifier(child) && child.Text() == "arguments" && !ast.IsArrowFunction(callback) {
			found = true
		} else if isAssignmentToName(child, parameterName) {
			found = true
		}
		if found || (ast.IsFunctionLike(child) && !ast.IsArrowFunction(child)) {
			return
		}
		tsx.ForEachChild(child, visit)
	}
	visit(callback.Body())
	return found
}

func forEachToForOf(source *ast.SourceFile, node *ast.Node) *sitefix.Result {
	if node == nil {
		return nil
	}
	access := tsx.Parent(node)
	if access == nil || !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	call := tsx.Parent(access)
	if call == nil || !ast.IsCallExpression(call) || propertyName(access) != "forEach" || ast.IsOptionalChain(call) || len(call.Arguments()) != 1 {
		return nil
	}
	callback := call.Arguments()[0]
	if (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) || !hasAsyncModifier(callback) {
		return nil
	}
	params := tsx.Parameters(callback)
	if len(params) != 1 {
		return nil
	}
	p := params[0].AsParameterDeclaration()
	if !ast.IsIdentifier(p.Name()) || p.Initializer != nil || p.DotDotDotToken != nil {
		return nil
	}
	parent := tsx.Parent(call)
	if parent == nil || !ast.IsExpressionStatement(parent) {
		return nil
	}
	owner := fixkit.Ancestor(parent, ast.IsFunctionLike)
	if owner == nil || !hasAsyncModifier(owner) || isGeneratorFunction(owner) || callbackPromiseIgnored(owner) {
		return nil
	}
	name := p.Name().Text()
	if mentionsName(access.Expression(), name) || changesMeaningInLoop(callback, name) {
		return nil
	}
	expr := nodeText(source, callback.Body())
	var body string
	if ast.IsBlock(callback.Body()) {
		body = expr
	} else {
		awaited := "await (" + expr + ")"
		if ast.IsAwaitExpression(callback.Body()) {
			awaited = expr
		} else if ast.IsCallExpression(callback.Body()) {
			awaited = "await " + expr
		}
		body = "{ " + awaited + "; }"
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   nodeStart(source, parent),
			End:     parent.End(),
			NewText: "for (const " + name + " of " + nodeText(source, access.Expression()) + ") " + body,
		}},
		RequiresReview: true,
		Note:           "The items now run one after another and the function waits for them, so a rejection reaches the caller. Use Promise.all over a map if they are independent and may run together.",
	}
}

func awaitFloatingCall(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	if fix := forEachToForOf(source, input.Node); fix != nil {
		return fix
	}
	statement := enclosingStatement(input.Node)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	call := ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
	if call == nil || !ast.IsCallExpression(call) || nodeStart(source, call) != nodeStart(source, input.Node) {
		return nil
	}
	owner := fixkit.Ancestor(statement, ast.IsFunctionLike)
	if owner == nil || !hasAsyncModifier(owner) || isGeneratorFunction(owner) || callbackPromiseIgnored(owner) {
		return nil
	}
	iter, hasIter := enclosingIteration(statement)
	inLoop := hasIter && iter.callback == nil
	looksLikeBackground := backgroundWorkNameRe.Test(calleeNameOf(call, skipOuter))
	// An unhandled rejection proves the need to handle errors, but awaiting the call also changes ordering.
	requiresReview := inLoop || looksLikeBackground || jsv.Truthy(input.Finding.Get("contextualReason")) ||
		input.Finding.Get("confidenceReason") == evidence.DiscardedRejection
	note := "The caller now waits for this call and receives its rejection instead of carrying on before it finishes."
	if inLoop {
		note = "Each iteration now waits for this call before the next one starts. Use Promise.all if the calls are independent and may run together."
	} else if requiresReview {
		note = "The caller now waits for this call and receives its rejection. Confirm it was not meant to run in the background; if it was, use `void` with `.catch(handler)` instead."
	}
	at := nodeStart(source, call)
	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: at, End: at, NewText: "await "}},
		RequiresReview: requiresReview,
		Note:           note,
	}
}

var floatingPromiseFix = fixkit.RequireReview(
	"The caller now waits for the call and receives its rejection, which changes ordering and error handling.",
	awaitFloatingCall,
	nil,
)

// declaresDisposable: a statement of the block is a `using` declaration.
func declaresDisposable(block *ast.Node) bool {
	for _, statement := range tsx.Statements(block) {
		if ast.IsVariableStatement(statement) && (statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsUsing) != 0 {
			return true
		}
	}
	return false
}
