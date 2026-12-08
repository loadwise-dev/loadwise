// graphql-batching-unbounded for Mercurius: `app.register(mercurius, { allowBatchedQueries: true })`
// with no query depth, depth or cost validation rule, or persisted-query allowlist.
import { ts } from '../performance/engine/compiler.js';
import { singleUseConstValue } from '../performance/request/phase5-ast.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  resolveImportedBinding,
  resolveRequiredModule,
  staticFalsy,
  staticNullish,
  staticPropertyName,
  staticTruthy,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import type { BinaryExpression, CallExpression, Expression, Node, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../shared/types.js';

const RULE_ID = 'graphql-batching-unbounded';
const MERCURIUS = 'mercurius';
const LIMIT_TEXT = /(?:depth|complexity|cost)/i;
const MAX_FLAG_DEPTH = 8;
const UNKNOWN_LITERAL = Symbol('unknown literal');
type LiteralValue = string | number | boolean | null | undefined | typeof UNKNOWN_LITERAL;
const MESSAGE =
  'Mercurius accepts batched queries without a `queryDepth`, a depth or cost validation rule, or a persisted-query allowlist, so one request can carry any number of expensive queries.';

function propertyValue(options: ObjectLiteralExpression, name: string): Expression | 'unknown' | undefined {
  const property = effectiveProperty(options, name, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return property;
  if (ts.isPropertyAssignment(property)) return unwrapExpression(property.initializer);
  return ts.isShorthandPropertyAssignment(property) ? property.name : 'unknown';
}

function resolveConstExpression(expression: Expression, checker: CheckerAdapter): Expression {
  let value = unwrapExpression(expression);
  for (let depth = 0; depth < MAX_FLAG_DEPTH && ts.isIdentifier(value); depth++) {
    const initializer = constInitializer(value, checker);
    if (!initializer) break;
    value = initializer;
  }
  return value;
}

function literalValue(expression: Expression, checker: CheckerAdapter): LiteralValue {
  const value = resolveConstExpression(expression, checker);
  if (ts.isStringLiteralLike(value)) return value.text;
  if (ts.isNumericLiteral(value)) return Number(value.text.replaceAll('_', ''));
  if (value.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (value.kind === ts.SyntaxKind.FalseKeyword) return false;
  if (value.kind === ts.SyntaxKind.NullKeyword) return null;
  if (ts.isVoidExpression(value) || isUnshadowedGlobal(value, 'undefined', checker)) return undefined;
  return UNKNOWN_LITERAL;
}

function comparisonValue(expression: BinaryExpression, checker: CheckerAdapter): boolean | undefined {
  const operator = expression.operatorToken.kind;
  if (operator < ts.SyntaxKind.LessThanToken || operator > ts.SyntaxKind.ExclamationEqualsEqualsToken) return;
  const left = literalValue(expression.left, checker);
  const right = literalValue(expression.right, checker);
  if (left === UNKNOWN_LITERAL || right === UNKNOWN_LITERAL) return;
  if (operator === ts.SyntaxKind.EqualsEqualsEqualsToken) return left === right;
  if (operator === ts.SyntaxKind.ExclamationEqualsEqualsToken) return left !== right;
  // Limit non-strict comparisons to same-type primitives so no object or string coercion is assumed.
  if (typeof left !== typeof right) return;
  if (operator === ts.SyntaxKind.EqualsEqualsToken) return left === right;
  if (operator === ts.SyntaxKind.ExclamationEqualsToken) return left !== right;
  if (typeof left !== 'number' && typeof left !== 'string') return;
  if (typeof right !== 'number' && typeof right !== 'string') return;
  if (operator === ts.SyntaxKind.LessThanToken) return left < right;
  if (operator === ts.SyntaxKind.LessThanEqualsToken) return left <= right;
  if (operator === ts.SyntaxKind.GreaterThanToken) return left > right;
  if (operator === ts.SyntaxKind.GreaterThanEqualsToken) return left >= right;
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
  if (depth >= MAX_FLAG_DEPTH) return;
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
}

function hasNullishValue(expression: Expression, checker: CheckerAdapter): boolean {
  return staticNullish(resolveConstExpression(expression, checker), checker);
}

// A depth limit, persisted queries only, or validation rules that name a depth, complexity or cost
// rule. Leave unreadable limits and rules alone.
function hasLimit(options: ObjectLiteralExpression, context: SecurityRuleContext): boolean {
  const depth = propertyValue(options, 'queryDepth');
  if (depth === 'unknown' || (depth !== undefined && !hasNullishValue(depth, context.checker))) return true;
  const persisted = propertyValue(options, 'onlyPersisted');
  if (persisted === 'unknown' || (persisted !== undefined && flagValue(persisted, context.checker) !== false))
    return true;
  const rules = propertyValue(options, 'validationRules');
  if (rules === 'unknown') return true;
  if (rules === undefined || hasNullishValue(rules, context.checker)) return false;
  const array = singleUseConstValue(rules, context.checker);
  if (!array || !ts.isArrayLiteralExpression(array)) return true;
  // For a stored array, an opaque entry could be a prebuilt limit rule.
  const storedArray = array !== rules;
  return array.elements.some(
    (element) =>
      ts.isSpreadElement(element) ||
      (storedArray && !ts.isFunctionLike(unwrapExpression(element))) ||
      LIMIT_TEXT.test(element.getText()) ||
      usesLimitImport(element, context),
  );
}

// A rule imported from a depth, complexity or cost package under any local name:
// `import limit from 'graphql-depth-limit'` then `const guard = limit(5); validationRules: [guard]`.
function usesLimitImport(rules: Node, context: SecurityRuleContext): boolean {
  const seen = new Set<Node>();
  function visit(node: Node): boolean | undefined {
    if (seen.has(node)) return;
    seen.add(node);
    if (ts.isIdentifier(node)) {
      const binding = resolveImportedBinding(node, context.checker);
      if (binding && LIMIT_TEXT.test(binding.module)) return true;
      const initializer = constInitializer(node, context.checker);
      if (initializer && visit(initializer)) return true;
    }
    return ts.forEachChild(node, visit);
  }
  return visit(rules) === true;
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
  if (
    options.properties.some(
      (property) => ts.isGetAccessorDeclaration(property) || staticPropertyName(property.name) === '__proto__',
    )
  )
    return;
  const batching = propertyValue(options, 'allowBatchedQueries');
  if (!batching || batching === 'unknown' || batching.kind !== ts.SyntaxKind.TrueKeyword || hasLimit(options, context))
    return;
  context.report(call, RULE_ID, MESSAGE);
}

export { checkMercuriusBatching };
