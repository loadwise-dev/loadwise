import { ts } from '../engine/compiler.js';
import {
  isImmutableVariable,
  outermostExpression as outsideWrappers,
  symbolOf,
} from '../../shared/analysis/ast-semantics.js';
import { isStandardArrayCall, standardInterface } from '../collections/repeated.js';
import type {
  AwaitExpression,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Identifier,
  MemberName,
  Node,
  PropertyAccessExpression,
  SourceFile,
  Statement,
} from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';
import type { MethodCall } from '../types/method-call.js';
const promiseConsumers = new Set(['all', 'allSettled', 'any', 'race']);
const canonicalArrayIndex = /^(?:0|[1-9]\d*)$/;

/**
 * The `receiver.method` name of a chained call that filters or sorts a query result, and the field
 * it tests.
 */
interface ClientSideQuery {
  method: MemberName;
  field: string;
  fieldNode?: Expression;
  value?: string | number | boolean;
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

function literalComparisonValue(expression: Expression | undefined): string | number | boolean | undefined {
  if (!expression) return;
  const value = ts.skipOuterExpressions(expression);
  if (ts.isStringLiteral(value)) return value.text;
  if (value.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (value.kind === ts.SyntaxKind.FalseKeyword) return false;
  const negative = ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.MinusToken;
  const numeric = negative ? value.operand : value;
  if (ts.isNumericLiteral(numeric) && Number.isFinite(Number(numeric.text)))
    return negative ? -Number(numeric.text) : Number(numeric.text);
}

function equalityFilter(call: CallExpression): Pick<ClientSideQuery, 'field' | 'fieldNode' | 'value'> | undefined {
  const callback = callbackResult(call, 1);
  if (
    !callback ||
    !ts.isBinaryExpression(callback.result) ||
    callback.result.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken
  )
    return;
  const { left, right } = callback.result;
  for (const [property, operand] of [
    [left, right],
    [right, left],
  ]) {
    const field = fieldOn(property, callback.parameters[0]);
    const value = literalComparisonValue(operand);
    if (field && value !== undefined) return { field, fieldNode: property, value };
  }
}

function positiveSafeInteger(value: unknown): boolean {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0;
}

function hasUseStrictDirective(statements: readonly Statement[]): boolean {
  for (const statement of statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isStringLiteral(statement.expression)) return false;
    if (statement.expression.text === 'use strict') return true;
  }
  return false;
}

// Strict-mode functions leave `arguments` unmapped, so writes to `arguments[i]` cannot mutate parameters.
function isStrictScope(scope: Node): boolean {
  const sourceFile = scope.getSourceFile();
  if (ts.isExternalModule(sourceFile) || /\.m[jt]s$/i.test(sourceFile.fileName)) return true;
  if (hasUseStrictDirective(sourceFile.statements)) return true;
  let current: Node | undefined = scope;
  while (current) {
    if (ts.isClassLike(current)) return true;
    if (
      ts.isFunctionLike(current) &&
      'body' in current &&
      current.body &&
      ts.isBlock(current.body) &&
      hasUseStrictDirective(current.body.statements)
    ) {
      return true;
    }
    current = current.parent;
  }
  return false;
}

function mappedParameterIndex(binding: Node, scope: Node): number | undefined {
  if (!ts.isParameter(binding) || !ts.isFunctionLike(scope) || ts.isArrowFunction(scope)) return;
  if (isStrictScope(scope)) return;
  const simple = scope.parameters.every(
    (parameter) => ts.isIdentifier(parameter.name) && !parameter.initializer && !parameter.dotDotDotToken,
  );
  if (!simple) return;
  // A `this` parameter is erased from the emitted function, so it takes no runtime argument slot.
  let index = 0;
  for (const parameter of scope.parameters) {
    if (parameter === binding) return index;
    if (!(ts.isIdentifier(parameter.name) && parameter.name.text === 'this')) index += 1;
  }
}

// The function's own `arguments` object, rather than a shadowing binding or a member name.
function isOwnArguments(target: Node, sourceFile: SourceFile, checker: CheckerAdapter): target is Identifier {
  return (
    ts.isIdentifier(target) &&
    target.text === 'arguments' &&
    !(ts.isPropertyAccessExpression(target.parent) && target.parent.name === target) &&
    !symbolOf(target, checker)?.declarations?.some((decl) => decl.getSourceFile() === sourceFile)
  );
}

function isMappedArgumentsWrite(
  node: Node,
  paramIndex: number,
  sourceFile: SourceFile,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isElementAccessExpression(node)) return false;
  if (!isOwnArguments(ts.skipOuterExpressions(node.expression), sourceFile, checker)) return false;
  if (!ts.isAssignmentTarget(outsideWrappers(node))) return false;
  const index = node.argumentExpression && ts.skipOuterExpressions(node.argumentExpression);
  if (index && ts.isNumericLiteral(index)) return Number(index.text) === paramIndex;
  if (index && ts.isStringLiteralLike(index)) {
    return canonicalArrayIndex.test(index.text) && Number(index.text) === paramIndex;
  }
  return true;
}

