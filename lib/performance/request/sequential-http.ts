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
import type { BinaryExpression, CallExpression, Node, PropertyAccessExpression } from 'typescript';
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

// `next = ...` and `({ next } = ...)` reassign a binding; `state.next = ...` writes a member path,
// which only carries when the request reads that same path (a for-of item's own field does not).
// Captured writes count only for freshness checks, where a nested function can replace the receiver.
function collectLoopWrites(node: Node, names: Set<string>, members: Set<string>, captured: boolean): void {
  if (ts.isFunctionLike(node) && !captured) return;
  if (isAssignmentExpression(node)) {
    const target = ts.skipOuterExpressions(node.left);
    const path = ts.isIdentifier(target) ? undefined : memberPath(target);
    if (path === undefined) assignmentTargetNames(node.left, names);
    else members.add(path);
  }
  ts.forEachChild(node, (child) => collectLoopWrites(child, names, members, captured));
}

function mentionsMemberPath(node: Node, path: string): boolean {
  const read = memberPath(node);
  if (read !== undefined && writeFeedsRead(path, read)) return true;
  return !!ts.forEachChild(node, (child) => mentionsMemberPath(child, path) || undefined);
}

// A variable or member the loop reassigns and the request reads (a cursor, a token) carries one
// iteration into the next.
function readsLoopCarriedValue(call: CallExpression, loop: LoopStatement): boolean {
  const assigned = new Set<string>();
  const members = new Set<string>();
  collectLoopWrites(loop.statement, assigned, members, false);
  return (
    [...assigned].some((name) => call.arguments.some((argument) => mentionsIdentifier(argument, name))) ||
    [...members].some((path) => call.arguments.some((argument) => mentionsMemberPath(argument, path)))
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
  // A `let` rebound inside a nested function is not provably fresh for every iteration, so a captured
  // write keeps the receiver unverified.
  collectLoopWrites(loop.statement, assigned, new Set<string>(), true);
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
  if (!creation || !ts.isCallExpression(creation)) return true;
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
