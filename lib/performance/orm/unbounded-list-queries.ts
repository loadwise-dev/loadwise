// A list query with no row limit whose rows are returned from a request handler: the response grows
// with the table.
import { ts } from '../engine/compiler.js';
import { constInitializer, unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { prismaModelName } from './prisma.js';
import { MONGOOSE_CHAIN_STEPS, isIdListOperator } from './unbounded-list-chain.js';
import { supabaseRead } from '../datastores/supabase.js';
import { methodOwner } from './orm-owners.js';
import { isDrizzleRelationalList } from './drizzle.js';
import { builderListRecognisers, isUnboundedSelect, knexTableList } from './unbounded-list-builders.js';
import {
  RULE_ID,
  PG_PACKAGES,
  PG_RECEIVERS,
  SEQUELIZE_PACKAGES,
  calledProjectMethod,
  checkHandlerLimit,
  checkLimitOneHop,
  checkSearchWindow,
  limitValue,
} from './unbounded-list-page-size.js';
import { querySite } from '../schema/query-sites.js';
import { declaredInPackage, propertyName, objectProperty } from '../schema/ts-helpers.js';
import { drizzleColumn } from '../schema/drizzle-schema.js';
import {
  enclosingRequestHandler,
  isFunctionLikeDeclaration,
  reachesResponse,
  isUserScopedQuery,
  USER_SCOPED_REASON,
} from '../request/request-handlers.js';
import { traceInputs, boundOf, requestInputOf, leafName } from '../request/request-inputs.js';
import { consumesLazyQuery } from '../query-loops/query-results.js';
import type {
  CallExpression,
  Expression,
  FunctionLikeDeclaration,
  Node,
  ParameterDeclaration,
  PropertyAccessExpression,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { RequestHandlerFunction } from '../types/request-handler.js';
import type { SchemaTable } from '../types/schema-model.js';

/**
 * A list query that has no row limit; `top` is the call whose result is returned, `idList` the ids
 * it is matched against.
 */
interface ListQuery {
  label: string;
  top: CallExpression;
  reportNode: Node;
  idList?: Expression;
  intersectingIdLists?: readonly Expression[];
  alternativeIdLists?: readonly Expression[];
  reason?: string;
  reaches?: (handler: RequestHandlerFunction) => boolean;
}

type ListRecogniser = (
  call: CallExpression,
  access: PropertyAccessExpression,
  context: PerformanceRuleContext,
) => ListQuery | undefined;

/** The method steps and string arguments of one builder chain. */
interface BuilderChain {
  methods: Set<string>;
  strings: string[];
  root: Expression;
}

/** Where a service method reads a request value from: the position of the parameter. */
interface ParameterPosition {
  parameterIndex: number;
}

const TYPEORM_LIST_METHODS = new Set(['find', 'findBy']);
const SEQUELIZE_LIST_METHODS = new Set(['findAll', 'findAndCountAll']);
const MIKRO_ORM_CORE = ['@mikro-orm/core'];
const BUILDER_LIMITS = new Set(['take', 'limit']);
const DRIZZLE_SELECTS = new Set(['select', 'selectDistinct']);
const DRIZZLE_CHAIN_STEPS = new Set([
  'where',
  'orderBy',
  'leftJoin',
  'rightJoin',
  'innerJoin',
  'fullJoin',
  '$dynamic',
  'for',
  'groupBy',
  'having',
  'limit',
  'offset',
]);
const AGGREGATES = new Set(['count', 'sum', 'avg', 'min', 'max', 'countDistinct']);
// Service queries are only judged by their text: catalogs and per-parent child lists look the same
// as large tables.
const SERVICE_QUERY_REASON =
  'The query is in a service method a handler returns, so how large the table is and whether paging is applied upstream could not be checked.';
const PAGING_PARAMETER = /pagin|page|take|limit|first|cursor|offset|skip|size/i;
const SQL_ID_ANY = /\b(?:\w+\.)?_?id\s*=\s*any\s*\(\s*\$(\d+)\s*\)/i;
const ID_LIST_REASON =
  'The id list comes from request input and no size cap on it was found; a cap applied by the caller or a validation layer could not be ruled out.';
const BUILDER_PINNED_ROW = /(?:^|\.)id\s*=\s*:/i;

function isUniqueColumn(table: SchemaTable | undefined, name: string): boolean {
  if (!table) return name === 'id';
  return table.indexes.some((index) => index.unique && index.keys.length === 1 && index.keys[0].column === name);
}

// A fixed-size literal list or a single value; an `in` over a variable can hold any number of ids.
function isBoundedValue(value: Expression): boolean {
  const node = unwrap(value);
  if (ts.isArrayLiteralExpression(node)) return true;
  if (ts.isObjectLiteralExpression(node)) {
    return node.properties.some((property) => {
      if (!ts.isPropertyAssignment(property)) return false;
      const name = propertyName(property);
      return name === 'equals' || (name === 'in' && ts.isArrayLiteralExpression(unwrap(property.initializer)));
    });
  }
  if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) {
    const [argument] = node.arguments;
    if (node.expression.text === 'In') return !!argument && ts.isArrayLiteralExpression(unwrap(argument));
  }
  return true;
}

// `id: { in: ids }`, `_id: { $in: ids }`, `id: { [Op.in]: ids }` and `id: In(ids)`: the list a
// unique column is matched against. Such a query returns at most as many rows as the list holds.
function idListOf(filter: Expression | undefined, table: SchemaTable | undefined): Expression | undefined {
  const literal = unwrap(filter);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  for (const property of literal.properties) {
    const name = ts.isPropertyAssignment(property) && propertyName(property);
    if (!name || !(name === '_id' || isUniqueColumn(table, name))) continue;
    const value = unwrap(property.initializer);
    if (ts.isCallExpression(value) && ts.isIdentifier(value.expression) && value.expression.text === 'In') {
      return value.arguments[0];
    }
    const operator = ts.isObjectLiteralExpression(value) ? value.properties.find(isIdListOperator) : undefined;
    if (operator && ts.isPropertyAssignment(operator)) return operator.initializer;
  }
}

function pinsUniqueRow(where: Expression | undefined, table: SchemaTable | undefined): boolean {
  const filter = unwrap(where);
  if (!filter || !ts.isObjectLiteralExpression(filter)) return false;
  return filter.properties.some((property) => {
    if (ts.isShorthandPropertyAssignment(property)) return isUniqueColumn(table, property.name.text);
    if (!ts.isPropertyAssignment(property)) return false;
    const name = propertyName(property);
    return !!name && isUniqueColumn(table, name) && isBoundedValue(property.initializer);
  });
}

// Whether an options argument carries no limit; a spread or a variable could hold one, so those are
// not judged.
function lacksLimit(options: Expression | undefined, limitName: string): boolean {
  if (!options) return true;
  const literal = unwrap(options);
  if (!ts.isObjectLiteralExpression(literal) || literal.properties.some(ts.isSpreadAssignment)) return false;
  return !literal.properties.some((property) => propertyName(property) === limitName);
}

const prismaList: ListRecogniser = (call, access, context) => {
  if (access.name.text !== 'findMany' || !prismaModelName(access.name, context.checker)) return;
  const [options] = call.arguments;
  if (!lacksLimit(options, 'take')) return;
  const table = querySite(call, context.checker)?.table;
  const where = objectProperty(unwrap(options), 'where');
  if (pinsUniqueRow(where, table)) return;
  return { label: 'findMany()', top: call, reportNode: access.name, idList: idListOf(where, table) };
};

const typeormFind: ListRecogniser = (call, access, context) => {
  if (!TYPEORM_LIST_METHODS.has(access.name.text) || !declaredInPackage(access, context.checker, ['typeorm'])) return;
  const [first] = call.arguments;
  const site = querySite(call, context.checker);
  if (!site) return;
  const where = access.name.text === 'findBy' ? first : objectProperty(unwrap(first), 'where');
  if (access.name.text !== 'findBy' && !lacksLimit(first, 'take')) return;
  if (pinsUniqueRow(where, site.table)) return;
  return {
    label: `${access.name.text}()`,
    top: call,
    reportNode: access.name,
    idList: idListOf(where, site.table),
  };
};

// `group` makes the rows one per group, so it is not judged.
const sequelizeList: ListRecogniser = (call, access, context) => {
  const method = access.name.text;
  if (!SEQUELIZE_LIST_METHODS.has(method) || !declaredInPackage(access, context.checker, SEQUELIZE_PACKAGES)) return;
  const [options] = call.arguments;
  if (!lacksLimit(options, 'limit') || objectProperty(unwrap(options), 'group')) return;
  const where = objectProperty(unwrap(options), 'where');
  if (pinsUniqueRow(where, undefined)) return;
  return { label: `${method}()`, top: call, reportNode: access.name, idList: idListOf(where, undefined) };
};

function isMikroOrmKeyList(where: Expression | undefined): boolean {
  const filter = unwrap(where);
  // An array of filter objects is an OR, which can match more rows than it has elements.
  return (
    !!filter &&
    ts.isArrayLiteralExpression(filter) &&
    filter.elements.every((element) => {
      const value = unwrap(element);
      return (
        ts.isStringLiteralLike(value) ||
        ts.isNumericLiteral(value) ||
        ts.isBigIntLiteral(value) ||
        (ts.isPrefixUnaryExpression(value) &&
          (value.operator === ts.SyntaxKind.MinusToken || value.operator === ts.SyntaxKind.PlusToken) &&
          ts.isNumericLiteral(value.operand))
      );
    })
  );
}

const mikroOrmList: ListRecogniser = (call, access, context) => {
  const method = access.name.text;
  if ((method !== 'find' && method !== 'findAll') || methodOwner(access.name, context.checker) !== 'MikroORM') return;
  const receiver = access.expression;
  const manager = context.isPackageType(receiver, MIKRO_ORM_CORE, ['EntityManager']);
  if (!manager && !context.isPackageType(receiver, MIKRO_ORM_CORE, ['EntityRepository'])) return;
  const parameters = manager ? call.arguments.slice(1) : call.arguments;
  const options = parameters[method === 'find' ? 1 : 0];
  if (!lacksLimit(options, 'limit')) return;
  const where = method === 'find' ? parameters[0] : objectProperty(unwrap(options), 'where');
  const table = querySite(call, context.checker)?.table;
  if (isMikroOrmKeyList(where) || pinsUniqueRow(where, table)) return;
  return { label: `${method}()`, top: call, reportNode: access.name, idList: idListOf(where, table) };
};

const drizzleRelationalList: ListRecogniser = (call, access, context) => {
  if (!isDrizzleRelationalList(access.name, context.checker) || !lacksLimit(call.arguments[0], 'limit')) return;
  return { label: 'findMany()', top: call, reportNode: access.name };
};

function pinsDocumentId(filter: Expression | undefined): boolean {
  const literal = unwrap(filter);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return false;
  return literal.properties.some((property) => {
    if (ts.isShorthandPropertyAssignment(property)) return property.name.text === '_id';
    return (
      ts.isPropertyAssignment(property) && propertyName(property) === '_id' && isBoundedValue(property.initializer)
    );
  });
}

const mongooseList: ListRecogniser = (call, access, context) => {
  if (access.name.text !== 'find' || !declaredInPackage(access, context.checker, ['mongoose'])) return;
  const [filter, , options] = call.arguments;
  if (!lacksLimit(options, 'limit') || pinsDocumentId(filter)) return;
  let top = call;
  let chainedIdList: Expression | undefined;
  while (
    ts.isPropertyAccessExpression(top.parent) &&
    top.parent.expression === top &&
    ts.isCallExpression(top.parent.parent) &&
    MONGOOSE_CHAIN_STEPS.has(top.parent.name.text)
  ) {
    const step = top.parent.name.text;
    const [stepArgument] = top.parent.parent.arguments;
    if (step === 'limit') return;
    // Bounds supplied through chained modifiers: `.where({ _id })` and `.setOptions({ limit })`.
    if (step === 'where' && pinsDocumentId(stepArgument)) return;
    if (step === 'where') {
      const stepIdList = idListOf(stepArgument, undefined);
      // A repeated id-list predicate replaces the earlier one in Mongoose; the effective list is unclear, so stay silent.
      if (stepIdList && (chainedIdList || idListOf(filter, undefined))) return;
      chainedIdList ??= stepIdList;
    }
    if (step === 'setOptions' && !lacksLimit(stepArgument, 'limit')) return;
    top = top.parent.parent;
  }
  return { label: 'find()', top, reportNode: access.name, idList: idListOf(filter, undefined) ?? chainedIdList };
};

function chainSteps(expression: Expression): BuilderChain {
  const methods = new Set<string>();
  const strings: string[] = [];
  let current = unwrap(expression);
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    methods.add(current.expression.name.text);
    for (const argument of current.arguments) {
      if (ts.isStringLiteralLike(argument)) strings.push(argument.text);
    }
    current = unwrap(current.expression.expression);
  }
  return { methods, strings, root: current };
}

