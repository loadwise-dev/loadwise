import { syntaxKindSet, ts, isDefaultLibrary } from '../shared/analysis/compiler.js';
import { importedFrom } from '../security/bindings.js';
import { isAsyncFunction } from '../shared/analysis/ast-helpers.js';
import { unwrapStableAlias } from './signal-aliases.js';
import type {
  ArrowFunction,
  CallExpression,
  DoStatement,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  IterationStatement,
  MethodDeclaration,
  Node,
  ParameterDeclaration,
  Statement,
  SwitchStatement,
  TryStatement,
} from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';
import type { ReactiveTarget } from './signal-mutation-lifecycle.js';

export type CallableBody = ArrowFunction | FunctionExpression | FunctionDeclaration | MethodDeclaration;
export type NotificationStatus = 'notified' | 'quiet' | 'unknown';
// One mutable budget per analysis: every nested setter callback charges the same count, so sibling calls cannot
// restart the limit.
export type NotificationBudget = { remaining: number };
export type NotificationState = {
  seen: Set<Node>;
  budget: NotificationBudget;
  // The parameter declarations that hold the same reference the signal stores, from the outer identity updater
  // down to the helper currently analyzed.
  sameValueParameters: ReadonlySet<Node>;
};

export interface UpdaterFlowContext {
  updater: CallableBody;
  target: ReactiveTarget;
  checker: CheckerAdapter;
  state: NotificationState;
  notifies: (node: Node, target: ReactiveTarget, checker: CheckerAdapter, state?: NotificationState) => boolean;
  resolveCallable: (expression: Expression, checker: CheckerAdapter) => CallableBody | undefined;
  isKnownSafeCall: (
    call: CallExpression,
    target: ReactiveTarget,
    updater: CallableBody,
    checker: CheckerAdapter,
    state: NotificationState,
  ) => boolean;
}

// How the quiet paths of a statement finish: normally, by leaving the function, by jumping out of the enclosing
// loop or switch, or by suspending at an `await`. A path that notifies sets none of them.
type FlowOutcome = {
  fallsThroughQuiet: boolean;
  returnsQuiet: boolean;
  throwsQuiet: boolean;
  breaksQuiet: boolean;
  breakLabels?: ReadonlySet<string>;
  continuesQuiet: boolean;
  hasUnknown: boolean;
};
type QuietOutcome = Omit<FlowOutcome, 'hasUnknown' | 'breakLabels'>;

const MAX_UPDATER_HELPER_VISITS = 64;
const synchronousWrapperNames = new Set(['batch', 'untrack']);
const deferredCallNames = new Set([
  'setTimeout',
  'setInterval',
  'setImmediate',
  'nextTick',
  'queueMicrotask',
  'requestAnimationFrame',
  'requestIdleCallback',
  'then',
  'catch',
  'finally',
]);
// Array iteration methods run their callback during the call itself, so a write inside one has already happened
// when the call returns. Schedulers and event subscriptions are deferred by `deferredCallNames` instead.
const synchronousCallbackMethods = new Set([
  'every',
  'filter',
  'find',
  'findIndex',
  'findLast',
  'findLastIndex',
  'flatMap',
  'forEach',
  'map',
  'reduce',
  'reduceRight',
  'some',
  'sort',
  'toSorted',
]);
// A project module can export its own synchronous `nextTick`, so an import defers only when its module names a
// platform scheduler and its export is one of that module's scheduling functions.
const deferredSchedulerExports = new Map<string, ReadonlySet<string>>([
  ['node:process', new Set(['nextTick'])],
  ['process', new Set(['nextTick'])],
  ['node:timers', new Set(['setTimeout', 'setInterval', 'setImmediate'])],
  ['timers', new Set(['setTimeout', 'setInterval', 'setImmediate'])],
  ['node:timers/promises', new Set(['setTimeout', 'setImmediate'])],
  ['timers/promises', new Set(['setTimeout', 'setImmediate'])],
]);

