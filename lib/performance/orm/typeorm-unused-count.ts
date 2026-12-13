import { ts } from '../../shared/analysis/compiler.js';
import { awaitedResult, outsideWrappers } from '../query-loops/query-results.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import type { CallExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const typeorm = ['typeorm'];
const methods = new Map([
  ['findAndCount', { owners: ['Repository'], replacement: 'find' }],
  ['findAndCountBy', { owners: ['Repository'], replacement: 'findBy' }],
  ['getManyAndCount', { owners: ['SelectQueryBuilder'], replacement: 'getMany' }],
]);

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || ts.isOptionalChain(call)) return;
  const method = methods.get(access.name.text);
  if (!method) return;

  const awaited = awaitedResult(call);
  if (!awaited) return;
  const initializer = outsideWrappers(awaited);
  const binding = initializer.parent;
  if (
    !ts.isVariableDeclaration(binding) ||
    binding.initializer !== initializer ||
    !ts.isArrayBindingPattern(binding.name)
  )
    return;
  const [rows, ...remaining] = binding.name.elements;
  if (!rows || !ts.isBindingElement(rows) || !rows.name || rows.dotDotDotToken) return;
  if (remaining.some((element) => ts.isBindingElement(element) && element.name)) return;
  if (
    !context.isPackageType(access.expression, typeorm, method.owners) ||
    !declaredInPackage(access.name, context.checker, typeorm)
  )
    return;

  context.report(
    access.name,
    'typeorm-unused-count',
    `\`${access.name.text}\` may run a count query, but this destructuring only keeps the rows. Use \`${method.replacement}\` with the same filter and paging to avoid requesting a total.`,
  );
}

export { check };
