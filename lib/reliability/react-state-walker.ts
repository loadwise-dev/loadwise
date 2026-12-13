// Execution paths and mutation facts for the React state rule.
import { ts } from '../shared/analysis/compiler.js';
import { unwrapExpression } from '../shared/analysis/ast-semantics.js';
import {
  chainedReceiverOf,
  finishesBeforeCallerContinues,
  fulfilledReceiverOf,
  isAwaitedAsyncInvocation,
  isCallbackArgument,
  isCertainSynchronousCallback,
  isMemberReceiver,
  isNeverCalled,
  mayRunAfterSiblings,
  outermostWrapper,
  promiseStepOf,
  promiseStepSettlement,
  rejectedReceiverOf,
  synchronousPrefixEnd,
} from './callback-completion.js';
import {
  forgetWritten,
  mayReferToItself,
  mutatedSymbolOf,
  recordAlias,
  tryPath,
  walkAlternatives,
} from './react-state-aliases.js';
import type { Aliases, WritersByName } from './react-state-aliases.js';
import {
  destructures,
  exclusiveBranches,
  followsInSameList,
  forEachInRunningOrder,
  guardOf,
  invokesPropertySetter,
  mayBeSkipped,
  mayThrowAfterEvaluation,
  settlementMayThrowBeforeEffect,
} from './react-state-order.js';
import type { ExclusiveBranches } from './react-state-order.js';
import { isLoopStatement, mayThrow } from './react-state-setter.js';
import {
  addExit,
  exitPaths,
  forwardExits,
  joinPaths,
  jumpOf,
  mayRepeat,
  noExits,
  takeExit,
} from './react-state-paths.js';
import type { ConfinedContinue, Exits, Path, SwitchBoundary } from './react-state-paths.js';
import {
  caseGuardOf,
  choosesAlikeOnEveryPass,
  enterClause,
  leaveClause,
  literalValue,
  noFallthrough,
  switchSubject,
  valuesInArm,
  valuesProvenFor,
} from './switch-fallthrough.js';
import type { CaseValue, CaseWrites, Fallthrough, Subject } from './switch-fallthrough.js';
import type {
  Block,
  CallExpression,
  CaseBlock,
  CatchClause,
  Expression,
  IterationStatement,
  LabeledStatement,
  Node,
  TryStatement,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

// --- react-state-mutated-in-place ---

function replaceMembers<Member>(target: Set<Member>, next: Set<Member>) {
  target.clear();
  for (const member of next) target.add(member);
}

// What is held after an `if` only when its guard binding was truthy, and only when it was falsy.
interface GuardedFacts {
  statement: Node;
  symbol: object;
  onlyWhen: Map<boolean, Set<object>>;
  continuing?: boolean;
}

interface RunningState {
  checker: CheckerAdapter;
  aliases: Aliases;
  writersByName: WritersByName;
}

interface HandBack {
  call: CallExpression;
  state: object;
  guards: ReadonlyMap<object, boolean>;
  selected?: { statement: Node; values: ReadonlySet<CaseValue> };
}

// Callbacks passed straight to a call (`items.forEach(...)`) and awaited async invocations run as part of the function;
// a nested helper that is only declared does not, and is checked as a function of its own. A callback that may run
// later sees the aliases known where it is passed, but what it does is not carried back to the caller.
// A call's receiver and a write's target are fixed before the computed keys, arguments or value run, so
// `writtenBy` sees the aliases as they were then.
// `visit` names the state that a setter call hands back. The calls whose state had changed on a path there are returned.
function walkRunningCode(
  root: Node,
  { checker, aliases, writersByName }: RunningState,
  visit: (node: Node) => object | undefined,
  writtenBy: (node: Node) => object | undefined,
): Set<CallExpression> {
  // What the running path has changed. Code that no path reaches is not walked.
  const mutated = new Set<object>();
  let isReachable = true;
  // The innermost switched binding, and which of its values can be on the running path.
  let subject: Subject | undefined;
  let entries: ReadonlySet<CaseValue> = new Set();
  let runningSwitch: SwitchBoundary | undefined;
  // What the paths that have jumped hold, until they arrive.
  let exits = noExits();
  // For each loop, its `continue`s that wait apart until the loop takes them.
  const confinedContinues = new Map<Node, ConfinedContinue[]>();
  // What awaited callbacks change, which the caller sees only once the wait is over.
  let pending = new Set<object>();
  // What the `try` being walked has changed wherever it can throw, which is all its `catch` can rely on.
  let thrown: Set<object> | undefined;
  const pendingByReceiver = new Map<Node, Set<object>>();
  const rejectedByStep = new Map<Node, Set<object>>();
  const changedByStep = new Map<Node, Set<object>>();
  // Where the running `async` callback's synchronous prefix ends, and what had changed by then.
  let prefixEnd: Node | undefined;
  let changedInPrefix = new Set<object>();
  // What the statements of the running `case` or `finally` write.
  let writes: CaseWrites | undefined;
  let normalFinally: { symbol: object; value: boolean; writes: Set<object> } | undefined;
  // The latest continuing outcomes of a stable guard in the current statement list.
  let lastGuarded: GuardedFacts | undefined;
  let stableGuards: ReadonlyMap<object, boolean> = new Map();
  const handBacks: HandBack[] = [];
  const changedHandBacks = new Set<CallExpression>();

  function walk(node: Node): void {
    if (!isReachable) return;
    if (ts.isCallExpression(node) && isMemberReceiver(node)) walkReceiver(node);
    else dispatch(node);
    if (node === prefixEnd) changedInPrefix = new Set(mutated);
    const jump = jumpOf(node);
    const leaving = jump && currentPath();
    if (!jump || !leaving) return;
    if (jump.kind === 'continue') {
      leaving.carry = [
        {
          facts: new Set([...leaving.facts].filter((symbol) => mayReferToItself(symbol, aliases))),
          guards: stableGuards,
        },
      ];
    }
    addExit(exits, jump, leaving);
    resume([]);
  }

  function dispatch(node: Node) {
    const isNestedFunction = node !== root && ts.isFunctionLike(node);
    if (isNestedFunction && !isCallbackArgument(node) && !isAwaitedAsyncInvocation(node, checker)) return;
    if (isNestedFunction && isNeverCalled(node, checker)) return;
    if (node === root) run(node);
    else if (isCallbackArgument(node) && !finishesBeforeCallerContinues(node, checker)) walkDeferred(node);
    else if (isNestedFunction) {
      if (mayRunAfterSiblings(node, checker)) walkLater(node);
      else if (isCertainSynchronousCallback(node, checker)) run(node, true);
      else walkSkippable(node, () => run(node, true));
    } else if (mayBeSkipped(node)) walkShortCircuited(node);
    else if (ts.isCaseBlock(node)) walkCases(node);
    else run(node);
  }

  function currentPath(): Path | undefined {
    return isReachable ? { facts: new Set(mutated), entries } : undefined;
  }

  // Goes on from where these paths meet. With none of them, nothing after this point runs.
  function resume(paths: (Path | undefined)[]) {
    const reached = paths.filter((path): path is Path => path !== undefined);
    const joined = joinPaths(reached);
    isReachable = reached.length > 0;
    replaceMembers(mutated, joined.facts);
    entries = joined.entries;
  }

  // Joins a path that jumped here with the one that ran on.
  function arrive(path: Path | undefined) {
    if (path) resume([currentPath(), path]);
  }

  // Keeps the jumps made inside apart, for a construct that all of them pass through.
  function walkEnclosed(walkPart: () => void, boundary?: SwitchBoundary): Exits {
    const outerExits = exits;
    const enclosed = noExits(boundary);
    exits = enclosed;
    walkPart();
    exits = outerExits;
    return enclosed;
  }

  function noteWrite(symbol: object) {
    if (writes && normalFinally && stableGuards.get(normalFinally.symbol) !== !normalFinally.value)
      normalFinally.writes.add(symbol);
    forgetGuardedWrite(symbol);
    const reaching = writes?.get(symbol);
    if (reaching) reaching.add(entries);
    else writes?.set(symbol, new Set([entries]));
  }

  // A later write can add the same fact on the other outcome, even though the guard itself is unchanged.
  function forgetGuardedWrite(symbol: object) {
    lastGuarded?.onlyWhen.get(true)?.delete(symbol);
    lastGuarded?.onlyWhen.get(false)?.delete(symbol);
  }

  function collectWrites(walkPart: () => void): CaseWrites {
    const outerWrites = writes;
    const collected: CaseWrites = new Map();
    writes = collected;
    walkPart();
    writes = outerWrites;
    return collected;
  }

  // What a part that may not run assigns is not known afterwards.
  function walkOptionally(walkPart: () => void) {
    walkAlternatives(aliases, [walkPart, () => {}]);
  }

  // A part that may not run cannot undo an earlier mutation, even when each of its own branches returns.
  function walkSkippable(node: Node, walkPart = () => run(node)) {
    const skipped = currentPath();
    walkAlternatives(aliases, [walkPart, () => {}], Boolean(promiseStepOf(node, checker)));
    resume([skipped, currentPath()]);
  }

  // `kind === 1 && items.push(1)` writes only for the values that can make the left side go on.
  function walkShortCircuited(node: Node) {
    walkSkippable(node, () => {
      const parent = node.parent;
      if (ts.isBinaryExpression(parent)) {
        const operator = parent.operatorToken.kind;
        const isAnd = operator === ts.SyntaxKind.AmpersandAmpersandToken;
        const guard = isAnd || operator === ts.SyntaxKind.BarBarToken ? caseGuardOf(parent.left, subject) : undefined;
        if (guard) entries = valuesInArm(guard, entries, isAnd);
      }
      run(node);
    });
  }

  // A `case` sees an earlier body's mutations only by falling through. Its selector runs only while no earlier one has
  // matched, and falling through runs no selector. After the `switch` are only the paths that break out of it, run off
  // its end or match nothing.
  function walkCases(caseBlock: CaseBlock) {
    const { selected, matched } = walkSelectors(caseBlock);
    const afterSelectors = new Set(mutated);
    const outerSubject = subject;
    const outerEntries = entries;
    const outerSwitch = runningSwitch;
    subject = switchSubject(caseBlock, checker);
    // With no `default`, a value that matches nothing goes straight on.
    const unmatched =
      matched || caseBlock.clauses.some(ts.isDefaultClause) ? undefined : { facts: afterSelectors, entries };
    const written = new Set<object>();
    let fallthrough: Fallthrough | undefined;
    const boundary: SwitchBoundary = { statement: caseBlock.parent, outerEntries, valuesLeaving: new Map() };
    runningSwitch = boundary;
    const walkClauses = () => {
      for (const clause of caseBlock.clauses) {
        // `default` is chosen only after every selector has run.
        const isDefault = ts.isDefaultClause(clause);
        const held = isDefault ? (matched ? undefined : afterSelectors) : selected.get(clause);
        // Neither a matching value nor an earlier body leads here.
        if (!held && !fallthrough) continue;
        const entering = fallthrough ?? noFallthrough();
        if (held) enterClause(entering, isDefault ? undefined : literalValue(clause.expression), held);
        resume([{ facts: new Set(entering.holders.keys()), entries: entering.values }]);
        const clauseWrites = collectWrites(() => walkOptionally(() => clause.statements.forEach(walk)));
        for (const symbol of clauseWrites.keys()) written.add(symbol);
        fallthrough = isReachable ? leaveClause(entering, mutated, entries, clauseWrites) : undefined;
      }
    };
    const enclosed = walkEnclosed(walkClauses, boundary);
    const ranOffEnd = fallthrough ? currentPath() : undefined;
    const broke = takeExit(enclosed, { kind: 'break', target: caseBlock.parent });
    resume([unmatched, ranOffEnd, broke]);
    confineContinues(caseBlock, enclosed, boundary, ranOffEnd);
    subject = outerSubject;
    entries = outerEntries;
    runningSwitch = outerSwitch;
    forwardExits(enclosed, exits, (path) => path);
    for (const symbol of written) noteWrite(symbol);
  }

  // A `continue` is confined when the `switch` chooses alike on every pass of its loop, and no value that takes it can
  // also break out of the `switch` or run off its end. A value that matches nothing is never one of its literal labels.
  function confineContinues(
    caseBlock: CaseBlock,
    enclosed: Exits,
    { statement, valuesLeaving, lostPossibleValues }: SwitchBoundary,
    ranOffEnd: Path | undefined,
  ) {
    if (lostPossibleValues) return;
    const completing = [...(valuesLeaving.get(statement) ?? [])];
    if (ranOffEnd) completing.push(ranOffEnd.entries);
    let valuesPast: Set<CaseValue> | undefined;
    for (const [loop, leaving] of valuesLeaving) {
      if (!loop || 'switchStatement' in loop || !isLoopStatement(loop)) continue;
      if (!choosesAlikeOnEveryPass(caseBlock, subject, loop)) continue;
      const past = (valuesPast ??= new Set(completing.flatMap((values) => [...values])));
      const values = new Set([...leaving].flatMap((leavingValues) => [...leavingValues]));
      if ([...values].some((value) => past.has(value))) continue;
      const path = takeExit(enclosed, { kind: 'continue', target: loop });
      if (!path) continue;
      const confined = { loop, switchStatement: statement, values };
      enclosed.continue.set(confined, path);
      const others = confinedContinues.get(loop);
      if (others) others.push(confined);
      else confinedContinues.set(loop, [confined]);
    }
  }

  // What has changed when each selector matches. A literal that matches a literal subject ends the search, and one that
  // differs from it never matches.
  function walkSelectors(caseBlock: CaseBlock) {
    const selected = new Map<Node, Set<object>>();
    const value = literalValue(caseBlock.parent.expression);
    let matched = false;
    // The first selector always runs, and so does each one after literals that cannot match a literal subject.
    let isCertain = true;
    for (const clause of caseBlock.clauses) {
      if (matched || !ts.isCaseClause(clause)) continue;
      if (isCertain) walk(clause.expression);
      else walkSkippable(clause.expression, () => walk(clause.expression));
      const label = literalValue(clause.expression);
      const isDecided = value !== undefined && label !== undefined;
      matched = isDecided && label === value;
      if (!isDecided || matched) selected.set(clause, new Set(mutated));
      isCertain &&= isDecided;
    }
    return { selected, matched };
  }

  // Any pass may be the last, and there may be none. A `continue` also leads to the next pass, where the setter calls
  // in the loop see what had changed when the rest of the earlier pass was skipped. After a confined one, no pass gets
  // past its `switch`.
  function walkLoop(loop: IterationStatement) {
    const firstHandBack = handBacks.length;
    let continued: ReturnType<typeof takeContinues> = [];
    const walkPart = (part: Node) => {
      if (part !== loop.statement) {
        walk(part);
        return;
      }
      walkSkippable(part, () => walk(part));
      continued = takeContinues(loop);
      for (const { path } of continued) arrive(path);
    };
    forEachInRunningOrder(loop, walkPart, checker);
    arrive(takeExit(exits, { kind: 'break', target: loop }));
    if (continued.length === 0 || !mayRepeat(loop)) return;
    const once = ts.isForStatement(loop)
      ? loop.initializer
      : ts.isForOfStatement(loop) || ts.isForInStatement(loop)
        ? loop.expression
        : undefined;
    for (const handBack of handBacks.slice(firstHandBack)) {
      if (once && once.pos <= handBack.call.pos && handBack.call.end <= once.end) continue;
      if (continued.some(({ path, confined }) => carriesTo(path, confined, handBack))) {
        changedHandBacks.add(handBack.call);
      }
    }
  }

  function carriesTo(path: Path, confined: ConfinedContinue | undefined, { call, state, guards, selected }: HandBack) {
    const compatible = path.carry?.some((carry) => {
      if (!carry.facts.has(state)) return false;
      for (const [symbol, value] of carry.guards) if (guards.get(symbol) === !value) return false;
      return true;
    });
    if (!compatible) return false;
    if (!confined) return true;
    if (followsInSameList(call, confined.switchStatement)) return false;
    return (
      selected?.statement !== confined.switchStatement ||
      selected.values.size === 0 ||
      [...selected.values].some((value) => confined.values.has(value))
    );
  }

  // The waiting `continue`s of `loop`, each with the `switch` that no later pass gets past, if there is one.
  function takeContinues(loop: IterationStatement) {
    return [undefined, ...(confinedContinues.get(loop) ?? [])].flatMap((confined) => {
      const path = takeExit(exits, { kind: 'continue', target: confined ?? loop });
      return path ? [{ path, confined }] : [];
    });
  }

  function walkLabeled(labeled: LabeledStatement) {
    walkOptionally(() => walk(labeled.statement));
    arrive(takeExit(exits, { kind: 'break', target: labeled }));
  }

  // A `return` ends only the function it is in. A promise reaction's throw reaches a rejection handler.
  function walkFunction(callback: Node, propagatesThrow: boolean) {
    const outerEntries = entries;
    const enclosed = walkEnclosed(() => forEachInRunningOrder(callback, walk, checker));
    const finished = [currentPath(), takeExit(enclosed, { kind: 'return', target: undefined })];
    const rejected = enclosed.throw.get(undefined);
    if (propagatesThrow && rejected) addExit(exits, { kind: 'throw', target: undefined }, rejected);
    const step = !propagatesThrow && rejected && promiseStepOf(callback, checker);
    if (step && rejected) {
      const previous = rejectedByStep.get(step);
      rejectedByStep.set(step, new Set([...(previous ?? []), ...rejected.facts]));
    }
    resume(propagatesThrow || step || finished.some(Boolean) ? finished : exitPaths(enclosed));
    if (!propagatesThrow) isReachable = true;
    entries = outerEntries;
  }

  function walkEvaluation(node: Node, propagatesThrow: boolean) {
    const exclusive = exclusiveBranches(node);
    if (exclusive) {
      walk(exclusive.condition);
      walkBranches(node, exclusive);
    } else if (ts.isTryStatement(node)) walkTry(node);
    else if (isLoopStatement(node)) walkLoop(node);
    else if (ts.isLabeledStatement(node)) walkLabeled(node);
    else if (ts.isFunctionLike(node)) walkFunction(node, propagatesThrow);
    else forEachInRunningOrder(node, walk, checker);
  }

  function run(node: Node, propagatesThrow = false) {
    const written = writtenBy(node);
    // An `await` waits for what its own operand starts, not for what a sibling expression has left pending.
    const outerPending = pending;
    if (ts.isAwaitExpression(node)) pending = new Set();
    walkEvaluation(node, propagatesThrow);
    if (!isReachable) {
      if (ts.isAwaitExpression(node)) pending = outerPending;
      return;
    }
    // Before an `await` settles: when it rejects, what it was waiting for may not have run.
    if (thrown && mayThrowAfterEvaluation(node, checker)) for (const symbol of mutated) thrown.add(symbol);
    if (ts.isAwaitExpression(node)) settleAwait(node, outerPending);
    if (written) {
      mutated.add(written);
      noteWrite(written);
    }
    // A node takes effect after its operands run: `items.push((setItems(items), 1))` calls the setter first.
    const state = visit(node);
    if (!state || !ts.isCallExpression(node)) return;
    const selected = runningSwitch && { statement: runningSwitch.statement, values: entries };
    handBacks.push({ call: node, state, guards: stableGuards, selected });
    if (mutated.has(state)) changedHandBacks.add(node);
  }

  // Two arms of one `if` or `?:` never both run. After them, mutations from either continuing arm count. An `if`
  // using the same stable guard also skips facts still confined to the opposite outcome.
  function walkBranches(node: Node, { condition, first, second }: ExclusiveBranches) {
    const before = new Set(mutated);
    const entriesBefore = entries;
    const guard = ts.isIfStatement(node) ? guardOf(node.expression, root, checker) : undefined;
    const caseGuard = caseGuardOf(condition, subject);
    const paired =
      lastGuarded?.symbol === guard?.symbol &&
      lastGuarded?.statement.parent === node.parent &&
      lastGuarded?.statement.end <= node.pos
        ? lastGuarded
        : undefined;
    // Both arms read the same earlier facts, before writes in either arm can invalidate them.
    if (paired) lastGuarded = undefined;
    // What each continuing outcome holds at its end, inherited changes included.
    const held = new Map<boolean, Set<object>>();
    // The path off the end of each arm, and whether a jump inside one dropped values that the arm started with.
    const ends: (Path | undefined)[] = [];
    let isNarrowedInside = false;
    const arms = [first, second].map((arm, index) => () => {
      // Whether the guard binding is truthy in this arm.
      const isTruthy = (index === 0) !== guard?.isNegated;
      const excluded = guard && paired?.onlyWhen.get(!isTruthy);
      const entering = caseGuard ? valuesInArm(caseGuard, entriesBefore, index === 0) : entriesBefore;
      resume([{ facts: new Set([...before].filter((symbol) => !excluded?.has(symbol))), entries: entering }]);
      const outerGuards = stableGuards;
      if (guard) stableGuards = new Map([...stableGuards, [guard.symbol, isTruthy]]);
      if (arm) walk(arm);
      stableGuards = outerGuards;
      ends[index] = currentPath();
      if (!isReachable) return;
      isNarrowedInside ||= entries !== entering;
      held.set(isTruthy, new Set(mutated));
    });
    walkAlternatives(aliases, arms);
    resume(ends);
    if (caseGuard) {
      const [whenTrue, whenFalse] = ends;
      if (!whenTrue || !whenFalse) {
        const proven = valuesProvenFor(caseGuard, entries, Boolean(whenTrue));
        if (runningSwitch && proven !== entries) runningSwitch.lostPossibleValues = true;
        entries = proven;
      } else if (!isNarrowedInside) entries = entriesBefore;
    }
    if (!guard) return;
    const onlyWhen = new Map<boolean, Set<object>>();
    for (const [isTruthy, facts] of held)
      onlyWhen.set(isTruthy, new Set([...facts].filter((symbol) => !held.get(!isTruthy)?.has(symbol))));
    lastGuarded = {
      statement: node,
      symbol: guard.symbol,
      onlyWhen,
      continuing: held.size === 1 ? held.has(true) : undefined,
    };
  }

  function walkDeferred(node: Node) {
    const mutatedBefore = new Set(mutated);
    const outerPending = pending;
    const outerThrown = thrown;
    const outerWrites = writes;
    const outerGuarded = lastGuarded;
    pending = new Set();
    thrown = undefined;
    writes = undefined;
    lastGuarded = undefined;
    tryPath(aliases, () => run(node));
    pending = outerPending;
    thrown = outerThrown;
    writes = outerWrites;
    lastGuarded = outerGuarded;
    replaceMembers(mutated, mutatedBefore);
  }

  // What a promise chain has surely changed by the time it settles, either way. Each step is worked out once.
  function changedOnceSettled(promise: Node): Set<object> | undefined {
    const known = changedByStep.get(promise);
    if (known) return known;
    const step = promiseStepSettlement(promise, checker);
    if (!step) return;
    const changed = new Set(changedOnceSettled(step.receiver));
    // A throw also settles the promise, so nothing after a call that may throw is sure to have run.
    // What the callback assigns to its aliases is followed while it is read, then undone.
    function evaluate(value: Expression, declaration?: VariableDeclaration): boolean {
      const operation = unwrapExpression(value);
      // A write resolves its receiver before its operands can rebind an alias.
      const symbol = mutatedSymbolOf(operation, checker, aliases);
      if (settlementMayThrowBeforeEffect(operation, checker, evaluate)) return false;
      if (symbol) changed.add(symbol);
      else if (mayThrow(operation)) return false;
      if (invokesPropertySetter(operation, checker)) return false;
      forgetWritten(operation, checker, aliases);
      recordAlias(declaration ?? operation, checker, aliases, writersByName);
      return true;
    }
    tryPath(aliases, () => {
      for (const evaluation of step.evaluated) {
        // A pattern's reads, keys and defaults can write or throw, and are not followed.
        if (destructures(evaluation)) break;
        const declaration = ts.isVariableDeclaration(evaluation) ? evaluation : undefined;
        const value = ts.isVariableDeclaration(evaluation) ? evaluation.initializer : evaluation;
        if (value && !evaluate(value, declaration)) break;
      }
    });
    changedByStep.set(promise, changed);
    return changed;
  }

  // The callback sees what the promise it follows has surely done. What it changes itself stays pending for its
  // siblings, except what an `async` function does before it can first suspend.
  function walkLater(callback: Node) {
    const before = new Set(mutated);
    const receiver = fulfilledReceiverOf(callback, checker);
    for (const symbol of (receiver && pendingByReceiver.get(receiver)) ?? []) mutated.add(symbol);
    const rejected = rejectedReceiverOf(callback, checker);
    const chained = chainedReceiverOf(callback, checker);
    for (const symbol of (chained && changedOnceSettled(chained)) ?? []) mutated.add(symbol);
    const outerPending = pending;
    const outerPrefixEnd = prefixEnd;
    const outerChangedInPrefix = changedInPrefix;
    pending = new Set();
    prefixEnd = synchronousPrefixEnd(callback, checker);
    changedInPrefix = new Set();
    walkSkippable(callback, () => {
      for (const symbol of (rejected && rejectedByStep.get(rejected)) ?? []) mutated.add(symbol);
      run(callback);
    });
    for (const symbol of mutated) if (!before.has(symbol)) outerPending.add(symbol);
    for (const symbol of pending) outerPending.add(symbol);
    pending = outerPending;
    replaceMembers(mutated, new Set([...before, ...changedInPrefix]));
    prefixEnd = outerPrefixEnd;
    changedInPrefix = outerChangedInPrefix;
  }

  // Keeps what one promise leaves pending apart from its siblings, for the step chained onto it.
  function walkReceiver(call: CallExpression) {
    const outerPending = pending;
    pending = new Set();
    dispatch(call);
    pendingByReceiver.set(call, pending);
    for (const symbol of pending) outerPending.add(symbol);
    pending = outerPending;
  }

  // An `await` that is a whole statement also waits for promises an earlier one started, as in `await Promise.all(tasks)`.
  function settleAwait(node: Node, outerPending: Set<object>) {
    const addPending = (symbol: object) => {
      mutated.add(symbol);
      forgetGuardedWrite(symbol);
    };
    for (const symbol of pending) addPending(symbol);
    pending = outerPending;
    if (!ts.isExpressionStatement(outermostWrapper(node).parent)) return;
    for (const symbol of pending) addPending(symbol);
    pending.clear();
  }

  // Every path out of the `try` or `catch`, jumping or not, runs `finally` first. What `finally` writes goes on with
  // each of them, unless it jumps away itself and replaces them all.
  function walkTry({ tryBlock, catchClause, finallyBlock }: TryStatement) {
    const walkProtected = () => {
      if (catchClause) walkTryCatch(tryBlock, catchClause);
      else walkOptionally(() => walk(tryBlock));
    };
    if (!finallyBlock) {
      walkProtected();
      return;
    }
    const leaving = walkEnclosed(walkProtected);
    const completed = currentPath();
    // Only the last guarded statement of a try without catch can supply this normal-completion fact.
    const guard = !catchClause && lastGuarded?.statement === tryBlock.statements.at(-1) ? lastGuarded : undefined;
    const outerNormal = normalFinally;
    const normal =
      guard?.continuing === undefined
        ? undefined
        : {
            symbol: guard.symbol,
            value: guard.continuing,
            writes: new Set<object>(),
          };
    resume([completed, ...exitPaths(leaving)]);
    const entering = new Set(mutated);
    normalFinally = normal;
    const written = collectWrites(() => walk(finallyBlock));
    normalFinally = outerNormal;
    const added = [...written.keys(), ...[...mutated].filter((symbol) => !entering.has(symbol))];
    const withAdded = (path: Path, additions = added): Path => {
      const continuing = path.carry && additions.filter((symbol) => mayReferToItself(symbol, aliases));
      return {
        ...path,
        facts: new Set([...path.facts, ...additions]),
        carry: continuing?.length
          ? path.carry?.map((carry) => ({
              ...carry,
              facts: new Set([...carry.facts, ...continuing]),
            }))
          : path.carry,
      };
    };
    if (isReachable) {
      forwardExits(leaving, exits, withAdded);
      const normalAdded = normal ? added.filter((symbol) => !written.has(symbol) || normal.writes.has(symbol)) : added;
      resume([completed && withAdded(completed, normalAdded)]);
    }
    for (const symbol of written.keys()) noteWrite(symbol);
  }

  function walkTryCatch(tryBlock: Block, catchClause: CatchClause) {
    // The general throw model is incomplete, but an empty statement cannot produce an exceptional completion.
    if (tryBlock.statements.every(ts.isEmptyStatement)) return;
    const before = new Set(mutated);
    const entriesBefore = entries;
    const outerThrown = thrown;
    const reached = new Set<object>();
    thrown = reached;
    const leaving = walkEnclosed(() => walkOptionally(() => walk(tryBlock)));
    thrown = outerThrown;
    // Explicit throws may carry changes made by a `finally` after the throw was evaluated.
    const caught = takeExit(leaving, { kind: 'throw', target: undefined });
    forwardExits(leaving, exits, (path) => path);
    const completed = currentPath();
    resume([{ facts: new Set([...before, ...reached, ...(caught?.facts ?? [])]), entries: entriesBefore }]);
    walkOptionally(() => walk(catchClause));
    arrive(completed);
  }

  walk(root);
  return changedHandBacks;
}

export { walkRunningCode };