export const shortCircuitOperators = syntaxKindSet(() => [
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.QuestionQuestionToken,
  ts.SyntaxKind.AmpersandAmpersandEqualsToken,
  ts.SyntaxKind.BarBarEqualsToken,
  ts.SyntaxKind.QuestionQuestionEqualsToken,
]);

function flowOf(quiet: Partial<QuietOutcome>, hasUnknown = false): FlowOutcome {
  return {
    fallsThroughQuiet: false,
    returnsQuiet: false,
    throwsQuiet: false,
    breaksQuiet: false,
    continuesQuiet: false,
    ...quiet,
    hasUnknown,
  };
}

const quietFlow = (hasUnknown = false): FlowOutcome => flowOf({ fallsThroughQuiet: true }, hasUnknown);
const notifiedFlow = (hasUnknown = false): FlowOutcome => flowOf({}, hasUnknown);
function exitFlow(kind: 'returnsQuiet' | 'throwsQuiet' | 'breaksQuiet' | 'continuesQuiet'): FlowOutcome {
  return {
    fallsThroughQuiet: false,
    returnsQuiet: kind === 'returnsQuiet',
    throwsQuiet: kind === 'throwsQuiet',
    breaksQuiet: kind === 'breaksQuiet',
    continuesQuiet: kind === 'continuesQuiet',
    hasUnknown: false,
  };
}

// A quiet path that continues past the statement, however it finishes.
function keepsGoing(outcome: FlowOutcome): boolean {
  return (
    outcome.fallsThroughQuiet ||
    outcome.returnsQuiet ||
    outcome.throwsQuiet ||
    outcome.breaksQuiet ||
    !!outcome.breakLabels?.size ||
    outcome.continuesQuiet
  );
}

export function createNotificationState(updater?: CallableBody): NotificationState {
  return {
    seen: new Set(),
    budget: { remaining: MAX_UPDATER_HELPER_VISITS },
    sameValueParameters: sameValueParametersOf(undefined, updater),
  };
}

// The parameter that receives the stored value. An explicit TypeScript `this` parameter is erased and does not
// receive an argument.
export function valueParameter(updater: CallableBody | undefined): ParameterDeclaration | undefined {
  return updater?.parameters.find((parameter) => !(ts.isIdentifier(parameter.name) && parameter.name.text === 'this'));
}

// The parameter declarations that hold the reference the signal stores: the outer updater's parameter and, once a
// helper is called with it, that helper's matching parameter.
function sameValueParametersOf(
  existing: ReadonlySet<Node> | undefined,
  updater: CallableBody | undefined,
): ReadonlySet<Node> {
  const parameters = new Set<Node>(existing);
  const first = valueParameter(updater);
  if (first) parameters.add(first);
  return parameters;
}

export function withSameValueUpdater(state: NotificationState | undefined, updater: CallableBody): NotificationState {
  const base = state ?? createNotificationState();
  return { ...base, sameValueParameters: sameValueParametersOf(base.sameValueParameters, updater) };
}

export function isAnalyzableCallable(callable: CallableBody | undefined): boolean {
  return (
    callable?.body !== undefined &&
    !isAsyncFunction(callable) &&
    (ts.isArrowFunction(callable) || !callable.asteriskToken) &&
    !callable.parameters.some((param) => param.initializer || !ts.isIdentifier(param.name))
  );
}

// The call that runs a function expression immediately, past parentheses, `as`, `!` and `satisfies`.
export function immediatelyInvokedCall(node: Node): CallExpression | undefined {
  let current = node;
  let parent = current.parent;
  while (
    parent &&
    (ts.isParenthesizedExpression(parent) ||
      ts.isAsExpression(parent) ||
      ts.isNonNullExpression(parent) ||
      ts.isSatisfiesExpression(parent) ||
      ts.isTypeAssertionExpression(parent))
  ) {
    current = parent;
    parent = current.parent;
  }
  if (!parent || !ts.isCallExpression(parent) || ts.skipOuterExpressions(parent.expression) !== node) return;
  return parent;
}

