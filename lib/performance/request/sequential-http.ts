import { ts } from '../../shared/analysis/compiler.js';
import { isTestSource } from '../analysis/review-context.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { isLoopStatement, type LoopStatement } from '../../shared/analysis/ast-helpers.js';
import { findRepeatOwner } from '../collections/repeated.js';
import { describeCall, isDefaultAxios, isGlobalFetch } from './http-timeouts.js';
import { runsOnServerInJsxFile } from './server-jsx-code.js';
import { isSequentialByDesign, iteratesArrayLiteral, loopReviewReason } from '../query-loops/sequential-loops.js';
import { initializerOf } from '../schema/ts-helpers.js';
import { boundedDomainReason, confirmedSourceDetails, loopDomain } from '../analysis/loop-domain.js';
import { importedFrom } from '../../security/bindings.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { assignmentTargetNames, memberPath, writeFeedsRead } from '../../shared/analysis/binding-names.js';
import type {
  BinaryExpression,
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';
import type { RepeatOwner } from '../types/repeat-owner.js';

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
  if (
    described?.library === 'fetch'
      ? isGlobalFetch(described.receiver, context)
      : described && isDefaultAxios(described.receiver, context)
  )
    return true;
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

// A written binding keeps its symbol, not only its spelling, so a shadowing local with the same name
// is a different value. An unresolved binding keeps the textual match, the conservative choice.
interface IdentifierWrite {
  name: string;
  symbol: SymbolAdapter | undefined;
}

// A member write keeps its root identifier so a read of the same path matches on the binding, not
// only on the spelled path: a shadowing local can spell the same member without sharing the value.
interface MemberWrite {
  path: string;
  root: Identifier;
}

function identifierBindingSymbol(node: Node, checker: CheckerAdapter | undefined): SymbolAdapter | undefined {
  if (!checker || !ts.isIdentifier(node)) return undefined;
  if (ts.isShorthandPropertyAssignment(node.parent) && node.parent.name === node)
    return checker.getShorthandAssignmentValueSymbol(node.parent);
  return checker.getSymbolAtLocation(node);
}

function collectAssignmentTargets(
  target: Node,
  identifiers: IdentifierWrite[],
  members: MemberWrite[],
  checker: CheckerAdapter | undefined,
): void {
  const node = ts.skipOuterExpressions(target);
  if (ts.isIdentifier(node)) {
    identifiers.push({ name: node.text, symbol: identifierBindingSymbol(node, checker) });
    return;
  }
  if (ts.isObjectLiteralExpression(node)) {
    for (const property of node.properties) {
      if (ts.isShorthandPropertyAssignment(property))
        identifiers.push({
          name: property.name.text,
          symbol: checker ? checker.getShorthandAssignmentValueSymbol(property) : undefined,
        });
      else if (ts.isPropertyAssignment(property))
        collectAssignmentTargets(property.initializer, identifiers, members, checker);
      else if (ts.isSpreadAssignment(property))
        collectAssignmentTargets(property.expression, identifiers, members, checker);
    }
    return;
  }
  if (ts.isArrayLiteralExpression(node)) {
    for (const element of node.elements) {
      if (ts.isOmittedExpression(element)) continue;
      if (ts.isSpreadElement(element)) collectAssignmentTargets(element.expression, identifiers, members, checker);
      else collectAssignmentTargets(element, identifiers, members, checker);
    }
    return;
  }
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    collectAssignmentTargets(node.left, identifiers, members, checker);
    return;
  }
  const path = memberPath(node);
  const root = rootIdentifier(node);
  if (path !== undefined && root) members.push({ path, root });
}

function isFreshAllocation(value: Expression | undefined): boolean {
  const expression = value && ts.skipOuterExpressions(value);
  return (
    !!expression &&
    (ts.isObjectLiteralExpression(expression) ||
      ts.isArrayLiteralExpression(expression) ||
      ts.isNewExpression(expression))
  );
}

