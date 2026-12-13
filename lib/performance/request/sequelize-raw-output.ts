// Where a Sequelize read result ends up, for sequelize-missing-raw: returned or serialized directly,
// nested in a returned or serialized literal, through a const alias, an indexed element, a `.map`
// projection or a `.then` callback. Any other use that could need a model instance keeps the rule quiet.
import { ts } from '../../shared/analysis/compiler.js';
import { outsideWrappers } from '../query-loops/query-results.js';
import { constInitializer, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { bindingUses } from './http-options-writes.js';
import {
  RESPONSE_RECEIVERS,
  SERIALIZATION_METHODS,
  initializedVariable,
  isDirectReadReturnOrSerialize,
  isSafeTruthinessCheck,
  resultUseVerdict,
} from './read-result-uses.js';
import type {
  CallExpression,
  Expression,
  Node,
  ParameterDeclaration,
  ShorthandPropertyAssignment,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { ResultUseVerdict } from './read-result-uses.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

type ResultBinding = VariableDeclaration | ParameterDeclaration;

interface ProjectionEvidence {
  checker: CheckerAdapter;
  isAttribute: (name: string) => boolean;
}

const ARRAY_READ = 'findAll';
const COUNTED_READ = 'findAndCountAll';
// An element of a findAll result is one instance, like a findOne result.
const SINGLE_READ = 'findOne';
const MAP_METHOD = 'map';
// Promise methods whose callback result becomes the value of the call.
const CHAINED_RESULT_METHODS = new Set(['then', 'catch']);
// Promise and array methods whose callback result flows back into the calling expression.
const RESULT_CALLBACK_METHODS = new Set([
  'then',
  'catch',
  'finally',
  'map',
  'flatMap',
  'filter',
  'find',
  'reduce',
  'some',
  'every',
  'forEach',
]);
// `res.status(201).json(rows)` and `reply.code(200).send(rows)`: response setters that return the
// response for chaining.
const CHAINED_RESPONSE_SETTERS = new Set(['status', 'code', 'type', 'header', 'set']);
// Instance members that raw rows lack, so a projection reading them would change its output.
const INSTANCE_ONLY_MEMBERS = new Set([
  'dataValues',
  'isNewRecord',
  'sequelize',
  'constructor',
  'save',
  'destroy',
  'reload',
  'update',
]);
const MAX_FOLLOW_DEPTH = 8;

// `res.status(200).json(value)`: the response receiver reached through chained setters.
function isChainedResponseSerialization(node: Node, argument: Node): boolean {
  if (!ts.isCallExpression(node) || !node.arguments.some((value) => value === argument)) return false;
  const callee = unwrapExpression(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || !SERIALIZATION_METHODS.has(callee.name.text)) return false;
  let receiver = unwrapExpression(callee.expression);
  let chained = false;
  while (ts.isCallExpression(receiver)) {
    const setter = unwrapExpression(receiver.expression);
    if (!ts.isPropertyAccessExpression(setter) || !CHAINED_RESPONSE_SETTERS.has(setter.name.text)) return false;
    receiver = unwrapExpression(setter.expression);
    chained = true;
  }
  return chained && ts.isIdentifier(receiver) && RESPONSE_RECEIVERS.test(receiver.text);
}

// The node that is returned or serialized when `node` is, or is part of an object or array literal that
// is: `res.json({ users })` or `return [first, second]`. A spread copies instance internals, so it ends
// the walk.
function outputContainer(node: Node): Node | undefined {
  if (isDirectReadReturnOrSerialize(node)) return node;
  const parent = node.parent;
  if (parent && isChainedResponseSerialization(parent, node)) return node;
  let literal: Node | undefined;
  if (ts.isShorthandPropertyAssignment(parent) && parent.name === node) literal = parent.parent;
  else if (ts.isPropertyAssignment(parent) && parent.initializer === node) literal = parent.parent;
  else if (ts.isArrayLiteralExpression(parent)) literal = parent;
  return literal && outputContainer(outsideWrappers(literal));
}

function isReturnPosition(reference: Node): boolean {
  const parent = reference.parent;
  return (
    (ts.isReturnStatement(parent) && parent.expression === reference) ||
    (ts.isArrowFunction(parent) && parent.body === reference)
  );
}

// The promise or array method call that receives the function returning `node`, if any.
function resultCallbackCall(node: Node): { call: CallExpression; method: string } | undefined {
  const enclosing = ts.findAncestor(node.parent, ts.isFunctionLike);
  if (!enclosing || !(ts.isArrowFunction(enclosing) || ts.isFunctionExpression(enclosing))) return;
  const call = enclosing.parent;
  if (!ts.isCallExpression(call) || !call.arguments.some((argument) => argument === enclosing)) return;
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !RESULT_CALLBACK_METHODS.has(callee.name.text)) return;
  return { call, method: callee.name.text };
}

// The expression a promise chain hands on: the call itself, outside `await` and type wrappers.
function settledValue(call: CallExpression): Node {
  let outer: Node = outsideWrappers(call);
  while (ts.isAwaitExpression(outer.parent)) outer = outsideWrappers(outer.parent);
  return outer;
}

function resultScope(node: Node): Node {
  return ts.findAncestor(node.parent, ts.isFunctionLike) ?? node.getSourceFile();
}

function isReturnedClosure(scope: Node, checker: CheckerAdapter): boolean {
  if (!ts.isArrowFunction(scope) && !ts.isFunctionExpression(scope) && !ts.isFunctionDeclaration(scope)) return false;
  const enclosing = ts.findAncestor(scope.parent, ts.isFunctionLike);
  if (!enclosing) return false;
  const symbol = ts.isFunctionDeclaration(scope) && scope.name && checker.getSymbolAtLocation(scope.name);

  function returnsValue(expression: Expression, depth = 0): boolean {
    const value = unwrapExpression(expression);
    if (value === scope) return true;
    if (depth >= MAX_FOLLOW_DEPTH) return false;
    if (ts.isConditionalExpression(value)) {
      return returnsValue(value.whenTrue, depth + 1) || returnsValue(value.whenFalse, depth + 1);
    }
    if (!ts.isIdentifier(value)) return false;
    if (symbol && checker.getSymbolAtLocation(value) === symbol) return true;
    const initializer = constInitializer(value, checker);
    return !!initializer && returnsValue(initializer, depth + 1);
  }

  function returnsClosure(node: Node): boolean {
    if (ts.isFunctionLike(node)) return false;
    if (ts.isReturnStatement(node) && node.expression) return returnsValue(node.expression);
    return !!ts.forEachChild(node, (child) => returnsClosure(child) || undefined);
  }

  if (ts.isArrowFunction(enclosing) && !ts.isBlock(enclosing.body)) return returnsValue(enclosing.body);
  const body = 'body' in enclosing ? enclosing.body : undefined;
  return !!body && returnsClosure(body);
}

// A result returned from a `.then` or `.catch` callback becomes the chain's value, which is followed;
// one returned from an array callback, `.finally` or `forEach` goes back to code this rule does not
// follow. Scoped returns retain the original read's function boundary through aliases and callbacks.
function containerVerdict(
  container: Node,
  method: string,
  evidence: ProjectionEvidence,
  depth: number,
  scope: Node,
): ResultUseVerdict {
  if (!isReturnPosition(container)) return 'output';
  const callback = resultCallbackCall(container);
  if (!callback)
    return resultScope(container) === scope && !isReturnedClosure(scope, evidence.checker) ? 'output' : 'unsafe';
  if (!CHAINED_RESULT_METHODS.has(callback.method)) return 'unsafe';
  const chainScope = resultScope(container) === scope ? resultScope(callback.call) : scope;
  return readReachesOutput(settledValue(callback.call), method, evidence, depth + 1, chainScope) ? 'output' : 'unsafe';
}

// `const copy = users`: a const alias of the whole result or of one element.
function constAlias(value: Node): VariableDeclaration | undefined {
  const declaration = initializedVariable(value);
  if (!declaration || !ts.isIdentifier(declaration.name)) return;
  const list = declaration.parent;
  return ts.isVariableDeclarationList(list) && hasBitFlag(list.flags, ts.NodeFlags.Const) ? declaration : undefined;
}

function isPlainFieldRead(reference: Node, { checker, isAttribute }: ProjectionEvidence): boolean {
  const access = reference.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== reference) return false;
  const field = access.name.text;
  if (!isAttribute(field) || INSTANCE_ONLY_MEMBERS.has(field) || field.startsWith('_')) return false;
  const type = checker.getTypeAtLocation(access);
  if (
    type.getCallSignatures().length ||
    (type.isUnion() && type.types?.some((member) => member.getCallSignatures().length))
  )
    return false;
  const member = outsideWrappers(access);
  const consumer = member.parent;
  return (
    !ts.isAssignmentTarget(member) &&
    !ts.isDeleteExpression(consumer) &&
    !(ts.isCallExpression(consumer) && consumer.expression === member)
  );
}

