import { ts } from '../engine/compiler.js';
import { isTestSource } from '../analysis/review-context.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { isLoopStatement, type LoopStatement } from '../../shared/analysis/ast-helpers.js';
import { findRepeatOwner } from '../collections/repeated.js';
import { describeCall, isDefaultAxios, isGlobalFetch } from './http-timeouts.js';
import { isSequentialByDesign, iteratesArrayLiteral, loopReviewReason } from '../query-loops/sequential-loops.js';
import { initializerOf } from '../schema/ts-helpers.js';
import { importedFrom } from '../../security/bindings.js';
import { assignmentTargetNames, memberPath, writeFeedsRead } from '../../shared/analysis/binding-names.js';
import { createReferenceChecks } from '../engine/reference-checks.js';
import type { BinaryExpression, CallExpression, Identifier, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { RepeatOwner } from '../types/repeat-owner.js';

let cachedRefChecksTs: typeof ts | undefined;
let cachedRefChecks: ReturnType<typeof createReferenceChecks> | undefined;

function mentionsIdentifier(node: Node, name: string): boolean {
  if (cachedRefChecksTs !== ts || !cachedRefChecks) {
    cachedRefChecksTs = ts;
    cachedRefChecks = createReferenceChecks(ts);
  }
  return cachedRefChecks.mentionsIdentifier(node, name);
}

const HTTP_MODULES = new Set(['got', 'ky', 'undici', 'node-fetch', 'axios', 'superagent']);
const HTTP_CLIENT_METHODS = new Set(['get', 'post', 'put', 'patch', 'delete', 'del', 'request', 'head', 'options']);
const AXIOS_TYPES = ['AxiosInstance', 'AxiosStatic'];
const SUPERAGENT_PACKAGES = ['superagent', '@types/superagent'];
const SUPERAGENT_AGENT_TYPES = ['Agent', 'SAgent', 'SuperAgent'];
const JSX_FILE_RE = /\.[jt]sx$/i;

function propertyAccessCallee(call: CallExpression): PropertyAccessExpression | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  return ts.isPropertyAccessExpression(callee) ? callee : undefined;
}

function importedHttpModule(expression: Node, checker: CheckerAdapter): boolean {
  const module = importedFrom(expression, checker)?.module;
  return module !== undefined && HTTP_MODULES.has(module);
}

function isHttpRequest(call: CallExpression, context: PerformanceRuleContext): boolean {
  const described = describeCall(call);
  if (described?.library === 'fetch') return isGlobalFetch(described.receiver, context);
  if (described) return isDefaultAxios(described.receiver, context);
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) {
    const binding = importedFrom(callee, context.checker);
    return (
      binding !== undefined &&
      HTTP_MODULES.has(binding.module) &&
      !(binding.module === 'superagent' && binding.exported === 'agent')
    );
  }
  if (!ts.isPropertyAccessExpression(callee) || !HTTP_CLIENT_METHODS.has(callee.name.text)) return false;
  return (
    context.isPackageType(callee.expression, ['axios'], AXIOS_TYPES) ||
    importedHttpModule(callee.expression, context.checker) ||
    context.isPackageType(callee.expression, SUPERAGENT_PACKAGES, SUPERAGENT_AGENT_TYPES)
  );
}

// `await fetch(url)`, `(await fetch(url)).json()` and `await fetch(url).then(parse)` all wait for
// the request.
function isAwaitedRequest(call: CallExpression): boolean {
  let node: Node = call;
  for (;;) {
    const parent = node.parent;
    if (ts.isParenthesizedExpression(parent)) node = parent;
    else if (ts.isPropertyAccessExpression(parent) && parent.expression === node && ts.isCallExpression(parent.parent))
      node = parent.parent;
    else return ts.isAwaitExpression(parent);
  }
}

