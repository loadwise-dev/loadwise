import { ts } from '../engine/compiler.js';
import { constInitializer, outermostExpression as outsideWrappers } from '../../shared/analysis/ast-semantics.js';
import { isStandardArrayCall, standardInterface } from '../collections/repeated.js';
import type {
  AwaitExpression,
  CallExpression,
  ElementAccessExpression,
  Expression,
  MemberName,
  PropertyAccessExpression,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { MethodCall } from '../types/method-call.js';
const promiseConsumers = new Set(['all', 'allSettled', 'any', 'race']);

/**
 * The `receiver.method` name of a chained call that filters or sorts a query result, the field it
 * tests, and for a sort the direction the comparator implies.
 */
interface ClientSideQuery {
  method: MemberName;
  field: string;
  value?: string | number | boolean;
  direction?: 'ASC' | 'DESC';
}

/**
 * A callback `(a, b) => expression` with only plain identifier parameters, and the expression it
 * returns.
 */
interface CallbackResult {
  parameters: string[];
  result: Expression;
}

function isDiscardedValue(value: Expression): boolean {
  let expression = outsideWrappers(value);
  while (
    ts.isBinaryExpression(expression.parent) &&
    expression.parent.operatorToken.kind === ts.SyntaxKind.CommaToken
  ) {
    if (expression.parent.left === expression) return true;
    expression = outsideWrappers(expression.parent);
  }
  return ts.isExpressionStatement(expression.parent) || ts.isVoidExpression(expression.parent);
}

function awaitedResult(call: Expression): AwaitExpression | undefined {
  const expression = outsideWrappers(call);
  const awaited = expression.parent;
  if (ts.isAwaitExpression(awaited) && awaited.expression === expression) return awaited;
}

function firstElementRead(receiver: Expression): ElementAccessExpression | undefined {
  const expression = outsideWrappers(receiver);
  const access = expression.parent;
  if (
    !ts.isElementAccessExpression(access) ||
    access.expression !== expression ||
    !ts.isNumericLiteral(access.argumentExpression) ||
    access.argumentExpression.text !== '0'
  )
    return;

  // A write can target either the array slot or a field on the selected row.
  let use = outsideWrappers(access);
  while (
    (ts.isPropertyAccessExpression(use.parent) || ts.isElementAccessExpression(use.parent)) &&
    use.parent.expression === use
  ) {
    use = outsideWrappers(use.parent);
  }
  if (!ts.isAssignmentTarget(use) && !ts.isDeleteExpression(use.parent) && !isDiscardedValue(use)) return access;
}

function standardPromiseConsumer(argument: Expression, checker: CheckerAdapter, single: boolean) {
  const consumer = argument.parent;
  if (
    !ts.isCallExpression(consumer) ||
    consumer.arguments[0] !== argument ||
    !ts.isPropertyAccessExpression(consumer.expression)
  )
    return false;
  const name = consumer.expression.name.text;
  return (
    (single ? name === 'resolve' : promiseConsumers.has(name)) &&
    standardInterface(consumer, checker) === 'PromiseConstructor'
  );
}

function consumesLazyQuery(call: Expression, checker: CheckerAdapter): boolean {
  const expression = outsideWrappers(call);
  if (ts.isAwaitExpression(expression.parent)) return true;
  if (ts.isArrayLiteralExpression(expression.parent))
    return standardPromiseConsumer(outsideWrappers(expression.parent), checker, false);
  if (ts.isCallExpression(expression.parent)) return standardPromiseConsumer(expression, checker, true);
  const callback =
    ts.isArrowFunction(expression.parent) && expression.parent.body === expression
      ? expression.parent
      : ts.isReturnStatement(expression.parent) && ts.findAncestor(expression.parent, ts.isFunctionLike);
  if (!callback || ('asteriskToken' in callback && callback.asteriskToken)) return false;
  if ('modifiers' in callback && callback.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword))
    return true;
  // Only a function expression can be passed on as an argument.
  if (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) return false;
  const argument = outsideWrappers(callback);
  const map = argument.parent;
  if (
    !ts.isCallExpression(map) ||
    map.arguments[0] !== argument ||
    !ts.isPropertyAccessExpression(map.expression) ||
    map.expression.name.text !== 'map'
  )
    return false;
  const items = outsideWrappers(map);
  // Building an array of thenables does not execute them. Native Promise combinators consume it.
  return standardPromiseConsumer(items, checker, false) && isStandardArrayCall(map, checker);
}

function isMethodCall(call: CallExpression, property: PropertyAccessExpression): call is MethodCall {
  return call.expression === property;
}

function chainedMethod(receiver: Expression): MethodCall | undefined {
  const expression = outsideWrappers(receiver);
  const property = expression.parent;
  if (!ts.isPropertyAccessExpression(property) || property.expression !== expression) return;
  const call = property.parent;
  if (ts.isCallExpression(call) && isMethodCall(call, property)) return call;
}

function callbackResult(call: CallExpression, arity: number): CallbackResult | undefined {
  if (call.arguments.length !== 1) return;
  const callback = call.arguments[0];
  if (
    (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) ||
    callback.asteriskToken ||
    callback.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword) ||
    callback.parameters.length !== arity ||
    !callback.parameters.every(
      (parameter) => ts.isIdentifier(parameter.name) && !parameter.initializer && !parameter.dotDotDotToken,
    )
  )
    return;
  let result: Expression | undefined;
  if (ts.isBlock(callback.body)) {
    const [onlyStatement] = callback.body.statements;
    if (callback.body.statements.length !== 1 || !ts.isReturnStatement(onlyStatement)) return;
    result = onlyStatement.expression;
  } else result = callback.body;
  if (result)
    return {
      parameters: callback.parameters.flatMap((parameter) =>
        ts.isIdentifier(parameter.name) ? [parameter.name.text] : [],
      ),
      result: ts.skipOuterExpressions(result),
    };
}

