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
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';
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

function rootIdentifier(node: Node): Identifier | undefined {
  let value = ts.skipOuterExpressions(node);
  while (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))
    value = ts.skipOuterExpressions(value.expression);
  return ts.isIdentifier(value) ? value : undefined;
}

// A member write keeps its root identifier so a read of the same path matches on the binding, not
// only on the spelled path: a shadowing local can spell the same member without sharing the value.
interface MemberWrite {
  path: string;
  root: Identifier;
}

function collectAssignmentTargets(target: Node, names: Set<string>, members: MemberWrite[]): void {
  const node = ts.skipOuterExpressions(target);
  if (ts.isIdentifier(node)) {
    names.add(node.text);
    return;
  }
  if (ts.isObjectLiteralExpression(node)) {
    for (const property of node.properties) {
      if (ts.isShorthandPropertyAssignment(property)) names.add(property.name.text);
      else if (ts.isPropertyAssignment(property)) collectAssignmentTargets(property.initializer, names, members);
      else if (ts.isSpreadAssignment(property)) collectAssignmentTargets(property.expression, names, members);
    }
    return;
  }
  if (ts.isArrayLiteralExpression(node)) {
    for (const element of node.elements) {
      if (ts.isOmittedExpression(element)) continue;
      if (ts.isSpreadElement(element)) collectAssignmentTargets(element.expression, names, members);
      else collectAssignmentTargets(element, names, members);
    }
    return;
  }
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    collectAssignmentTargets(node.left, names, members);
    return;
  }
  const path = memberPath(node);
  const root = rootIdentifier(node);
  if (path !== undefined && root) members.push({ path, root });
}

// `const options = {}` declared inside the loop is allocated per iteration, so a later write to one
// of its members cannot carry into the next iteration. A rebound variable can hold a shared object
// on some iteration, so it stays unverified.
function freshPerIterationMember(root: Identifier, loop: LoopStatement, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(root);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  if (declaration.getStart() < loop.statement.getStart() || declaration.getEnd() > loop.statement.getEnd())
    return false;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  if (
    !ts.isObjectLiteralExpression(initializer) &&
    !ts.isArrayLiteralExpression(initializer) &&
    !ts.isNewExpression(initializer)
  )
    return false;
  let rebound = false;
  const scan = (node: Node): void => {
    if (rebound) return;
    if (isAssignmentExpression(node)) {
      const target = ts.skipOuterExpressions(node.left);
      if (ts.isIdentifier(target) && checker.getSymbolAtLocation(target) === symbol) rebound = true;
    }
    ts.forEachChild(node, scan);
  };
  scan(loop.statement);
  return !rebound;
}

interface LoopWrites {
  names: Set<string>;
  members: MemberWrite[];
}

// `next = ...`, `({ next } = ...)` and `({ next: state.next } = ...)` all carry a value into the next
// iteration: a binding is reassigned by name, a member by the path a request reads. Writes inside a
// nested function count too, because it can run during the iteration (an invoked closure replacing
// the cursor) and then the value is no longer provably per-item.
function collectLoopWrites(
  node: Node,
  writes: LoopWrites,
  loop: LoopStatement | undefined,
  checker: CheckerAdapter | undefined,
): void {
  if (isAssignmentExpression(node)) {
    const targets: MemberWrite[] = [];
    collectAssignmentTargets(node.left, writes.names, targets);
    for (const target of targets) {
      if (loop && checker && freshPerIterationMember(target.root, loop, checker)) continue;
      writes.members.push(target);
    }
  }
  ts.forEachChild(node, (child) => collectLoopWrites(child, writes, loop, checker));
}

function collectLoopNames(node: Node, names: Set<string>): void {
  if (isAssignmentExpression(node)) assignmentTargetNames(node.left, names);
  ts.forEachChild(node, (child) => collectLoopNames(child, names));
}

function mentionsBoundMember(node: Node, written: MemberWrite, checker: CheckerAdapter): boolean {
  const read = memberPath(node);
  if (read !== undefined && writeFeedsRead(written.path, read)) {
    const root = rootIdentifier(node);
    const readSymbol = root ? checker.getSymbolAtLocation(root) : undefined;
    const writtenSymbol = checker.getSymbolAtLocation(written.root);
    // An unresolved binding keeps the textual match, which is the conservative choice.
    if (!readSymbol || !writtenSymbol || readSymbol === writtenSymbol) return true;
  }
  return !!ts.forEachChild(node, (child) => mentionsBoundMember(child, written, checker) || undefined);
}

// A variable or member the loop reassigns and the request reads (a cursor, a token) carries one
// iteration into the next. The read can sit on a builder call chained after the request.
function readsLoopCarriedValue(call: CallExpression, loop: LoopStatement, checker: CheckerAdapter): boolean {
  const writes: LoopWrites = { names: new Set(), members: [] };
  collectLoopWrites(loop.statement, writes, loop, checker);
  const argumentsList = requestChainArguments(call);
  return (
    [...writes.names].some((name) => argumentsList.some((argument) => mentionsIdentifier(argument, name))) ||
    writes.members.some((member) => argumentsList.some((argument) => mentionsBoundMember(argument, member, checker)))
  );
}

function isIndependentRequestLoop(
  call: CallExpression,
  loop: RepeatOwner | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!loop || !isLoopStatement(loop)) return false;
  if (ts.isForOfStatement(loop) && loop.awaitModifier) return false;
  if (isSequentialByDesign(call, loop) || iteratesArrayLiteral(loop)) return false;
  return !leavesLoopEarly(loop.statement) && !readsLoopCarriedValue(call, loop, checker);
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
  collectLoopNames(loop.statement, assigned);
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

// A destructuring assignment writes its bound names, not a member path; a write back to the
// receiver through a pattern still ends the fresh-per-iteration guarantee.
function patternWritesSymbol(target: Node, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  const node = ts.skipOuterExpressions(target);
  if (ts.isIdentifier(node)) return checker.getSymbolAtLocation(node) === symbol;
  if (ts.isObjectLiteralExpression(node))
    return node.properties.some((property) => {
      if (ts.isShorthandPropertyAssignment(property))
        return checker.getShorthandAssignmentValueSymbol(property) === symbol;
      if (ts.isPropertyAssignment(property)) return patternWritesSymbol(property.initializer, symbol, checker);
      return ts.isSpreadAssignment(property) && patternWritesSymbol(property.expression, symbol, checker);
    });
  if (ts.isArrayLiteralExpression(node))
    return node.elements.some(
      (element) =>
        !ts.isOmittedExpression(element) &&
        patternWritesSymbol(ts.isSpreadElement(element) ? element.expression : element, symbol, checker),
    );
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return patternWritesSymbol(node.left, symbol, checker);
  return false;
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
    if (isAssignmentExpression(node) && patternWritesSymbol(node.left, symbol, checker)) {
      const fresh = ts.skipOuterExpressions(node.right);
      if (!topLevelAssignments.has(node) || !ts.isCallExpression(fresh) || !isSuperAgentFactoryCall(fresh, checker)) {
        otherWrite = true;
        return;
      }
    }
    ts.forEachChild(node, scan);
  };
  scan(loop.statement);
  if (otherWrite) return false;
  // The fresh agent has to exist before the request starts; an assignment whose initializer contains
  // the request runs it first and keeps the previous iteration's agent.
  return [...topLevelAssignments].some((assignment) => assignment.getEnd() < call.getStart());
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
  if (!isIndependentRequestLoop(call, loop, context.checker) || sharesSuperAgentSession(call, loop, context)) return;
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