function declarationsNamed(scope: Node, name: string): VariableDeclaration[] {
  const declared: VariableDeclaration[] = [];
  (function visit(node: Node): void {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.name.text === name) declared.push(node);
    ts.forEachChild(node, visit);
  })(scope);
  return declared;
}

// Builder steps made on a local after its declaration, such as `qb.take(limit)` under an `if`.
function stepsOnLocal(name: string, scope: Node): BuilderChain[] {
  const steps: BuilderChain[] = [];
  (function visit(node: Node): void {
    if (ts.isCallExpression(node)) {
      const chain = chainSteps(node);
      if (ts.isIdentifier(chain.root) && chain.root.text === name) steps.push(chain);
    }
    ts.forEachChild(node, visit);
  })(scope);
  return steps;
}

// The steps of a builder chain, following one local variable; undefined when the builder comes from
// elsewhere.
function builderSteps(
  expression: Expression,
  call: CallExpression,
): { methods: Set<string>; strings: string[] } | undefined {
  const chain = chainSteps(expression);
  const steps = [chain];
  if (!chain.methods.has('createQueryBuilder') && ts.isIdentifier(chain.root)) {
    const owner = ts.findAncestor(call, isFunctionLikeDeclaration);
    const scope = owner?.body;
    const declared = scope && declarationsNamed(scope, chain.root.text);
    if (!declared || declared.length !== 1 || !declared[0].initializer) return;
    steps.push(chainSteps(declared[0].initializer), ...stepsOnLocal(chain.root.text, scope));
  }
  const methods = new Set(steps.flatMap((step) => [...step.methods]));
  if (methods.has('createQueryBuilder')) return { methods, strings: steps.flatMap((step) => step.strings) };
}