// The request builder calls chained after the request: `client.get(url).set('X-Cursor', next)`.
// Their arguments carry values the request still depends on.
function requestChainCalls(call: CallExpression): CallExpression[] {
  const calls = [call];
  let node: Node = call;
  for (;;) {
    const parent = node.parent;
    if (ts.isParenthesizedExpression(parent)) {
      node = parent;
      continue;
    }
    if (ts.isPropertyAccessExpression(parent) && parent.expression === node) {
      const outer = ts.skipOuterExpressions(parent.parent);
      if (ts.isCallExpression(outer) && outer.expression === parent) {
        calls.push(outer);
        node = outer;
        continue;
      }
      node = parent;
      continue;
    }
    return calls;
  }
}

function requestChainArguments(call: CallExpression): Node[] {
  const argumentsList: Node[] = [];
  for (const request of requestChainCalls(call)) argumentsList.push(...request.arguments);
  return argumentsList;
}

// A return or break after one response is a fallback chain: the next request only runs if this one
// fails.
function leavesLoopEarly(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isReturnStatement(node) || ts.isBreakStatement(node)) return true;
  return !!ts.forEachChild(node, (child) => leavesLoopEarly(child) || undefined);
}

function isAssignmentExpression(node: Node): node is BinaryExpression {
  return (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  );
}

// `next = ...`, `({ next } = ...)` and `({ next: state.next } = ...)` all carry a value into the next
// iteration: a binding is reassigned by name, a member by the path a request reads. Writes inside a
// nested function count too, because it can run during the iteration (an invoked closure replacing
// the cursor) and then the value is no longer provably per-item.
function collectLoopWrites(node: Node, names: Set<string>, members: Set<string>): void {
  if (isAssignmentExpression(node)) assignmentTargetNames(node.left, names, members);
  ts.forEachChild(node, (child) => collectLoopWrites(child, names, members));
}

function mentionsMemberPath(node: Node, path: string): boolean {
  const read = memberPath(node);
  if (read !== undefined && writeFeedsRead(path, read)) return true;
  return !!ts.forEachChild(node, (child) => mentionsMemberPath(child, path) || undefined);
}

// A variable or member the loop reassigns and the request reads (a cursor, a token) carries one
// iteration into the next. The read can sit on a builder call chained after the request.
function readsLoopCarriedValue(call: CallExpression, loop: LoopStatement): boolean {
  const assigned = new Set<string>();
  const members = new Set<string>();
  collectLoopWrites(loop.statement, assigned, members);
  const argumentsList = requestChainArguments(call);
  return (
    [...assigned].some((name) => argumentsList.some((argument) => mentionsIdentifier(argument, name))) ||
    [...members].some((path) => argumentsList.some((argument) => mentionsMemberPath(argument, path)))
  );
}

function isIndependentRequestLoop(call: CallExpression, loop: RepeatOwner | undefined): boolean {
  if (!loop || !isLoopStatement(loop)) return false;
  if (ts.isForOfStatement(loop) && loop.awaitModifier) return false;
  if (isSequentialByDesign(call, loop) || iteratesArrayLiteral(loop)) return false;
  return !leavesLoopEarly(loop.statement) && !readsLoopCarriedValue(call, loop);
}

function unReassignedLoopInitializer(expression: Node, loop: RepeatOwner | undefined, checker: CheckerAdapter) {
  if (!ts.isIdentifier(expression)) return undefined;
  const constInit = initializerOf(expression, checker);
  if (constInit) return constInit;
  if (!loop || !isLoopStatement(loop)) return undefined;
  const declaration = checker.getSymbolAtLocation(expression)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return undefined;
  if (findRepeatOwner(declaration, checker) !== loop) return undefined;
  const assigned = new Set<string>();
  // A `let` rebound anywhere in the loop body is not provably fresh for every iteration, so the
  // receiver stays unverified and the session check runs.
  collectLoopWrites(loop.statement, assigned, new Set<string>());
  if (assigned.has(expression.text)) return undefined;
  return ts.skipOuterExpressions(declaration.initializer);
}

function isSuperAgentFactoryCall(creation: CallExpression, checker: CheckerAdapter): boolean {
  const factory = propertyAccessCallee(creation);
  if (factory) {
    return factory.name.text === 'agent' && importedFrom(factory.expression, checker)?.module === 'superagent';
  }
  const callee = ts.skipOuterExpressions(creation.expression);
  if (!ts.isIdentifier(callee)) return false;
  const binding = importedFrom(callee, checker);
  return binding?.module === 'superagent' && binding.exported === 'agent';
}