function objectMemberInitializer(object: ObjectLiteralExpression, name: string): Expression | undefined {
  const property = effectiveProperty(object, name, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  if (ts.isPropertyAssignment(property)) return ts.skipOuterExpressions(property.initializer);
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
}

// `const options = {}` declared inside the loop is allocated per iteration, so a write to one of its
// own members cannot carry into the next iteration. A nested member write mutates its receiver
// instead: `const options = { session: state }` is a fresh root, but `options.session` is shared, so
// `options.session.token = ...` still carries. A rebound variable or receiver can hold a shared
// object on some iteration, so it stays unverified.
function freshPerIterationReceiver(target: MemberWrite, loop: LoopStatement, checker: CheckerAdapter): boolean {
  const segments = target.path.split('.');
  if (segments.length < 2) return false;
  const symbol = checker.getSymbolAtLocation(target.root);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  if (
    declaration.getSourceFile() !== loop.getSourceFile() ||
    declaration.getStart() < loop.statement.getStart() ||
    declaration.getEnd() > loop.statement.getEnd()
  )
    return false;
  let value: Expression | undefined = ts.skipOuterExpressions(declaration.initializer);
  if (!isFreshAllocation(value)) return false;
  // The last segment is the written member; every segment before it names a receiver that has to be
  // proven fresh in this iteration as well.
  for (let index = 1; index < segments.length - 1; index++) {
    const object = value && ts.skipOuterExpressions(value);
    if (!object || !ts.isObjectLiteralExpression(object)) return false;
    const nested = objectMemberInitializer(object, segments[index]);
    if (!isFreshAllocation(nested)) return false;
    value = nested;
  }
  const receiver = segments.slice(0, -1).join('.');
  let rebound = false;
  const scan = (node: Node): void => {
    if (rebound) return;
    if (isAssignmentExpression(node)) {
      const assigned = ts.skipOuterExpressions(node.left);
      if (ts.isIdentifier(assigned)) {
        if (checker.getSymbolAtLocation(assigned) === symbol) rebound = true;
      } else {
        const path = memberPath(assigned);
        // Only a write that replaces the receiver itself breaks the proven-fresh chain; a write below
        // it is the member write under consideration.
        if (path !== undefined && path === receiver) rebound = true;
      }
    }
    ts.forEachChild(node, scan);
  };
  scan(loop.statement);
  return !rebound;
}

interface LoopWrites {
  identifiers: IdentifierWrite[];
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
    collectAssignmentTargets(node.left, writes.identifiers, targets, checker);
    for (const target of targets) {
      if (loop && checker && freshPerIterationReceiver(target, loop, checker)) continue;
      writes.members.push(target);
    }
  }
  ts.forEachChild(node, (child) => collectLoopWrites(child, writes, loop, checker));
}

function collectLoopNames(node: Node, names: Set<string>): void {
  if (isAssignmentExpression(node)) assignmentTargetNames(node.left, names);
  ts.forEachChild(node, (child) => collectLoopNames(child, names));
}

function mentionsWrittenIdentifier(node: Node, written: IdentifierWrite, checker: CheckerAdapter): boolean {
  let found = false;
  const visit = (current: Node): void => {
    if (found) return;
    if (ts.isIdentifier(current) && current.text === written.name) {
      const symbol = identifierBindingSymbol(current, checker);
      if (written.symbol === undefined || symbol === undefined || symbol === written.symbol) {
        found = true;
        return;
      }
    }
    ts.forEachChild(current, visit);
  };
  visit(node);
  return found;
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
  const writes: LoopWrites = { identifiers: [], members: [] };
  collectLoopWrites(loop.statement, writes, loop, checker);
  const argumentsList = requestChainArguments(call);
  return (
    writes.identifiers.some((written) =>
      argumentsList.some((argument) => mentionsWrittenIdentifier(argument, written, checker)),
    ) ||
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
  if (JSX_FILE_RE.test(sourceFile.fileName) && !runsOnServerInJsxFile(call)) return;
  if (!isAwaitedRequest(call) || !isHttpRequest(call, context)) return;
  const loop = findRepeatOwner(call, context.checker);
  if (!isIndependentRequestLoop(call, loop, context.checker) || sharesSuperAgentSession(call, loop, context)) return;
  const testReason =
    isTestSource(sourceFile.fileName) || classifyExecutionContext(sourceFile).runtime === 'test-fixture'
      ? 'Runs in a test or evaluation source rather than a request path.'
      : undefined;
  const domain = loopDomain(call, context);
  const reviewReason =
    testReason ??
    boundedDomainReason(domain) ??
    loopReviewReason(call, loop, context.checker, 'sequential-http-in-loop');
  context.report(
    call,
    'sequential-http-in-loop',
    'Awaiting an HTTP request inside a loop runs the requests one after another, so total latency grows with the number of items. Start independent requests together with `Promise.all`, or with a bounded pool such as `p-limit` when the list can be large or the API rate-limits.',
    reviewReason,
    // Evidence alone decides confirmation; settings withdraw it when a contextual reason survives.
    confirmedSourceDetails(domain),
  );
}