const typeormBuilder: ListRecogniser = (call, access, context) => {
  if (access.name.text !== 'getMany' || !declaredInPackage(access, context.checker, ['typeorm'])) return;
  const builder = builderSteps(access.expression, call);
  if (!builder || [...builder.methods].some((method) => BUILDER_LIMITS.has(method))) return;
  if (builder.strings.some((text) => BUILDER_PINNED_ROW.test(text))) return;
  return { label: 'getMany()', top: call, reportNode: access.name };
};

function isAggregateSelect(selectCall: Node): boolean {
  let aggregate = false;
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && AGGREGATES.has(node.expression.text)) {
      aggregate = true;
    }
    ts.forEachChild(node, visit);
  })(selectCall);
  return aggregate;
}

function drizzlePinsUniqueRow(whereCall: CallExpression | undefined, checker: CheckerAdapter): boolean {
  const condition = whereCall && unwrap(whereCall.arguments[0]);
  if (!condition || !ts.isCallExpression(condition) || !ts.isIdentifier(condition.expression)) return false;
  if (condition.expression.text !== 'eq' || !condition.arguments[0]) return false;
  const reference = drizzleColumn(condition.arguments[0], checker);
  return reference ? isUniqueColumn(reference.table, reference.column) : false;
}

// `inArray(users.id, ids)`: the list of ids a unique column is matched against.
function drizzleIdList(whereCall: CallExpression | undefined, checker: CheckerAdapter): Expression | undefined {
  const condition = whereCall && unwrap(whereCall.arguments[0]);
  if (!condition || !ts.isCallExpression(condition) || !ts.isIdentifier(condition.expression)) return;
  if (condition.expression.text !== 'inArray' || condition.arguments.length < 2) return;
  const reference = drizzleColumn(condition.arguments[0], checker);
  return reference && isUniqueColumn(reference.table, reference.column) ? condition.arguments[1] : undefined;
}

