package corejsonreact

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/corejsonworking"
	callbacks "github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// GuardedFacts: what is held after an `if` only when its guard binding was truthy, and only when it was falsy.
type guardedFacts struct {
	statement  *ast.Node
	symbol     any
	onlyWhen   *jskit.Map[bool, *jskit.Set[any]]
	continuing *bool
}

type runningState struct {
	checker       *checker.Checker
	aliases       *corejsonworking.Aliases
	writersByName corejsonworking.WritersByName
}

type handBack struct {
	call     *ast.Node
	state    any
	guards   *jskit.Map[any, bool]
	selected *selection
}

type selection struct {
	statement *ast.Node
	values    *jskit.Set[corejsonworking.CaseValue]
}

type facts = jskit.Set[any]
type caseValues = jskit.Set[corejsonworking.CaseValue]
type path = corejsonworking.Path
type jump = corejsonworking.Jump

type guardedCompletion struct {
	symbol any
	value  bool
	writes *facts
}

type continuation struct {
	path     *path
	confined *corejsonworking.ConfinedContinue
}

// Callbacks passed straight to a call and awaited async invocations run as part of the function.
// A nested helper that is only declared is checked as a function of its own. A callback that may run
// later sees the aliases known where it is passed, but its changes are not carried back to the caller.
// A call's receiver and a write's target are fixed before computed keys, arguments or values run.
// visit names the state handed back. Return calls whose state had changed on a path there.
func walkRunningCode(
	root *ast.Node,
	state runningState,
	visit func(node *ast.Node) any,
	writtenBy func(node *ast.Node) any,
) *jskit.Set[*ast.Node] {
	typeChecker, aliases, writersByName := state.checker, state.aliases, state.writersByName
	// What the running path has changed. Code that no path reaches is not walked.
	mutated := jskit.NewSet[any]()
	isReachable := true
	// The innermost switched binding and its possible values on the running path.
	var subject *corejsonworking.Subject
	entries := jskit.NewSet[corejsonworking.CaseValue]()
	var runningSwitch *corejsonworking.SwitchBoundary
	exits := corejsonworking.NoExits(nil)
	confinedContinues := make(map[*ast.Node][]*corejsonworking.ConfinedContinue)
	// What awaited callbacks change, which the caller sees only once the wait is over.
	pending := jskit.NewSet[any]()
	var thrown *facts
	pendingByReceiver := make(map[*ast.Node]*facts)
	rejectedByStep := make(map[*ast.Node]*facts)
	changedByStep := make(map[*ast.Node]*facts)
	// Where the running async callback's synchronous prefix ends, and what had changed by then.
	var prefixEnd *ast.Node
	changedInPrefix := jskit.NewSet[any]()
	var writes corejsonworking.CaseWrites
	var normalFinally *guardedCompletion
	var lastGuarded *guardedFacts
	stableGuards := jskit.NewMap[any, bool]()
	var handBacks []handBack
	changedHandBacks := jskit.NewSet[*ast.Node]()

	var walk, dispatch, walkReceiver, walkDeferred, walkLater, walkShortCircuited, walkCases func(*ast.Node)
	var run func(*ast.Node, bool)
	var currentPath func() *path
	var resume func(...*path)
	var walkSkippable func(*ast.Node, func())
	walk = func(node *ast.Node) {
		if !isReachable {
			return
		}
		if ast.IsCallExpression(node) && callbacks.IsMemberReceiver(node) {
			walkReceiver(node)
		} else {
			dispatch(node)
		}
		if node == prefixEnd {
			changedInPrefix = jskit.NewSet(mutated.Values()...)
		}
		leap := corejsonworking.JumpOf(node)
		if leap == nil {
			return
		}
		leaving := currentPath()
		if leaving == nil {
			return
		}
		if leap.Kind == corejsonworking.JumpContinue {
			carried := jskit.NewSet[any]()
			for _, symbol := range leaving.Facts.Values() {
				if corejsonworking.MayReferToItself(symbol, aliases) {
					carried.Add(symbol)
				}
			}
			leaving.Carry = []*corejsonworking.ContinueCarry{{Facts: carried, Guards: stableGuards}}
		}
		corejsonworking.AddExit(exits, *leap, leaving)
		resume()
	}

	dispatch = func(node *ast.Node) {
		isNestedFunction := node != root && ast.IsFunctionLike(node)
		if isNestedFunction && !callbacks.IsCallbackArgument(node) && !callbacks.IsAwaitedAsyncInvocation(node, typeChecker) {
			return
		}
		if isNestedFunction && callbacks.IsNeverCalled(node, typeChecker) {
			return
		}
		switch {
		case node == root:
			run(node, false)
		case callbacks.IsCallbackArgument(node) && !callbacks.FinishesBeforeCallerContinues(node, typeChecker):
			walkDeferred(node)
		case isNestedFunction:
			switch {
			case callbacks.MayRunAfterSiblings(node, typeChecker):
				walkLater(node)
			case callbacks.IsCertainSynchronousCallback(node, typeChecker):
				run(node, true)
			default:
				walkSkippable(node, func() { run(node, true) })
			}
		case corejsonworking.MayBeSkipped(node):
			walkShortCircuited(node)
		case ast.IsCaseBlock(node):
			walkCases(node)
		default:
			run(node, false)
		}
	}

	currentPath = func() *path {
		if !isReachable {
			return nil
		}
		return &path{Facts: jskit.NewSet(mutated.Values()...), Entries: entries}
	}

	// Goes on from where these paths meet. With none of them, nothing after this point runs.
	resume = func(paths ...*path) {
		reached := make([]*path, 0, len(paths))
		for _, candidate := range paths {
			if candidate != nil {
				reached = append(reached, candidate)
			}
		}
		joined := corejsonworking.JoinPaths(reached)
		isReachable = len(reached) > 0
		corejsonworking.ReplaceFacts(mutated, joined.Facts)
		entries = joined.Entries
	}

	// Joins a path that jumped here with the one that ran on.
	arrive := func(arrival *path) {
		if arrival != nil {
			resume(currentPath(), arrival)
		}
	}

	// Keeps the jumps made inside apart, for a construct that all of them pass through.
	walkEnclosed := func(walkPart func(), boundary *corejsonworking.SwitchBoundary) *corejsonworking.Exits {
		outerExits := exits
		enclosed := corejsonworking.NoExits(boundary)
		exits = enclosed
		walkPart()
		exits = outerExits
		return enclosed
	}

	var forgetGuardedWrite func(any)
	noteWrite := func(symbol any) {
		if writes != nil && normalFinally != nil {
			if value, known := stableGuards.Get(normalFinally.symbol); !known || value == normalFinally.value {
				normalFinally.writes.Add(symbol)
			}
		}
		forgetGuardedWrite(symbol)
		if writes == nil {
			return
		}
		if reaching, ok := writes.Get(symbol); ok {
			reaching.Add(entries)
		} else {
			writes.Set(symbol, jskit.NewSet(entries))
		}
	}

	// A later write can add the same fact on the other outcome, even though the guard itself is unchanged.
	forgetGuardedWrite = func(symbol any) {
		if lastGuarded == nil {
			return
		}
		for _, outcome := range []bool{true, false} {
			if held, ok := lastGuarded.onlyWhen.Get(outcome); ok {
				held.Delete(symbol)
			}
		}
	}

	collectWrites := func(walkPart func()) corejsonworking.CaseWrites {
		outerWrites := writes
		collected := jskit.NewMap[any, *jskit.Set[*caseValues]]()
		writes = collected
		walkPart()
		writes = outerWrites
		return collected
	}

	// What a part that may not run assigns is not known afterwards.
	walkOptionally := func(walkPart func()) {
		corejsonworking.WalkAlternatives(aliases, []func(){walkPart, func() {}}, false)
	}

	// A part that may not run cannot undo an earlier mutation, even when each of its own branches returns.
	walkSkippable = func(node *ast.Node, walkPart func()) {
		skipped := currentPath()
		corejsonworking.WalkAlternatives(aliases, []func(){walkPart, func() {}}, callbacks.PromiseStepOf(node, typeChecker) != nil)
		resume(skipped, currentPath())
	}

	// A short-circuited write runs only for the values that can make the left side go on.
	walkShortCircuited = func(node *ast.Node) {
		walkSkippable(node, func() {
			parent := tsx.Parent(node)
			if ast.IsBinaryExpression(parent) {
				binary := parent.AsBinaryExpression()
				operator := binary.OperatorToken.Kind
				isAnd := operator == ast.KindAmpersandAmpersandToken
				if isAnd || operator == ast.KindBarBarToken {
					if guard := corejsonworking.CaseGuardOf(tsx.Unreparse(binary.Left), subject); guard != nil {
						entries = corejsonworking.ValuesInArm(guard, entries, isAnd)
					}
				}
			}
			run(node, false)
		})
	}

	var walkSelectors func(*ast.Node) (map[*ast.Node]*facts, bool)
	var confineContinues func(*ast.Node, *corejsonworking.Exits, *corejsonworking.SwitchBoundary, *path)
	// A case sees an earlier body's mutations only by falling through. Its selector runs only while no earlier
	// one has matched. Only paths that break, run off the end or match nothing reach the end of the switch.
	walkCases = func(caseBlock *ast.Node) {
		selected, matched := walkSelectors(caseBlock)
		afterSelectors := jskit.NewSet(mutated.Values()...)
		outerSubject, outerEntries, outerSwitch := subject, entries, runningSwitch
		subject = corejsonworking.SwitchSubject(caseBlock, typeChecker)
		clauses := caseBlock.AsCaseBlock().Clauses.Nodes
		// With no default, a value that matches nothing goes straight on.
		var unmatched *path
		if !matched && !slices.ContainsFunc(clauses, ast.IsDefaultClause) {
			unmatched = &path{Facts: afterSelectors, Entries: entries}
		}
		written := jskit.NewSet[any]()
		var falling *corejsonworking.Fallthrough
		boundary := &corejsonworking.SwitchBoundary{
			Statement: tsx.Parent(caseBlock), OuterEntries: outerEntries,
			ValuesLeaving: jskit.NewMap[corejsonworking.ExitTarget, *jskit.Set[*caseValues]](),
		}
		runningSwitch = boundary
		walkClauses := func() {
			for _, clause := range clauses {
				// Default is chosen only after every selector has run.
				isDefault := ast.IsDefaultClause(clause)
				held := selected[clause]
				if isDefault && !matched {
					held = afterSelectors
				}
				if held == nil && falling == nil {
					continue
				}
				entering := falling
				if entering == nil {
					entering = corejsonworking.NoFallthrough()
				}
				if held != nil {
					var label corejsonworking.CaseValue
					if !isDefault {
						label = corejsonworking.LiteralValue(tsx.Unreparse(clause.Expression()))
					}
					corejsonworking.EnterClause(entering, label, held)
				}
				resume(&path{Facts: jskit.NewSet(entering.Holders.Keys()...), Entries: entering.Values})
				clauseWrites := collectWrites(func() {
					walkOptionally(func() {
						for _, statement := range tsx.Statements(clause) {
							walk(statement)
						}
					})
				})
				for _, symbol := range clauseWrites.Keys() {
					written.Add(symbol)
				}
				falling = nil
				if isReachable {
					falling = corejsonworking.LeaveClause(entering, mutated, entries, clauseWrites)
				}
			}
		}
		enclosed := walkEnclosed(walkClauses, boundary)
		var ranOffEnd *path
		if falling != nil {
			ranOffEnd = currentPath()
		}
		broke := corejsonworking.TakeExit(enclosed, jump{Kind: corejsonworking.JumpBreak, Target: boundary.Statement})
		resume(unmatched, ranOffEnd, broke)
		confineContinues(caseBlock, enclosed, boundary, ranOffEnd)
		subject, entries, runningSwitch = outerSubject, outerEntries, outerSwitch
		corejsonworking.ForwardExits(enclosed, exits, func(leaving *path) *path { return leaving })
		for _, symbol := range written.Values() {
			noteWrite(symbol)
		}
	}

	// A continue is confined when the switch chooses alike on every pass and no value that takes it
	// can also break out of the switch or run off its end.
	confineContinues = func(caseBlock *ast.Node, enclosed *corejsonworking.Exits, boundary *corejsonworking.SwitchBoundary, ranOffEnd *path) {
		if boundary.LostPossibleValues {
			return
		}
		completing, _ := boundary.ValuesLeaving.Get(boundary.Statement)
		var valuesPast *caseValues
		for _, target := range boundary.ValuesLeaving.Keys() {
			loop, ok := target.(*ast.Node)
			if !ok || loop == nil || !coresyntaxast.IsLoopStatement(loop) {
				continue
			}
			if !corejsonworking.ChoosesAlikeOnEveryPass(caseBlock, subject, loop) {
				continue
			}
			if valuesPast == nil {
				valuesPast = jskit.NewSet[corejsonworking.CaseValue]()
				addGroups(valuesPast, completing)
				if ranOffEnd != nil {
					addAll(valuesPast, ranOffEnd.Entries)
				}
			}
			leaving, _ := boundary.ValuesLeaving.Get(loop)
			values := jskit.NewSet[corejsonworking.CaseValue]()
			addGroups(values, leaving)
			if slices.ContainsFunc(values.Values(), valuesPast.Has) {
				continue
			}
			taken := corejsonworking.TakeExit(enclosed, jump{Kind: corejsonworking.JumpContinue, Target: loop})
			if taken == nil {
				continue
			}
			confined := &corejsonworking.ConfinedContinue{Loop: loop, SwitchStatement: boundary.Statement, Values: values}
			enclosed.Continue.Set(confined, taken)
			confinedContinues[loop] = append(confinedContinues[loop], confined)
		}
	}

	// A literal that matches a literal subject ends the search, and one that differs never matches.
	walkSelectors = func(caseBlock *ast.Node) (map[*ast.Node]*facts, bool) {
		selected := make(map[*ast.Node]*facts)
		value := corejsonworking.LiteralValue(tsx.Unreparse(tsx.Parent(caseBlock).Expression()))
		matched := false
		// The first selector always runs, as does each one after literals that cannot match a literal subject.
		isCertain := true
		for _, clause := range caseBlock.AsCaseBlock().Clauses.Nodes {
			if matched || !ast.IsCaseClause(clause) {
				continue
			}
			expression := tsx.Unreparse(clause.Expression())
			if isCertain {
				walk(expression)
			} else {
				walkSkippable(expression, func() { walk(expression) })
			}
			label := corejsonworking.LiteralValue(expression)
			isDecided := value.Kind != corejsonworking.CaseValueUndefined && label.Kind != corejsonworking.CaseValueUndefined
			matched = isDecided && label == value
			if !isDecided || matched {
				selected[clause] = jskit.NewSet(mutated.Values()...)
			}
			isCertain = isCertain && isDecided
		}
		return selected, matched
	}

	var takeContinues func(*ast.Node) []continuation
	var carriesTo func(*path, *corejsonworking.ConfinedContinue, handBack) bool
	// Any pass may be the last, and there may be none. A continue leads to the next pass, where setters
	// see what changed before skipping the rest of the earlier pass. A confined one never gets past its switch.
	walkLoop := func(loop *ast.Node) {
		firstHandBack := len(handBacks)
		var continued []continuation
		walkPart := func(part *ast.Node) {
			if part != loop.Statement() {
				walk(part)
				return
			}
			walkSkippable(part, func() { walk(part) })
			continued = takeContinues(loop)
			for _, waiting := range continued {
				arrive(waiting.path)
			}
		}
		corejsonworking.ForEachInRunningOrder(loop, walkPart, typeChecker)
		arrive(corejsonworking.TakeExit(exits, jump{Kind: corejsonworking.JumpBreak, Target: loop}))
		if len(continued) == 0 || !corejsonworking.MayRepeat(loop) {
			return
		}
		var once *ast.Node
		if ast.IsForStatement(loop) {
			once = tsx.Unreparse(loop.Initializer())
		} else if ast.IsForOfStatement(loop) || ast.IsForInStatement(loop) {
			once = tsx.Unreparse(loop.Expression())
		}
		for _, handed := range handBacks[firstHandBack:] {
			if once != nil && once.Pos() <= handed.call.Pos() && handed.call.End() <= once.End() {
				continue
			}
			for _, waiting := range continued {
				if carriesTo(waiting.path, waiting.confined, handed) {
					changedHandBacks.Add(handed.call)
					break
				}
			}
		}
	}

	carriesTo = func(arrival *path, confined *corejsonworking.ConfinedContinue, handed handBack) bool {
		compatible := slices.ContainsFunc(arrival.Carry, func(carry *corejsonworking.ContinueCarry) bool {
			if !carry.Facts.Has(handed.state) {
				return false
			}
			for _, symbol := range carry.Guards.Keys() {
				value, _ := carry.Guards.Get(symbol)
				if guard, known := handed.guards.Get(symbol); known && guard != value {
					return false
				}
			}
			return true
		})
		if !compatible {
			return false
		}
		if confined == nil {
			return true
		}
		if corejsonworking.FollowsInSameList(handed.call, confined.SwitchStatement) {
			return false
		}
		selected := handed.selected
		return selected == nil || selected.statement != confined.SwitchStatement || selected.values.Len() == 0 ||
			slices.ContainsFunc(selected.values.Values(), confined.Values.Has)
	}

	// The waiting continues, each with the switch that no later pass gets past, if there is one.
	takeContinues = func(loop *ast.Node) []continuation {
		var waiting []continuation
		for _, confined := range append([]*corejsonworking.ConfinedContinue{nil}, confinedContinues[loop]...) {
			var target corejsonworking.ExitTarget = loop
			if confined != nil {
				target = confined
			}
			taken := corejsonworking.TakeExit(exits, jump{Kind: corejsonworking.JumpContinue, Target: target})
			if taken != nil {
				waiting = append(waiting, continuation{taken, confined})
			}
		}
		return waiting
	}

	walkLabeled := func(labeled *ast.Node) {
		walkOptionally(func() { walk(labeled.Statement()) })
		arrive(corejsonworking.TakeExit(exits, jump{Kind: corejsonworking.JumpBreak, Target: labeled}))
	}

	// A return ends only the function it is in. A promise reaction's throw reaches a rejection handler.
	walkFunction := func(callback *ast.Node, propagatesThrow bool) {
		outerEntries := entries
		enclosed := walkEnclosed(func() { corejsonworking.ForEachInRunningOrder(callback, walk, typeChecker) }, nil)
		finished := []*path{currentPath(), corejsonworking.TakeExit(enclosed, jump{Kind: corejsonworking.JumpReturn})}
		rejected, _ := enclosed.Throw.Get(nil)
		var step *ast.Node
		if rejected != nil {
			if propagatesThrow {
				corejsonworking.AddExit(exits, jump{Kind: corejsonworking.JumpThrow}, rejected)
			} else {
				step = callbacks.PromiseStepOf(callback, typeChecker)
				if step != nil {
					changed := jskit.NewSet[any]()
					addAll(changed, rejectedByStep[step])
					addAll(changed, rejected.Facts)
					rejectedByStep[step] = changed
				}
			}
		}
		if propagatesThrow || step != nil || finished[0] != nil || finished[1] != nil {
			resume(finished...)
		} else {
			resume(corejsonworking.ExitPaths(enclosed)...)
		}
		if !propagatesThrow {
			isReachable = true
		}
		entries = outerEntries
	}

	var walkBranches func(*ast.Node, *corejsonworking.ExclusiveBranches)
	var walkTry func(*ast.Node)
	var settleAwait func(*ast.Node, *facts)
	walkEvaluation := func(node *ast.Node, propagatesThrow bool) {
		exclusive := corejsonworking.ReactStateOrderExclusiveBranches(node)
		switch {
		case exclusive != nil:
			walk(exclusive.Condition)
			walkBranches(node, exclusive)
		case ast.IsTryStatement(node):
			walkTry(node)
		case coresyntaxast.IsLoopStatement(node):
			walkLoop(node)
		case ast.IsLabeledStatement(node):
			walkLabeled(node)
		case ast.IsFunctionLike(node):
			walkFunction(node, propagatesThrow)
		default:
			corejsonworking.ForEachInRunningOrder(node, walk, typeChecker)
		}
	}

	run = func(node *ast.Node, propagatesThrow bool) {
		written := writtenBy(node)
		// An await waits for what its own operand starts, not what a sibling expression left pending.
		outerPending := pending
		if ast.IsAwaitExpression(node) {
			pending = jskit.NewSet[any]()
		}
		walkEvaluation(node, propagatesThrow)
		if !isReachable {
			if ast.IsAwaitExpression(node) {
				pending = outerPending
			}
			return
		}
		// When an await rejects, what it was waiting for may not have run.
		if thrown != nil && corejsonworking.MayThrowAfterEvaluation(node, typeChecker) {
			addAll(thrown, mutated)
		}
		if ast.IsAwaitExpression(node) {
			settleAwait(node, outerPending)
		}
		if written != nil {
			mutated.Add(written)
			noteWrite(written)
		}
		// A node takes effect after its operands run. items.push((setItems(items), 1)) calls the setter first.
		handed := visit(node)
		if handed == nil || !ast.IsCallExpression(node) {
			return
		}
		var selected *selection
		if runningSwitch != nil {
			selected = &selection{statement: runningSwitch.Statement, values: entries}
		}
		handBacks = append(handBacks, handBack{call: node, state: handed, guards: stableGuards, selected: selected})
		if mutated.Has(handed) {
			changedHandBacks.Add(node)
		}
	}

	// Two arms of one if or conditional never both run. Mutations from either continuing arm count.
	// An if using the same stable guard skips facts still confined to the opposite outcome.
	walkBranches = func(node *ast.Node, exclusive *corejsonworking.ExclusiveBranches) {
		before := jskit.NewSet(mutated.Values()...)
		entriesBefore := entries
		var guard *corejsonworking.Guard
		if ast.IsIfStatement(node) {
			guard = corejsonworking.GuardOf(tsx.Unreparse(node.Expression()), root, typeChecker)
		}
		caseGuard := corejsonworking.CaseGuardOf(exclusive.Condition, subject)
		var paired *guardedFacts
		if lastGuarded != nil && guard != nil && lastGuarded.symbol == guard.Symbol &&
			tsx.Parent(lastGuarded.statement) == tsx.Parent(node) && lastGuarded.statement.End() <= node.Pos() {
			// Both arms read the same earlier facts, before writes in either arm can invalidate them.
			paired, lastGuarded = lastGuarded, nil
		}
		held := jskit.NewMap[bool, *facts]()
		ends := make([]*path, 2)
		isNarrowedInside := false
		arms := make([]func(), 2)
		for index, arm := range []*ast.Node{exclusive.First, exclusive.Second} {
			arms[index] = func() {
				isTruthy := guard == nil || (index == 0) != guard.IsNegated
				var excluded *facts
				if paired != nil {
					excluded, _ = paired.onlyWhen.Get(!isTruthy)
				}
				entering := entriesBefore
				if caseGuard != nil {
					entering = corejsonworking.ValuesInArm(caseGuard, entriesBefore, index == 0)
				}
				resume(&path{Facts: excluding(before, excluded), Entries: entering})
				outerGuards := stableGuards
				if guard != nil {
					stableGuards = jskit.NewMap[any, bool]()
					outerGuards.Each(stableGuards.Set)
					stableGuards.Set(guard.Symbol, isTruthy)
				}
				if arm != nil {
					walk(arm)
				}
				stableGuards = outerGuards
				ends[index] = currentPath()
				if !isReachable {
					return
				}
				isNarrowedInside = isNarrowedInside || entries != entering
				held.Set(isTruthy, jskit.NewSet(mutated.Values()...))
			}
		}
		corejsonworking.WalkAlternatives(aliases, arms, false)
		resume(ends...)
		if caseGuard != nil {
			if ends[0] == nil || ends[1] == nil {
				proven := corejsonworking.ValuesProvenFor(caseGuard, entries, ends[0] != nil)
				if runningSwitch != nil && proven != entries {
					runningSwitch.LostPossibleValues = true
				}
				entries = proven
			} else if !isNarrowedInside {
				entries = entriesBefore
			}
		}
		if guard == nil {
			return
		}
		onlyWhen := jskit.NewMap[bool, *facts]()
		held.Each(func(isTruthy bool, armFacts *facts) {
			other, _ := held.Get(!isTruthy)
			onlyWhen.Set(isTruthy, excluding(armFacts, other))
		})
		lastGuarded = &guardedFacts{statement: node, symbol: guard.Symbol, onlyWhen: onlyWhen}
		if held.Len() == 1 {
			continuing := held.Has(true)
			lastGuarded.continuing = &continuing
		}
	}

	walkDeferred = func(node *ast.Node) {
		mutatedBefore := jskit.NewSet(mutated.Values()...)
		outerPending, outerThrown, outerWrites, outerGuarded := pending, thrown, writes, lastGuarded
		pending, thrown, writes, lastGuarded = jskit.NewSet[any](), nil, nil, nil
		corejsonworking.TryPath(aliases, func() { run(node, false) })
		pending, thrown, writes, lastGuarded = outerPending, outerThrown, outerWrites, outerGuarded
		corejsonworking.ReplaceFacts(mutated, mutatedBefore)
	}

	// What a promise chain has surely changed by the time it settles, either way. Work out each step once.
	var changedOnceSettled func(*ast.Node) *facts
	changedOnceSettled = func(promise *ast.Node) *facts {
		if known := changedByStep[promise]; known != nil {
			return known
		}
		step := callbacks.PromiseStepSettlement(promise, typeChecker)
		if step == nil {
			return nil
		}
		changed := jskit.NewSet[any]()
		addAll(changed, changedOnceSettled(step.Receiver))
		// A throw also settles the promise, so nothing after a call that may throw is sure to have run.
		// Follow what the callback assigns to its aliases while it is read, then undo it.
		var evaluate func(*ast.Node, *ast.Node) bool
		evaluate = func(value, declaration *ast.Node) bool {
			operation := sharedmisc.UnwrapExpression(value)
			// A write resolves its receiver before its operands can rebind an alias.
			symbol := corejsonworking.MutatedSymbolOf(operation, typeChecker, aliases)
			if corejsonworking.SettlementMayThrowBeforeEffect(operation, typeChecker, func(operand *ast.Node) bool {
				return evaluate(operand, nil)
			}) {
				return false
			}
			if symbol != nil {
				changed.Add(symbol)
			} else if corejsonworking.MayThrow(operation) {
				return false
			}
			if corejsonworking.InvokesPropertySetter(operation, typeChecker) {
				return false
			}
			corejsonworking.ForgetWritten(operation, typeChecker, aliases)
			if declaration == nil {
				declaration = operation
			}
			corejsonworking.RecordAlias(declaration, typeChecker, aliases, writersByName)
			return true
		}
		corejsonworking.TryPath(aliases, func() {
			for _, evaluation := range step.Evaluated {
				// A pattern's reads, keys and defaults can write or throw, and are not followed.
				if corejsonworking.Destructures(evaluation) {
					break
				}
				var declaration *ast.Node
				value := evaluation
				if ast.IsVariableDeclaration(evaluation) {
					declaration = evaluation
					value = tsx.Unreparse(evaluation.Initializer())
				}
				if value != nil && !evaluate(value, declaration) {
					break
				}
			}
		})
		changedByStep[promise] = changed
		return changed
	}

	// The callback sees what the promise it follows has surely done. Its own changes stay pending for its
	// siblings, except what an async function does before it can first suspend.
	walkLater = func(callback *ast.Node) {
		before := jskit.NewSet(mutated.Values()...)
		receiver := callbacks.FulfilledReceiverOf(callback, typeChecker)
		addAll(mutated, pendingByReceiver[receiver])
		rejected := callbacks.RejectedReceiverOf(callback, typeChecker)
		chained := callbacks.ChainedReceiverOf(callback, typeChecker)
		if chained != nil {
			addAll(mutated, changedOnceSettled(chained))
		}
		outerPending, outerPrefixEnd, outerChangedInPrefix := pending, prefixEnd, changedInPrefix
		pending = jskit.NewSet[any]()
		prefixEnd = callbacks.SynchronousPrefixEnd(callback, typeChecker)
		changedInPrefix = jskit.NewSet[any]()
		walkSkippable(callback, func() {
			addAll(mutated, rejectedByStep[rejected])
			run(callback, false)
		})
		for _, symbol := range mutated.Values() {
			if !before.Has(symbol) {
				outerPending.Add(symbol)
			}
		}
		addAll(outerPending, pending)
		pending = outerPending
		addAll(before, changedInPrefix)
		corejsonworking.ReplaceFacts(mutated, before)
		prefixEnd, changedInPrefix = outerPrefixEnd, outerChangedInPrefix
	}

	// Keeps what one promise leaves pending apart from its siblings, for the step chained onto it.
	walkReceiver = func(call *ast.Node) {
		outerPending := pending
		pending = jskit.NewSet[any]()
		dispatch(call)
		pendingByReceiver[call] = pending
		addAll(outerPending, pending)
		pending = outerPending
	}

	// Only the leading wait in a statement can settle an earlier list of promises.
	settleAwait = func(node *ast.Node, outerPending *facts) {
		addPending := func(symbol any) {
			mutated.Add(symbol)
			forgetGuardedWrite(symbol)
		}
		for _, symbol := range pending.Values() {
			addPending(symbol)
		}
		pending = outerPending
		parent := tsx.Parent(callbacks.OutermostWrapper(node))
		statement := parent
		if ast.IsVariableDeclaration(parent) {
			statement = tsx.Parent(tsx.Parent(parent))
		}
		if !ast.IsStatement(statement) || callbacks.StatementAwait(statement) != node {
			return
		}
		for _, symbol := range pending.Values() {
			addPending(symbol)
		}
		for _, symbol := range pending.Values() {
			pending.Delete(symbol)
		}
	}

	// Every path out of the try or catch runs finally first. What finally writes goes on with each
	// path, unless it jumps away itself and replaces them all.
	var walkTryCatch func(*ast.Node, *ast.Node)
	walkTry = func(node *ast.Node) {
		statement := node.AsTryStatement()
		tryBlock, catchClause, finallyBlock := statement.TryBlock, statement.CatchClause, statement.FinallyBlock
		walkProtected := func() {
			if catchClause != nil {
				walkTryCatch(tryBlock, catchClause)
			} else {
				walkOptionally(func() { walk(tryBlock) })
			}
		}
		if finallyBlock == nil {
			walkProtected()
			return
		}
		leaving := walkEnclosed(walkProtected, nil)
		completed := currentPath()
		// Only the last guarded statement of a try without catch can supply this normal-completion fact.
		statements := tsx.Statements(tryBlock)
		outerNormal := normalFinally
		var normal *guardedCompletion
		if catchClause == nil && lastGuarded != nil && len(statements) > 0 &&
			lastGuarded.statement == statements[len(statements)-1] && lastGuarded.continuing != nil {
			normal = &guardedCompletion{symbol: lastGuarded.symbol, value: *lastGuarded.continuing, writes: jskit.NewSet[any]()}
		}
		resume(append([]*path{completed}, corejsonworking.ExitPaths(leaving)...)...)
		entering := jskit.NewSet(mutated.Values()...)
		normalFinally = normal
		written := collectWrites(func() { walk(finallyBlock) })
		normalFinally = outerNormal
		added := append(written.Keys(), excluding(mutated, entering).Values()...)
		withAdded := func(original *path, additions []any) *path {
			next := *original
			next.Facts = jskit.NewSet(append(original.Facts.Values(), additions...)...)
			if original.Carry == nil {
				return &next
			}
			var continuing []any
			for _, symbol := range additions {
				if corejsonworking.MayReferToItself(symbol, aliases) {
					continuing = append(continuing, symbol)
				}
			}
			if len(continuing) > 0 {
				next.Carry = make([]*corejsonworking.ContinueCarry, 0, len(original.Carry))
				for _, carry := range original.Carry {
					updated := *carry
					updated.Facts = jskit.NewSet(append(carry.Facts.Values(), continuing...)...)
					next.Carry = append(next.Carry, &updated)
				}
			}
			return &next
		}
		if isReachable {
			corejsonworking.ForwardExits(leaving, exits, func(original *path) *path { return withAdded(original, added) })
			normalAdded := added
			if normal != nil {
				normalAdded = additionsAfterNormal(added, written, normal.writes)
			}
			if completed != nil {
				completed = withAdded(completed, normalAdded)
			}
			resume(completed)
		}
		for _, symbol := range written.Keys() {
			noteWrite(symbol)
		}
	}
	walkTryCatch = func(tryBlock, catchClause *ast.Node) {
		// The general throw model is incomplete, but an empty statement cannot produce an exceptional completion.
		if !slices.ContainsFunc(tsx.Statements(tryBlock), func(node *ast.Node) bool { return !ast.IsEmptyStatement(node) }) {
			return
		}
		before := jskit.NewSet(mutated.Values()...)
		entriesBefore, outerThrown := entries, thrown
		reached := jskit.NewSet[any]()
		thrown = reached
		leaving := walkEnclosed(func() { walkOptionally(func() { walk(tryBlock) }) }, nil)
		thrown = outerThrown
		// Explicit throws may carry changes made by a finally after the throw was evaluated.
		caught := corejsonworking.TakeExit(leaving, jump{Kind: corejsonworking.JumpThrow})
		corejsonworking.ForwardExits(leaving, exits, func(original *path) *path { return original })
		completed := currentPath()
		addAll(before, reached)
		if caught != nil {
			addAll(before, caught.Facts)
		}
		resume(&path{Facts: before, Entries: entriesBefore})
		walkOptionally(func() { walk(catchClause) })
		arrive(completed)
	}

	walk(root)
	return changedHandBacks
}

func addAll[Value comparable](target, source *jskit.Set[Value]) {
	if source == nil {
		return
	}
	for _, value := range source.Values() {
		target.Add(value)
	}
}

// addGroups adds the values of every group to target.
func addGroups(target *caseValues, groups *jskit.Set[*caseValues]) {
	if groups == nil {
		return
	}
	for _, group := range groups.Values() {
		addAll(target, group)
	}
}

// additionsAfterNormal drops what a finally block wrote, unless the normal completion it follows wrote it too.
func additionsAfterNormal(added []any, written corejsonworking.CaseWrites, normalWrites *facts) []any {
	var kept []any
	for _, symbol := range added {
		if !written.Has(symbol) || normalWrites.Has(symbol) {
			kept = append(kept, symbol)
		}
	}
	return kept
}

func excluding(source, excluded *facts) *facts {
	remaining := jskit.NewSet[any]()
	for _, symbol := range source.Values() {
		if excluded == nil || !excluded.Has(symbol) {
			remaining.Add(symbol)
		}
	}
	return remaining
}
