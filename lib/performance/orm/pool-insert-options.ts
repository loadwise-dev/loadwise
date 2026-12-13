// Which operations on a tracked mysql2 options literal preserve its selected value: the known methods
// that cannot run code which rewrites it, the escapes and hooks that may, and the array-like `length`
// that `Array.from` converts without running user code.
import { ts } from '../../shared/analysis/compiler.js';
import { orderBeforeRequest } from '../request/http-options-writes.js';
import {
  declaresGetter,
  declaresIterator,
  declaresSetter,
  isUnshadowedGlobal,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  Expression,
  NewExpression,
  Node,
  ElementAccessExpression,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

type TrackedLiteral = ObjectLiteralExpression | ArrayLiteralExpression;

const READONLY_OBJECT_METHODS = new Set([
  'freeze',
  'seal',
  'preventExtensions',
  'keys',
  'getOwnPropertyNames',
  'getOwnPropertySymbols',
  'getPrototypeOf',
  'isFrozen',
  'isSealed',
  'isExtensible',
  'hasOwn',
  'getOwnPropertyDescriptor',
  'getOwnPropertyDescriptors',
  'is',
]);

// These read own property values, so an accessor declared in the literal runs and can rewrite the
// selected property through `this`. They preserve only an accessor-free literal.
const VALUE_READING_OBJECT_METHODS = new Set(['values', 'entries']);

const READONLY_REFLECT_METHODS = new Set([
  'has',
  'ownKeys',
  'getPrototypeOf',
  'isExtensible',
  'getOwnPropertyDescriptor',
]);

// Primitive literals whose conversion to a number runs no user code.
function staticPrimitive(expression: Expression): boolean {
  const value = ts.skipOuterExpressions(expression);
  return (
    ts.isNumericLiteral(value) ||
    ts.isBigIntLiteral(value) ||
    ts.isStringLiteralLike(value) ||
    ts.isVoidExpression(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

// A computed key that names a known member of the global `Symbol` cannot be `length`.
function knownSymbolKey(name: Node, checker: CheckerAdapter): boolean {
  if (!ts.isComputedPropertyName(name)) return false;
  const key = unwrapExpression(name.expression);
  return (
    (ts.isPropertyAccessExpression(key) || ts.isElementAccessExpression(key)) &&
    staticMemberName(key) !== undefined &&
    isUnshadowedGlobal(key.expression, 'Symbol', checker)
  );
}

// `Array.from` converts an array-like `length` to a number, which runs user code unless the literal
// stores a primitive there. A spread or dynamic key can add a coercible `length`; an array literal
// keeps its own safe length.
function preservesArrayLikeLength(object: Node, checker: CheckerAdapter): boolean {
  if (!ts.isObjectLiteralExpression(object)) return true;
  for (const property of object.properties.toReversed()) {
    if (ts.isSpreadAssignment(property)) return false;
    const key = staticPropertyName(property.name);
    if (key === 'length') return ts.isPropertyAssignment(property) && staticPrimitive(property.initializer);
    if (key === undefined && (!property.name || !knownSymbolKey(property.name, checker))) return false;
  }
  return true;
}

// `Object.defineProperty`'s descriptor can install a getter or setter, or hide one behind a spread or a
// dynamic key, so a later read or write of that key can run code that rewrites the tracked object.
function installsAccessor(call: CallExpression): boolean {
  const descriptor = call.arguments[2] && ts.skipOuterExpressions(call.arguments[2]);
  if (!descriptor || !ts.isObjectLiteralExpression(descriptor)) return true;
  return descriptor.properties.some((property) => {
    if (ts.isGetAccessorDeclaration(property) || ts.isSetAccessorDeclaration(property)) return true;
    if (ts.isSpreadAssignment(property)) return true;
    const key = ts.isShorthandPropertyAssignment(property) ? property.name.text : staticPropertyName(property.name);
    return key === undefined || key === 'get' || key === 'set';
  });
}

// A value placed in an aggregate, object spread, return or property assignment can be read or mutated
// by code outside the rule's view; an object spread also runs the literal's getters.
function isAggregateEscape(parent: Node, value: Expression, object: Node): boolean {
  if (ts.isShorthandPropertyAssignment(parent)) return parent.name === value;
  if (ts.isPropertyAssignment(parent)) return parent.initializer === value;
  if (ts.isArrayLiteralExpression(parent) || ts.isReturnStatement(parent)) return true;
  if (ts.isArrowFunction(parent) && parent.body === value) return true;
  if (ts.isSpreadAssignment(parent)) return parent.expression === value && declaresGetter(object);
  if (ts.isBinaryExpression(parent))
    return parent.operatorToken.kind === ts.SyntaxKind.EqualsToken && parent.right === value;
  return false;
}

// A write inside a function body runs when that function is invoked, so a helper declared before the
// literal can still run before the read.
function writesBeforeRead(literal: Node, readSite: Node): (write: Node) => boolean {
  const ordered = orderBeforeRequest(literal, readSite);
  return (write) =>
    ordered(write) || ts.findAncestor(write, ts.isFunctionLike) !== ts.findAncestor(readSite, ts.isFunctionLike);
}

// A dynamic member name can be any declared getter, and reading it runs that getter's body.
function dynamicGetterRead(
  access: Node,
  key: string | undefined,
  target: Node,
  literal: TrackedLiteral,
  writesBefore: (write: Node) => boolean,
): boolean {
  return key === undefined && !ts.isAssignmentTarget(target) && declaresGetter(literal) && writesBefore(access);
}

// `Array.from` reads own values, so a getter the read invokes can rewrite the selection, it runs the
// iterator the literal declares, it converts an array-like `length`, and it calls its mapping callback
// with `thisArg`, which may be the tracked object and rewrite it through `this`.
function preservesFrom(
  call: CallExpression,
  argument: Expression,
  method: string,
  literal: TrackedLiteral,
  checker: CheckerAdapter,
): boolean {
  return (
    method === 'from' &&
    call.arguments[2] !== argument &&
    !declaresGetter(literal) &&
    !declaresIterator(literal, checker) &&
    preservesArrayLikeLength(literal, checker)
  );
}

// One call that receives the tracked literal, with the parts that decide what it writes or reads.
interface MemberCall {
  readonly call: CallExpression;
  readonly method: string;
  readonly argument: Expression;
  readonly isFirstArg: boolean;
  readonly selectedKey: string;
  readonly keyName: string | undefined;
  readonly preservesSelectedKey: boolean;
}

function preservesObjectCall(
  { call, method, isFirstArg, preservesSelectedKey }: MemberCall,
  literal: TrackedLiteral,
): boolean {
  if (VALUE_READING_OBJECT_METHODS.has(method)) return !declaresGetter(literal);
  if (READONLY_OBJECT_METHODS.has(method)) return true;
  if (method === 'assign') return !isFirstArg && !declaresGetter(literal);
  if (method !== 'defineProperty') return false;
  // Reading the descriptor runs its getters, and an installed accessor runs on a later use of its key.
  if (!isFirstArg) return !declaresGetter(literal);
  return preservesSelectedKey && !installsAccessor(call);
}

// `Reflect.set` writes through its first target or fourth receiver, running whichever setter exists.
function setWritesSelection(
  call: CallExpression,
  argument: Expression,
  keyName: string | undefined,
  selectedKey: string,
  literal: TrackedLiteral,
): boolean {
  const writes = (value: Node | undefined): boolean =>
    value === argument &&
    (keyName === undefined || keyName === selectedKey || keyName === '__proto__' || declaresSetter(literal, keyName));
  return writes(call.arguments[0]) || writes(call.arguments[3]);
}

function preservesReflectCall(
  { call, method, argument, selectedKey, keyName, preservesSelectedKey }: MemberCall,
  literal: TrackedLiteral,
): boolean {
  if (READONLY_REFLECT_METHODS.has(method)) return true;
  if (method === 'get') return !declaresGetter(literal);
  if (method === 'set') return !setWritesSelection(call, argument, keyName, selectedKey, literal);
  return method === 'deleteProperty' && preservesSelectedKey;
}

function preservesProperty(
  call: CallExpression | NewExpression,
  argument: Expression,
  selectedKey: string,
  checker: CheckerAdapter,
  literal: TrackedLiteral,
): boolean {
  if (ts.isNewExpression(call)) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const owner = ts.skipOuterExpressions(callee.expression);
  const method = staticMemberName(callee);
  if (!method) return false;
  const isFirstArg = call.arguments[0] === argument;
  const key = call.arguments[1] && ts.skipOuterExpressions(call.arguments[1]);
  const keyName = key && ts.isStringLiteralLike(key) ? key.text : undefined;
  const preservesSelectedKey =
    !isFirstArg || (keyName !== undefined && keyName !== selectedKey && keyName !== '__proto__');
  const member: MemberCall = { call, method, argument, isFirstArg, selectedKey, keyName, preservesSelectedKey };
  if (isUnshadowedGlobal(owner, 'Object', checker)) return preservesObjectCall(member, literal);
  if (isUnshadowedGlobal(owner, 'Reflect', checker)) return preservesReflectCall(member, literal);
  if (isUnshadowedGlobal(owner, 'Array', checker))
    return method === 'isArray' || method === 'of' || preservesFrom(call, argument, method, literal, checker);
  return false;
}

// Whether a member name is the selected property, `__proto__`, the selected array index or its length.
function matchesSelectedKey(
  literal: TrackedLiteral,
  expectedKey: string | undefined,
  key: string | undefined,
  depth: number,
): boolean {
  return (
    key === undefined ||
    key === expectedKey ||
    key === '__proto__' ||
    (key === 'length' && (depth > 0 || ts.isArrayLiteralExpression(literal)))
  );
}

// The small use shapes the write-tracking walk tests: a member read or write, a call receiving the
// value, a destructuring initializer and an assignment or `delete` target.
function isMemberAccessOf(node: Node, value: Node): node is PropertyAccessExpression | ElementAccessExpression {
  return (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) && node.expression === value;
}

function isCallOf(node: Node, value: Node): boolean {
  return ts.isCallExpression(node) && node.expression === value;
}

function isCallArgumentOf(node: Node, value: Node): node is CallExpression | NewExpression {
  return (ts.isCallExpression(node) || ts.isNewExpression(node)) && node.expression !== value;
}

function isBindingOf(node: Node, value: Node): node is VariableDeclaration {
  return ts.isVariableDeclaration(node) && node.initializer === value && ts.isBindingName(node.name);
}

function isAssignmentOrDelete(target: Node, nextParent: Node): boolean {
  return ts.isAssignmentTarget(target) || ts.isDeleteExpression(nextParent);
}

// Another module can import and mutate an exported binding, so its value is not provably constant.
function exportedBinding(declaration: Node): boolean {
  const statement = ts.findAncestor(declaration, ts.isVariableStatement);
  return Boolean(
    statement && ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword),
  );
}

export {
  dynamicGetterRead,
  exportedBinding,
  isAggregateEscape,
  isAssignmentOrDelete,
  isBindingOf,
  isCallArgumentOf,
  isCallOf,
  isMemberAccessOf,
  matchesSelectedKey,
  preservesProperty,
  writesBeforeRead,
};
