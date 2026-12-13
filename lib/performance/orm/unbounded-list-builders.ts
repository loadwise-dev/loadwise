// unbounded-list-query for query builders and raw drivers that carry no schema: Knex, Objection,
// Kysely, the MongoDB driver, mysql2 and better-sqlite3. Without a schema a filter on a unique
// column cannot be told apart from a list filter, so these findings are contextual.
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { declaredInPackage, initializerOf, propertyName } from '../schema/ts-helpers.js';
import { identifiersNamed, reachesResponse } from '../request/request-handlers.js';
import { mainStatement, sqlCodeWithIdentifiers } from './sql-statement-text.js';
import type { CallExpression, Expression, Identifier, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';
import type { RequestHandlerFunction } from '../types/request-handler.js';

/** A list query with no row limit, shaped like the list queries of unbounded-list-queries.ts. */
interface BuilderListQuery {
  label: string;
  top: CallExpression;
  reportNode: Node;
  reason: string;
  /** The id list a MongoDB `_id: { $in }` filter matches, which caps the rows at its length. */
  idList?: Expression;
  intersectingIdLists?: readonly Expression[];
  alternativeIdLists?: readonly Expression[];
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
  'orWhereIn',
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
// `skip` drops the first rows and still returns all the others.
const MONGODB_CURSOR_STEPS = new Set([
  'sort',
  'skip',
  'project',
  'hint',
  'comment',
  'maxTimeMS',
  'collation',
  'allowDiskUse',
]);
const AGGREGATE_CALL = /\b(?:count|countAll|countDistinct|sum|avg|min|max)\s*\(|\bfn\s*\./i;
// `where('id', x)`, `where('users.id', '=', x)` and `where({ id })`: one row.
const ID_COLUMN = /^(?:\w+\.)?id$/i;
// Operators that keep an id filter to the rows it names: one row, or the listed ones.
const ID_PIN_OPERATORS = new Set(['=', '==', 'in']);
const SQL_SELECT = /^\s*select\b/i;
const SQL_WITH = /^\s*with\b/i;
const SQL_LIMIT = /\blimit\b|\bfetch\s+(?:first|next)\b/i;
// `SELECT 1` or `SELECT now()` reads no table and returns one row.
const SQL_FROM = /\bfrom\b/i;
const SUBQUERY_START = /^\s*(?:select|with)\b/i;
const DERIVED_FROM = /\bfrom\s*$/i;
const CTE_START = /^\s*with\s+(?:recursive\s+)?/i;
const CTE_NAME_AS = /^\s*([\w$]+|"[\w$]+"|"")\s*(?:\([^()]*\)\s*)?as\s+(?:not\s+)?(?:materialized\s+)?\(/i;
const SOLE_CTE_SOURCE =
  /\bfrom\s+([\w$]+|"[\w$]+")(?:\s+(?:as\s+)?(?:[\w$]+|"[\w$]+"|""))?\s*(?:where\b|group\s+by\b|having\b|order\s+by\b|limit\b|fetch\b|(?:;\s*)?$)/i;
const SOLE_DERIVED_SOURCE =
  /\bfrom\s*\(\)(?:\s+(?:as\s+)?(?:[\w$]+|"[\w$]+"|""))?\s*(?:where\b|group\s+by\b|having\b|order\s+by\b|limit\b|fetch\b|(?:;\s*)?$)/i;
const SQL_AGGREGATE = /\b(?:count|sum|avg|min|max)\s*\(|\bgroup\s+by\b|\bdistinct\s+on\b/i;
const SQL_PINNED_ROW = /\bwhere\s+(?:(?:[\w$]+|"[\w$]+")\.)?(?:id|"id")\s*=\s*(?:\$\d+|\?|[:@$]\w+)/i;
const SQL_WHERE_CLAUSE =
  /\bwhere\b([\s\S]*?)(?=\bgroup\s+by\b|\bhaving\b|\border\s+by\b|\blimit\b|\bfetch\b|\bfor\s+(?:update|share)\b|\bunion\b|;|$)/i;
const SQL_AND_PINNED_ROW = /\band\s+(?:(?:[\w$]+|"[\w$]+")\.)?(?:id|"id")\s*=\s*(?:\$\d+|\?|[:@$]\w+)/i;
// An `or`, or a `not (...)` around the conjuncts, can match rows the id conjunct does not.
const SQL_WIDENING = /\bor\b|\bnot\s*\(/i;
const SQL_ID_IN_SUBQUERY = /\bwhere\s+(?:(?:[\w$]+|"[\w$]+")\.)?(?:id|"id")\s+in\s*\(/i;

type SqlDialect = 'postgres' | 'mysql' | 'sqlite';

function normalizeSqlIdentifier(identifier: string, dialect: SqlDialect): string {
  const unquoted = identifier.startsWith('"') && identifier.endsWith('"') ? identifier.slice(1, -1) : identifier;
  if (dialect === 'postgres' && identifier.startsWith('"')) return unquoted;
  return unquoted.toLowerCase();
}

// A subquery's row bound is relevant only when it is the outer SELECT's sole source.
function withoutInnerQueries(sql: string, preserveDerivedSource = false): string {
  let depth = 0;
  let hiddenAt = 0;
  let output = '';
  for (let index = 0; index < sql.length; index++) {
    const character = sql[index];
    if (character === '(') {
      depth++;
      const isPreserved = preserveDerivedSource && depth === 1 && DERIVED_FROM.test(output);
      if (!hiddenAt && !isPreserved && SUBQUERY_START.test(sql.slice(index + 1))) {
        hiddenAt = depth;
        output += '()';
      }
    } else if (character === ')') {
      const closesInnerQuery = hiddenAt === depth;
      depth--;
      if (closesInnerQuery) {
        hiddenAt = 0;
        continue;
      }
    }
    if (!hiddenAt) output += character;
  }
  return output;
}

function balancedParenEnd(sql: string, openIndex: number): number | undefined {
  let depth = 0;
  for (let index = openIndex; index < sql.length; index++) {
    if (sql[index] === '(') depth++;
    else if (sql[index] === ')') {
      depth--;
      if (depth === 0) return index + 1;
    }
  }
  return undefined;
}

interface CteDefinition {
  body: string;
}

function extractCtes(
  code: string,
  dialect: SqlDialect,
): { ctes: Map<string, CteDefinition>; main: string | undefined } | undefined {
  const startMatch = CTE_START.exec(code);
  if (!startMatch) return;
  let cursor = startMatch[0].length;
  const ctes = new Map<string, CteDefinition>();
  let duplicate = false;
  for (;;) {
    const nameMatch = CTE_NAME_AS.exec(code.slice(cursor));
    if (!nameMatch) return;
    const openParen = cursor + nameMatch[0].length - 1;
    const closeParen = balancedParenEnd(code, openParen);
    if (closeParen === undefined) return;
    const name = normalizeSqlIdentifier(nameMatch[1], dialect);
    if (ctes.has(name)) duplicate = true;
    ctes.set(name, { body: code.slice(openParen + 1, closeParen - 1) });
    cursor = closeParen;
    while (cursor < code.length && /\s/.test(code[cursor])) cursor++;
    if (code[cursor] !== ',') break;
    cursor++;
  }
  return { ctes, main: duplicate ? undefined : code.slice(cursor).trim() };
}

const SQL_WORK_BUDGET = 256;

interface SqlAnalysisState {
  dialect: SqlDialect;
  visited: Set<CteDefinition>;
  memo: WeakMap<ReadonlyMap<string, CteDefinition>, Map<string, boolean>>;
  remaining: number;
}

function resolveCtesAndMain(
  code: string,
  outerCtes: ReadonlyMap<string, CteDefinition>,
  dialect: SqlDialect,
): { ctes: ReadonlyMap<string, CteDefinition>; main: string | undefined } {
  if (!SQL_WITH.test(code)) return { ctes: outerCtes, main: code };
  const parsed = extractCtes(code, dialect);
  if (!parsed) return { ctes: outerCtes, main: mainStatement(code, true) };
  return {
    ctes: outerCtes.size ? new Map([...outerCtes, ...parsed.ctes]) : parsed.ctes,
    main: parsed.main,
  };
}

function isBoundedByIdSubquery(
  main: string,
  outer: string,
  ctes: ReadonlyMap<string, CteDefinition>,
  state: SqlAnalysisState,
): boolean {
  if (/\bwhere\b[\s\S]*\bor\b/i.test(outer)) return false;
  const idInMatch = SQL_ID_IN_SUBQUERY.exec(main);
  if (!idInMatch) return false;
  const openParen = idInMatch.index + idInMatch[0].length - 1;
  const closeParen = balancedParenEnd(main, openParen);
  return closeParen !== undefined && !isUnboundedSql(main.slice(openParen + 1, closeParen - 1), ctes, state);
}

function isBoundedBySoleCte(outer: string, ctes: ReadonlyMap<string, CteDefinition>, state: SqlAnalysisState): boolean {
  const rawCteName = SOLE_CTE_SOURCE.exec(outer)?.[1];
  const cteName = rawCteName && normalizeSqlIdentifier(rawCteName, state.dialect);
  const cteDef = cteName ? ctes.get(cteName) : undefined;
  if (!cteName || cteDef === undefined || state.visited.has(cteDef)) return false;
  let ctesMemo = state.memo.get(ctes);
  let unbounded = ctesMemo?.get(cteName);
  if (unbounded === undefined) {
    state.visited.add(cteDef);
    unbounded = isUnboundedSql(cteDef.body, ctes, state);
    state.visited.delete(cteDef);
    if (!ctesMemo) {
      ctesMemo = new Map();
      state.memo.set(ctes, ctesMemo);
    }
    ctesMemo.set(cteName, unbounded);
  }
  return !unbounded;
}

// `where org_id = $1 and id = $2`: a tenant-scoped primary-key lookup returns one row.
function pinsRowInConjunction(scope: string): boolean {
  const clause = SQL_WHERE_CLAUSE.exec(scope)?.[1];
  return clause !== undefined && !SQL_WIDENING.test(clause) && SQL_AND_PINNED_ROW.test(clause);
}

function isUnboundedSql(code: string, outerCtes: ReadonlyMap<string, CteDefinition>, state: SqlAnalysisState): boolean {
  if (state.remaining <= 0) return false;
  state.remaining--;
  const { ctes, main } = resolveCtesAndMain(code, outerCtes, state.dialect);
  if (main === undefined || !SQL_SELECT.test(main)) return false;
  const outer = withoutInnerQueries(main);
  if (!SQL_FROM.test(outer)) return false;
  const boundScope = SOLE_DERIVED_SOURCE.test(outer) ? withoutInnerQueries(main, true) : outer;
  if (SQL_LIMIT.test(boundScope) || SQL_AGGREGATE.test(boundScope) || SQL_PINNED_ROW.test(boundScope)) return false;
  if (pinsRowInConjunction(boundScope)) return false;
  if (isBoundedByIdSubquery(main, outer, ctes, state)) return false;
  return !isBoundedBySoleCte(outer, ctes, state);
}

// A SELECT, or a `WITH ... SELECT`, whose code has no limit, no aggregate and no `where id = ?`.
// Comments and quoted text are dropped first. A limit or aggregate inside an unused CTE body does
// not bound the outer query, while a sole referenced CTE preserves its bound.
function isUnboundedSelect(text: string, dialect: SqlDialect = 'postgres'): boolean {
  return isUnboundedSql(sqlCodeWithIdentifiers(text, dialect === 'mysql'), new Map(), {
    dialect,
    visited: new Set(),
    memo: new WeakMap(),
    remaining: SQL_WORK_BUDGET,
  });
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

// `where('id', '!=', x)` or `where('id', '>', x)` still lists rows; an operator that is not a
// literal is not judged.
function isListingOperator(operator: Expression | undefined): boolean {
  const value = unwrap(operator);
  return !!value && ts.isStringLiteralLike(value) && !ID_PIN_OPERATORS.has(value.text.toLowerCase());
}

function builderIdList(step: ChainStep): Expression | undefined {
  const [column, operator, values] = step.call.arguments;
  if (!isIdColumn(column)) return;
  if (step.name === 'whereIn') return operator;
  if (step.name !== 'where' && step.name !== 'andWhere') return;
  const comparison = unwrap(operator);
  if (comparison && ts.isStringLiteralLike(comparison) && comparison.text.toLowerCase() === 'in') return values;
}

function pinsIdRow(step: ChainStep): boolean {
  // `whereNot('id', x)` and `whereNot({ id })` exclude one row and list the rest.
  if (!step.name.startsWith('where') || step.name.startsWith('whereNot')) return false;
  const list = unwrap(builderIdList(step));
  if (list) return ts.isArrayLiteralExpression(list) && !list.elements.some(ts.isSpreadElement);
  const [first, operator] = step.call.arguments;
  const filter = unwrap(first);
  if (filter && ts.isObjectLiteralExpression(filter)) {
    return filter.properties.some((property) => ID_COLUMN.test(propertyName(property) ?? ''));
  }
  if (step.call.arguments.length === 3 && isListingOperator(operator)) return false;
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

function builderQuery(
  label: string,
  top: CallExpression,
  reportNode: Node,
  steps: readonly ChainStep[],
): BuilderListQuery | undefined {
  const idLists = steps.map(builderIdList).filter((value) => value !== undefined);
  const query = listQuery(label, top, reportNode);
  const alternatives = steps.filter((step) => step.name === 'orWhere' || step.name === 'orWhereIn');
  if (alternatives.length) {
    // `steps` is reversed (chain top to root); an ID list chained after `orWhere` is ambiguous.
    const lastAltIndex = Math.max(...alternatives.map((step) => steps.indexOf(step)));
    if (idLists.length > 1 && steps.some((step, index) => index < lastAltIndex && builderIdList(step) !== undefined)) {
      return;
    }
    const normalized = alternatives.map((step) => ({ ...step, name: step.name === 'orWhereIn' ? 'whereIn' : 'where' }));
    const rawAltIdLists = normalized.map(builderIdList);
    const allIdAlternatives = normalized.every((step, index) => pinsIdRow(step) || rawAltIdLists[index] !== undefined);
    if (!idLists.length || !allIdAlternatives) return query;
    const altIdLists = rawAltIdLists.filter((value) => value !== undefined);
    if (altIdLists.length) {
      return idLists.length > 1
        ? { ...query, intersectingIdLists: idLists, alternativeIdLists: altIdLists }
        : { ...query, alternativeIdLists: [...idLists, ...altIdLists] };
    }
  }
  if (idLists.length <= 1) return { ...query, idList: idLists[0] };
  return { ...query, intersectingIdLists: idLists };
}

// `await knex('users')`: a bare table read with no step at all selects every row.
function knexTableList(call: CallExpression, context: PerformanceRuleContext): BuilderListQuery | undefined {
  if (call.arguments.length !== 1 || !isChainTop(call) || isHeldBuilder(call)) return;
  if (!context.isPackageType(call.expression, ['knex'], ['Knex'])) return;
  return listQuery('This Knex query', call, call.expression);
}

// `knex('users').where(...)` or `knex.select('*').from('users')`.
const knexList: BuilderListRecogniser = (call, access, context) => {
  if (!KNEX_LIST_STEPS.has(access.name.text) || !isChainTop(call) || isHeldBuilder(call)) return;
  if (!declaredInPackage(access, context.checker, ['knex'])) return;
  const { steps, root } = builderChain(call);
  if (!listsRows(steps, KNEX_LIST_STEPS)) return;
  const fromTable = ts.isCallExpression(root) && context.isPackageType(root.expression, ['knex'], ['Knex']);
  if (!fromTable && !steps.some((step) => step.name === 'from')) return;
  return builderQuery('This Knex query', call, access.name, steps);
};

// `Person.query().where(...)`: Objection's static `query()` on a model class.
const objectionList: BuilderListRecogniser = (call, access, context) => {
  const method = access.name.text;
  if ((method !== 'query' && !OBJECTION_LIST_STEPS.has(method)) || !isChainTop(call) || isHeldBuilder(call)) return;
  const { steps } = builderChain(call);
  const rootStep = steps.at(-1);
  if (!rootStep || rootStep.name !== 'query') return;
  if (!declaredInPackage(rootStep.access, context.checker, ['objection'])) return;
  const filters = steps.slice(0, -1);
  if (!listsRows(filters, OBJECTION_LIST_STEPS)) return;
  return builderQuery('This Objection query', call, access.name, filters);
};

// `db.selectFrom('users').selectAll().execute()`.
const kyselyList: BuilderListRecogniser = (call, access, context) => {
  if (access.name.text !== 'execute' || !declaredInPackage(access, context.checker, ['kysely'])) return;
  const { steps } = builderChain(call);
  const rootStep = steps.at(-1);
  if (!rootStep || rootStep.name !== 'selectFrom') return;
  const filters = steps.slice(1, -1);
  if (!listsRows(filters, KYSELY_LIST_STEPS)) return;
  return builderQuery('selectFrom().execute()', call, access.name, filters);
};

// A filter on `_id` returns at most as many documents as it lists.
function filtersById(filter: Expression | undefined): boolean {
  const literal = unwrap(filter);
  if (!literal) return false;
  if (!ts.isObjectLiteralExpression(literal)) return true;
  if (literal.properties.some(ts.isSpreadAssignment)) return true;
  const id = literal.properties.find((property) => propertyName(property) === '_id');
  if (!id) return false;
  if (!ts.isPropertyAssignment(id)) return true;
  const value = unwrap(id.initializer);
  if (!ts.isObjectLiteralExpression(value)) return true;
  const keys = value.properties.map(propertyName);
  if (keys.includes('$eq') || keys.includes('$in')) return true;
  return !keys.some((key) => key?.startsWith('$'));
}

// A known fixed-size array bounds the rows, even when its individual IDs come from a request.
function mongoIdList(filter: Expression | undefined): Expression | undefined {
  const literal = unwrap(filter);
  if (!literal || !ts.isObjectLiteralExpression(literal) || literal.properties.some(ts.isSpreadAssignment)) return;
  const id = literal.properties.findLast((property) => propertyName(property) === '_id');
  const value = id && ts.isPropertyAssignment(id) ? unwrap(id.initializer) : undefined;
  if (!value || !ts.isObjectLiteralExpression(value) || value.properties.some(ts.isSpreadAssignment)) return;
  if (value.properties.some((property) => propertyName(property) === '$eq')) return;
  const operator = value.properties.findLast((property) => propertyName(property) === '$in');
  if (!operator) return;
  if (ts.isShorthandPropertyAssignment(operator)) return operator.name;
  if (!ts.isPropertyAssignment(operator)) return;
  const array = unwrap(operator.initializer);
  if (!ts.isArrayLiteralExpression(array) || array.elements.some(ts.isSpreadElement)) return operator.initializer;
}

// A zero limit is unlimited. An undefined find option omits the limit.
function includesUnboundedMongoLimit(type: TypeAdapter, optional: boolean): boolean {
  if (type.isUnion()) return type.types?.some((member) => includesUnboundedMongoLimit(member, optional)) ?? false;
  if (optional && type.flags & ts.TypeFlags.Undefined) return true;
  return type.isNumberLiteral() && type.value === 0;
}

function hasUnboundedMongoLimit(
  expression: Expression | undefined,
  checker: CheckerAdapter,
  optional = false,
): boolean {
  const value = unwrap(expression);
  if (!value) return false;
  const useSiteType = checker.getTypeAtLocation(value);
  if (includesUnboundedMongoLimit(useSiteType, optional)) return true;
  if (!(useSiteType.flags & ts.TypeFlags.Number)) return false;
  const initializer = ts.isIdentifier(value) ? constInitializer(value, checker) : undefined;
  return !!initializer && includesUnboundedMongoLimit(checker.getTypeAtLocation(initializer), optional);
}

function lacksMongoLimit(options: Expression | undefined, checker: CheckerAdapter): boolean {
  const literal = unwrap(options);
  if (!literal) return true;
  if (!ts.isObjectLiteralExpression(literal) || literal.properties.some(ts.isSpreadAssignment)) return false;
  const limit = literal.properties.findLast((property) => propertyName(property) === 'limit');
  if (!limit) return true;
  if (ts.isShorthandPropertyAssignment(limit)) return hasUnboundedMongoLimit(limit.name, checker, true);
  return ts.isPropertyAssignment(limit) && hasUnboundedMongoLimit(limit.initializer, checker, true);
}

// `collection.find(filter).sort(...).toArray()`.
const mongodbList: BuilderListRecogniser = (call, access, context) => {
  if (access.name.text !== 'toArray' || !declaredInPackage(access, context.checker, MONGODB_PACKAGES)) return;
  const { steps } = builderChain(call);
  const find = steps.at(-1);
  if (!find || find.name !== 'find') return;
  const modifiers = steps.slice(1, -1);
  if (!modifiers.every((step) => step.name === 'limit' || MONGODB_CURSOR_STEPS.has(step.name))) return;
  if (!declaredInPackage(find.access, context.checker, MONGODB_PACKAGES)) return;
  const [filter, options] = find.call.arguments;
  const idList = mongoIdList(filter);
  const limit = modifiers.find((step) => step.name === 'limit');
  if (
    limit
      ? !hasUnboundedMongoLimit(limit.call.arguments[0], context.checker)
      : !lacksMongoLimit(options, context.checker)
  )
    return;
  if (filter && !idList && filtersById(filter)) return;
  return { ...listQuery('find().toArray()', call, access.name), idList };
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
  if (!text || !ts.isStringLiteralLike(text) || !isUnboundedSelect(text.text, 'mysql')) return;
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
  if (text === undefined || !isUnboundedSelect(text, 'sqlite')) return;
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

export { builderListRecognisers, filtersById, isUnboundedSelect, knexTableList, mongoIdList, NO_SCHEMA_REASON };
