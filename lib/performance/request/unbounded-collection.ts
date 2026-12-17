import { ts } from '../../shared/analysis/compiler.js';
import { hasPromiseType } from '../async/awaits.js';
import { declaredTypeNode, smallLiteralLimit, syncCallback } from '../collections/collection-bindings.js';
import { hasSmallReadonlyTuple } from '../collections/collection-bounds.js';
import { standardInterface } from '../collections/repeated.js';
import {
  effectiveProperty,
  isUnshadowedGlobal,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { MAX_SOURCE_DEPTH, constSource, containsMatchingNode, isGlobalMethodCall, valueSymbol } from './phase5-ast.js';
import type { ArrayLiteralExpression, CallExpression, Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';

// Decides whether the collection handed to Promise.all can grow without a bound: request input, query
// results and transforms of them, unless a tuple type, a literal or a truncation caps it.
const COLLECTION_TRANSFORMS = new Set(['map', 'flatMap', 'filter', 'sort', 'toSorted', 'reverse', 'toReversed']);
const COLLECTION_SOURCES = new Set(['findMany', 'find', 'readdir']);

function isUndefinedSeparator(expression: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = unwrapExpression(expression);
  if (!ts.isIdentifier(value)) return false;
  if (value.text === 'undefined') return isUnshadowedGlobal(value, 'undefined', checker);
  if (depth >= MAX_SOURCE_DEPTH) return false;
  const declaration = valueSymbol(value, checker)?.declarations?.[0];
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const source = constSource(value, checker);
  return source !== undefined && isUndefinedSeparator(source, checker, depth + 1);
}

function literalSliceIndex(expression: Expression): number | undefined {
  const value = unwrapExpression(expression);
  if (ts.isNumericLiteral(value)) {
    const index = Number(value.text.replaceAll('_', ''));
    if (Number.isFinite(index)) return Math.trunc(index);
  }
  if (ts.isPrefixUnaryExpression(value)) {
    const operand = unwrapExpression(value.operand);
    if (!ts.isNumericLiteral(operand)) return;
    const index = literalSliceIndex(operand);
    if (index === undefined) return;
    if (value.operator === ts.SyntaxKind.MinusToken) return -index;
    if (value.operator === ts.SyntaxKind.PlusToken) return index;
  }
}

function sliceCanPreserveUnboundedSize(call: CallExpression, checker: CheckerAdapter): boolean {
  const [start, end] = call.arguments;
  const startIndex =
    start === undefined || isUnshadowedGlobal(unwrapExpression(start), 'undefined', checker)
      ? 0
      : literalSliceIndex(start);
  // A negative start caps the tail length. A negative end only drops items from that tail.
  if (startIndex === undefined || startIndex < 0) return false;
  if (end === undefined || isUnshadowedGlobal(unwrapExpression(end), 'undefined', checker)) return true;
  const endIndex = literalSliceIndex(end);
  return endIndex !== undefined && endIndex < 0;
}

function isRequestReference(
  expression: Expression,
  checker: CheckerAdapter,
  depth: number,
  allowProperties = false,
): boolean {
  const value = unwrapExpression(expression);
  if (allowProperties && (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)))
    return isRequestReference(value.expression, checker, depth, allowProperties);
  if (allowProperties && ts.isAwaitExpression(value))
    return isRequestReference(value.expression, checker, depth, allowProperties);
  if (allowProperties && ts.isCallExpression(value)) return isRequestJsonCall(value, checker, depth);
  if (!ts.isIdentifier(value)) return false;
  const source = constSource(value, checker);
  return source
    ? depth < MAX_SOURCE_DEPTH && isRequestReference(source, checker, depth + 1, allowProperties)
    : /^(?:req|request)$/.test(value.text);
}

function isRequestJsonCall(call: CallExpression, checker: CheckerAdapter, depth: number): boolean {
  const callee = unwrapExpression(call.expression);
  return (
    call.arguments.length === 0 &&
    (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) &&
    staticMemberName(callee) === 'json' &&
    isRequestReference(callee.expression, checker, depth)
  );
}

function hasRequestArrayLikeLength(input: Expression, checker: CheckerAdapter, depth: number): boolean {
  const literal = unwrapExpression(input);
  if (!ts.isObjectLiteralExpression(literal)) return false;
  // An unknown key, spread, or supplied prototype can install an iterator and bypass the length.
  if (
    !literal.properties.every((property) => {
      const name = staticPropertyName(property.name);
      return name !== undefined && name !== '__proto__';
    })
  )
    return false;
  const property = effectiveProperty(literal, 'length');
  if (!property || property === 'unknown') return false;
  const length = ts.isPropertyAssignment(property)
    ? property.initializer
    : ts.isShorthandPropertyAssignment(property)
      ? property.name
      : undefined;
  return (
    length !== undefined &&
    isRequestReference(length, checker, depth, true) &&
    (checker.getTypeAtLocation(length).flags & ts.TypeFlags.NumberLike) !== 0
  );
}

function flatMapExpandsRequestCollection(
  call: CallExpression,
  checker: CheckerAdapter,
  depth: number,
  trustTupleBound: boolean,
): boolean {
  const callback = unwrapExpression(call.arguments[0]);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return false;
  const isUnboundedArray = (result: Expression): boolean =>
    isUnboundedCollection(result, checker, depth, trustTupleBound) &&
    checker.isArrayType(checker.getTypeAtLocation(result));
  return ts.isBlock(callback.body)
    ? containsMatchingNode(
        callback.body,
        (node) => ts.isReturnStatement(node) && node.expression !== undefined && isUnboundedArray(node.expression),
      )
    : isUnboundedArray(callback.body);
}

// The array literal a synchronous callback always returns, when its body is nothing else.
function flatMapLiteralResult(call: CallExpression): ArrayLiteralExpression | undefined {
  const argument = call.arguments[0];
  const callback = argument && syncCallback(argument);
  if (!callback?.body) return;
  let result: Expression | undefined = undefined;
  if (ts.isBlock(callback.body)) {
    const [statement] = callback.body.statements;
    if (callback.body.statements.length === 1 && ts.isReturnStatement(statement)) result = statement.expression;
  } else {
    result = callback.body;
  }
  const value = unwrapExpression(result);
  return value !== undefined && ts.isArrayLiteralExpression(value) ? value : undefined;
}

// A short literal without spreads adds a fixed number of items per input, whatever they hold.
function flatMapReturnsSmallLiteral(call: CallExpression): boolean {
  const elements = flatMapLiteralResult(call)?.elements;
  return elements !== undefined && elements.length <= smallLiteralLimit && !elements.some(ts.isSpreadElement);
}

const SCALAR_TYPE_FLAGS =
  ts.TypeFlags.StringLike |
  ts.TypeFlags.NumberLike |
  ts.TypeFlags.BigIntLike |
  ts.TypeFlags.BooleanLike |
  ts.TypeFlags.ESSymbolLike |
  ts.TypeFlags.Undefined |
  ts.TypeFlags.Null;

// An allowlist: `any`, `unknown`, type parameters and object types can all stand for an array.
function isNeverFlattened(type: TypeAdapter, checker: CheckerAdapter): boolean {
  if (type.isUnion()) return (type.types ?? []).every((member) => isNeverFlattened(member, checker));
  if ((type.flags & SCALAR_TYPE_FLAGS) !== 0) return true;
  // PromiseLike is structural, so an array with a `then` method satisfies it and is still flattened.
  return type.getSymbol()?.name === 'Promise' && hasPromiseType(type, checker);
}

// flatMap flattens arrays only, so a scalar or a Promise adds exactly one item per input.
function flatMapReturnsNonArrays(call: CallExpression, checker: CheckerAdapter): boolean {
  const [callback] = call.arguments;
  if (!callback) return false;
  const signatures = checker.getTypeAtLocation(callback).getCallSignatures();
  return (
    signatures.length > 0 &&
    signatures.every((signature) => isNeverFlattened(checker.getReturnTypeOfSignature(signature), checker))
  );
}

function directlyUsesCollection(statement: Node, identifier: Identifier, checker: CheckerAdapter): boolean {
  let expression: Expression | undefined;
  if (ts.isExpressionStatement(statement) || ts.isReturnStatement(statement)) expression = statement.expression;
  if (ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1)
    expression = statement.declarationList.declarations[0].initializer;

  let root = unwrapExpression(expression);
  if (root && ts.isAwaitExpression(root)) root = unwrapExpression(root.expression);
  if (!root || !ts.isCallExpression(root) || root.arguments.length !== 1) return false;
  if (!isGlobalMethodCall(root, 'Promise', 'all', checker)) return false;

  const mapping = promiseAllInput(root.arguments[0]);
  if (mapping === identifier) return true;
  if (!ts.isCallExpression(mapping) || mapping.arguments.length !== 1) return false;
  const callee = unwrapExpression(mapping.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  if (staticMemberName(callee) !== 'map' || unwrapExpression(callee.expression) !== identifier) return false;
  // Evaluating a callback factory or a second argument could grow the array before map reads its length.
  const callback = unwrapExpression(mapping.arguments[0]);
  return ts.isIdentifier(callback) || ts.isArrowFunction(callback) || ts.isFunctionExpression(callback);
}

function precedingCollectionStatement(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  const statement = ts.findAncestor(identifier, (node) => node.parent && ts.isBlock(node.parent));
  if (!statement || !ts.isBlock(statement.parent) || !directlyUsesCollection(statement, identifier, checker)) return;
  const statements = statement.parent.statements;
  return statements.find((candidate, index) => statements[index + 1] === statement);
}

function isFreshLiteralAlias(identifier: Identifier, checker: CheckerAdapter): boolean {
  const previous = precedingCollectionStatement(identifier, checker);
  if (!previous || !ts.isVariableStatement(previous) || previous.declarationList.declarations.length !== 1)
    return false;
  const [declaration] = previous.declarationList.declarations;
  if (valueSymbol(identifier, checker)?.declarations?.[0] !== declaration) return false;
  const source = constSource(identifier, checker);
  return (
    source !== undefined &&
    ts.isArrayLiteralExpression(source) &&
    source.elements.every((element) => !ts.isSpreadElement(element))
  );
}

function directlyTruncatedBeforeUse(identifier: Identifier, checker: CheckerAdapter): boolean {
  const previous = precedingCollectionStatement(identifier, checker);
  if (!previous || !ts.isExpressionStatement(previous)) return false;
  const call = unwrapExpression(previous.expression);
  if (!ts.isCallExpression(call) || call.arguments.length !== 1) return false;
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  if (staticMemberName(callee) !== 'splice') return false;
  const receiver = unwrapExpression(callee.expression);
  const symbol = valueSymbol(identifier, checker);
  if (!symbol || !ts.isIdentifier(receiver) || valueSymbol(receiver, checker) !== symbol) return false;
  const start = literalSliceIndex(call.arguments[0]);
  // Array.splice(start) retains at most start elements for a nonnegative start.
  return start !== undefined && start >= 0 && standardInterface(call, checker) === 'Array';
}

function isDeclaredReadonlyTupleMember(
  owner: Expression,
  member: string | undefined,
  checker: CheckerAdapter,
): boolean {
  let receiver = owner;
  while (
    ts.isParenthesizedExpression(receiver) ||
    ts.isPropertyAccessExpression(receiver) ||
    ts.isElementAccessExpression(receiver)
  ) {
    receiver = receiver.expression;
  }
  // Trust the declared property of a direct parameter, not a tuple asserted on an input or receiver.
  if (!ts.isIdentifier(receiver)) return false;
  const root = valueSymbol(receiver, checker)?.declarations?.[0];
  if (!root || !ts.isParameter(root) || member === undefined) return false;
  const receiverType = checker.getTypeAtLocation(owner);
  if (receiverType.isUnion()) return false;
  const declarations = receiverType.getProperty(member)?.declarations;
  return declarations?.length === 1 && hasSmallReadonlyTuple(declaredTypeNode(declarations[0]));
}

// A tuple property read directly, or through `const` aliases and object destructuring.
function hasDeclaredReadonlyTupleBound(expression: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = unwrapExpression(expression);
  if (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))
    return isDeclaredReadonlyTupleMember(value.expression, staticMemberName(value), checker);
  if (!ts.isIdentifier(value) || depth >= MAX_SOURCE_DEPTH) return false;
  const source = constSource(value, checker);
  if (!source) return false;
  const declaration = valueSymbol(value, checker)?.declarations?.[0];
  if (!declaration || !ts.isBindingElement(declaration))
    return hasDeclaredReadonlyTupleBound(source, checker, depth + 1);
  // A destructuring default can supply a value the tuple type says nothing about.
  if (declaration.initializer) return false;
  const member = declaration.propertyName ? staticPropertyName(declaration.propertyName) : value.text;
  return isDeclaredReadonlyTupleMember(source, member, checker);
}

// A tuple's length says nothing about what is read out of it or flattened from it, so those paths
// stop trusting tuple bounds.
function isUnboundedCollection(
  expression: Expression,
  checker: CheckerAdapter,
  depth = 0,
  trustTupleBound = true,
): boolean {
  const value = unwrapExpression(expression);
  if (trustTupleBound && hasDeclaredReadonlyTupleBound(value, checker)) return false;
  if (ts.isIdentifier(value)) {
    const source = constSource(value, checker);
    if (!source) return /^(?:req|request)$/.test(value.text);
    const declaration = valueSymbol(value, checker)?.declarations?.[0];
    const isDestructured = declaration !== undefined && ts.isBindingElement(declaration);
    return (
      depth < MAX_SOURCE_DEPTH &&
      !directlyTruncatedBeforeUse(value, checker) &&
      isUnboundedCollection(source, checker, depth + 1, trustTupleBound && !isDestructured)
    );
  }
  if (ts.isArrayLiteralExpression(value))
    return value.elements.some(
      (element) =>
        ts.isSpreadElement(element) && isUnboundedCollection(element.expression, checker, depth, trustTupleBound),
    );
  if (ts.isAwaitExpression(value)) return isUnboundedCollection(value.expression, checker, depth, trustTupleBound);
  if (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))
    return isUnboundedCollection(value.expression, checker, depth, false);
  return ts.isCallExpression(value) && isUnboundedCollectionCall(value, checker, depth, trustTupleBound);
}