const drizzleList: ListRecogniser = (call, access, context) => {
  if (access.name.text !== 'from') return;
  const select = unwrap(access.expression);
  if (!ts.isCallExpression(select) || !ts.isPropertyAccessExpression(select.expression)) return;
  if (!DRIZZLE_SELECTS.has(select.expression.name.text)) return;
  if (!declaredInPackage(select.expression, context.checker, ['drizzle-orm']) || isAggregateSelect(select)) return;
  let top = call;
  const steps = new Map<string, CallExpression>();
  while (
    ts.isPropertyAccessExpression(top.parent) &&
    top.parent.expression === top &&
    ts.isCallExpression(top.parent.parent) &&
    DRIZZLE_CHAIN_STEPS.has(top.parent.name.text)
  ) {
    steps.set(top.parent.name.text, top.parent.parent);
    top = top.parent.parent;
  }
  if (steps.has('limit') || steps.has('groupBy')) return;
  if (drizzlePinsUniqueRow(steps.get('where'), context.checker)) return;
  return {
    label: 'select().from()',
    top,
    reportNode: access.name,
    idList: drizzleIdList(steps.get('where'), context.checker),
  };
};

const pgList: ListRecogniser = (call, access, context) => {
  if (access.name.text !== 'query' || !context.isPackageType(access.expression, PG_PACKAGES, PG_RECEIVERS)) return;
  const text = call.arguments[0] && unwrap(call.arguments[0]);
  if (!text || !ts.isStringLiteralLike(text) || !isUnboundedSelect(text.text)) return;
  const idParameter = SQL_ID_ANY.exec(text.text);
  const values = call.arguments[1] && unwrap(call.arguments[1]);
  const idList =
    idParameter && values && ts.isArrayLiteralExpression(values)
      ? values.elements[Number(idParameter[1]) - 1]
      : undefined;
  return { label: 'SELECT without LIMIT', top: call, reportNode: access.name, idList };
};

