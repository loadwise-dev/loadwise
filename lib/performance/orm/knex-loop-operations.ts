import { resolveImportedBinding } from '../../shared/analysis/ast-semantics.js';
import { declaredTypeNode } from '../collections/collection-bindings.js';
import { findRepeatOwner } from '../collections/repeated.js';
import { ts } from '../../shared/analysis/compiler.js';
import { isBatchCollection } from '../query-loops/query-loops.js';
import { consumesLazyQuery } from '../query-loops/query-results.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

export const knexDatabaseTypes = ['Knex', 'Transaction'];
const knexWrites = new Set(['insert', 'update', 'delete', 'del']);
const knexQuerySteps = new Set([
  'select',
  'first',
  'where',
  'whereRaw',
  'andWhereRaw',
  'orWhereRaw',
  'andWhere',
  'whereIn',
  'whereNull',
  'whereNotNull',
  'join',
  'leftJoin',
  'orderBy',
  'groupBy',
  'distinct',
  'limit',
  'offset',
  'pluck',
  'count',
  ...knexWrites,
]);

function importedType(expression: Expression, checker: CheckerAdapter) {
  const value = ts.skipOuterExpressions(expression);
  const binding = ts.isPropertyAccessExpression(value) ? value.name : value;
  if (!ts.isIdentifier(binding)) return;
  const type = declaredTypeNode(checker.getSymbolAtLocation(binding)?.valueDeclaration);
  if (type && ts.isTypeReferenceNode(type)) return resolveImportedBinding(type.typeName, checker);
}

function isKnexConnection(expression: Expression, context: PerformanceRuleContext): boolean {
  if (context.isPackageType(expression, ['knex'], knexDatabaseTypes)) return true;
  const imported = importedType(expression, context.checker);
  return imported?.module === 'knex' && knexDatabaseTypes.includes(imported.exported ?? '');
}

function isStrapiConnection(expression: Expression, context: PerformanceRuleContext): boolean {
  if (!ts.isPropertyAccessExpression(expression) || expression.name.text !== 'connection') return false;
  const owner = importedType(expression.expression, context.checker);
  return owner?.module === '@strapi/database' && owner.exported === 'Database';
}

// A filter often follows the write. Read the operation and batch shape from the consumed chain.
function queryChain(call: CallExpression) {
  let base = call;
  let write: { call: CallExpression; name: string } | undefined;
  const keyLists: Expression[] = [];
  while (ts.isPropertyAccessExpression(base.expression)) {
    const { expression, name } = base.expression;
    const receiver = ts.skipOuterExpressions(expression);
    if (!ts.isCallExpression(receiver)) break;
    if (!knexQuerySteps.has(name.text)) return;
    if (knexWrites.has(name.text)) write ??= { call: base, name: name.text };
    const keys = base.arguments[1];
    if (name.text === 'whereIn' && keys) keyLists.push(keys);
    base = receiver;
  }
  return { base, write, keyLists };
}

export function consumedKnexLoopOperation(call: CallExpression, context: PerformanceRuleContext) {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || !knexQuerySteps.has(access.name.text)) return;
  if (!consumesLazyQuery(call, context.checker)) return;
  const chain = queryChain(call);
  if (!chain || chain.base === call || chain.base.arguments.length !== 1) return;
  const connection = chain.base.expression;
  const strapi = isStrapiConnection(connection, context);
  // Only intercept ordinary Knex reads when a proven whereIn batch should be skipped.
  const ordinaryRead = !strapi && !chain.write;
  if (ordinaryRead && !chain.keyLists.length) return;
  if (!strapi && !isKnexConnection(connection, context)) return;
  const owner = findRepeatOwner(call, context.checker);
  if (!owner) return;
  const batched = chain.keyLists.some((keys) => isBatchCollection(keys, owner, context.checker));
  // Keep the usual owner path for independent reads, including counting opportunities.
  if (ordinaryRead && !batched) return;
  return {
    call,
    writeCall: chain.write?.call,
    name: chain.write?.name ?? access.name.text,
    write: !!chain.write,
    reportAt: connection,
    batched,
  };
}