function fallbackVerdict(value: Node, evidence: ProjectionEvidence, depth: number, scope: Node): ResultUseVerdict {
  if (depth > MAX_FOLLOW_DEPTH) return 'unsafe';
  const container = outputContainer(value);
  if (container) return containerVerdict(container, SINGLE_READ, evidence, depth, scope);
  if (isPlainFieldRead(value, evidence)) {
    const fieldOutput = outputContainer(outsideWrappers(value.parent));
    return fieldOutput ? containerVerdict(fieldOutput, SINGLE_READ, evidence, depth, scope) : 'safe';
  }
  if (ts.isExpressionStatement(value.parent) || isSafeTruthinessCheck(value, value.parent)) return 'safe';
  const alias = constAlias(value);
  if (!alias) return 'unsafe';
  const references = bindingUses(alias, evidence.checker);
  const shorthandNames = shorthandUses(alias, evidence.checker).map(({ name }) => name);
  let output = false;
  for (const use of [...references, ...shorthandNames]) {
    const verdict = fallbackVerdict(outsideWrappers(use), evidence, depth + 1, scope);
    if (verdict === 'unsafe') return verdict;
    if (verdict === 'output') output = true;
  }
  return output ? 'output' : 'safe';
}

// `const first = users[0]` that is itself output, `res.json(users[0])`, or an element handed to another
// binding or call, where instance methods may be used on it.
function elementVerdict(
  element: Node,
  evidence: ProjectionEvidence,
  depth: number,
  scope: Node,
): ResultUseVerdict | undefined {
  let value = element;
  while (
    ts.isBinaryExpression(value.parent) &&
    value.parent.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken &&
    value.parent.left === value
  )
    value = outsideWrappers(value.parent);
  const container = outputContainer(value);
  if (container) return containerVerdict(container, SINGLE_READ, evidence, depth, scope);
  if (value !== element) return fallbackVerdict(value, evidence, depth, scope);
  const alias = constAlias(element);
  if (alias) return bindingReachesOutput(alias, SINGLE_READ, evidence, depth + 1, scope) ? 'output' : 'unsafe';
  const consumer = element.parent;
  const handedOn =
    ts.isVariableDeclaration(consumer) ||
    (ts.isBinaryExpression(consumer) &&
      consumer.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      consumer.right === element) ||
    (ts.isCallExpression(consumer) && consumer.arguments.some((argument) => argument === element));
  return handedOn ? 'unsafe' : undefined;
}