const recognisers: readonly ListRecogniser[] = [
  prismaList,
  typeormFind,
  typeormBuilder,
  drizzleList,
  drizzleRelationalList,
  pgList,
  sequelizeList,
  mikroOrmList,
  mongooseList,
  ...builderListRecognisers,
];

function recognised(call: CallExpression, context: PerformanceRuleContext): ListQuery | undefined {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access)) return knexTableList(call, context);
  for (const recognise of recognisers) {
    const list = recognise(call, access, context);
    if (list) return list;
  }
}

function handlerLabel(handler: FunctionLikeDeclaration): string {
  const name = handler.name && ts.isIdentifier(handler.name) ? handler.name.text : '';
  return name ? `${name}()` : 'a request handler';
}

function message(label: string, exposure: string): string {
  return `${label} has no row limit and its rows are returned from ${exposure}, so the response, memory use and query time grow with the table. Add paging (\`take\`/\`limit\` with a stable order, or a cursor) and cap the page size. Ignore if the table is small by construction.`;
}

function definedNames(names: readonly (string | undefined)[]): string[] {
  return names.filter((name): name is string => Boolean(name));
}

// A method that takes paging parameters is assumed to apply them, even conditionally.
function acceptsPaging(method: FunctionLikeDeclaration): boolean {
  return method.parameters.some((parameter) => PAGING_PARAMETER.test(parameter.getText()));
}

