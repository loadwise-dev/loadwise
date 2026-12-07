// unbounded-list-query for query builders and raw drivers that carry no schema: Knex, Objection,
// Kysely, the MongoDB driver, mysql2 and better-sqlite3. Without a schema a filter on a unique
// column cannot be told apart from a list filter, so these findings are contextual.
import { ts } from '../engine/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { declaredInPackage, initializerOf, propertyName } from '../schema/ts-helpers.js';
import { identifiersNamed, reachesResponse } from '../request/request-handlers.js';
import type { CallExpression, Expression, Identifier, Node, PropertyAccessExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';
import type { RequestHandlerFunction } from '../types/request-handler.js';

/** A list query with no row limit, shaped like the list queries of unbounded-list-queries.ts. */
interface BuilderListQuery {
  label: string;
  top: CallExpression;
  reportNode: Node;
  reason: string;
  /** Set when the rows reach the response through a binding rather than through `top` itself. */
  reaches?: (handler: RequestHandlerFunction) => boolean;
}

type BuilderListRecogniser = (
  call: CallExpression,
  access: PropertyAccessExpression,
  context: PerformanceRuleContext,
) => BuilderListQuery | undefined;

/** One method call of a builder chain, outermost first. */
interface ChainStep {
  name: string;
  call: CallExpression;
  access: PropertyAccessExpression;
}

const NO_SCHEMA_REASON =
  'This query builder or driver carries no schema here, so a filter on a unique column (one row) or a table that is small by construction could not be ruled out.';
const MYSQL2_PACKAGES = ['mysql2'];
const SQLITE_PACKAGES = ['better-sqlite3', '@types/better-sqlite3'];
const MONGODB_PACKAGES = ['mongodb'];
// Steps that only filter, order, join or pick columns: the query still returns every matching row.
// Any other step (limit, first, count, groupBy, insert, a conditional `modify`) keeps the chain quiet.
const KNEX_LIST_STEPS = new Set([
  'select',
  'column',
  'columns',
  'from',
  'distinct',
  'where',
  'andWhere',
  'orWhere',
  'whereNot',
  'whereIn',
  'whereNotIn',
  'whereNull',
  'whereNotNull',
  'whereBetween',
  'whereLike',
  'whereILike',
  'orderBy',
  'join',
  'innerJoin',
  'leftJoin',
  'leftOuterJoin',
  'rightJoin',
]);
const OBJECTION_LIST_STEPS = new Set([...KNEX_LIST_STEPS, 'withGraphFetched', 'withGraphJoined', 'joinRelated']);
const KYSELY_LIST_STEPS = new Set([
  'select',
  'selectAll',
  'distinct',
  'where',
  'whereRef',
  'orderBy',
  'innerJoin',
  'leftJoin',
  'rightJoin',
  'fullJoin',
]);
const MONGODB_CURSOR_STEPS = new Set(['sort', 'project', 'hint', 'comment', 'maxTimeMS', 'collation', 'allowDiskUse']);
const AGGREGATE_CALL = /\b(?:count|countAll|countDistinct|sum|avg|min|max)\s*\(|\bfn\s*\./i;
// `where('id', x)`, `where('users.id', '=', x)` and `where({ id })`: one row.
const ID_COLUMN = /^(?:\w+\.)?id$/i;
const SQL_SELECT = /^\s*select\b/i;
const SQL_LIMIT = /\blimit\b|\bfetch\s+(?:first|next)\b/i;
// `SELECT 1` or `SELECT now()` reads no table and returns one row.
const SQL_FROM = /\bfrom\b/i;
const SQL_AGGREGATE = /\b(?:count|sum|avg|min|max)\s*\(|\bgroup\s+by\b|\bdistinct\s+on\b/i;
const SQL_PINNED_ROW = /\bwhere\s+(?:\w+\.)?id\s*=\s*(?:\$\d+|\?|[:@$]\w+)/i;

// A SELECT whose text has no limit, no aggregate and no `where id = ?`.
function isUnboundedSelect(text: string): boolean {
  if (!SQL_SELECT.test(text) || !SQL_FROM.test(text)) return false;
  return !SQL_LIMIT.test(text) && !SQL_AGGREGATE.test(text) && !SQL_PINNED_ROW.test(text);
}

// The call is the last one of its chain, so its result is what the code awaits or returns.
function isChainTop(call: CallExpression): boolean {
  const parent = call.parent;
  return !(ts.isPropertyAccessExpression(parent) && parent.expression === call);
}

// `const q = knex('users').where(...)`: a thenable builder kept in a binding can still get
// `q.limit(20)` before it runs, so it is not judged.
function isHeldBuilder(call: CallExpression): boolean {
  const parent = ts.skipOuterExpressions(call).parent;
  if (ts.isVariableDeclaration(parent)) return parent.initializer !== undefined;
  return ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken;
}

function builderChain(top: CallExpression): { steps: ChainStep[]; root: Expression } {
  const steps: ChainStep[] = [];
  let current: Expression = top;
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    steps.push({ name: current.expression.name.text, call: current, access: current.expression });
    current = unwrap(current.expression.expression);
  }
  return { steps, root: current };
}

function isIdColumn(argument: Expression | undefined): boolean {
  const value = unwrap(argument);
  return !!value && ts.isStringLiteralLike(value) && ID_COLUMN.test(value.text);
}

function pinsIdRow(step: ChainStep): boolean {
  if (!step.name.startsWith('where')) return false;
  const [first] = step.call.arguments;
  const filter = unwrap(first);
  if (filter && ts.isObjectLiteralExpression(filter)) {
    return filter.properties.some((property) => ID_COLUMN.test(propertyName(property) ?? ''));
  }
  return isIdColumn(first);
}

function aggregates(step: ChainStep): boolean {
  return (
    (step.name.startsWith('select') || step.name.startsWith('column')) &&
    step.call.arguments.some((argument) => AGGREGATE_CALL.test(argument.getText()))
  );
}

// Every step lists rows and none pins one row or aggregates.
function listsRows(steps: readonly ChainStep[], allowed: ReadonlySet<string>): boolean {
  return steps.every((step) => allowed.has(step.name) && !pinsIdRow(step) && !aggregates(step));
}

function listQuery(label: string, top: CallExpression, reportNode: Node): BuilderListQuery {
  return { label, top, reportNode, reason: NO_SCHEMA_REASON };
}

// `knex('users').where(...)` or `knex.select('*').from('users')`.
const knexList: BuilderListRecogniser = (call, access, context) => {
  if (!KNEX_LIST_STEPS.has(access.name.text) || !isChainTop(call) || isHeldBuilder(call)) return;
  if (!declaredInPackage(access, context.checker, ['knex'])) return;
  const { steps, root } = builderChain(call);
  if (!listsRows(steps, KNEX_LIST_STEPS)) return;
  const fromTable = ts.isCallExpression(root) && context.isPackageType(root.expression, ['knex'], ['Knex']);
  if (!fromTable && !steps.some((step) => step.name === 'from')) return;
  return listQuery('This Knex query', call, access.name);
};

// `Person.query().where(...)`: Objection's static `query()` on a model class.
const objectionList: BuilderListRecogniser = (call, access, context) => {
  const method = access.name.text;
  if ((method !== 'query' && !OBJECTION_LIST_STEPS.has(method)) || !isChainTop(call) || isHeldBuilder(call)) return;
  const { steps } = builderChain(call);
  const rootStep = steps.at(-1);
  if (!rootStep || rootStep.name !== 'query') return;
  if (!declaredInPackage(rootStep.access, context.checker, ['objection'])) return;
  if (!listsRows(steps.slice(0, -1), OBJECTION_LIST_STEPS)) return;
  return listQuery('This Objection query', call, access.name);
};

// `db.selectFrom('users').selectAll().execute()`.
const kyselyList: BuilderListRecogniser = (call, access, context) => {
  if (access.name.text !== 'execute' || !declaredInPackage(access, context.checker, ['kysely'])) return;
  const { steps } = builderChain(call);
  const rootStep = steps.at(-1);
  if (!rootStep || rootStep.name !== 'selectFrom') return;
  if (!listsRows(steps.slice(1, -1), KYSELY_LIST_STEPS)) return;
  return listQuery('selectFrom().execute()', call, access.name);
};

// A filter on `_id` returns at most as many documents as it lists.
function filtersById(filter: Expression | undefined): boolean {
  const literal = unwrap(filter);
  if (!literal) return false;
  if (!ts.isObjectLiteralExpression(literal)) return true;
  return literal.properties.some((property) => ts.isSpreadAssignment(property) || propertyName(property) === '_id');
}

function lacksMongoLimit(options: Expression | undefined): boolean {
  const literal = unwrap(options);
  if (!literal) return true;
  if (!ts.isObjectLiteralExpression(literal) || literal.properties.some(ts.isSpreadAssignment)) return false;
  return !literal.properties.some((property) => propertyName(property) === 'limit');
}

// `collection.find(filter).sort(...).toArray()`.
const mongodbList: BuilderListRecogniser = (call, access, context) => {
  if (access.name.text !== 'toArray' || !declaredInPackage(access, context.checker, MONGODB_PACKAGES)) return;
  const { steps } = builderChain(call);
  const find = steps.at(-1);
  if (!find || find.name !== 'find' || !steps.slice(1, -1).every((step) => MONGODB_CURSOR_STEPS.has(step.name))) return;
  if (!declaredInPackage(find.access, context.checker, MONGODB_PACKAGES)) return;
  const [filter, options] = find.call.arguments;
  if ((filter && filtersById(filter)) || !lacksMongoLimit(options)) return;
  return listQuery('find().toArray()', call, access.name);
};

// `const [rows] = await pool.query(...)`: mysql2 resolves to a [rows, fields] pair.
function destructuredRows(call: CallExpression): Identifier | undefined {
  const awaited = call.parent;
  const declaration = ts.isAwaitExpression(awaited) ? awaited.parent : undefined;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isArrayBindingPattern(declaration.name)) return;
  const [first] = declaration.name.elements;
  if (first && ts.isBindingElement(first) && !first.dotDotDotToken && ts.isIdentifier(first.name)) return first.name;
}

// A use of the binding itself, not a property key or a shadowing local of the same name.
function isSameBinding(use: Identifier, binding: Identifier, context: PerformanceRuleContext): boolean {
  const { checker } = context;
  const parent = use.parent;
  const symbol =
    ts.isShorthandPropertyAssignment(parent) && parent.name === use
      ? checker.getShorthandAssignmentValueSymbol(parent)
      : checker.getSymbolAtLocation(use);
  const declaration = checker.getSymbolAtLocation(binding)?.declarations?.[0];
  return !!declaration && symbol?.declarations?.[0] === declaration;
}

// `connection.query('SELECT ...')` or `pool.execute('SELECT ...')`.
const mysql2List: BuilderListRecogniser = (call, access, context) => {
  const method = access.name.text;
  if ((method !== 'query' && method !== 'execute') || !declaredInPackage(access, context.checker, MYSQL2_PACKAGES))
    return;
  const text = unwrap(call.arguments[0]);
  if (!text || !ts.isStringLiteralLike(text) || !isUnboundedSelect(text.text)) return;
  const list = listQuery('SELECT without LIMIT', call, access.name);
  const rows = destructuredRows(call);
  if (!rows) return list;
  const reaches = (handler: RequestHandlerFunction) =>
    identifiersNamed(handler.body, rows.text, rows).some(
      (use) => isSameBinding(use, rows, context) && reachesResponse(use, handler),
    );
  return { ...list, reaches };
};

// The SQL text of `db.prepare('...')`, inline or through a `const` statement.
function preparedText(statement: Expression, context: PerformanceRuleContext): string | undefined {
  const value = unwrap(statement);
  const prepare = ts.isIdentifier(value) ? initializerOf(value, context.checker) : value;
  if (!prepare || !ts.isCallExpression(prepare) || !ts.isPropertyAccessExpression(prepare.expression)) return;
  if (prepare.expression.name.text !== 'prepare') return;
  const text = unwrap(prepare.arguments[0]);
  return text && ts.isStringLiteralLike(text) ? text.text : undefined;
}

// `db.prepare('SELECT ...').all()`.
const betterSqliteList: BuilderListRecogniser = (call, access, context) => {
  if (access.name.text !== 'all' || !declaredInPackage(access, context.checker, SQLITE_PACKAGES)) return;
  const text = preparedText(access.expression, context);
  if (text === undefined || !isUnboundedSelect(text)) return;
  return listQuery('SELECT without LIMIT', call, access.name);
};

const builderListRecognisers: readonly BuilderListRecogniser[] = [
  knexList,
  objectionList,
  kyselyList,
  mongodbList,
  mysql2List,
  betterSqliteList,
];

export { builderListRecognisers, isUnboundedSelect, NO_SCHEMA_REASON };