// `(user) => ({ id: user.id })`: one parameter read only through plain fields that raw rows also carry.
function readsOnlyRowFields(callback: Expression, evidence: ProjectionEvidence): boolean {
  const { checker } = evidence;
  const fn = unwrapExpression(callback);
  if (!ts.isArrowFunction(fn) || fn.parameters.length !== 1) return false;
  const [row] = fn.parameters;
  if (!ts.isIdentifier(row.name) || shorthandUses(row, checker).length > 0) return false;
  return bindingUses(row, checker).every((use) => isPlainFieldRead(outsideWrappers(use), evidence));
}

// `res.json(users.map((user) => ({ id: user.id })))`: a field projection of every row that is output.
function projectionVerdict(
  call: CallExpression,
  method: string,
  evidence: ProjectionEvidence,
  depth: number,
  scope: Node,
): ResultUseVerdict | undefined {
  const [callback] = call.arguments;
  if (call.arguments.length !== 1 || !callback || !readsOnlyRowFields(callback, evidence)) return;
  const container = outputContainer(outsideWrappers(call));
  return container && containerVerdict(container, method, evidence, depth, scope);
}

function classifyUse(result: Node, method: string, evidence: ProjectionEvidence, depth: number, scope: Node) {
  const container = outputContainer(result);
  if (container) return containerVerdict(container, method, evidence, depth, scope);
  const alias = constAlias(result);
  if (alias) return bindingReachesOutput(alias, method, evidence, depth + 1, scope) ? 'output' : 'unsafe';
  if (method !== ARRAY_READ) return;
  const access = result.parent;
  if (ts.isElementAccessExpression(access) && access.expression === result) {
    return elementVerdict(outsideWrappers(access), evidence, depth, scope);
  }
  const call = access.parent;
  if (
    ts.isPropertyAccessExpression(access) &&
    access.expression === result &&
    access.name.text === MAP_METHOD &&
    ts.isCallExpression(call) &&
    call.expression === access
  ) {
    return projectionVerdict(call, method, evidence, depth, scope);
  }
}

