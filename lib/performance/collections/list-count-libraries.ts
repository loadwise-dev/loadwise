// list-count-per-request count sites for MikroORM, Knex, Kysely, Objection, mysql2 and the MongoDB
// driver. Each needs type evidence that the call belongs to the library.
import { ts } from '../engine/compiler.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { MIKRO_ORM_PACKAGES } from '../orm/mikro-orm-packages.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { RuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

// A step into the result of a count call: a tuple index or an object field name.
type ResultSlot = number | string;

/** A count call, the filter it runs over, and how its total reaches the code. */
interface CountSite {
  filter?: Expression;
  // The call whose awaited value holds the total, when it is not the count call itself: the end of
  // a builder chain such as `knex('users').count('* as total').where(filter)`.
  resultCall?: CallExpression;
  // The steps from that value to the total, when the method name alone does not tell.
  slots?: ResultSlot[];
  // The total is a field of the first returned row (`[{ total }]`).
  readsFirstRow?: boolean;
  // The same call or handler already proves that the endpoint pages rows.
  listsRows?: boolean;
}

const MONGODB = ['mongodb'];
const OBJECTION = ['objection'];
const KNEX_BUILDERS = ['knex', 'objection'];
const KYSELY = ['kysely'];
const MYSQL2 = ['mysql2'];
const KNEX_COUNTS = new Set(['count', 'countDistinct']);
const KYSELY_COUNTS = new Set(['count', 'countAll']);
const KYSELY_EXECUTES = new Set(['execute', 'executeTakeFirst', 'executeTakeFirstOrThrow']);
const OBJECTION_PAGES = new Set(['page', 'range']);
const SQL_METHODS = new Set(['query', 'execute']);
const SQL_COUNT_ALL = /^\s*select\s+count\s*\(/i;
const SQL_GROUP_BY = /\bgroup\s+by\b/i;
const SQL_LIMIT = /\blimit\b/i;
const GROUPING_METHODS = new Set(['groupBy', 'groupByRaw']);
const TOTAL_FIELD = 'total';
const TOTAL_INDEX = 1;
const ROWS_INDEX = 0;

function argument(call: CallExpression, index: number): Expression | undefined {
  const value = call.arguments[index];
  return value && ts.skipOuterExpressions(value);
}

// The outermost call of the builder chain that `call` belongs to.
function chainEnd(call: CallExpression): CallExpression {
  let end = call;
  while (
    ts.isPropertyAccessExpression(end.parent) &&
    end.parent.expression === end &&
    ts.isCallExpression(end.parent.parent) &&
    end.parent.parent.expression === end.parent
  ) {
    end = end.parent.parent;
  }
  return end;
}

// The method names of every call in the chain that ends at `end`.
function chainMethods(end: CallExpression): string[] {
  const names: string[] = [];
  for (let current: Expression = end; ts.isCallExpression(current);) {
    const callee = ts.skipOuterExpressions(current.expression);
    if (!ts.isPropertyAccessExpression(callee)) break;
    names.push(callee.name.text);
    current = ts.skipOuterExpressions(callee.expression);
  }
  return names;
}

function isGrouped(end: CallExpression): boolean {
  return chainMethods(end).some((name) => GROUPING_METHODS.has(name));
}

// `em.count(User, where)` or `repository.count(where)`, and `findAndCount` with its `[rows, total]`.
function mikroOrmCount(call: CallExpression, method: string, context: RuleContext): CountSite | undefined {
  if (method !== 'count' && method !== 'findAndCount') return;
  if (!declaredInPackage(call.expression, context.checker, MIKRO_ORM_PACKAGES)) return;
  const first = argument(call, 0);
  const filter = first && ts.isObjectLiteralExpression(first) ? first : argument(call, 1);
  return method === 'count' ? { filter } : { filter, slots: [TOTAL_INDEX], listsRows: true };
}

// `Person.query().resultSize()`, and `page()` or `range()` with its `{ results, total }`.
function objectionCount(call: CallExpression, method: string, context: RuleContext): CountSite | undefined {
  const isPage = OBJECTION_PAGES.has(method) && call.arguments.length > 0;
  if (method !== 'resultSize' && !isPage) return;
  if (!declaredInPackage(call.expression, context.checker, OBJECTION)) return;
  return isPage ? { slots: [TOTAL_FIELD], listsRows: true } : {};
}

// `knex('users').count('* as total')`, whose rows hold the total; a grouped count is not a total.
function knexCount(call: CallExpression, method: string, context: RuleContext): CountSite | undefined {
  if (!KNEX_COUNTS.has(method) || !declaredInPackage(call.expression, context.checker, KNEX_BUILDERS)) return;
  const end = chainEnd(call);
  return isGrouped(end) ? undefined : { resultCall: end, readsFirstRow: true };
}

// `eb.fn.countAll()` selected by a query that ends in `execute*()`. A count inside a subquery belongs
// to that subquery's own `select`, whose chain does not end in an execute call.
function kyselyCount(call: CallExpression, method: string, context: RuleContext): CountSite | undefined {
  if (!KYSELY_COUNTS.has(method) || !declaredInPackage(call.expression, context.checker, KYSELY)) return;
  const select = ts.findAncestor(call.parent, (node: Node) => {
    if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return false;
    return node.expression.name.text === 'select';
  });
  if (!select || !ts.isCallExpression(select)) return;
  if (!select.arguments.some((selected) => selected.pos <= call.pos && call.end <= selected.end)) return;
  const end = chainEnd(select);
  const callee = end.expression;
  const executes =
    ts.isPropertyAccessExpression(callee) &&
    KYSELY_EXECUTES.has(callee.name.text) &&
    declaredInPackage(callee, context.checker, KYSELY);
  return executes && !isGrouped(end) ? { resultCall: end, readsFirstRow: true } : undefined;
}

function sqlText(call: CallExpression): string | undefined {
  const text = argument(call, 0);
  return text && ts.isStringLiteralLike(text) ? text.text : undefined;
}

// The handler also runs a mysql2 query whose SQL text limits the rows to one page.
function pagesWithSql(handler: FunctionWithBody, context: RuleContext): boolean {
  let pages = false;
  (function visit(node: Node): void {
    if (pages) return;
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      SQL_METHODS.has(node.expression.name.text) &&
      SQL_LIMIT.test(sqlText(node) ?? '') &&
      declaredInPackage(node.expression, context.checker, MYSQL2)
    )
      pages = true;
    else ts.forEachChild(node, visit);
  })(handler.body);
  return pages;
}

// `pool.query('SELECT COUNT(*) AS total FROM users')`, which resolves to `[rows, fields]`.
function mysqlCount(
  call: CallExpression,
  method: string,
  handler: FunctionWithBody,
  context: RuleContext,
): CountSite | undefined {
  const text = SQL_METHODS.has(method) ? sqlText(call) : undefined;
  if (!text || !SQL_COUNT_ALL.test(text) || SQL_GROUP_BY.test(text)) return;
  if (!declaredInPackage(call.expression, context.checker, MYSQL2)) return;
  return { slots: [ROWS_INDEX], readsFirstRow: true, listsRows: pagesWithSql(handler, context) };
}

// A count call of one of these libraries, or undefined for any other call.
function libraryCountSite(
  call: CallExpression,
  handler: FunctionWithBody,
  context: RuleContext,
): CountSite | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  if (method === 'countDocuments' && declaredInPackage(callee, context.checker, MONGODB)) {
    return { filter: argument(call, 0) };
  }
  return (
    mikroOrmCount(call, method, context) ??
    objectionCount(call, method, context) ??
    knexCount(call, method, context) ??
    kyselyCount(call, method, context) ??
    mysqlCount(call, method, handler, context)
  );
}

export { libraryCountSite };
export type { CountSite, ResultSlot };
