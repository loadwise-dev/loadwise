// list-count-per-request count sites for MikroORM, Knex, Kysely, Objection, mysql2 and the MongoDB
// driver. Each needs type evidence that the call belongs to the library.
import { ts } from '../engine/compiler.js';
import { declaredInPackage, propertyName, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { awaitedPromiseGroupInput, outerParentheses } from '../analysis/call-syntax.js';
import { isMikroOrmQueryMethod } from '../orm/mikro-orm-packages.js';
import { bindingUses } from '../request/http-options-writes.js';
import { insideUnusedLocalFunction } from '../query-loops/guard-queries.js';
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
  // The count site is a lazy query builder whose SQL runs only when awaited/consumed.
  isLazyBuilder?: boolean;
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
const SQL_GROUP_BY = /\bgroup\s+by\b/i;
const SQL_SELECT = /^\s*select\s/i;
const SQL_FROM_TABLE = /^from\s+((?:\w+|[\x60"]\w+[\x60"])(?:\.(?:\w+|[\x60"]\w+[\x60"]))?)/i;
const SQL_SELECT_COUNT_START = /^\s*select\s+count\s*\(/i;
const SQL_COUNT_FROM_TAIL = /^(?:\s+(?:as\s+)?([\w`"]+))?\s+from\b/i;

function skipSqlQuoted(text: string, index: number, quote: string): number {
  let i = index + 1;
  while (i < text.length) {
    if (text[i] === '\\' || (text[i] === quote && text[i + 1] === quote)) {
      i += 2;
      continue;
    }
    if (text[i] === quote) return i + 1;
    i += 1;
  }
  return text.length;
}

function skipSqlStringOrComment(text: string, index: number): number | undefined {
  const ch = text[index];
  if (ch === "'" || ch === '"' || ch === '`') return skipSqlQuoted(text, index, ch);
  if (ch === '-' && text[index + 1] === '-') {
    const newline = text.indexOf('\n', index + 2);
    return newline === -1 ? text.length : newline + 1;
  }
  if (ch === '/' && text[index + 1] === '*') {
    const end = text.indexOf('*/', index + 2);
    return end === -1 ? text.length : end + 2;
  }
  return undefined;
}

// Matches `SELECT COUNT(...) [AS alias] FROM ...` with balanced parentheses.
function sqlCountOnly(text: string): { alias?: string } | undefined {
  const start = SQL_SELECT_COUNT_START.exec(text);
  if (!start) return;
  let depth = 1;
  let i = start[0].length;
  while (i < text.length && depth > 0) {
    const skipped = skipSqlStringOrComment(text, i);
    if (skipped !== undefined) {
      i = skipped;
      continue;
    }
    if (text[i] === '(') depth += 1;
    else if (text[i] === ')') depth -= 1;
    i += 1;
  }
  if (depth !== 0) return;
  const tail = SQL_COUNT_FROM_TAIL.exec(text.slice(i));
  if (!tail) return;
  return { alias: tail[1]?.replaceAll(/^[\x60"]|[\x60"]$/g, '') };
}

// Reads the table name from the top-level FROM clause, ignoring literals, comments, and subqueries.
function sqlFromTable(text: string): string | undefined {
  let depth = 0;
  for (let i = 0; i < text.length;) {
    const skipped = skipSqlStringOrComment(text, i);
    if (skipped !== undefined) {
      i = skipped;
      continue;
    }
    const ch = text[i];
    if (ch === '(') {
      depth += 1;
      i += 1;
      continue;
    }
    if (ch === ')') {
      if (depth > 0) depth -= 1;
      i += 1;
      continue;
    }
    if (depth === 0 && (i === 0 || !/[\w$"`]/.test(text[i - 1]))) {
      const match = SQL_FROM_TABLE.exec(text.slice(i));
      if (match) return match[1];
    }
    i += 1;
  }
  return undefined;
}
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
    const arg0 = BUILDER_WHERE_METHODS.has(callee.name.text) ? argument(current, 0) : undefined;
    current = ts.skipOuterExpressions(callee.expression);
    if (!arg0) continue;
    if (ts.isObjectLiteralExpression(arg0)) {
      filter ??= arg0;
      continue;
    }
    const column = stringValue(arg0)?.split('.').pop();
    if (column && PARENT_FILTER_KEY.test(column)) hasParentFilter = true;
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
    ? { filter, hasParentFilter, slots: [TOTAL_FIELD], listsRows: true, isLazyBuilder: true }
    : { filter, hasParentFilter, pagePackages: OBJECTION, isLazyBuilder: true };
}

function knexCountAliases(call: CallExpression): string[] {
  if (call.arguments.length === 0) return ['count'];
  if (call.arguments.length !== 1) return [];
  const arg0 = argument(call, 0);
  if (!arg0) return [];
  const text = stringValue(arg0);
  if (text !== undefined) return [KNEX_COUNT_ALIAS.exec(text)?.[1] ?? 'count'];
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
    isLazyBuilder: true,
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

function kyselyExecuteEnd(end: CallExpression, checker: RuleContext['checker']): CallExpression | undefined {
  const callee = end.expression;
  if (
    ts.isPropertyAccessExpression(callee) &&
    KYSELY_EXECUTES.has(callee.name.text) &&
    declaredInPackage(callee, checker, KYSELY)
  ) {
    return end;
  }
  const outer = outerParentheses(end);
  const declaration = outer.parent;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== outer ||
    !ts.isIdentifier(declaration.name)
  ) {
    return;
  }
  for (const use of bindingUses(declaration, checker)) {
    const useOuter = outerParentheses(use);
    const parent = useOuter.parent;
    if (!ts.isPropertyAccessExpression(parent) || parent.expression !== useOuter) continue;
    const next = outerParentheses(parent).parent;
    if (!ts.isCallExpression(next) || next.expression !== outerParentheses(parent)) continue;
    const useEnd = chainEnd(next);
    const endCallee = useEnd.expression;
    if (
      ts.isPropertyAccessExpression(endCallee) &&
      KYSELY_EXECUTES.has(endCallee.name.text) &&
      declaredInPackage(endCallee, checker, KYSELY)
    ) {
      return useEnd;
    }
  }
}

const KYSELY_PROJECTION_MODIFIERS = new Set(['select', 'selectAll', 'clearSelect', '$if', '$call']);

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
  const builderEnd = chainEnd(select);
  const methods = chainMethods(builderEnd);
  if (methods.at(-1) !== 'selectFrom' || methods.filter((name) => name === 'select').length !== 1) return;
  if (methods.some((name) => name === 'selectAll' || name === 'clearSelect' || name === '$if' || name === '$call'))
    return;
  const end = kyselyExecuteEnd(builderEnd, context.checker);
  if (!end || isGrouped(end) || isGrouped(builderEnd)) return;
  if (end !== builderEnd && chainMethods(end).some((name) => KYSELY_PROJECTION_MODIFIERS.has(name))) return;
  const callee = end.expression;
  if (!ts.isPropertyAccessExpression(callee)) return;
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
  return {
    filter,
    hasParentFilter,
    resultCall: end,
    slots,
    pagePackages: KYSELY,
    pageTable: literalBuilderTable(builderEnd),
  };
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
  const table = sqlFromTable(countText);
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
      !sqlCountOnly(text) &&
      !SQL_GROUP_BY.test(text) &&
      sqlFromTable(text) === table &&
      declaredInPackage(method, context.checker, MYSQL2),
    );
  });
}

function mongoCursorIsRead(call: CallExpression, checker: RuleContext['checker'], handler: FunctionWithBody): boolean {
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
    if (!ts.findAncestor(use, (node) => node === handler)) return false;
    if (insideUnusedLocalFunction(use, handler, checker)) return false;
    const outer = outerParentheses(use);
    const parent = outer.parent;
    if (ts.isForOfStatement(parent) && parent.awaitModifier !== undefined && parent.expression === outer) return true;
    if (!ts.isPropertyAccessExpression(parent) || parent.expression !== outer || parent.name.text !== 'toArray')
      return false;
    const accessOuter = outerParentheses(parent);
    return ts.isCallExpression(accessOuter.parent) && accessOuter.parent.expression === accessOuter;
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
    return mongoCursorIsRead(call, checker, handler);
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
  const count = text ? sqlCountOnly(text) : undefined;
  if (!text || !count || SQL_GROUP_BY.test(text)) return;
  if (!declaredInPackage(call.expression, context.checker, MYSQL2)) return;
  const slots: ResultSlot[] = [ROWS_INDEX, FIRST_ROW];
  if (count.alias) slots.push(count.alias);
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
    if (insideUnusedLocalFunction(call, handler, context.checker)) return;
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

function kyselySelectsOnlyCount(selectCall: CallExpression, checker: RuleContext['checker']): boolean {
  let hasCount = false;
  const findCount = (node: Node): void => {
    if (hasCount) return;
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      KYSELY_COUNTS.has(node.expression.name.text) &&
      declaredInPackage(node.expression, checker, KYSELY) &&
      selectsOnlyCount(selectCall, node)
    ) {
      hasCount = true;
      return;
    }
    ts.forEachChild(node, findCount);
  };
  findCount(selectCall);
  return hasCount;
}

function isAggregateCountChain(
  end: CallExpression,
  packages: NonNullable<CountSite['pagePackages']>,
  context: RuleContext,
): boolean {
  if (!Array.isArray(packages)) return false;
  const methods = chainMethods(end);
  if (packages.includes('knex') || packages.includes('objection')) {
    if (methods.includes('first') || methods.includes('resultSize')) return true;
    return methods.some((name) => KNEX_COUNTS.has(name)) && !methods.some((name) => KNEX_COLUMN_METHODS.has(name));
  }
  if (!packages.includes('kysely')) return false;
  if (methods.some((name) => name === 'selectAll' || name === 'clearSelect')) return false;
  for (let current: Expression = end; ts.isCallExpression(current);) {
    const callee = ts.skipOuterExpressions(current.expression);
    if (!ts.isPropertyAccessExpression(callee)) break;
    if (callee.name.text === 'select' && kyselySelectsOnlyCount(current, context.checker)) return true;
    current = ts.skipOuterExpressions(callee.expression);
  }
  return false;
}

export {
  chainEnd,
  isAggregateCountChain,
  libraryCountSite,
  literalBuilderTable,
  pageQueryExecutes,
  pagesSameLibraryModel,
};
export type { CountSite, ResultSlot };