// `{ users }` names the property symbol, so the shorthand uses of a binding are found separately.
function shorthandUses(binding: ResultBinding, checker: CheckerAdapter): ShorthandPropertyAssignment[] {
  const name = binding.name;
  if (!ts.isIdentifier(name)) return [];
  const scope = ts.findAncestor(binding.parent, ts.isFunctionLike) ?? binding.getSourceFile();
  const uses: ShorthandPropertyAssignment[] = [];
  (function visit(node: Node): void {
    if (
      ts.isShorthandPropertyAssignment(node) &&
      node.name.text === name.text &&
      checker.getShorthandAssignmentValueSymbol(node)?.declarations?.[0] === binding
    ) {
      uses.push(node);
    }
    ts.forEachChild(node, visit);
  })(scope);
  return uses;
}

// A findAndCountAll result is `{ rows, count }`: reading its members could reach instance methods
// on the rows, so only the whole result returned or serialized counts.
function readsCountedResultMembers(binding: ResultBinding, checker: CheckerAdapter): boolean {
  return bindingUses(binding, checker).some((use) => {
    const reference = outsideWrappers(use);
    const parent = reference.parent;
    return (
      (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) && parent.expression === reference
    );
  });
}

function bindingReachesOutput(
  binding: ResultBinding,
  method: string,
  evidence: ProjectionEvidence,
  depth: number,
  scope: Node,
) {
  const { checker } = evidence;
  if (depth > MAX_FOLLOW_DEPTH) return false;
  if (method === COUNTED_READ && readsCountedResultMembers(binding, checker)) return false;
  let output = false;
  for (const shorthand of shorthandUses(binding, checker)) {
    const container = outputContainer(shorthand.name);
    if (!container || containerVerdict(container, method, evidence, depth, scope) !== 'output') return false;
    output = true;
  }
  const verdict = resultUseVerdict(binding, checker, method === ARRAY_READ, (result) =>
    classifyUse(result, method, evidence, depth, scope),
  );
  return verdict === 'output' || (verdict === 'safe' && output);
}

// `User.findAll().then((users) => res.json(users))`: the callback parameter is the result.
function thenParameter(outer: Node): ParameterDeclaration | undefined {
  const access = outer.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== outer || access.name.text !== 'then') return;
  const call = access.parent;
  if (!ts.isCallExpression(call) || call.expression !== access) return;
  const callback = call.arguments[0] && unwrapExpression(call.arguments[0]);
  if (!callback || !(ts.isArrowFunction(callback) || ts.isFunctionExpression(callback))) return;
  const [parameter] = callback.parameters;
  return parameter && ts.isIdentifier(parameter.name) ? parameter : undefined;
}

// True when the read's value (outside `await` and type wrappers) is returned or serialized, and nothing
// on the way could need a model instance.
function readReachesOutput(
  outer: Node,
  method: string,
  evidence: ProjectionEvidence,
  depth = 0,
  scope = resultScope(outer),
): boolean {
  if (depth > MAX_FOLLOW_DEPTH) return false;
  const container = outputContainer(outer);
  if (container) return containerVerdict(container, method, evidence, depth, scope) === 'output';
  const binding = initializedVariable(outer) ?? thenParameter(outer);
  return !!binding && bindingReachesOutput(binding, method, evidence, depth, scope);
}

export { readReachesOutput, shorthandUses };
