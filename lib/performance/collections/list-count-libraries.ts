// list-count-per-request count sites for MikroORM, Knex, Kysely, Objection, mysql2 and the MongoDB
// driver. Each needs type evidence that the call belongs to the library.
import { ts } from '../engine/compiler.js';
import { declaredInPackage, propertyName, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { awaitedPromiseGroupInput, outerParentheses } from '../analysis/call-syntax.js';
import { isMikroOrmQueryMethod } from '../orm/mikro-orm-packages.js';
import { bindingUses } from '../request/http-options-writes.js';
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
  // The same call or handler already proves that the endpoint pages rows.
  listsRows?: boolean;
  // The builder or SQL query already filters by a parent ID column.
  hasParentFilter?: boolean;
  // Which package must own a separate list call when the count does not include rows.
  pagePackages?: readonly string[] | 'prisma' | 'mikro-orm';
  pageTable?: string;
}

const MONGODB = ['mongodb'];
const OBJECTION = ['objection'];
const KNEX = ['knex'];
const KYSELY = ['kysely'];
const MYSQL2 = ['mysql2'];
const KNEX_COUNTS = new Set(['count', 'countDistinct']);
const KYSELY_COUNTS = new Set(['count', 'countAll']);
const KYSELY_EXECUTES = new Set(['execute', 'executeTakeFirst', 'executeTakeFirstOrThrow']);
const OBJECTION_PAGES = new Set(['page', 'range']);
const SQL_METHODS = new Set(['query', 'execute']);
// Only the count is selected, so the first row's one field is the total.
const SQL_COUNT_ONLY = /^\s*select\s+count\s*\([^)]*\)(?:\s+(?:as\s+)?([\w`"]+))?\s+from\b/i;
const SQL_GROUP_BY = /\bgroup\s+by\b/i;
const SQL_SELECT = /^\s*select\s/i;
const SQL_TABLE = /\sfrom\s+((?:\w+|[\x60"]\w+[\x60"])(?:\.(?:\w+|[\x60"]\w+[\x60"]))?)/i;
const SQL_LIMIT = /\blimit\b/i;
// Grouping turns the total into per-group counts, and a promise callback replaces the result.
const GROUPING_METHODS = new Set(['groupBy', 'groupByRaw', 'then', 'catch', 'finally']);
// Extra selected columns mean the first row's field may not be the count.
const KNEX_COLUMN_METHODS = new Set(['select', 'column', 'columns', 'distinct']);
const TOTAL_FIELD = 'total';
const TOTAL_INDEX = 1;
const ROWS_INDEX = 0;
const FIRST_ROW = 0;
const KNEX_COUNT_ALIAS = /^(?:[\w.]+|\*)\s+as\s+(\w+)$/i;
const PARENT_FILTER_KEY = /^(?:_?id|\w+Id|\w+_id)$/;
const SQL_PARENT_WHERE = /\bwhere\b[\s\S]*?\b(?:_?id|\w+Id|\w+_id)\s*=/i;
const BUILDER_WHERE_METHODS = new Set(['where', 'andWhere']);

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

function literalBuilderTable(call: CallExpression): string | undefined {
  for (let current: Expression = call; ts.isCallExpression(current);) {
    const callee = ts.skipOuterExpressions(current.expression);
    if (ts.isIdentifier(callee)) return stringValue(current.arguments[0]);
    if (!ts.isPropertyAccessExpression(callee)) return;
    if (callee.name.text === 'selectFrom' || callee.name.text === 'table' || callee.name.text === 'from')
      return stringValue(current.arguments[0]);
    current = ts.skipOuterExpressions(callee.expression);
  }
}

function pageQueryExecutes(
  call: CallExpression,
  packages: NonNullable<CountSite['pagePackages']>,
  context: RuleContext,
): boolean {
  const end = chainEnd(call);
  if (Array.isArray(packages) && packages.includes('kysely')) {
    const executes = end.expression;
    if (!ts.isPropertyAccessExpression(executes) || !KYSELY_EXECUTES.has(executes.name.text)) return false;
    if (!declaredInPackage(executes, context.checker, KYSELY)) return false;
  }
  const consumer = outerParentheses(end).parent;
  return (
    ts.isAwaitExpression(consumer) || ts.isReturnStatement(consumer) || awaitedPromiseGroupInput(end, context.checker)
  );
}

function builderChainFilter(end: CallExpression): { filter?: Expression; hasParentFilter?: boolean } {
  let filter: Expression | undefined;
  let hasParentFilter = false;
  for (let current: Expression = end; ts.isCallExpression(current);) {
    const callee = ts.skipOuterExpressions(current.expression);
    if (!ts.isPropertyAccessExpression(callee)) break;
    if (BUILDER_WHERE_METHODS.has(callee.name.text)) {
      const arg0 = argument(current, 0);
      if (arg0 && ts.isObjectLiteralExpression(arg0)) {
        filter ??= arg0;
      } else {
        const column = stringValue(arg0)?.split('.').pop();
        if (column && PARENT_FILTER_KEY.test(column)) hasParentFilter = true;
      }
    }
    current = ts.skipOuterExpressions(callee.expression);
  }
  return { filter, hasParentFilter: hasParentFilter || undefined };
}

function isEntityManagerMethod(method: Expression, checker: RuleContext['checker']): boolean {
  return Boolean(
    resolvedSymbol(method, checker)?.declarations?.some((declaration) => {
      const owner = declaration.parent;
      return (
        (ts.isClassDeclaration(owner) || ts.isInterfaceDeclaration(owner)) && owner.name?.text.endsWith('EntityManager')
      );
    }),
  );
}

function mikroPageTarget(call: CallExpression, context: RuleContext): Expression | undefined {
  const method = call.expression;
  if (!ts.isPropertyAccessExpression(method)) return;
  return isEntityManagerMethod(method, context.checker)
    ? argument(call, 0)
    : ts.skipOuterExpressions(method.expression);
}

function objectionPageTarget(call: CallExpression, context: RuleContext): Expression | undefined {
  for (let current: Expression = call; ts.isCallExpression(current);) {
    const method = ts.skipOuterExpressions(current.expression);
    if (!ts.isPropertyAccessExpression(method)) return;
    if (method.name.text === 'query' && declaredInPackage(method, context.checker, OBJECTION))
      return ts.skipOuterExpressions(method.expression);
    current = ts.skipOuterExpressions(method.expression);
  }
}

function samePageTarget(left: Expression, right: Expression, context: RuleContext): boolean {
  if (ts.isStringLiteralLike(left) && ts.isStringLiteralLike(right)) return left.text === right.text;
  if (ts.isIdentifier(left) && ts.isIdentifier(right)) {
    const symbol = resolvedSymbol(left, context.checker);
    return Boolean(symbol && symbol === resolvedSymbol(right, context.checker));
  }
  if (ts.isPropertyAccessExpression(left) && ts.isPropertyAccessExpression(right))
    return left.name.text === right.name.text && samePageTarget(left.expression, right.expression, context);
  return left.kind === ts.SyntaxKind.ThisKeyword && right.kind === ts.SyntaxKind.ThisKeyword;
}

function pagesSameLibraryModel(
  count: CallExpression,
  rows: CallExpression,
  packages: NonNullable<CountSite['pagePackages']>,
  context: RuleContext,
): boolean {
  const target =
    packages === 'mikro-orm'
      ? mikroPageTarget
      : Array.isArray(packages) && packages.includes('objection')
        ? objectionPageTarget
        : undefined;
  if (!target) return true;
  const countTarget = target(count, context);
  const rowsTarget = target(rows, context);
  return Boolean(countTarget && rowsTarget && samePageTarget(countTarget, rowsTarget, context));
}

function isGrouped(end: CallExpression): boolean {
  return chainMethods(end).some((name) => GROUPING_METHODS.has(name));
}

// `em.count(User, where)` or `repository.count(where)`, and `findAndCount` with its `[rows, total]`.
function mikroOrmCount(call: CallExpression, method: string, context: RuleContext): CountSite | undefined {
  if (method !== 'count' && method !== 'findAndCount') return;
  if (!isMikroOrmQueryMethod(call.expression, context.checker)) return;
  const filter = isEntityManagerMethod(call.expression, context.checker) ? argument(call, 1) : argument(call, 0);
  return method === 'count' ? { filter, pagePackages: 'mikro-orm' } : { filter, slots: [TOTAL_INDEX], listsRows: true };
}

// `Person.query().resultSize()`, and `page()` or `range()` with its `{ results, total }`.
function objectionCount(call: CallExpression, method: string, context: RuleContext): CountSite | undefined {
  const isPage = OBJECTION_PAGES.has(method) && call.arguments.length > 0;
  if (method !== 'resultSize' && !isPage) return;
  if (!declaredInPackage(call.expression, context.checker, OBJECTION)) return;
  const { filter, hasParentFilter } = builderChainFilter(chainEnd(call));
  return isPage
    ? { filter, hasParentFilter, slots: [TOTAL_FIELD], listsRows: true }
    : { filter, hasParentFilter, pagePackages: OBJECTION };
}

function knexCountAliases(call: CallExpression): string[] {
  if (call.arguments.length !== 1) return [];
  const arg0 = argument(call, 0);
  if (!arg0) return [];
  const textAlias = KNEX_COUNT_ALIAS.exec(stringValue(arg0) ?? '')?.[1];
  if (textAlias) return [textAlias];
  if (!ts.isObjectLiteralExpression(arg0)) return [];
  return arg0.properties.map((property) => propertyName(property)).filter((name): name is string => name !== undefined);
}

// `knex('users').count('* as total')`, whose rows hold the total; a grouped count is not a total.
function knexCount(call: CallExpression, method: string, context: RuleContext): CountSite | undefined {
  if (!KNEX_COUNTS.has(method)) return;
  const pagePackages = declaredInPackage(call.expression, context.checker, KNEX) ? KNEX : OBJECTION;
  if (pagePackages === OBJECTION && !declaredInPackage(call.expression, context.checker, OBJECTION)) return;
  const end = chainEnd(call);
  const methods = chainMethods(end);
  if (isGrouped(end) || methods.some((name) => KNEX_COLUMN_METHODS.has(name))) return;
  if (methods.filter((name) => KNEX_COUNTS.has(name)).length !== 1) return;
  const firstRow = methods[0] === 'first';
  if (methods.includes('first') && (!firstRow || end.arguments.length)) return;
  const slots: ResultSlot[] = firstRow ? [] : [FIRST_ROW];
  slots.push(...knexCountAliases(call));
  const { filter, hasParentFilter } = builderChainFilter(end);
  return {
    filter,
    hasParentFilter,
    resultCall: end,
    slots,
    pagePackages,
    pageTable: pagePackages === KNEX ? literalBuilderTable(end) : undefined,
  };
}

// `select((eb) => eb.fn.countAll().as('total'))`: the count is the only selected expression.
function selectsOnlyCount(select: CallExpression, count: CallExpression): boolean {
  const selector = select.arguments.length === 1 ? argument(select, 0) : undefined;
  if (!selector || !ts.isArrowFunction(selector)) return false;
  const body = ts.skipOuterExpressions(selector.body);
  const selection =
    ts.isArrayLiteralExpression(body) && body.elements.length === 1 ? ts.skipOuterExpressions(body.elements[0]) : body;
  const aliased = count.parent.parent;
  return (
    selection === count ||
    (ts.isCallExpression(aliased) && aliased.expression === count.parent && selection === aliased)
  );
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
  if (!selectsOnlyCount(select, call)) return;
  const end = chainEnd(select);
  const methods = chainMethods(end);
  if (methods.at(-1) !== 'selectFrom' || methods.filter((name) => name === 'select').length !== 1) return;
  if (methods.some((name) => name === 'selectAll' || name === 'clearSelect' || name === '$if' || name === '$call'))
    return;
  const callee = end.expression;
  const executes =
    ts.isPropertyAccessExpression(callee) &&
    KYSELY_EXECUTES.has(callee.name.text) &&
    declaredInPackage(callee, context.checker, KYSELY);
  if (!executes || isGrouped(end)) return;
  const aliasCall = call.parent.parent;
  const alias =
    ts.isCallExpression(aliasCall) &&
    ts.isPropertyAccessExpression(aliasCall.expression) &&
    aliasCall.expression.expression === call &&
    aliasCall.expression.name.text === 'as'
      ? stringValue(aliasCall.arguments[0])
      : undefined;
  const slots: ResultSlot[] = callee.name.text === 'execute' ? [FIRST_ROW] : [];
  if (alias) slots.push(alias);
  const { filter, hasParentFilter } = builderChainFilter(end);
  return { filter, hasParentFilter, resultCall: end, slots, pagePackages: KYSELY, pageTable: literalBuilderTable(end) };
}

function sqlText(call: CallExpression): string | undefined {
  const text = argument(call, 0);
  return text && ts.isStringLiteralLike(text) ? text.text : undefined;
}

function handlerRunsCall(handler: FunctionWithBody, matches: (call: CallExpression) => boolean): boolean {
  const visit = (node: Node): true | undefined => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node) && matches(node)) return true;
    return ts.forEachChild(node, visit);
  };
  return Boolean(visit(handler.body));
}

// A separate mysql2 read of the counted table limits its rows to one page.
function pagesWithSql(handler: FunctionWithBody, countText: string, context: RuleContext): boolean {
  const table = SQL_TABLE.exec(countText)?.[1];
  if (!table) return false;
  return handlerRunsCall(handler, (call) => {
    const method = call.expression;
    if (!ts.isPropertyAccessExpression(method) || !SQL_METHODS.has(method.name.text)) return false;
    const consumer = outerParentheses(call).parent;
    if (
      !ts.isAwaitExpression(consumer) &&
      !ts.isReturnStatement(consumer) &&
      !awaitedPromiseGroupInput(call, context.checker)
    )
      return false;
    const text = sqlText(call);
    return Boolean(
      text &&
      SQL_SELECT.test(text) &&
      SQL_LIMIT.test(text) &&
      !SQL_COUNT_ONLY.test(text) &&
      SQL_TABLE.exec(text)?.[1] === table &&
      declaredInPackage(method, context.checker, MYSQL2),
    );
  });
}

function mongoCursorIsRead(call: CallExpression, checker: RuleContext['checker']): boolean {
  const end = chainEnd(call);
  const method = end.expression;
  if (ts.isPropertyAccessExpression(method) && method.name.text === 'toArray') return true;
  const declaration = outerParentheses(end).parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== outerParentheses(end) ||
    !ts.isIdentifier(declaration.name)
  ) {
    return false;
  }
  return bindingUses(declaration, checker).some((use) => {
    const outer = outerParentheses(use);
    const parent = outer.parent;
    if (ts.isForOfStatement(parent) && parent.awaitModifier !== undefined && parent.expression === outer) return true;
    return ts.isPropertyAccessExpression(parent) && parent.expression === outer && parent.name.text === 'toArray';
  });
}

function readsMongoList(handler: FunctionWithBody, collection: Expression, context: RuleContext): boolean {
  const { checker } = context;
  const symbol = checker.getSymbolAtLocation(collection);
  if (!symbol) return false;
  return handlerRunsCall(handler, (call) => {
    const method = call.expression;
    if (
      !ts.isPropertyAccessExpression(method) ||
      method.name.text !== 'find' ||
      checker.getSymbolAtLocation(method.expression) !== symbol ||
      !declaredInPackage(method, checker, MONGODB)
    )
      return false;
    return mongoCursorIsRead(call, checker);
  });
}

// `pool.query('SELECT COUNT(*) AS total FROM users')`, which resolves to `[rows, fields]`.
function mysqlCount(
  call: CallExpression,
  method: string,
  handler: FunctionWithBody,
  context: RuleContext,
): CountSite | undefined {
  const text = SQL_METHODS.has(method) ? sqlText(call) : undefined;
  const count = text && SQL_COUNT_ONLY.exec(text);
  if (!text || !count || SQL_GROUP_BY.test(text)) return;
  if (!declaredInPackage(call.expression, context.checker, MYSQL2)) return;
  const alias = count[1]?.replaceAll(/^[\x60"]|[\x60"]$/g, '');
  const slots: ResultSlot[] = [ROWS_INDEX, FIRST_ROW];
  if (alias) slots.push(alias);
  return {
    slots,
    hasParentFilter: SQL_PARENT_WHERE.test(text) || undefined,
    listsRows: pagesWithSql(handler, text, context),
  };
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
    return { filter: argument(call, 0), listsRows: readsMongoList(handler, callee.expression, context) };
  }
  return (
    mikroOrmCount(call, method, context) ??
    objectionCount(call, method, context) ??
    knexCount(call, method, context) ??
    kyselyCount(call, method, context) ??
    mysqlCount(call, method, handler, context)
  );
}

export { chainEnd, libraryCountSite, literalBuilderTable, pageQueryExecutes, pagesSameLibraryModel };
export type { CountSite, ResultSlot };