const reportedServiceQueries = new WeakSet<Node>();

interface ServiceQueryReport {
  node: Node;
  list: ListQuery;
  call: CallExpression;
  handler: RequestHandlerFunction;
  context: PerformanceRuleContext;
}

function reportServiceQuery({ node, list, call, handler, context }: ServiceQueryReport): void {
  reportedServiceQueries.add(node);
  const file = node.getSourceFile();
  const { line, character } = file.getLineAndCharacterOfPosition(list.reportNode.getStart(file));
  const exposure = `the request handler ${handlerLabel(handler)}, which returns this method's result`;
  // The finding is placed on the query itself, which lives in another file than the handler being
  // scanned.
  context.report(call, RULE_ID, message(list.label, exposure), SERVICE_QUERY_REASON, {
    file: file.fileName,
    line: line + 1,
    column: character + 1,
  });
}

interface ServiceIdListCheck {
  call: CallExpression;
  method: FunctionWithBody;
  handler: RequestHandlerFunction;
  context: PerformanceRuleContext;
}

// An id list a service method reads from its parameters is as long as the argument the handler
// passes, so the cap is looked for on the request input and in the method. The finding sits on the
// handler's call, where the input arrives.
function idListsOf(list: ListQuery): readonly Expression[] {
  return list.intersectingIdLists ?? (list.idList ? [list.idList] : []);
}

// A literal's non-spread elements add a fixed number of IDs.
function listInputs(expression: Expression, checker: CheckerAdapter): readonly Expression[] {
  const value = unwrap(expression);
  const array = ts.isIdentifier(value) ? unwrap(constInitializer(value, checker) ?? value) : value;
  return ts.isArrayLiteralExpression(array)
    ? array.elements.filter(ts.isSpreadElement).map((element) => element.expression)
    : [expression];
}

function serviceListIsUncapped({ call, method, handler, context }: ServiceIdListCheck, idList: Expression): boolean {
  const parameterInput = (parameter: ParameterDeclaration): ParameterPosition => ({
    parameterIndex: method.parameters.indexOf(parameter),
  });
  const listName = leafName(idList);
  const sources = listInputs(idList, context.checker).flatMap((value) => traceInputs(value, method, parameterInput));
  for (const source of sources) {
    const argument = call.arguments[source.parameterIndex];
    if (!argument || hasLengthCheck(definedNames([source.name, listName]), method)) continue;
    if (requestListIsUncapped(argument, handler, context)) return true;
  }
  return false;
}

interface ServiceListQueryCheck {
  node: CallExpression;
  list: ListQuery;
  call: CallExpression;
  method: FunctionWithBody;
  handler: RequestHandlerFunction;
  context: PerformanceRuleContext;
}

function reportServiceListQuery({ node, list, call, method, handler, context }: ServiceListQueryCheck): void {
  const altLists = list.alternativeIdLists;
  const idLists = idListsOf(list);
  if (!altLists?.length && !idLists.length) {
    reportServiceQuery({ node, list, call, handler, context });
    return;
  }
  const isUncapped = (idList: Expression) => serviceListIsUncapped({ call, method, handler, context }, idList);
  if (altLists?.some(isUncapped) || (idLists.length > 0 && idLists.every(isUncapped))) {
    context.report(call, RULE_ID, idListMessage(list.label), ID_LIST_REASON);
  }
}