// A subclass can override any member that is not private, and a static method is no exception: `this.append`
// inside an inherited static method resolves to the subclass member when the subclass owns the call.
export function isOverridableMethod(node: CallableBody): boolean {
  if (!ts.isMethodDeclaration(node) || ts.isPrivateIdentifier(node.name)) return false;
  const flags = ts.getCombinedModifierFlags(node);
  return (flags & ts.ModifierFlags.Private) === 0;
}

// A generator body does not run when the function is called; only advancing the iterator starts it.
export function isGeneratorCallable(node: Node): boolean {
  return (
    (ts.isFunctionDeclaration(node) || ts.isFunctionExpression(node) || ts.isMethodDeclaration(node)) &&
    node.asteriskToken !== undefined
  );
}

// The end of the first `await` or `yield` in a function: its operand runs before the function suspends, and every
// statement after it runs only once the function resumes.
export function firstSuspensionEnd(node: Node): number | undefined {
  let earliest: number | undefined;
  const visit = (child: Node): void => {
    if (child !== node && ts.isFunctionLike(child)) return;
    if (
      (ts.isAwaitExpression(child) || ts.isYieldExpression(child)) &&
      (earliest === undefined || child.end < earliest)
    )
      earliest = child.end;
    ts.forEachChild(child, visit);
  };
  ts.forEachChild(node, visit);
  return earliest;
}

// A function that contains an `await` or `yield` re-enters here only when it is resuming, so it suspends quietly.
function suspendingFlow(operand: FlowOutcome): FlowOutcome {
  return {
    fallsThroughQuiet: false,
    returnsQuiet: operand.fallsThroughQuiet || operand.returnsQuiet,
    throwsQuiet: operand.throwsQuiet,
    breaksQuiet: operand.breaksQuiet,
    continuesQuiet: operand.continuesQuiet,
    hasUnknown: operand.hasUnknown,
  };
}

function isDeferredCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  const imported = importedFrom(callee, checker);
  if (imported?.exported) return deferredSchedulerExports.get(imported.module)?.has(imported.exported) ?? false;
  const name = ts.isIdentifier(callee) ? callee : ts.isPropertyAccessExpression(callee) ? callee.name : undefined;
  if (!name || !deferredCallNames.has(name.text)) return false;
  const declaration = checker.getSymbolAtLocation(name)?.valueDeclaration;
  return !declaration || declaration.getSourceFile().isDeclarationFile;
}

function isSynchronousWrapper(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  const imported = importedFrom(callee, checker);
  return (
    imported?.module === 'solid-js' && Boolean(imported.exported && synchronousWrapperNames.has(imported.exported))
  );
}

// Whether the call hands each function argument to a built-in that invokes it before returning. A project
// declaration file describes project JavaScript that can defer its callback, so only the default library counts.
export function isSynchronousCallbackCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !synchronousCallbackMethods.has(callee.name.text)) return false;
  const declaration = checker.getSymbolAtLocation(callee.name)?.valueDeclaration;
  return declaration !== undefined && isDefaultLibrary(checker, declaration.getSourceFile());
}

function mergeBreaks(first?: FlowOutcome, second?: FlowOutcome): ReadonlySet<string> | undefined {
  if (!first?.breakLabels) return second?.breakLabels;
  if (!second?.breakLabels) return first.breakLabels;
  return new Set([...first.breakLabels, ...second.breakLabels]);
}

function seqFlow(first: FlowOutcome, next: () => FlowOutcome): FlowOutcome {
  if (!first.fallsThroughQuiet) return first;
  const second = next();
  return {
    fallsThroughQuiet: second.fallsThroughQuiet,
    returnsQuiet: first.returnsQuiet || second.returnsQuiet,
    throwsQuiet: first.throwsQuiet || second.throwsQuiet,
    breaksQuiet: first.breaksQuiet || second.breaksQuiet,
    breakLabels: mergeBreaks(first, second),
    continuesQuiet: first.continuesQuiet || second.continuesQuiet,
    hasUnknown: first.hasUnknown || second.hasUnknown,
  };
}