function isDirectEval(node: Node, sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(node)) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  return (
    ts.isIdentifier(callee) &&
    callee.text === 'eval' &&
    !symbolOf(callee, checker)?.declarations?.some((decl) => decl.getSourceFile() === sourceFile)
  );
}

// An `arguments` object used anywhere else can be aliased and written after the limit check, which
// the direct index scan above cannot see.
function escapesArguments(node: Node, sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  if (!isOwnArguments(node, sourceFile, checker)) return false;
  const use = outsideWrappers(node);
  const parent = use.parent;
  return !(
    (ts.isElementAccessExpression(parent) && parent.expression === use) ||
    (ts.isPropertyAccessExpression(parent) && parent.expression === use && parent.name.text === 'length')
  );
}

function hasAssignment(
  scope: Node,
  symbol: SymbolAdapter,
  name: string,
  checker: CheckerAdapter,
  paramIndex?: number,
): boolean {
  let assigned = false;
  const sourceFile = scope.getSourceFile();
  function visit(node: Node, inOwnArgumentsScope: boolean): void {
    if (assigned) return;
    if (isDirectEval(node, sourceFile, checker)) {
      assigned = true;
      return;
    }
    if (
      ts.isIdentifier(node) &&
      node.text === name &&
      symbolOf(node, checker) === symbol &&
      ts.isAssignmentTarget(outsideWrappers(node))
    ) {
      assigned = true;
      return;
    }
    if (
      inOwnArgumentsScope &&
      paramIndex !== undefined &&
      (isMappedArgumentsWrite(node, paramIndex, sourceFile, checker) || escapesArguments(node, sourceFile, checker))
    ) {
      assigned = true;
      return;
    }
    const childArgumentsScope = inOwnArgumentsScope && (!ts.isFunctionLike(node) || ts.isArrowFunction(node));
    ts.forEachChild(node, (child) => visit(child, childArgumentsScope));
  }
  ts.forEachChild(scope, (child) => visit(child, true));
  return assigned;
}

// A narrowed mutable binding can be changed by a closure while an async query awaits.
function isImmutableBinding(identifier: Identifier, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(identifier);
  const declarations = symbol?.declarations;
  if (!symbol || !declarations || declarations.length !== 1) return false;
  let binding: Node = declarations[0];
  while (
    ts.isBindingElement(binding) &&
    (ts.isObjectBindingPattern(binding.parent) || ts.isArrayBindingPattern(binding.parent))
  ) {
    binding = binding.parent.parent;
  }
  if (ts.isVariableDeclaration(binding) && isImmutableVariable(binding)) return true;
  if (
    (!ts.isVariableDeclaration(binding) && !ts.isParameter(binding)) ||
    binding.getSourceFile() !== identifier.getSourceFile()
  )
    return false;
  const flags = ts.getCombinedModifierFlags(binding);
  const sourceFile = binding.getSourceFile();
  // A module keeps its top-level bindings file-local, so scanning its file covers every write. A
  // script shares its globals with the other scripts in the program, and those writes are not here.
  const fileLocal = ts.isExternalModule(sourceFile) && !(flags & (ts.ModifierFlags.Export | ts.ModifierFlags.Ambient));
  const scope = ts.findAncestor(binding, ts.isFunctionLike) ?? (fileLocal ? sourceFile : undefined);
  return Boolean(
    scope && !hasAssignment(scope, symbol, identifier.text, checker, mappedParameterIndex(binding, scope)),
  );
}

function knownTopKLimit(expression: Expression, checker: CheckerAdapter | undefined): boolean {
  let target = expression;
  while (ts.isParenthesizedExpression(target)) target = target.expression;
  if (ts.isNumericLiteral(target)) return positiveSafeInteger(Number(target.text));
  if (!checker || !ts.isIdentifier(target) || !isImmutableBinding(target, checker)) return false;
  const type = checker.getTypeAtLocation(target);
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.length > 0 && members.every((member) => member.isNumberLiteral() && positiveSafeInteger(member.value));
}

function topKSort(call: CallExpression, checker: CheckerAdapter | undefined): string | undefined {
  const slice = chainedMethod(call);
  if (
    !firstElementRead(call) &&
    !(
      slice?.expression.name.text === 'slice' &&
      !isDiscardedValue(slice) &&
      slice.arguments.length === 2 &&
      ts.isNumericLiteral(slice.arguments[0]) &&
      slice.arguments[0].text === '0' &&
      knownTopKLimit(slice.arguments[1], checker)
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
  for (const [first, second] of [callback.parameters, [...callback.parameters].reverse()]) {
    const field = fieldOn(left, first);
    if (field && fieldOn(right, second) === field) return field;
  }
}

function clientSideQuery(receiver: Expression, checker?: CheckerAdapter): ClientSideQuery | undefined {
  const call = chainedMethod(receiver);
  if (!call || isDiscardedValue(call)) return;
  const method = call.expression.name;
  if (method.text === 'filter') {
    const predicate = equalityFilter(call);
    return predicate && { method, ...predicate };
  }
  const field = method.text === 'sort' && topKSort(call, checker);
  if (field) return { method, field };
}

export {
  awaitedResult,
  chainedMethod,
  clientSideQuery,
  consumesLazyQuery,
  firstElementRead,
  isDiscardedValue,
  literalComparisonValue,
  outsideWrappers,
};