function checkOneHop(call: CallExpression, handler: RequestHandlerFunction, context: PerformanceRuleContext): void {
  const method = calledProjectMethod(call, context.checker);
  if (!method || acceptsPaging(method) || !reachesResponse(call, handler)) return;
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && !reportedServiceQueries.has(node)) {
      const list = recognised(node, context);
      if (list && reachesResponse(list.top, method)) {
        reportServiceListQuery({ node, list, call, method, handler, context });
      }
    }
    // Callbacks inside the method do not return to the handler.
    if (!ts.isFunctionLike(node)) ts.forEachChild(node, visit);
  })(method.body);
}

function idListMessage(label: string): string {
  return `${label} filters by an id list taken from request input with no size cap, so one request can send ids for the whole table and the response, memory use and query time grow with it. Cap the list length (for example reject more than 100 ids).`;
}

// A query matched against an id list returns at most as many rows as the list holds, so it only
// matters when a request can make that list arbitrarily long.
// `ids.length > 100` on the field or on the local the list was read into.
function hasLengthCheck(names: readonly string[], handler: FunctionWithBody): boolean {
  const text = handler.body.getText();
  return names.some((name) => {
    const escaped = name.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&');
    return new RegExp(String.raw`(?<![\w$])${escaped}(?![\w$])\.length\s*[<>]`).test(text);
  });
}

function requestListIsUncapped(
  idList: Expression,
  handler: RequestHandlerFunction,
  context: PerformanceRuleContext,
): boolean {
  const listName = leafName(idList);
  const requestInput = requestInputOf(handler);
  return listInputs(idList, context.checker).some((value) =>
    traceInputs(value, handler, requestInput).some(
      (source) =>
        boundOf(source, handler, context) === 'unbounded' &&
        !hasLengthCheck(definedNames([source.name, listName]), handler),
    ),
  );
}

function checkSupabaseRead(
  call: CallExpression,
  handler: RequestHandlerFunction,
  context: PerformanceRuleContext,
): boolean {
  const read = supabaseRead(call, context);
  if (!read) return false;
  if (
    !read.headOnly &&
    !read.steps.has('range') &&
    !read.steps.has('limit') &&
    !read.steps.has('single') &&
    !read.steps.has('maybeSingle') &&
    consumesLazyQuery(call, context.checker) &&
    reachesResponse(call, handler)
  ) {
    context.report(
      call,
      RULE_ID,
      'This Supabase list response has no requested page size. The server row cap depends on deployment settings. Set a bounded range or limit and return pagination metadata.',
    );
  }
  return true;
}

function reportHandlerListQuery(
  call: CallExpression,
  list: ListQuery,
  handler: RequestHandlerFunction,
  context: PerformanceRuleContext,
): void {
  const altLists = list.alternativeIdLists;
  const idLists = idListsOf(list);
  if (!altLists?.length && !idLists.length) {
    context.report(
      list.reportNode,
      RULE_ID,
      message(list.label, 'a request handler'),
      list.reason ?? (isUserScopedQuery(call) ? USER_SCOPED_REASON : undefined),
    );
    return;
  }
  const isUncapped = (idList: Expression) => requestListIsUncapped(idList, handler, context);
  if (altLists?.some(isUncapped) || (idLists.length > 0 && idLists.every(isUncapped))) {
    context.report(list.reportNode, RULE_ID, idListMessage(list.label), ID_LIST_REASON);
  }
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const handler = enclosingRequestHandler(call);
  if (!handler) return;
  if (checkSearchWindow(call, handler, context)) return;
  if (checkSupabaseRead(call, handler, context)) return;
  const pageSize = limitValue(call, context);
  const access = call.expression;
  if (pageSize && ts.isPropertyAccessExpression(access)) return checkHandlerLimit(access, pageSize, handler, context);
  if (checkLimitOneHop(call, handler, context)) return;
  const list = recognised(call, context);
  if (!list) return checkOneHop(call, handler, context);
  if (!(list.reaches ? list.reaches(handler) : reachesResponse(list.top, handler))) return;
  reportHandlerListQuery(call, list, handler, context);
}

export { check, message };