function branchFlow(left: FlowOutcome, right: FlowOutcome): FlowOutcome {
  return {
    fallsThroughQuiet: left.fallsThroughQuiet || right.fallsThroughQuiet,
    returnsQuiet: left.returnsQuiet || right.returnsQuiet,
    throwsQuiet: left.throwsQuiet || right.throwsQuiet,
    breaksQuiet: left.breaksQuiet || right.breaksQuiet,
    breakLabels: mergeBreaks(left, right),
    continuesQuiet: left.continuesQuiet || right.continuesQuiet,
    hasUnknown: left.hasUnknown || right.hasUnknown,
  };
}

// Every path that enters the `finally` block runs it, and its own completion replaces the one the body was
// carrying, so those exits count on every entered path and not only when the body falls through.
function composeFinally(body: FlowOutcome, fin: FlowOutcome): FlowOutcome {
  const resumes = fin.fallsThroughQuiet;
  const entered = keepsGoing(body);
  const replaced = (quiet: keyof QuietOutcome) => (body[quiet] && resumes) || (entered && fin[quiet]);
  return {
    fallsThroughQuiet: body.fallsThroughQuiet && resumes,
    returnsQuiet: replaced('returnsQuiet'),
    throwsQuiet: replaced('throwsQuiet'),
    breaksQuiet: replaced('breaksQuiet'),
    breakLabels: mergeBreaks(resumes ? body : undefined, entered ? fin : undefined),
    continuesQuiet: replaced('continuesQuiet'),
    hasUnknown: body.hasUnknown || fin.hasUnknown,
  };
}

function analyzeTryFlow(node: TryStatement, ctx: UpdaterFlowContext): FlowOutcome {
  const tryFlow = analyzeNodeFlow(node.tryBlock, ctx);
  let afterTry = tryFlow;
  if (node.catchClause && tryFlow.throwsQuiet) {
    const catchFlow = analyzeNodeFlow(node.catchClause.block, ctx);
    // The throwing path continues in the `catch`; every other quiet completion keeps its own kind.
    afterTry = {
      fallsThroughQuiet: tryFlow.fallsThroughQuiet || catchFlow.fallsThroughQuiet,
      returnsQuiet: tryFlow.returnsQuiet || catchFlow.returnsQuiet,
      throwsQuiet: catchFlow.throwsQuiet,
      breaksQuiet: tryFlow.breaksQuiet || catchFlow.breaksQuiet,
      breakLabels: mergeBreaks(tryFlow, catchFlow),
      continuesQuiet: tryFlow.continuesQuiet || catchFlow.continuesQuiet,
      hasUnknown: tryFlow.hasUnknown || catchFlow.hasUnknown,
    };
  }
  return node.finallyBlock ? composeFinally(afterTry, analyzeNodeFlow(node.finallyBlock, ctx)) : afterTry;
}

function analyzeCallFlow(node: CallExpression, ctx: UpdaterFlowContext): FlowOutcome {
  let argsFlow = analyzeNodeFlow(node.expression, ctx);
  for (const arg of node.arguments) argsFlow = seqFlow(argsFlow, () => analyzeNodeFlow(arg, ctx));
  return seqFlow(argsFlow, () => {
    // The setter runs only after its argument and updater complete, so the notification follows their flow.
    if (ctx.notifies(node, ctx.target, ctx.checker, ctx.state)) return notifiedFlow();
    if (isDeferredCall(node, ctx.checker)) return quietFlow();
    if (isSynchronousWrapper(node, ctx.checker))
      return analyzeHelperFlow(
        node.arguments[0] ? ctx.resolveCallable(node.arguments[0], ctx.checker) : undefined,
        ctx,
      );
    if (isSynchronousCallbackCall(node, ctx.checker)) return analyzeCallbackFlow(node, ctx);
    if (ctx.isKnownSafeCall(node, ctx.target, ctx.updater, ctx.checker, ctx.state)) return quietFlow();
    return analyzeHelperFlow(ctx.resolveCallable(node.expression, ctx.checker), ctx, node);
  });
}

