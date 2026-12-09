import { ts } from '../performance/engine/compiler.js';
import { importedFrom } from '../security/bindings.js';
import { isAsyncFunction } from '../shared/analysis/ast-helpers.js';
import type {
  ArrowFunction,
  CallExpression,
  CaseOrDefaultClause,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  IterationStatement,
  MethodDeclaration,
  Node,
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
export type NotificationState = { seen: Set<Node>; budget: NotificationBudget; sameValueUpdater?: CallableBody };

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

type FlowOutcome = {
  fallsThroughQuiet: boolean;
  returnsQuiet: boolean;
  throwsQuiet: boolean;
  hasUnknown: boolean;
};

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

const shortCircuitOperators = new Set([
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.QuestionQuestionToken,
  ts.SyntaxKind.AmpersandAmpersandEqualsToken,
  ts.SyntaxKind.BarBarEqualsToken,
  ts.SyntaxKind.QuestionQuestionEqualsToken,
]);

export function createNotificationState(sameValueUpdater?: CallableBody): NotificationState {
  return { seen: new Set(), budget: { remaining: MAX_UPDATER_HELPER_VISITS }, sameValueUpdater };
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

const quietFlow = (hasUnknown = false): FlowOutcome => ({
  fallsThroughQuiet: true,
  returnsQuiet: false,
  throwsQuiet: false,
  hasUnknown,
});

const notifiedFlow = (hasUnknown = false): FlowOutcome => ({
  fallsThroughQuiet: false,
  returnsQuiet: false,
  throwsQuiet: false,
  hasUnknown,
});

function seqFlow(first: FlowOutcome, next: () => FlowOutcome): FlowOutcome {
  if (!first.fallsThroughQuiet) return first;
  const second = next();
  return {
    fallsThroughQuiet: second.fallsThroughQuiet,
    returnsQuiet: first.returnsQuiet || second.returnsQuiet,
    throwsQuiet: first.throwsQuiet || second.throwsQuiet,
    hasUnknown: first.hasUnknown || second.hasUnknown,
  };
}

function branchFlow(left: FlowOutcome, right: FlowOutcome): FlowOutcome {
  return {
    fallsThroughQuiet: left.fallsThroughQuiet || right.fallsThroughQuiet,
    returnsQuiet: left.returnsQuiet || right.returnsQuiet,
    throwsQuiet: left.throwsQuiet || right.throwsQuiet,
    hasUnknown: left.hasUnknown || right.hasUnknown,
  };
}

// Every path that enters the `finally` block runs it, and its own `return` or `throw` replaces the completion the
// body was carrying, so those exits count on every entered path and not only when the body falls through.
function composeFinally(body: FlowOutcome, fin: FlowOutcome): FlowOutcome {
  const resumes = fin.fallsThroughQuiet;
  return {
    fallsThroughQuiet: body.fallsThroughQuiet && fin.fallsThroughQuiet,
    returnsQuiet:
      (body.fallsThroughQuiet && fin.returnsQuiet) ||
      (body.returnsQuiet && (resumes || fin.returnsQuiet)) ||
      (body.throwsQuiet && fin.returnsQuiet),
    throwsQuiet:
      (body.fallsThroughQuiet && fin.throwsQuiet) ||
      (body.returnsQuiet && fin.throwsQuiet) ||
      (body.throwsQuiet && (resumes || fin.throwsQuiet)),
    hasUnknown: body.hasUnknown || fin.hasUnknown,
  };
}

function analyzeTryFlow(node: TryStatement, ctx: UpdaterFlowContext): FlowOutcome {
  const tryFlow = analyzeNodeFlow(node.tryBlock, ctx);
  let afterTry = tryFlow;
  if (node.catchClause && tryFlow.throwsQuiet) {
    const catchFlow = analyzeNodeFlow(node.catchClause.block, ctx);
    afterTry = {
      fallsThroughQuiet: tryFlow.fallsThroughQuiet || catchFlow.fallsThroughQuiet,
      returnsQuiet: tryFlow.returnsQuiet || catchFlow.returnsQuiet,
      throwsQuiet: catchFlow.throwsQuiet,
      hasUnknown: tryFlow.hasUnknown || catchFlow.hasUnknown,
    };
  }
  return node.finallyBlock ? composeFinally(afterTry, analyzeNodeFlow(node.finallyBlock, ctx)) : afterTry;
}

function analyzeCallFlow(node: CallExpression, ctx: UpdaterFlowContext): FlowOutcome {
  let argsFlow = analyzeNodeFlow(node.expression, ctx);
  for (const arg of node.arguments) argsFlow = seqFlow(argsFlow, () => analyzeNodeFlow(arg, ctx));
  return seqFlow(argsFlow, () => {
    if (isDeferredCall(node, ctx.checker)) return quietFlow();
    if (isSynchronousWrapper(node, ctx.checker)) {
      const callback = node.arguments[0] ? ctx.resolveCallable(node.arguments[0], ctx.checker) : undefined;
      return analyzeHelperFlow(callback, ctx);
    }
    if (ctx.isKnownSafeCall(node, ctx.target, ctx.updater, ctx.checker, ctx.state)) return quietFlow();
    return analyzeHelperFlow(ctx.resolveCallable(node.expression, ctx.checker), ctx);
  });
}

function analyzeHelperFlow(helper: CallableBody | undefined, ctx: UpdaterFlowContext): FlowOutcome {
  if (!helper?.body || !isAnalyzableCallable(helper) || isOverridableMethod(helper)) return quietFlow(true);
  const nested = updaterNotifies({ ...ctx, updater: helper });
  if (nested === 'notified') return notifiedFlow();
  return quietFlow(nested === 'unknown');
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
  // A `do` loop runs its body before the condition can exit, so its first iteration is not a path that skips it.
  if (ts.isDoStatement(node))
    return seqFlow(analyzeNodeFlow(node.statement, ctx), () => analyzeNodeFlow(node.expression, ctx));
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
      hasUnknown: skippable.hasUnknown || childFlow.hasUnknown,
    };
  });
  return outcome.fallsThroughQuiet ? branchFlow(outcome, skippable) : outcome;
}

