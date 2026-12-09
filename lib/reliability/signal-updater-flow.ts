import { ts } from '../performance/engine/compiler.js';
import { importedFrom } from '../security/bindings.js';
import { isAsyncFunction } from '../shared/analysis/ast-helpers.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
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
export type NotificationState = { seen: Set<Node>; remaining: number; sameValueUpdater?: CallableBody };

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
  return { seen: new Set(), remaining: MAX_UPDATER_HELPER_VISITS, sameValueUpdater };
}

export function isAnalyzableCallable(callable: CallableBody | undefined): boolean {
  return (
    callable?.body !== undefined &&
    !isAsyncFunction(callable) &&
    (ts.isArrowFunction(callable) || !callable.asteriskToken) &&
    !callable.parameters.some((param) => param.initializer || !ts.isIdentifier(param.name))
  );
}

export function isOverridableMethod(node: CallableBody): boolean {
  if (!ts.isMethodDeclaration(node) || ts.isPrivateIdentifier(node.name)) return false;
  const flags = ts.getCombinedModifierFlags(node);
  return (flags & (ts.ModifierFlags.Private | ts.ModifierFlags.Static)) === 0;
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

function composeFinally(body: FlowOutcome, fin: FlowOutcome): FlowOutcome {
  // The finalizer runs only on the paths that enter it, so its own exits count only when one of those falls through.
  const reached = body.fallsThroughQuiet;
  return {
    fallsThroughQuiet: body.fallsThroughQuiet && fin.fallsThroughQuiet,
    returnsQuiet: (body.returnsQuiet && fin.fallsThroughQuiet) || (reached && fin.returnsQuiet),
    throwsQuiet: (body.throwsQuiet && fin.fallsThroughQuiet) || (reached && fin.throwsQuiet),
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

function analyzeIterationFlow(node: Node, ctx: UpdaterFlowContext): FlowOutcome {
  // A `do` loop runs its body before the condition can exit, so its first iteration is not a path that skips it.
  if (ts.isDoStatement(node))
    return seqFlow(analyzeNodeFlow(node.statement, ctx), () => analyzeNodeFlow(node.expression, ctx));
  let outcome = quietFlow();
  ts.forEachChild(node, (child) => {
    if (ts.isFunctionLike(child)) return;
    const childFlow = analyzeNodeFlow(child, ctx);
    outcome = {
      fallsThroughQuiet: true,
      returnsQuiet: outcome.returnsQuiet || childFlow.returnsQuiet,
      throwsQuiet: outcome.throwsQuiet || childFlow.throwsQuiet,
      hasUnknown: outcome.hasUnknown || childFlow.hasUnknown,
    };
  });
  return outcome;
}

function analyzeSwitchFlow(node: SwitchStatement, ctx: UpdaterFlowContext): FlowOutcome {
  return seqFlow(analyzeNodeFlow(node.expression, ctx), () => {
    let outcome: FlowOutcome = { fallsThroughQuiet: false, returnsQuiet: false, throwsQuiet: false, hasUnknown: false };
    let hasDefault = false;
    for (const clause of node.caseBlock.clauses) {
      if (ts.isDefaultClause(clause)) hasDefault = true;
      outcome = branchFlow(outcome, analyzeStatementsFlow(clause.statements, 0, ctx));
    }
    if (!hasDefault) outcome.fallsThroughQuiet = true;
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
  if (state.remaining <= 0) return 'unknown';
  state.remaining -= 1;
  state.seen.add(updater);
  const outcome = afterNode ? analyzeAfterNode(afterNode, ctx) : analyzeNodeFlow(updater.body, ctx);
  state.seen.delete(updater);
  if (!outcome.fallsThroughQuiet && !outcome.returnsQuiet) return 'notified';
  if (outcome.hasUnknown) return 'unknown';
  return 'quiet';
}