// `let client = superagent.agent()` declared outside a loop whose body assigns `client =
// superagent.agent()` before the request: every iteration starts from a fresh agent, so the requests
// do not share a session. Any other write leaves the receiver unverified.
function loopEstablishesFreshAgent(
  receiver: Identifier,
  call: CallExpression,
  loop: RepeatOwner | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!loop || !isLoopStatement(loop) || !ts.isBlock(loop.statement)) return false;
  const symbol = checker.getSymbolAtLocation(receiver);
  if (!symbol) return false;
  const topLevelAssignments = new Set<Node>();
  for (const statement of loop.statement.statements) {
    if (!ts.isExpressionStatement(statement)) continue;
    const assignment = ts.skipOuterExpressions(statement.expression);
    if (!isAssignmentExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) continue;
    const target = ts.skipOuterExpressions(assignment.left);
    if (ts.isIdentifier(target) && checker.getSymbolAtLocation(target) === symbol) topLevelAssignments.add(assignment);
  }
  if (topLevelAssignments.size === 0) return false;
  let otherWrite = false;
  const scan = (node: Node): void => {
    if (otherWrite) return;
    if (isAssignmentExpression(node)) {
      const target = ts.skipOuterExpressions(node.left);
      if (ts.isIdentifier(target) && checker.getSymbolAtLocation(target) === symbol) {
        const fresh = ts.skipOuterExpressions(node.right);
        if (!topLevelAssignments.has(node) || !ts.isCallExpression(fresh) || !isSuperAgentFactoryCall(fresh, checker)) {
          otherWrite = true;
          return;
        }
      }
    }
    ts.forEachChild(node, scan);
  };
  scan(loop.statement);
  if (otherWrite) return false;
  return [...topLevelAssignments].some((assignment) => assignment.getStart() < call.getStart());
}

function sharesSuperAgentSession(
  call: CallExpression,
  loop: RepeatOwner | undefined,
  context: PerformanceRuleContext,
): boolean {
  const receiver = propertyAccessCallee(call)?.expression;
  if (!receiver || !context.isPackageType(receiver, SUPERAGENT_PACKAGES, SUPERAGENT_AGENT_TYPES)) return false;
  const expression = ts.skipOuterExpressions(receiver);
  if (importedFrom(expression, context.checker)?.module === 'superagent') return false;
  const creation = ts.isIdentifier(expression)
    ? unReassignedLoopInitializer(expression, loop, context.checker)
    : expression;
  if (creation && importedFrom(creation, context.checker)?.module === 'superagent') return false;
  if (!creation) {
    return !(ts.isIdentifier(expression) && loopEstablishesFreshAgent(expression, call, loop, context.checker));
  }
  if (!ts.isCallExpression(creation)) return true;
  const isFreshAgent =
    isSuperAgentFactoryCall(creation, context.checker) &&
    loop !== undefined &&
    findRepeatOwner(creation, context.checker) === loop;
  return !isFreshAgent;
}

export function checkSequentialHttp(call: CallExpression, context: PerformanceRuleContext): void {
  const sourceFile = call.getSourceFile();
  if (JSX_FILE_RE.test(sourceFile.fileName)) return;
  if (!isAwaitedRequest(call) || !isHttpRequest(call, context)) return;
  const loop = findRepeatOwner(call, context.checker);
  if (!isIndependentRequestLoop(call, loop) || sharesSuperAgentSession(call, loop, context)) return;
  const testReason =
    isTestSource(sourceFile.fileName) || classifyExecutionContext(sourceFile).runtime === 'test-fixture'
      ? 'Runs in a test or evaluation source rather than a request path.'
      : undefined;
  context.report(
    call,
    'sequential-http-in-loop',
    'Awaiting an HTTP request inside a loop runs the requests one after another, so total latency grows with the number of items. Start independent requests together with `Promise.all`, or with a bounded pool such as `p-limit` when the list can be large or the API rate-limits.',
    testReason ?? loopReviewReason(call, loop, context.checker, 'sequential-http-in-loop'),
  );
}
