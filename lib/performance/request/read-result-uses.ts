// How a database read result is used after the query: returned, serialized into a response, or read
// field by field. Shared by mongoose-missing-lean and sequelize-missing-raw.
import { ts } from '../../shared/analysis/compiler.js';
import { outsideWrappers } from '../query-loops/query-results.js';
import { symbolDeclarations } from '../schema/ts-helpers.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { bindingUses } from './http-options-writes.js';
import type {
  CallExpression,
  ElementAccessExpression,
  Expression,
  Node,
  ParameterDeclaration,
  PropertyAccessExpression,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const SAFE_ARRAY_METHODS = new Set([
  'map',
  'filter',
  'slice',
  'forEach',
  'find',
  'some',
  'every',
  'reduce',
  'reduceRight',
  'flatMap',
  'concat',
  'includes',
  'indexOf',
  'at',
  'join',
  'entries',
  'keys',
  'values',
]);
const SERIALIZATION_METHODS = new Set(['json', 'send', 'jsonp']);
const CHAINED_RESPONSE_SETTERS = new Set(['status', 'code', 'type', 'header', 'set']);
const RESPONSE_RECEIVERS = /^(?:res|response|reply|ctx|c|NextResponse|Response)$/;

function initializedVariable(initializer: Node) {
  const parent = initializer.parent;
  return parent && ts.isVariableDeclaration(parent) && parent.initializer === initializer ? parent : undefined;
}

function responseRootIdentifier(expression: Expression): string | undefined {
  let current = ts.skipOuterExpressions(expression);
  while (ts.isCallExpression(current)) {
    const callee = ts.skipOuterExpressions(current.expression);
    if (!ts.isPropertyAccessExpression(callee) || !CHAINED_RESPONSE_SETTERS.has(callee.name.text)) return undefined;
    current = ts.skipOuterExpressions(callee.expression);
  }
  return ts.isIdentifier(current) ? current.text : undefined;
}

function isJsonSerializationCall(node: Node, argNode: Node): boolean {
  if (!ts.isCallExpression(node) || !node.arguments.some((arg) => arg === argNode)) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  if (ts.isIdentifier(callee.expression) && callee.expression.text === 'JSON' && callee.name.text === 'stringify') {
    return true;
  }
  const root = responseRootIdentifier(callee.expression);
  return SERIALIZATION_METHODS.has(callee.name.text) && root !== undefined && RESPONSE_RECEIVERS.test(root);
}

// `ctx.body` (the response receiver's body property), as `root.body` so a later write through the same
// response is recognised.
function responseBodyPath(access: PropertyAccessExpression): string | undefined {
  if (access.name.text !== 'body') return undefined;
  const root = responseRootIdentifier(access.expression);
  return root === undefined ? undefined : `${root}.body`;
}

// The member chain from `ctx.body` ends in a write, a delete, a call on it or a value it is stored in or
// passed to: any of those can change or escape the reference the assignment stored.
function writesOrEscapesBody(access: PropertyAccessExpression): boolean {
  let end: Node = ts.skipOuterExpressions(access);
  while (
    (ts.isPropertyAccessExpression(end.parent) || ts.isElementAccessExpression(end.parent)) &&
    end.parent.expression === end
  ) {
    end = ts.skipOuterExpressions(end.parent);
  }
  const holder = end.parent;
  return (
    ts.isAssignmentTarget(end) ||
    ts.isDeleteExpression(holder) ||
    (ts.isVariableDeclaration(holder) && holder.initializer === end) ||
    (ts.isBinaryExpression(holder) && holder.right === end) ||
    (ts.isCallExpression(holder) && holder.arguments.some((argument) => argument === end))
  );
}

// A later write through, or escape of, the same response body means the first assignment is not the
// value the framework serializes, so it is not evidence that the read result is the response.
function bodyChangedAfter(assignment: Node, path: string): boolean {
  const sourceFile = assignment.getSourceFile();
  const scope = ts.findAncestor(assignment.parent, ts.isFunctionLike) ?? sourceFile;
  let changed = false;
  (function visit(node: Node): void {
    if (changed) return;
    if (
      ts.isPropertyAccessExpression(node) &&
      node.getStart(sourceFile) > assignment.end &&
      responseBodyPath(node) === path &&
      writesOrEscapesBody(node)
    ) {
      changed = true;
      return;
    }
    ts.forEachChild(node, visit);
  })(scope);
  return changed;
}

// `ctx.body = result` (Koa) hands the result to the framework, which serializes it as the response.
function isResponseBodyAssignment(parent: Node, node: Node): boolean {
  if (!ts.isBinaryExpression(parent) || parent.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  if (parent.right !== node) return false;
  const target = ts.skipOuterExpressions(parent.left);
  if (!ts.isPropertyAccessExpression(target)) return false;
  const path = responseBodyPath(target);
  return path !== undefined && !bodyChangedAfter(parent, path);
}

function isDirectReadReturnOrSerialize(outer: Node): boolean {
  const parent = outer.parent;
  if (!parent) return false;
  if (ts.isReturnStatement(parent) && parent.expression === outer) return true;
  if (ts.isArrowFunction(parent) && parent.body === outer) return true;
  if (ts.isExpression(outer) && isJsonSerializationCall(parent, outer)) return true;
  return false;
}

// Queues the project declarations that identifiers under `node` name, skipping files already checked.
function queueReferencedDeclarations(
  node: Node,
  checker: CheckerAdapter,
  checkedFiles: ReadonlySet<SourceFile>,
  queue: Node[],
): void {
  if (ts.isIdentifier(node)) {
    for (const target of symbolDeclarations(node, checker)) {
      const targetFile = target.getSourceFile();
      if (!targetFile.isDeclarationFile && !checkedFiles.has(targetFile)) {
        queue.push(target);
      }
    }
    return;
  }
  ts.forEachChild(node, (child) => queueReferencedDeclarations(child, checker, checkedFiles, queue));
}

function isSafeTruthinessCheck(result: Node, parent: Node | undefined): boolean {
  if (!parent) return false;
  if (ts.isIfStatement(parent) && parent.expression === result) return true;
  if (ts.isConditionalExpression(parent) && parent.condition === result) return true;
  if (ts.isPrefixUnaryExpression(parent) && parent.operator === ts.SyntaxKind.ExclamationToken) return true;
  if (ts.isBinaryExpression(parent)) {
    const op = parent.operatorToken.kind;
    if (op === ts.SyntaxKind.AmpersandAmpersandToken && parent.left === result) return true;
    if (
      op === ts.SyntaxKind.EqualsEqualsToken ||
      op === ts.SyntaxKind.ExclamationEqualsToken ||
      op === ts.SyntaxKind.EqualsEqualsEqualsToken ||
      op === ts.SyntaxKind.ExclamationEqualsEqualsToken
    ) {
      const other = parent.left === result ? parent.right : parent.left;
      const unwrapped = ts.skipOuterExpressions(other);
      return (
        unwrapped.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(unwrapped) && unwrapped.text === 'undefined')
      );
    }
  }
  return false;
}

// The object or array literal that holds `node`, when `node` is one of its elements. A literal does not
// copy a value, so an entity placed in one is still the loaded entity where the literal goes.
function enclosingLiteral(node: Node): Node | undefined {
  let current: Node = node;
  for (;;) {
    const parent = current.parent;
    if (!parent || !holdsAsElement(parent, current)) return current === node ? undefined : current;
    current = parent;
  }
}

function holdsAsElement(parent: Node, child: Node): boolean {
  return (
    (ts.isPropertyAssignment(parent) && parent.initializer === child) ||
    (ts.isShorthandPropertyAssignment(parent) && parent.name === child) ||
    ts.isSpreadAssignment(parent) ||
    ts.isSpreadElement(parent) ||
    ts.isArrayLiteralExpression(parent) ||
    ts.isObjectLiteralExpression(parent)
  );
}

function isSafeMemberRead(
  access: PropertyAccessExpression | ElementAccessExpression,
  checker: CheckerAdapter,
  visited: Set<Node>,
): boolean {
  let member = outsideWrappers(access);
  while (isMemberAccessOn(member.parent, member)) member = outsideWrappers(member.parent);
  const consumer = member.parent;
  if (
    ts.isAssignmentTarget(member) ||
    ts.isDeleteExpression(consumer) ||
    (ts.isCallExpression(consumer) && !isJsonSerializationCall(consumer, member)) ||
    ts.isNewExpression(consumer) ||
    (ts.isBinaryExpression(consumer) &&
      consumer.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      consumer.right === member)
  ) {
    return false;
  }
  const literal = enclosingLiteral(member);
  if (literal) {
    // A helper receives the reference the literal holds and may keep or change it; serialization
    // reads the value and keeps nothing.
    const holder = outsideWrappers(literal).parent;
    return !ts.isCallExpression(holder) || isJsonSerializationCall(holder, literal);
  }
  if (!ts.isVariableDeclaration(consumer) || consumer.initializer !== member) return true;
  if (!ts.isIdentifier(consumer.name)) return false;
  if (visited.has(consumer)) return true;
  visited.add(consumer);
  return bindingUsesSafeReads(consumer, checker, visited);
}

function bindingUsesSafeReads(
  binding: VariableDeclaration | ParameterDeclaration,
  checker: CheckerAdapter,
  visited: Set<Node>,
): boolean {
  for (const use of bindingUses(binding, checker)) {
    const result = outsideWrappers(use);
    const parent = result.parent;
    if (ts.isAssignmentTarget(result)) return false;
    if (isMemberAccessOn(parent, result)) {
      if (!isSafeMemberRead(parent, checker, visited)) return false;
      continue;
    }
    if (!isSafeTruthinessCheck(result, parent)) return false;
  }
  return true;
}

// The callback parameters that receive a loaded entity: the element and the array; a reducer without
// an initial value also passes the first element as its accumulator.
function entityParameterIndices(method: string, hasInitialValue: boolean): number[] {
  if (method !== 'reduce' && method !== 'reduceRight') return [0, 2];
  return hasInitialValue ? [1, 3] : [0, 1, 3];
}

function callbackUsesSafeElementReads(
  callback: Expression,
  method: string,
  call: CallExpression,
  checker: CheckerAdapter,
): boolean {
  const fn = ts.skipOuterExpressions(callback);
  if (!ts.isArrowFunction(fn) && !ts.isFunctionExpression(fn)) return false;
  if (fn.parameters.length === 0) return false;
  const entityParamIndices = entityParameterIndices(method, call.arguments.length > 1);
  return entityParamIndices.every((index) => {
    const parameter = fn.parameters[index];
    if (!parameter) return true;
    if (!ts.isIdentifier(parameter.name)) return false;
    return bindingUsesSafeReads(parameter, checker, new Set([parameter]));
  });
}

function isUnsafeArrayCallResult(call: CallExpression, allowStoredResult = false): boolean {
  const callResult = outsideWrappers(call);
  const callParent = callResult.parent;
  const isMemberChain =
    (ts.isPropertyAccessExpression(callParent) || ts.isElementAccessExpression(callParent)) &&
    callParent.expression === callResult;
  if (!isMemberChain) {
    return (
      (!allowStoredResult && ts.isVariableDeclaration(callParent)) ||
      ts.isAssignmentTarget(callResult) ||
      (ts.isCallExpression(callParent) && !isJsonSerializationCall(callParent, callResult))
    );
  }
  const nextMember = outsideWrappers(callParent);
  const nextConsumer = nextMember.parent;
  return (
    ts.isAssignmentTarget(nextMember) ||
    ts.isDeleteExpression(nextConsumer) ||
    (ts.isCallExpression(nextConsumer) && nextConsumer.expression === nextMember)
  );
}

function isMemberAccessOn(
  node: Node,
  expression: Expression,
): node is PropertyAccessExpression | ElementAccessExpression {
  return (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) && node.expression === expression;
}

function isSafeMemberUse(
  memberAccess: PropertyAccessExpression | ElementAccessExpression,
  isArrayRead: boolean,
  checker: CheckerAdapter,
  allowStoredResult = false,
): boolean {
  const member = outsideWrappers(memberAccess);
  const consumer = member.parent;
  const method = staticMemberName(memberAccess);
  if (ts.isAssignmentTarget(member) || ts.isDeleteExpression(consumer)) return false;
  if (isArrayRead && ts.isElementAccessExpression(memberAccess) && isMemberAccessOn(consumer, member)) {
    // An indexed element is a Document, so follow its member uses (e.g. users[0]?.validate()).
    return isSafeMemberUse(consumer, false, checker, allowStoredResult);
  }
  if (!ts.isCallExpression(consumer)) return true;
  if (consumer.expression !== member) {
    // A member handed to a call can be changed by the callee (e.g. a loaded relation), so a stored
    // element is no longer read-only. Only serialization reads the argument without changing it.
    return !allowStoredResult || isJsonSerializationCall(consumer, member);
  }
  if (!isArrayRead || method === undefined || !SAFE_ARRAY_METHODS.has(method)) return false;
  const [callback] = consumer.arguments;
  if (callback && !callbackUsesSafeElementReads(callback, method, consumer, checker)) return false;
  return !isUnsafeArrayCallResult(consumer, allowStoredResult);
}

// How a read result binding is used: `output` when it is returned or serialized and every other use is
// a safe field read, `unsafe` when any use could need a model instance, `safe` otherwise.
type ResultUseVerdict = 'output' | 'safe' | 'unsafe';

// `classifyUse` lets a rule judge a use first; undefined falls back to the shared reading.
function resultUseVerdict(
  declaration: VariableDeclaration | ParameterDeclaration,
  checker: CheckerAdapter,
  isArrayRead: boolean,
  classifyUse?: (result: Node) => ResultUseVerdict | undefined,
): ResultUseVerdict {
  let returnedOrSerialized = false;
  for (const use of bindingUses(declaration, checker)) {
    const result = outsideWrappers(use);
    const parent = result.parent;
    const verdict = classifyUse?.(result);
    if (verdict === 'unsafe') return verdict;
    if (verdict) {
      returnedOrSerialized ||= verdict === 'output';
      continue;
    }
    if (ts.isAssignmentTarget(result)) return 'unsafe';
    if (
      (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) &&
      parent.expression === result
    ) {
      if (!isSafeMemberUse(parent, isArrayRead, checker)) return 'unsafe';
      continue;
    }
    if ((ts.isReturnStatement(parent) && parent.expression === result) || isJsonSerializationCall(parent, result)) {
      returnedOrSerialized = true;
      continue;
    }
    if (!isSafeTruthinessCheck(result, parent)) return 'unsafe';
  }
  return returnedOrSerialized ? 'output' : 'safe';
}

function isVariableReturnedOrSerialized(
  declaration: VariableDeclaration,
  checker: CheckerAdapter,
  isArrayRead: boolean,
): boolean {
  return resultUseVerdict(declaration, checker, isArrayRead) === 'output';
}

export {
  RESPONSE_RECEIVERS,
  SERIALIZATION_METHODS,
  initializedVariable,
  isDirectReadReturnOrSerialize,
  isJsonSerializationCall,
  isResponseBodyAssignment,
  isSafeMemberUse,
  isSafeTruthinessCheck,
  isVariableReturnedOrSerialized,
  queueReferencedDeclarations,
  resultUseVerdict,
};
export type { ResultUseVerdict };
