import { ts } from '../engine/compiler.js';
import { awaitedResult, outsideWrappers } from '../query-loops/query-results.js';
import { declaredMikroOrmOwner, declaredTypeormOwner, methodOwner } from './orm-owners.js';
import { declaringType, onlyOptionKeys } from './row-sources.js';
import type { AwaitExpression, CallExpression, PropertyAccessExpression } from 'typescript';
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
function comparesCountWithNone(awaited: AwaitExpression): boolean {
  const count = outsideWrappers(awaited);
  const comparison = count.parent;
  if (!ts.isBinaryExpression(comparison)) return false;

  const countOnLeft = comparison.left === count;
  let threshold = countOnLeft ? comparison.right : comparison.left;
  while (ts.isParenthesizedExpression(threshold)) threshold = threshold.expression;
  if (!ts.isNumericLiteral(threshold)) return false;

  const operator = comparison.operatorToken.kind;
  const thresholds = existenceThresholds().get(operator);
  const expected = zeroComparisons().has(operator) ? 0 : thresholds?.[countOnLeft ? 'left' : 'right'];
  return Number(threshold.text) === expected;
}

function receiverHas(access: PropertyAccessExpression, member: string, context: PerformanceRuleContext): boolean {
  return !!context.checker.getTypeAtLocation(access.expression).getProperty(member);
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
  if (owner === 'MikroORM' && name === 'count') {
    const manager = declaringType(access.name, checker)?.endsWith('EntityManager');
    if (args.length > (manager ? 2 : 1)) return;
    return 'Use `find()` with the same filter, `limit: 1` and `fields` set to the primary key, then test for an empty result; it stops at the first match.';
  }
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
  if (!awaited || !comparesCountWithNone(awaited)) return;
  const advice = existenceAdvice(call, access, context);
  if (!advice) return;
  context.report(
    access.name,
    'orm-count-for-existence',
    `This ${access.name.text}() comparison only checks whether any row exists, but the database counts every match. ${advice}`,
  );
}

export { checkCountForExistence, comparesCountWithNone };
