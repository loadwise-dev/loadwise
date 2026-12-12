// graphql-batching-unbounded for Mercurius: `app.register(mercurius, { allowBatchedQueries: true })`
// with no query depth, depth or cost validation rule, or persisted-query allowlist.
import { ts } from '../performance/engine/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  identifiersByName,
  isUnshadowedGlobal,
  literalKey,
  outermostExpression,
  resolveImportedBinding,
  resolveRequiredModule,
  singleUseConstValue,
  staticFalsy,
  staticNullish,
  staticPropertyName,
  staticTruthy,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import type {
  ArrayLiteralExpression,
  BinaryExpression,
  CallExpression,
  Expression,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../shared/types.js';

const RULE_ID = 'graphql-batching-unbounded';
const MERCURIUS = 'mercurius';
const MAX_RESOLUTION_DEPTH = 8;
const UNKNOWN_LITERAL = Symbol('unknown literal');
type LiteralValue = string | number | bigint | boolean | null | undefined | typeof UNKNOWN_LITERAL;
const MESSAGE =
  'Mercurius accepts batched queries without a `queryDepth`, a depth or cost validation rule, or a persisted-query allowlist, so one request can carry any number of expensive queries.';

function prototypeExpression(options: ObjectLiteralExpression): Expression | undefined {
  for (const property of options.properties.toReversed()) {
    if (
      ts.isPropertyAssignment(property) &&
      !ts.isComputedPropertyName(property.name) &&
      staticPropertyName(property.name) === '__proto__'
    ) {
      return property.initializer;
    }
  }
}

function propertyValue(
  options: ObjectLiteralExpression,
  name: string,
  checker: CheckerAdapter,
  depth = 0,
): Expression | 'unknown' | undefined {
  const property = effectiveProperty(options, name, {
    guardSpreadGetters: true,
    resolveSpread: (expression) => singleUseConstValue(expression, checker),
  });
  if (property === 'unknown') return 'unknown';
  if (property !== undefined) {
    if (ts.isSetAccessorDeclaration(property)) return undefined;
    if (ts.isPropertyAssignment(property)) return unwrapExpression(property.initializer);
    return ts.isShorthandPropertyAssignment(property) ? property.name : 'unknown';
  }
  const protoExpression = prototypeExpression(options);
  if (!protoExpression) return undefined;
  if (literalValue(protoExpression, checker) !== UNKNOWN_LITERAL) return undefined;
  const proto = depth < MAX_RESOLUTION_DEPTH ? singleUseConstValue(protoExpression, checker) : undefined;
  if (!proto || !ts.isObjectLiteralExpression(proto)) return 'unknown';
  return propertyValue(proto, name, checker, depth + 1);
}

function resolveConstExpression(expression: Expression, checker: CheckerAdapter): Expression {
  let value = unwrapExpression(expression);
  for (let depth = 0; depth < MAX_RESOLUTION_DEPTH && ts.isIdentifier(value); depth++) {
    const initializer = constInitializer(value, checker);
    if (!initializer) break;
    value = initializer;
  }
  return value;
}

const NUMBER_PROPERTIES: Record<string, number> = {
  POSITIVE_INFINITY: Infinity,
  NEGATIVE_INFINITY: -Infinity,
  NaN: Number.NaN,
};

function specialNumberValue(value: Expression, checker: CheckerAdapter): number | typeof UNKNOWN_LITERAL {
  if (isUnshadowedGlobal(value, 'Infinity', checker)) return Infinity;
  if (isUnshadowedGlobal(value, 'NaN', checker)) return Number.NaN;
  if (
    ts.isPropertyAccessExpression(value) &&
    isUnshadowedGlobal(unwrapExpression(value.expression), 'Number', checker)
  ) {
    return Object.hasOwn(NUMBER_PROPERTIES, value.name.text) ? NUMBER_PROPERTIES[value.name.text] : UNKNOWN_LITERAL;
  }
  return UNKNOWN_LITERAL;
}

function prefixLiteralValue(value: Expression, checker: CheckerAdapter, depth = 0): LiteralValue {
  if (!ts.isPrefixUnaryExpression(value)) return UNKNOWN_LITERAL;
  const numeric = literalValue(value.operand, checker, depth + 1);
  if (value.operator === ts.SyntaxKind.PlusToken && typeof numeric === 'number') return numeric;
  if (value.operator === ts.SyntaxKind.MinusToken && (typeof numeric === 'number' || typeof numeric === 'bigint'))
    return -numeric;
  return UNKNOWN_LITERAL;
}

function literalValue(expression: Expression, checker: CheckerAdapter, depth = 0): LiteralValue {
  if (depth >= MAX_RESOLUTION_DEPTH) return UNKNOWN_LITERAL;
  const value = resolveConstExpression(expression, checker);
  if (ts.isStringLiteralLike(value)) return value.text;
  if (ts.isNumericLiteral(value)) return Number(value.text.replaceAll('_', ''));
  if (ts.isBigIntLiteral(value)) {
    const key = literalKey(value);
    return key === undefined ? UNKNOWN_LITERAL : BigInt(key);
  }
  if (ts.isPrefixUnaryExpression(value)) return prefixLiteralValue(value, checker, depth);
  if (value.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (value.kind === ts.SyntaxKind.FalseKeyword) return false;
  if (value.kind === ts.SyntaxKind.NullKeyword) return null;
  if (ts.isVoidExpression(value) || isUnshadowedGlobal(value, 'undefined', checker)) return undefined;
  return specialNumberValue(value, checker);
}

function orderedLiteral(value: Exclude<LiteralValue, typeof UNKNOWN_LITERAL>): string | number | bigint {
  if (value === undefined) return Number.NaN;
  if (value === null || typeof value === 'boolean') return Number(value);
  return value;
}

function comparisonValue(expression: BinaryExpression, checker: CheckerAdapter): boolean | undefined {
  const operator = expression.operatorToken.kind;
  if (operator < ts.SyntaxKind.LessThanToken || operator > ts.SyntaxKind.ExclamationEqualsEqualsToken) return;
  const left = literalValue(expression.left, checker);
  const right = literalValue(expression.right, checker);
  if (left === UNKNOWN_LITERAL || right === UNKNOWN_LITERAL) return;
  if (operator === ts.SyntaxKind.EqualsEqualsEqualsToken) return left === right;
  if (operator === ts.SyntaxKind.ExclamationEqualsEqualsToken) return left !== right;
  if (operator === ts.SyntaxKind.EqualsEqualsToken || operator === ts.SyntaxKind.ExclamationEqualsToken) {
    // Both operands are proven primitive literals. Apply the coercion of the analyzed operator.
    // oxlint-disable-next-line eqeqeq
    const coercedEqual = left == right;
    return operator === ts.SyntaxKind.EqualsEqualsToken ? coercedEqual : !coercedEqual;
  }
  const orderedLeft = orderedLiteral(left);
  const orderedRight = orderedLiteral(right);
  if (operator === ts.SyntaxKind.LessThanToken) return orderedLeft < orderedRight;
  if (operator === ts.SyntaxKind.LessThanEqualsToken) return orderedLeft <= orderedRight;
  if (operator === ts.SyntaxKind.GreaterThanToken) return orderedLeft > orderedRight;
  if (operator === ts.SyntaxKind.GreaterThanEqualsToken) return orderedLeft >= orderedRight;
}

function logicalValue(expression: BinaryExpression, checker: CheckerAdapter, depth: number): boolean | undefined {
  const operator = expression.operatorToken.kind;
  if (operator !== ts.SyntaxKind.AmpersandAmpersandToken && operator !== ts.SyntaxKind.BarBarToken) return;
  const shortCircuit = operator === ts.SyntaxKind.BarBarToken;
  const left = flagValue(expression.left, checker, depth);
  if (left === shortCircuit) return shortCircuit;
  const right = flagValue(expression.right, checker, depth);
  // An unknown left value only collapses when both possible paths agree.
  return left === undefined && right !== shortCircuit ? undefined : right;
}

function flagValue(expression: Expression, checker: CheckerAdapter, depth = 0): boolean | undefined {
  const current = unwrapExpression(expression);
  if (staticFalsy(current, checker)) return false;
  if (staticTruthy(current, checker)) return true;
  if (depth >= MAX_RESOLUTION_DEPTH) return;
  const nextDepth = depth + 1;
  if (ts.isIdentifier(current)) {
    const initializer = constInitializer(current, checker);
    if (initializer) return flagValue(initializer, checker, nextDepth);
  } else if (ts.isPrefixUnaryExpression(current) && current.operator === ts.SyntaxKind.ExclamationToken) {
    const operand = flagValue(current.operand, checker, nextDepth);
    return operand === undefined ? undefined : !operand;
  } else if (ts.isBinaryExpression(current)) {
    return logicalValue(current, checker, nextDepth) ?? comparisonValue(current, checker);
  } else if (ts.isConditionalExpression(current)) {
    const condition = flagValue(current.condition, checker, nextDepth);
    if (condition !== undefined) return flagValue(condition ? current.whenTrue : current.whenFalse, checker, nextDepth);
    const yes = flagValue(current.whenTrue, checker, nextDepth);
    if (yes === flagValue(current.whenFalse, checker, nextDepth)) return yes;
  }
  const literal = literalValue(current, checker, depth);
  if (literal !== UNKNOWN_LITERAL) return Boolean(literal);
}

function hasNullishValue(expression: Expression, checker: CheckerAdapter): boolean {
  return staticNullish(resolveConstExpression(expression, checker), checker);
}

function localValidationRule(expression: Expression, checker: CheckerAdapter): Node {
  const value = resolveConstExpression(expression, checker);
  if (!ts.isIdentifier(value)) return value;
  const symbol = checker.getSymbolAtLocation(value);
  const declaration = symbol?.valueDeclaration;
  const file = value.getSourceFile();
  if (
    !declaration ||
    !ts.isFunctionDeclaration(declaration) ||
    !declaration.body ||
    declaration.getSourceFile() !== file
  )
    return value;
  const references = identifiersByName(file).get(value.text) ?? [];
  const reassigned = references.some(
    (reference) =>
      checker.getSymbolAtLocation(reference)?.valueDeclaration === declaration &&
      ts.isAssignmentTarget(outermostExpression(reference)),
  );
  return reassigned ? value : declaration;
}

function hasDepthLimit(expression: Expression, checker: CheckerAdapter): boolean {
  const value = literalValue(expression, checker);
  if (value === UNKNOWN_LITERAL) return true;
  return typeof value === 'number' && Number.isFinite(value) && value > 0;
}

// The value of a getter is the callback GraphQL invokes, so follow the callbacks it returns. The
// getter body runs when GraphQL reads the property, so a call it executes can apply the limit and
// therefore stays opaque, just like a call in a validation function body.
function accessorMayLimit(accessor: Node, context: SecurityRuleContext, seen: Set<Node>): boolean {
  function visit(current: Node): boolean | undefined {
    if (current !== accessor && ts.isFunctionLike(current)) return;
    if (
      ts.isReturnStatement(current) &&
      current.expression !== undefined &&
      callbackMayLimit(current.expression, context, seen)
    )
      return true;
    if (ts.isCallExpression(current) || ts.isNewExpression(current)) {
      const callee = localValidationRule(current.expression, context.checker);
      if (!ts.isFunctionLike(callee) || functionMayLimit(callee, context, seen)) return true;
    }
    return ts.forEachChild(current, visit);
  }
  return visit(accessor) === true;
}

// GraphQL invokes only the PascalCase node-kind and Enter/Leave callbacks of the visitor a validation
// rule returns, including a node-kind object, a method, the value of an accessor, or a spread of a
// readable visitor. A computed key read from a local constant or literal is the key GraphQL sees; a
// key this rule cannot resolve may still name an invoked callback, so its callback is read and stays
// opaque when unreadable. A returned callback this rule cannot read may install the limit, so it stays
// opaque, while a local callback is followed. An empty visitor, a message and other data stay inert,
// so their registration is still reported.
function visitorPropertyName(property: ObjectLiteralElementLike, checker: CheckerAdapter): string | undefined {
  if (ts.isSpreadAssignment(property)) return;
  if (!ts.isComputedPropertyName(property.name)) return staticPropertyName(property.name);
  const key = literalValue(property.name.expression, checker);
  return typeof key === 'string' || typeof key === 'number' || typeof key === 'bigint'
    ? String(key)
    : staticPropertyName(property.name);
}

function visitorPropertyMayLimit(
  property: ObjectLiteralElementLike,
  context: SecurityRuleContext,
  seen: Set<Node>,
): boolean {
  if (ts.isSpreadAssignment(property)) {
    const spread = singleUseConstValue(property.expression, context.checker);
    return (
      spread === undefined || !ts.isObjectLiteralExpression(spread) || returnedVisitorMayLimit(spread, context, seen)
    );
  }
  const name = visitorPropertyName(property, context.checker);
  if (name !== undefined && name !== 'enter' && name !== 'leave' && !/^[A-Z]/.test(name)) return false;
  if (ts.isGetAccessorDeclaration(property)) return accessorMayLimit(property, context, seen);
  if (ts.isMethodDeclaration(property)) return functionMayLimit(property, context, seen);
  const callback = ts.isPropertyAssignment(property)
    ? property.initializer
    : ts.isShorthandPropertyAssignment(property)
      ? property.name
      : undefined;
  return callback !== undefined && callbackMayLimit(callback, context, seen);
}

function returnedVisitorMayLimit(expression: Expression, context: SecurityRuleContext, seen: Set<Node>): boolean {
  const value = resolveConstExpression(expression, context.checker);
  if (!ts.isObjectLiteralExpression(value) || seen.has(value)) return false;
  seen.add(value);
  return value.properties.some((property) => visitorPropertyMayLimit(property, context, seen));
}

function callbackMayLimit(expression: Expression, context: SecurityRuleContext, seen: Set<Node>): boolean {
  const value = resolveConstExpression(expression, context.checker);
  if (ts.isFunctionLike(value)) return functionMayLimit(value, context, seen);
  if (ts.isObjectLiteralExpression(value)) return returnedVisitorMayLimit(value, context, seen);
  if (ts.isIdentifier(value)) {
    const rule = localValidationRule(value, context.checker);
    return ts.isFunctionLike(rule) ? functionMayLimit(rule, context, seen) : true;
  }
  return ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value);
}

// A validation function that installs a limit calls a depth, complexity or cost rule, a local helper
// it invokes that does, or returns a visitor callback it cannot read. A term in a comment, a message or
// a bare reference returned where GraphQL expects a visitor proves nothing, so it is not a limit. A call
// this rule cannot resolve stays opaque, since it may install the limit itself. A nested helper the
// function never calls cannot apply a limit, so its body is not inspected.
function functionMayLimit(node: Node, context: SecurityRuleContext, seen = new Set<Node>()): boolean {
  if (seen.has(node)) return false;
  seen.add(node);
  function visit(current: Node): boolean | undefined {
    if (current !== node && ts.isFunctionLike(current)) return;
    if (ts.isReturnStatement(current) && current.expression) {
      if (returnedVisitorMayLimit(current.expression, context, seen)) return true;
    }
    if (ts.isArrowFunction(current) && !ts.isBlock(current.body)) {
      if (returnedVisitorMayLimit(current.body, context, seen)) return true;
    }
    if (ts.isCallExpression(current) || ts.isNewExpression(current)) {
      const callee = localValidationRule(current.expression, context.checker);
      if (!ts.isFunctionLike(callee) || functionMayLimit(callee, context, seen)) return true;
    }
    return ts.forEachChild(current, visit);
  }
  return visit(node) === true;
}

function validationMayLimit(array: ArrayLiteralExpression, context: SecurityRuleContext, depth = 0): boolean {
  return array.elements.some((element) => {
    if (ts.isSpreadElement(element)) {
      const spread = singleUseConstValue(element.expression, context.checker);
      if (depth >= MAX_RESOLUTION_DEPTH || !spread || !ts.isArrayLiteralExpression(spread)) return true;
      return validationMayLimit(spread, context, depth + 1);
    }
    const rule = localValidationRule(element, context.checker);
    return !ts.isFunctionLike(rule) || functionMayLimit(rule, context);
  });
}

// A depth limit, persisted queries only, or validation rules that apply a depth, complexity or cost
// rule. Leave unreadable limits and rules alone.
function hasLimit(options: ObjectLiteralExpression, context: SecurityRuleContext): boolean {
  const depth = propertyValue(options, 'queryDepth', context.checker);
  if (depth === 'unknown' || (depth !== undefined && hasDepthLimit(depth, context.checker))) return true;
  const persisted = propertyValue(options, 'onlyPersisted', context.checker);
  if (persisted === 'unknown' || (persisted !== undefined && flagValue(persisted, context.checker) !== false))
    return true;
  const rules = propertyValue(options, 'validationRules', context.checker);
  if (rules === 'unknown') return true;
  if (rules === undefined || hasNullishValue(rules, context.checker)) return false;
  const array = singleUseConstValue(rules, context.checker);
  if (!array || !ts.isArrayLiteralExpression(array)) return true;
  return validationMayLimit(array, context);
}

// `mercurius` imported or required, or `require('mercurius')` inline.
function isMercurius(plugin: Expression, context: SecurityRuleContext): boolean {
  const value = unwrapExpression(plugin);
  const binding = resolveImportedBinding(value, context.checker) ?? resolveRequiredModule(value, context.checker);
  return binding?.module === MERCURIUS;
}

function checkMercuriusBatching(call: CallExpression, context: SecurityRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'register') return;
  const [plugin, optionsArgument] = call.arguments;
  if (!plugin || !optionsArgument || !isMercurius(plugin, context)) return;
  const options = singleUseConstValue(optionsArgument, context.checker);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  if (options.properties.some(ts.isGetAccessorDeclaration)) return;
  const batching = propertyValue(options, 'allowBatchedQueries', context.checker);
  if (
    !batching ||
    batching === 'unknown' ||
    flagValue(batching, context.checker) !== true ||
    hasLimit(options, context)
  )
    return;
  context.report(call, RULE_ID, MESSAGE);
}

export { checkMercuriusBatching };