function fieldOn(expression: Expression, parameter: string): string | undefined {
  if (
    ts.isPropertyAccessExpression(expression) &&
    ts.isIdentifier(expression.expression) &&
    expression.expression.text === parameter
  )
    return expression.name.text;
}

// Subtraction coerces its operands, so database ordering matches JavaScript only for numeric fields.
function numericSortOperand(operand: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(operand);
  const members = type.isUnion() ? (type.types ?? [type]) : [type];
  return members.length > 0 && members.every((member) => Boolean(member.flags & ts.TypeFlags.NumberLike));
}

function scalarLiteralValue(expression: Expression): string | number | boolean | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isStringLiteral(value)) return value.text;
  if (value.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (value.kind === ts.SyntaxKind.FalseKeyword) return false;
  let negative = false;
  let numeric = value;
  if (ts.isPrefixUnaryExpression(numeric) && numeric.operator === ts.SyntaxKind.MinusToken) {
    negative = true;
    numeric = ts.skipOuterExpressions(numeric.operand);
  }
  if (ts.isNumericLiteral(numeric) && Number.isFinite(Number(numeric.text))) {
    const parsed = Number(numeric.text);
    return negative ? -parsed : parsed;
  }
}

function equalityFilter(call: CallExpression): { field: string; value: string | number | boolean } | undefined {
  const callback = callbackResult(call, 1);
  if (
    !callback ||
    !ts.isBinaryExpression(callback.result) ||
    callback.result.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken
  )
    return;
  const { left, right } = callback.result;
  const rightValue = scalarLiteralValue(right);
  if (rightValue !== undefined) {
    const field = fieldOn(left, callback.parameters[0]);
    return field ? { field, value: rightValue } : undefined;
  }
  const leftValue = scalarLiteralValue(left);
  if (leftValue !== undefined) {
    const field = fieldOn(right, callback.parameters[0]);
    return field ? { field, value: leftValue } : undefined;
  }
}

function isPositiveIntegerLiteral(node: Expression): boolean {
  return ts.isNumericLiteral(node) && Number.isSafeInteger(Number(node.text)) && Number(node.text) > 0;
}

function positiveLimit(bound: Expression, checker?: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(bound);
  if (isPositiveIntegerLiteral(value)) return true;
  if (!checker) return false;
  if (ts.isIdentifier(value)) {
    const initialized = constInitializer(value, checker);
    if (initialized && isPositiveIntegerLiteral(initialized)) return true;
  }
  const type = checker.getTypeAtLocation(value);
  const members = type.isUnion() ? (type.types ?? [type]) : [type];
  return (
    members.length > 0 &&
    members.every(
      (member) =>
        member.isNumberLiteral() &&
        typeof member.value === 'number' &&
        Number.isSafeInteger(member.value) &&
        member.value > 0,
    )
  );
}

interface SortedField {
  field: string;
  direction: 'ASC' | 'DESC';
}

// `(a, b) => a.x - b.x` sorts ascending and `(a, b) => b.x - a.x` sorts descending.
function topKSort(call: CallExpression, checker?: CheckerAdapter): SortedField | undefined {
  const slice = chainedMethod(call);
  if (
    !firstElementRead(call) &&
    !(
      slice?.expression.name.text === 'slice' &&
      !isDiscardedValue(slice) &&
      slice.arguments.length === 2 &&
      ts.isNumericLiteral(slice.arguments[0]) &&
      slice.arguments[0].text === '0' &&
      positiveLimit(slice.arguments[1], checker)
    )
  )
    return;
  const callback = callbackResult(call, 2);
  if (
    !callback ||
    !ts.isBinaryExpression(callback.result) ||
    callback.result.operatorToken.kind !== ts.SyntaxKind.MinusToken
  )
    return;
  const { left, right } = callback.result;
  // Subtraction coerces, so a comparator over unverified operands does not prove the database can
  // order the same way: a text field would sort lexically in SQL and numerically in JavaScript.
  if (!checker || !numericSortOperand(left, checker) || !numericSortOperand(right, checker)) return;
  const [first, second] = callback.parameters;
  const ascending = fieldOn(left, first);
  if (ascending && fieldOn(right, second) === ascending) return { field: ascending, direction: 'ASC' };
  const descending = fieldOn(left, second);
  if (descending && fieldOn(right, first) === descending) return { field: descending, direction: 'DESC' };
}

function clientSideQuery(receiver: Expression, checker?: CheckerAdapter): ClientSideQuery | undefined {
  const call = chainedMethod(receiver);
  if (!call || isDiscardedValue(call)) return;
  const method = call.expression.name;
  if (method.text === 'filter') {
    const equality = equalityFilter(call);
    if (equality) return { method, field: equality.field, value: equality.value };
    return;
  }
  if (method.text === 'sort') {
    const sorted = topKSort(call, checker);
    if (sorted) return { method, field: sorted.field, direction: sorted.direction };
  }
}

export {
  awaitedResult,
  chainedMethod,
  clientSideQuery,
  consumesLazyQuery,
  firstElementRead,
  isDiscardedValue,
  numericSortOperand,
  outsideWrappers,
};