function isUnboundedCollectionCall(
  value: CallExpression,
  checker: CheckerAdapter,
  depth: number,
  trustTupleBound: boolean,
): boolean {
  const callee = unwrapExpression(value.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const method = staticMemberName(callee);
  if (method === undefined) return false;
  if (method === 'from' && isUnshadowedGlobal(unwrapExpression(callee.expression), 'Array', checker)) {
    const [input] = value.arguments;
    return (
      input !== undefined &&
      (isUnboundedCollection(input, checker, depth, trustTupleBound) ||
        hasRequestArrayLikeLength(input, checker, depth))
    );
  }
  if (
    (method === 'keys' || method === 'values' || method === 'entries') &&
    isUnshadowedGlobal(unwrapExpression(callee.expression), 'Object', checker)
  ) {
    const [input] = value.arguments;
    return input !== undefined && isRequestReference(input, checker, depth, true);
  }
  if (COLLECTION_SOURCES.has(method)) {
    const owner = method === 'find' ? standardInterface(value, checker) : undefined;
    if (owner !== 'Array' && owner !== 'ReadonlyArray') return true;
    // A request batch can itself be unbounded. The size of an outer transformed list says nothing
    // about the size of each element it produces.
    const selectedType = checker.getNonNullableType(checker.getTypeAtLocation(value));
    return checker.isArrayType(selectedType) && isRequestReference(callee.expression, checker, depth, true);
  }
  if (method === 'json') return isRequestJsonCall(value, checker, depth);
  if (method === 'split') {
    const [separator, limit] = value.arguments;
    if (!separator || ts.isSpreadElement(separator)) return false;
    return (
      !isUndefinedSeparator(separator, checker) &&
      (!limit || isUnshadowedGlobal(unwrapExpression(limit), 'undefined', checker)) &&
      isUnboundedCollection(callee.expression, checker, depth, trustTupleBound)
    );
  }
  // Empty output does not undo work already started by an upstream eager transform.
  if (
    method === 'flatMap' &&
    flatMapLiteralResult(value)?.elements.length === 0 &&
    isRequestReference(callee.expression, checker, depth, true)
  )
    return false;
  // With fixed output per input, flatMap keeps its receiver's bound. Not on paths that already
  // stopped trusting tuples, such as a later flatMap that expands what these literals hold.
  if (
    method === 'flatMap' &&
    trustTupleBound &&
    (flatMapReturnsSmallLiteral(value) || flatMapReturnsNonArrays(value, checker))
  )
    return isUnboundedCollection(callee.expression, checker, depth, trustTupleBound);
  // A transform's receiver determines its input size. Callback captures and other arguments do not.
  // Any other flatMap is the exception: a fixed number of callbacks can each return any number of items.
  if (
    (COLLECTION_TRANSFORMS.has(method) || (method === 'slice' && sliceCanPreserveUnboundedSize(value, checker))) &&
    isUnboundedCollection(callee.expression, checker, depth, trustTupleBound && method !== 'flatMap')
  )
    return true;
  return method === 'flatMap' && flatMapExpandsRequestCollection(value, checker, depth, trustTupleBound);
}

function promiseAllInput(expression: Expression): Expression {
  const value = unwrapExpression(expression);
  if (!ts.isSpreadElement(value)) return value;
  const spread = unwrapExpression(value.expression);
  if (!ts.isArrayLiteralExpression(spread) || spread.elements.length !== 1) return value;
  const [element] = spread.elements;
  return ts.isOmittedExpression(element) || ts.isSpreadElement(element) ? value : unwrapExpression(element);
}

export {
  COLLECTION_TRANSFORMS,
  SCALAR_TYPE_FLAGS,
  directlyTruncatedBeforeUse,
  hasDeclaredReadonlyTupleBound,
  isFreshLiteralAlias,
  isUnboundedCollection,
  promiseAllInput,
};