// A `break` in a clause leaves the switch; one inside a nested loop or switch belongs to that statement.
function breaksOutOfSwitch(clause: CaseOrDefaultClause): boolean {
  let breaks = false;
  const visit = (node: Node): void => {
    if (breaks) return;
    if (ts.isBreakStatement(node)) {
      breaks = true;
      return;
    }
    if (ts.isFunctionLike(node) || ts.isSwitchStatement(node) || ts.isIterationStatement(node, false)) return;
    ts.forEachChild(node, visit);
  };
  ts.forEachChild(clause, visit);
  return breaks;
}

function analyzeSwitchFlow(node: SwitchStatement, ctx: UpdaterFlowContext): FlowOutcome {
  return seqFlow(analyzeNodeFlow(node.expression, ctx), () => {
    const clauses = node.caseBlock.clauses;
    const suffixes: FlowOutcome[] = [];
    let hasDefault = false;
    for (let index = clauses.length - 1; index >= 0; index -= 1) {
      const clause = clauses[index];
      if (ts.isDefaultClause(clause)) hasDefault = true;
      const flow = analyzeStatementsFlow(clause.statements, 0, ctx);
      const next = suffixes[index + 1];
      // A clause that completes normally runs the next clause's statements, so a notification the clause falls into
      // still runs on that path; an explicit `break` cannot.
      suffixes[index] = next && flow.fallsThroughQuiet && !breaksOutOfSwitch(clause) ? seqFlow(flow, () => next) : flow;
    }
    let outcome: FlowOutcome = { ...quietFlow(), fallsThroughQuiet: !hasDefault };
    for (const suffix of suffixes) outcome = branchFlow(outcome, suffix);
    return outcome;
  });
}

function analyzeStatementFlow(node: Node, ctx: UpdaterFlowContext): FlowOutcome | undefined {
  if (ts.isBlock(node)) return analyzeStatementsFlow(node.statements, 0, ctx);
  if (ts.isReturnStatement(node)) {
    const expr = node.expression ? analyzeNodeFlow(node.expression, ctx) : quietFlow();
    return {
      fallsThroughQuiet: false,
      returnsQuiet: expr.fallsThroughQuiet || expr.returnsQuiet,
      throwsQuiet: expr.throwsQuiet,
      hasUnknown: expr.hasUnknown,
    };
  }
  if (ts.isThrowStatement(node)) {
    const expr = analyzeNodeFlow(node.expression, ctx);
    return {
      fallsThroughQuiet: false,
      returnsQuiet: expr.returnsQuiet,
      throwsQuiet: expr.fallsThroughQuiet || expr.throwsQuiet,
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
  if (ctx.notifies(node, ctx.target, ctx.checker, ctx.state)) return notifiedFlow();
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
    if (ts.isBreakStatement(stmt) || ts.isContinueStatement(stmt)) return { ...outcome, fallsThroughQuiet: true };
    outcome = seqFlow(outcome, () => analyzeNodeFlow(stmt, ctx));
  }
  return outcome;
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
    } else if (ts.isTryStatement(parent)) {
      if ((child === parent.tryBlock || child === parent.catchClause) && parent.finallyBlock) {
        outcome = composeFinally(outcome, analyzeNodeFlow(parent.finallyBlock, ctx));
      }
    }
    // A pending return or throw still runs the enclosing finalizers; only a path that already notified stops the walk.
    if (!outcome.fallsThroughQuiet && !outcome.returnsQuiet && !outcome.throwsQuiet) break;
  }
  return outcome;
}

// Synchronous notifications on the updater's direct path protect readers from stale state; deferred callbacks do not.
export function updaterNotifies(ctx: UpdaterFlowContext, afterNode?: Node): NotificationStatus {
  const { updater, state } = ctx;
  if (!updater.body || state.seen.has(updater)) return 'quiet';
  if (state.budget.remaining <= 0) return 'unknown';
  state.budget.remaining -= 1;
  state.seen.add(updater);
  const outcome = afterNode ? analyzeAfterNode(afterNode, ctx) : analyzeNodeFlow(updater.body, ctx);
  state.seen.delete(updater);
  // A path that throws or returns quietly never hands the setter a value, so only a path that notifies counts.
  if (!outcome.fallsThroughQuiet && !outcome.returnsQuiet && !outcome.throwsQuiet) return 'notified';
  if (outcome.hasUnknown) return 'unknown';
  return 'quiet';
}
