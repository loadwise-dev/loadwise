import { ts } from '../engine/compiler.js';
import { awaitedResult, outsideWrappers } from '../query-loops/query-results.js';
import {
  declaredMikroOrmOwner,
  declaredMikroOrmReceiverName,
  declaredTypeormOwner,
  methodOwner,
} from './orm-owners.js';
import { declaringType, onlyOptionKeys } from './row-sources.js';
import type { AwaitExpression, CallExpression, Expression, PropertyAccessExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const MONGODB_PACKAGES = ['mongodb'];
const zeroComparisons = () =>
  new Set([
    ts.SyntaxKind.EqualsEqualsEqualsToken,
    ts.SyntaxKind.ExclamationEqualsEqualsToken,
    ts.SyntaxKind.EqualsEqualsToken,
    ts.SyntaxKind.ExclamationEqualsToken,
  ]);
const existenceThresholds = () =>
  new Map([
    [ts.SyntaxKind.GreaterThanToken, { left: 0, right: 1 }],
    [ts.SyntaxKind.LessThanEqualsToken, { left: 0, right: 1 }],
    [ts.SyntaxKind.GreaterThanEqualsToken, { left: 1, right: 0 }],
    [ts.SyntaxKind.LessThanToken, { left: 1, right: 0 }],
  ]);
const countMethods = new Set(['count', 'countBy', 'countDocuments']);

// `(await count) > 0`, `=== 0`, `>= 1` and their mirrored forms: the comparison only tells whether
// any row matched.
function countComparison(awaited: AwaitExpression): 'present' | 'absent' | undefined {
  const count = outsideWrappers(awaited);
  const comparison = count.parent;
  if (!ts.isBinaryExpression(comparison)) return;

  const countOnLeft = comparison.left === count;
  let threshold = countOnLeft ? comparison.right : comparison.left;
  while (ts.isParenthesizedExpression(threshold)) threshold = threshold.expression;
  if (!ts.isNumericLiteral(threshold)) return;

  const operator = comparison.operatorToken.kind;
  const thresholds = existenceThresholds().get(operator);
  const zeroComparison = zeroComparisons().has(operator);
  const expected = zeroComparison ? 0 : thresholds?.[countOnLeft ? 'left' : 'right'];
  if (Number(threshold.text) !== expected) return;
  if (zeroComparison) {
    return operator === ts.SyntaxKind.EqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsEqualsToken
      ? 'absent'
      : 'present';
  }
  const greaterOperator =
    operator === ts.SyntaxKind.GreaterThanToken || operator === ts.SyntaxKind.GreaterThanEqualsToken;
  return countOnLeft === greaterOperator ? 'present' : 'absent';
}

function comparesCountWithNone(awaited: AwaitExpression): boolean {
  return countComparison(awaited) !== undefined;
}

function receiverHas(access: PropertyAccessExpression, member: string, context: PerformanceRuleContext): boolean {
  return !!context.checker.getTypeAtLocation(access.expression).getProperty(member);
}

function mikroCountFilter(
  where: Expression | undefined,
  checker: PerformanceRuleContext['checker'],
): string | undefined {
  if (!where) return;
  const filterType = checker.getTypeAtLocation(where);
  if (filterType.flags & ts.TypeFlags.Undefined) return;
  if (filterType.isUnion() && filterType.types?.some((member) => member.flags & ts.TypeFlags.Undefined))
    return 'where ?? {}';
  return 'where';
}

function mikroManagerCountArguments(args: readonly Expression[]): readonly Expression[] | undefined {
  // The third position may change which rows the count checks through options such as schema and filters.
  const maximumArguments = 2;
  if (!args.length || args.length > maximumArguments) return;
  const resolved: Expression[] = [];
  for (const argument of args) {
    if (!ts.isSpreadElement(argument)) {
      resolved.push(argument);
      continue;
    }
    const tuple = ts.skipOuterExpressions(argument.expression);
    if (!ts.isArrayLiteralExpression(tuple) || !tuple.elements.length || tuple.elements.length > maximumArguments)
      return;
    if (tuple.elements.some((element) => ts.isSpreadElement(element) || ts.isOmittedExpression(element))) return;
    resolved.push(...tuple.elements);
  }
  return resolved.length <= maximumArguments ? resolved : undefined;
}

function mikroCountAdvice(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const { checker } = context;
  const args = call.arguments;
  const receiver = declaringType(access.name, checker) ?? declaredMikroOrmReceiverName(access.expression, checker);
  if (receiver?.endsWith('EntityManager')) {
    const resolved = mikroManagerCountArguments(args);
    if (!resolved) return;
    const filter = mikroCountFilter(resolved[1], checker);
    if (!filter)
      return 'Use `em.findAll(Entity, { limit: 1, fields: [primaryKey] })` with the same entity, then test for an empty result.';
    return `Use \`em.find(Entity, ${filter}, { limit: 1, fields: [primaryKey] })\` with the same entity and use the count's filter as \`where\`, then test for an empty result.`;
  }
  if (args.length > 1 || args.some(ts.isSpreadElement)) return;
  return 'Use `find()` with the same filter, `limit: 1` and `fields` set to the primary key, then test for an empty result; it stops at the first match.';
}

// The advice for a count whose call shape keeps the same filter in the existence read, or undefined.
function existenceAdvice(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const name = access.name.text;
  const { checker } = context;
  const owner =
    methodOwner(access.name, checker) ??
    (checker.getSymbolAtLocation(access.name)
      ? undefined
      : (declaredTypeormOwner(access.expression, checker) ?? declaredMikroOrmOwner(access.expression, checker)));
  const args = call.arguments;
  if (owner === 'TypeORM') {
    const exists = name === 'countBy' ? 'existsBy' : 'exists';
    const sameOptions = name === 'countBy' ? args.length === 1 : onlyOptionKeys(args, ['where']);
    if (!sameOptions || !receiverHas(access, exists, context)) return;
    return `Use \`Repository.${exists}()\` with the same ${name === 'countBy' ? 'filter' : 'options'}; it stops at the first match.`;
  }
  if (owner === 'Sequelize' && name === 'count' && onlyOptionKeys(args, ['where']))
    return 'Use `findOne({ where, attributes: [primaryKey] })` and test the result for null; it stops at the first match.';
  if (owner === 'Mongoose Model' && name === 'countDocuments' && args.length <= 1)
    return 'Use `Model.exists(filter)`, which stops at the first match and resolves to null when nothing matches.';
  if (owner === 'MikroORM' && name === 'count') return mikroCountAdvice(call, access, context);
  if (
    name === 'countDocuments' &&
    args.length <= 1 &&
    context.isPackageType(access.expression, MONGODB_PACKAGES, ['Collection'])
  )
    return 'Pass `{ limit: 1 }` as the count options, or use `findOne(filter, { projection: { _id: 1 } })`; either stops at the first match.';
}

function checkCountForExistence(call: CallExpression, context: PerformanceRuleContext): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || !countMethods.has(access.name.text) || ts.isOptionalChain(call)) return;
  const awaited = awaitedResult(call);
  const comparison = awaited && countComparison(awaited);
  if (!comparison) return;
  const advice = existenceAdvice(call, access, context);
  if (!advice) return;
  context.report(
    access.name,
    'orm-count-for-existence',
    `This ${access.name.text}() comparison only checks whether any row exists, but the database counts every match. ${advice} Keep the condition true when ${comparison === 'present' ? 'a match exists' : 'no match exists'}.`,
  );
}

export { checkCountForExistence, comparesCountWithNone };