// Each function argument of a synchronous callback API runs during the call, in argument order.
function analyzeCallbackFlow(node: CallExpression, ctx: UpdaterFlowContext): FlowOutcome {
  let outcome = quietFlow();
  for (const arg of node.arguments) {
    outcome = seqFlow(outcome, () => analyzeHelperFlow(ctx.resolveCallable(arg, ctx.checker), ctx));
  }
  return outcome;
}

function analyzeHelperFlow(
  helper: CallableBody | undefined,
  ctx: UpdaterFlowContext,
  call?: CallExpression,
): FlowOutcome {
  if (!helper?.body || !isAnalyzableCallable(helper) || isOverridableMethod(helper)) return quietFlow(true);
  const state: NotificationState = call
    ? { ...ctx.state, sameValueParameters: bindHelperParameters(ctx.state, helper, call, ctx.checker) }
    : ctx.state;
  const flow = analyzeUpdater({ ...ctx, updater: helper, state }, undefined);
  if (!flow) return notifiedFlow();
  if (!keepsGoing(flow) && !flow.hasUnknown) return notifiedFlow();
  // From the caller's side the helper's `return` is a normal completion; a helper that always throws throws here.
  return {
    fallsThroughQuiet: flow.fallsThroughQuiet || flow.returnsQuiet,
    returnsQuiet: false,
    throwsQuiet: flow.throwsQuiet,
    breaksQuiet: false,
    continuesQuiet: false,
    hasUnknown: flow.hasUnknown,
  };
}

function bindHelperParameters(
  state: NotificationState,
  helper: CallableBody,
  call: CallExpression,
  checker: CheckerAdapter,
): ReadonlySet<Node> {
  const bound = new Set<Node>(state.sameValueParameters);
  const parameters = helper.parameters.filter(
    (parameter) => !(ts.isIdentifier(parameter.name) && parameter.name.text === 'this'),
  );
  call.arguments.forEach((argument, index) => {
    const parameter = parameters[index];
    const declaration = parameterDeclaration(argument, checker);
    // A rest parameter is a fresh array, not the stored reference itself.
    if (parameter && !parameter.dotDotDotToken && declaration !== undefined && bound.has(declaration))
      bound.add(parameter);
  });
  return bound;
}

function parameterDeclaration(argument: Expression, checker: CheckerAdapter): Node | undefined {
  const value = unwrapStableAlias(argument, checker);
  if (!ts.isIdentifier(value)) return;
  const symbol = checker.getSymbolAtLocation(value);
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

function analyzeChildrenFlow(node: Node, ctx: UpdaterFlowContext): FlowOutcome {
  let outcome = quietFlow();
  const children: Node[] = [];
  ts.forEachChild(node, (child) => {
    children.push(child);
  });
  for (const child of children) outcome = seqFlow(outcome, () => analyzeNodeFlow(child, ctx));
  return outcome;
}

function analyzeIterationFlow(node: IterationStatement, ctx: UpdaterFlowContext): FlowOutcome {
  // A `for await` awaits its first value, so the body runs only once the function has suspended.
  if (ts.isForOfStatement(node) && node.awaitModifier) return suspendingFlow(analyzeNodeFlow(node.expression, ctx));
  if (ts.isDoStatement(node)) return analyzeDoFlow(node, ctx);
  // A `for` initializer, a loop condition and a `for…of`/`for…in` iterable run before the loop can exit, so a
  // notification there holds for every path. The body may run zero times, and a `for` increment only runs after it.
  let outcome = quietFlow();
  let skippable = quietFlow();
  ts.forEachChild(node, (child) => {
    if (child !== node.statement && !(ts.isForStatement(node) && child === node.incrementor)) {
      outcome = seqFlow(outcome, () => analyzeNodeFlow(child, ctx));
      return;
    }
    // The body and the `for` increment are unreachable once a mandatory part ends the path.
    const childFlow = outcome.fallsThroughQuiet ? analyzeNodeFlow(child, ctx) : quietFlow();
    skippable = {
      fallsThroughQuiet: true,
      returnsQuiet: skippable.returnsQuiet || childFlow.returnsQuiet,
      throwsQuiet: skippable.throwsQuiet || childFlow.throwsQuiet,
      breaksQuiet: skippable.breaksQuiet || childFlow.breaksQuiet,
      breakLabels: mergeBreaks(skippable, childFlow),
      continuesQuiet: skippable.continuesQuiet || childFlow.continuesQuiet,
      hasUnknown: skippable.hasUnknown || childFlow.hasUnknown,
    };
  });
  const loopFlow = outcome.fallsThroughQuiet ? branchFlow(outcome, skippable) : outcome;
  // A `break` leaves the loop and continues after it; `continue` only reaches the next iteration.
  return {
    ...loopFlow,
    fallsThroughQuiet: loopFlow.fallsThroughQuiet || loopFlow.breaksQuiet || loopFlow.continuesQuiet,
    breaksQuiet: false,
    continuesQuiet: false,
  };
}

// A `do` loop runs its body before the condition can exit, so its first iteration is not a path that skips it.
// A `break` leaves before the condition; `continue` and normal completion still evaluate it.
function analyzeDoFlow(node: DoStatement, ctx: UpdaterFlowContext): FlowOutcome {
  const bodyFlow = analyzeNodeFlow(node.statement, ctx);
  const conditionReached = bodyFlow.fallsThroughQuiet || bodyFlow.continuesQuiet;
  const loopFlow = conditionReached
    ? seqFlow({ ...bodyFlow, fallsThroughQuiet: true, breaksQuiet: false, continuesQuiet: false }, () =>
        analyzeNodeFlow(node.expression, ctx),
      )
    : { ...bodyFlow, continuesQuiet: false };
  return bodyFlow.breaksQuiet ? { ...loopFlow, fallsThroughQuiet: true, breaksQuiet: false } : loopFlow;
}

function analyzeSwitchFlow(node: SwitchStatement, ctx: UpdaterFlowContext): FlowOutcome {
  const clauses = node.caseBlock.clauses;
  // The matching search evaluates case expressions in order, so the first `case` expression runs on every path that
  // reaches the switch. Later expressions only run when the earlier cases did not match.
  const firstCase = clauses.find(ts.isCaseClause);
  return seqFlow(analyzeNodeFlow(node.expression, ctx), () =>
    seqFlow(firstCase ? analyzeNodeFlow(firstCase.expression, ctx) : quietFlow(), () => {
      const suffixes: FlowOutcome[] = [];
      let hasDefault = false;
      for (let index = clauses.length - 1; index >= 0; index -= 1) {
        const clause = clauses[index];
        if (ts.isDefaultClause(clause)) hasDefault = true;
        const flow = analyzeStatementsFlow(clause.statements, 0, ctx);
        const next = suffixes[index + 1];
        // A clause that completes normally runs the next clause's statements, so a notification the clause falls into
        // still runs on that path; an explicit `break` cannot.
        suffixes[index] = next ? seqFlow(flow, () => next) : flow;
      }
      let outcome: FlowOutcome = { ...quietFlow(), fallsThroughQuiet: !hasDefault };
      for (const suffix of suffixes) outcome = branchFlow(outcome, suffix);
      // A `break` that leaves the switch continues after it.
      return outcome.breaksQuiet ? { ...outcome, fallsThroughQuiet: true, breaksQuiet: false } : outcome;
    }),
  );
}

function analyzeStatementFlow(node: Node, ctx: UpdaterFlowContext): FlowOutcome | undefined {
  if (ts.isBlock(node)) return analyzeStatementsFlow(node.statements, 0, ctx);
  if (ts.isBreakStatement(node)) {
    if (!node.label) return exitFlow('breaksQuiet');
    return { ...notifiedFlow(), breakLabels: new Set([node.label.text]) };
  }
  if (ts.isLabeledStatement(node)) {
    const inner = analyzeNodeFlow(node.statement, ctx);
    if (!inner.breakLabels?.has(node.label.text)) return inner;
    const breakLabels = new Set(inner.breakLabels);
    breakLabels.delete(node.label.text);
    return { ...inner, fallsThroughQuiet: true, breakLabels };
  }
  if (ts.isContinueStatement(node)) return exitFlow('continuesQuiet');
  if (ts.isReturnStatement(node)) {
    const expr = node.expression ? analyzeNodeFlow(node.expression, ctx) : quietFlow();
    return {
      fallsThroughQuiet: false,
      returnsQuiet: expr.fallsThroughQuiet || expr.returnsQuiet,
      throwsQuiet: expr.throwsQuiet,
      breaksQuiet: expr.breaksQuiet,
      continuesQuiet: expr.continuesQuiet,
      hasUnknown: expr.hasUnknown,
    };
  }
  if (ts.isThrowStatement(node)) {
    const expr = analyzeNodeFlow(node.expression, ctx);
    return {
      fallsThroughQuiet: false,
      returnsQuiet: expr.returnsQuiet,
      throwsQuiet: expr.fallsThroughQuiet || expr.throwsQuiet,
      breaksQuiet: expr.breaksQuiet,
      continuesQuiet: expr.continuesQuiet,
      hasUnknown: expr.hasUnknown,
    };
  }
  if (ts.isIfStatement(node)) {
    return seqFlow(analyzeNodeFlow(node.expression, ctx), () =>
      branchFlow(
        analyzeNodeFlow(node.thenStatement, ctx),
        node.elseStatement ? analyzeNodeFlow(node.elseStatement, ctx) : quietFlow(),
      ),
    );
  }
  if (ts.isTryStatement(node)) return analyzeTryFlow(node, ctx);
  if (ts.isIterationStatement(node, false)) return analyzeIterationFlow(node, ctx);
  if (ts.isSwitchStatement(node)) return analyzeSwitchFlow(node, ctx);
}

function analyzeNodeFlow(node: Node, ctx: UpdaterFlowContext): FlowOutcome {
  if (ts.isFunctionLike(node)) return quietFlow();
  if (!ts.isCallExpression(node) && ctx.notifies(node, ctx.target, ctx.checker, ctx.state)) return notifiedFlow();
  const stmtFlow = analyzeStatementFlow(node, ctx);
  if (stmtFlow) return stmtFlow;
  if (ts.isConditionalExpression(node)) {
    return seqFlow(analyzeNodeFlow(node.condition, ctx), () =>
      branchFlow(analyzeNodeFlow(node.whenTrue, ctx), analyzeNodeFlow(node.whenFalse, ctx)),
    );
  }
  if (ts.isBinaryExpression(node) && shortCircuitOperators.has(node.operatorToken.kind)) {
    return seqFlow(analyzeNodeFlow(node.left, ctx), () => branchFlow(analyzeNodeFlow(node.right, ctx), quietFlow()));
  }
  if (ts.isCallExpression(node)) return analyzeCallFlow(node, ctx);
  if (ts.isAwaitExpression(node) || ts.isYieldExpression(node))
    return suspendingFlow(node.expression ? analyzeNodeFlow(node.expression, ctx) : quietFlow());
  return analyzeChildrenFlow(node, ctx);
}

function analyzeStatementsFlow(
  statements: readonly Statement[],
  startIndex: number,
  ctx: UpdaterFlowContext,
): FlowOutcome {
  let outcome = quietFlow();
  for (let i = startIndex; i < statements.length && outcome.fallsThroughQuiet; i += 1) {
    const stmt = statements[i];
    outcome = seqFlow(outcome, () => analyzeNodeFlow(stmt, ctx));
  }
  return outcome;
}

// A quiet throw out of the `try` block continues in its `catch`; a finalizer then runs on the way out.
function afterTryFlow(outcome: FlowOutcome, child: Node, node: TryStatement, ctx: UpdaterFlowContext): FlowOutcome {
  let pending = outcome;
  if (child === node.tryBlock && node.catchClause && pending.throwsQuiet) {
    const caught = analyzeNodeFlow(node.catchClause.block, ctx);
    pending = {
      fallsThroughQuiet: pending.fallsThroughQuiet || caught.fallsThroughQuiet,
      returnsQuiet: pending.returnsQuiet || caught.returnsQuiet,
      throwsQuiet: caught.throwsQuiet,
      breaksQuiet: pending.breaksQuiet || caught.breaksQuiet,
      breakLabels: mergeBreaks(pending, caught),
      continuesQuiet: pending.continuesQuiet || caught.continuesQuiet,
      hasUnknown: pending.hasUnknown || caught.hasUnknown,
    };
  }
  if ((child === node.tryBlock || child === node.catchClause) && node.finallyBlock)
    return composeFinally(pending, analyzeNodeFlow(node.finallyBlock, ctx));
  return pending;
}

function analyzeAfterNode(afterNode: Node, ctx: UpdaterFlowContext): FlowOutcome {
  let outcome = quietFlow();
  for (
    let child: Node = afterNode, parent = afterNode.parent;
    parent && child !== ctx.updater;
    child = parent, parent = parent.parent
  ) {
    if (ts.isBlock(parent)) {
      const idx = parent.statements.findIndex((statement) => statement === child);
      if (idx !== -1) outcome = seqFlow(outcome, () => analyzeStatementsFlow(parent.statements, idx + 1, ctx));
    } else if (
      ts.isBinaryExpression(parent) &&
      parent.operatorToken.kind === ts.SyntaxKind.CommaToken &&
      parent.left === child
    ) {
      // The comma's right operand is evaluated next, in the same statement.
      outcome = seqFlow(outcome, () => analyzeNodeFlow(parent.right, ctx));
    } else if (ts.isThrowStatement(parent) && parent.expression === child && outcome.fallsThroughQuiet) {
      // The operand of a throw completes first; a quiet completion there still leaves the statement as a throw.
      outcome = { ...outcome, fallsThroughQuiet: false, throwsQuiet: true };
    } else if (ts.isTryStatement(parent)) {
      outcome = afterTryFlow(outcome, child, parent, ctx);
    }
    // A pending return, throw, break or continue still runs the enclosing finalizers; only a notified path stops.
    if (!keepsGoing(outcome)) break;
  }
  return outcome;
}

// The quiet outcome of one updater, or undefined when re-entering it while it is already being analyzed.
function analyzeUpdater(ctx: UpdaterFlowContext, afterNode: Node | undefined): FlowOutcome | undefined {
  const { updater, state } = ctx;
  if (!updater.body) return quietFlow();
  // Re-entry: a recursive call notifies whenever the recursion reaches a notification, so treating it as notified
  // keeps the analysis from inventing a quiet path around the recursion. An exhausted budget is unknown instead.
  if (state.seen.has(updater)) return notifiedFlow();
  if (state.budget.remaining <= 0) return quietFlow(true);
  state.budget.remaining -= 1;
  state.seen.add(updater);
  const outcome = afterNode ? analyzeAfterNode(afterNode, ctx) : analyzeNodeFlow(updater.body, ctx);
  state.seen.delete(updater);
  return outcome;
}

// Synchronous notifications on the updater's direct path protect readers from stale state; deferred callbacks do not.
export function updaterNotifies(ctx: UpdaterFlowContext, afterNode?: Node): NotificationStatus {
  const outcome = analyzeUpdater(ctx, afterNode);
  if (!outcome) return 'quiet';
  if (!keepsGoing(outcome) && !outcome.hasUnknown) return 'notified';
  return outcome.hasUnknown ? 'unknown' : 'quiet';
}
