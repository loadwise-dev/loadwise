import { ts } from '../../shared/analysis/compiler.js';
import { effectiveProperty, unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { searchClientOwner } from '../datastores/search-clients.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { prismaModelName } from './prisma.js';
import { listOptionsArgument } from './orm-owners.js';
import { cacheWithin } from './scoped-caches.js';
import { SEQUELIZE_PACKAGES } from './sequelize-packages.js';
import { filtersById, mongoIdList } from './unbounded-list-builders.js';
import { isRequestHandler } from '../request/request-handlers.js';
import { traceInputs, boundOf, requestInputOf } from '../request/request-inputs.js';
import type {
  CallExpression,
  Expression,
  FunctionLikeDeclaration,
  Node,
  ParameterDeclaration,
  PropertyAccessExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { RequestHandlerFunction } from '../types/request-handler.js';

/** A page-size expression of a list call, with the call that carries it. */
interface LimitCall {
  call: CallExpression;
  value: Expression;
}

/**
 * How a call sets its page size: the methods it applies to and the option or argument that holds
 * the size.
 */
interface LimitOptionSite {
  methods: ReadonlySet<string>;
  option: string;
  isOrm(access: PropertyAccessExpression, context: PerformanceRuleContext): boolean;
}

const RULE_ID = 'unbounded-list-query';
const PG_PACKAGES = ['pg', '@types/pg', 'pg-pool', '@types/pg-pool'];
const PG_RECEIVERS = ['Pool', 'Client', 'ClientBase', 'PoolClient'];
const limitCallsByChecker = new WeakMap<CheckerAdapter, WeakMap<FunctionWithBody, readonly LimitCall[]>>();

// A method, a function, or a function assigned to a variable (`export const list = async () =>
// ...`).
function isProjectFunction(declaration: Node): declaration is FunctionLikeDeclaration {
  if (ts.isMethodDeclaration(declaration) || ts.isFunctionDeclaration(declaration)) return true;
  return (
    (ts.isArrowFunction(declaration) || ts.isFunctionExpression(declaration)) &&
    ts.isVariableDeclaration(declaration.parent) &&
    declaration.parent.initializer === declaration
  );
}

// A project method with a body that is not itself a route: the one hop a handler's returned call is
// followed through.
function calledProjectMethod(call: CallExpression, checker: CheckerAdapter): FunctionWithBody | undefined {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !isProjectFunction(declaration)) return;
  const file = declaration.getSourceFile();
  if (!hasBody(declaration) || file.isDeclarationFile || /[\\/]node_modules[\\/]/.test(file.fileName)) return;
  return isRequestHandler(declaration) ? undefined : declaration;
}

function hasBody(fn: FunctionLikeDeclaration): fn is FunctionWithBody {
  return fn.body !== undefined;
}

// A page size read from request input with no upper cap lets one request ask for the whole table.
const SQL_LIMIT_PARAMETER = /\blimit\s+\$(\d+)/i;
const LIMIT_OPTION_SITES: readonly LimitOptionSite[] = [
  {
    methods: new Set(['findMany']),
    option: 'take',
    isOrm: (access, context) => !!prismaModelName(access.name, context.checker),
  },
  {
    methods: new Set(['find', 'findAndCount']),
    option: 'take',
    isOrm: (access, context) => declaredInPackage(access, context.checker, ['typeorm']),
  },
  {
    methods: new Set(['findAll', 'findAndCountAll']),
    option: 'limit',
    isOrm: (access, context) => declaredInPackage(access, context.checker, SEQUELIZE_PACKAGES),
  },
];
const LIMIT_CHAIN_SITES = [
  { method: 'take', packages: ['typeorm'] },
  {
    method: 'limit',
    packages: [
      'typeorm',
      'mongoose',
      'knex',
      'drizzle-orm',
      'kysely',
      'objection',
      'mongodb',
      '@mikro-orm/knex',
      '@mikro-orm/sql',
    ],
  },
];

function optionValue(options: Expression | undefined, name: string): Expression | 'unknown' | undefined {
  const literal = unwrap(options);
  if (!literal) return;
  if (!ts.isObjectLiteralExpression(literal)) return 'unknown';
  const property = effectiveProperty(literal, name, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return property;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  if (ts.isPropertyAssignment(property)) return property.initializer;
  return 'unknown';
}

function pgLimitValue(
  call: CallExpression,
  access: PropertyAccessExpression,
  context: PerformanceRuleContext,
): Expression | undefined {
  const [text, values] = call.arguments;
  const sql = unwrap(text);
  const isPg = context.isPackageType(access.expression, PG_PACKAGES, PG_RECEIVERS);
  if (!sql || !ts.isStringLiteralLike(sql) || !isPg) return;
  const parameter = SQL_LIMIT_PARAMETER.exec(sql.text);
  const list = unwrap(values);
  if (parameter && list && ts.isArrayLiteralExpression(list)) return list.elements[Number(parameter[1]) - 1];
}

function hasChainedCursorLimit(call: CallExpression): boolean {
  let current: Node = call;
  while (current.parent) {
    if (ts.isParenthesizedExpression(current.parent)) {
      current = current.parent;
      continue;
    }
    if (
      ts.isPropertyAccessExpression(current.parent) &&
      current.parent.expression === current &&
      ts.isCallExpression(current.parent.parent) &&
      current.parent.parent.expression === current.parent
    ) {
      if (current.parent.name.text === 'limit') return true;
      current = current.parent.parent;
      continue;
    }
    break;
  }
  return false;
}

// The expression holding the page size of a list call, or undefined when the call does not set one.
function limitValue(call: CallExpression, context: PerformanceRuleContext): Expression | undefined {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access)) return;
  const method = access.name.text;
  if (method === 'query') return pgLimitValue(call, access, context);
  // The MongoDB driver's `find(filter, { limit })`.
  if (method === 'find' && declaredInPackage(access, context.checker, ['mongodb'])) {
    if (hasChainedCursorLimit(call)) return;
    const [filter, options] = call.arguments;
    if (filter && !mongoIdList(filter) && filtersById(filter)) return;
    const value = optionValue(options, 'limit');
    return value === 'unknown' ? undefined : value;
  }
  const chainSite = LIMIT_CHAIN_SITES.find((site) => site.method === method);
  if (chainSite && declaredInPackage(access, context.checker, chainSite.packages)) return call.arguments[0];
  const optionSite = LIMIT_OPTION_SITES.find((site) => site.methods.has(method));
  if (!optionSite?.isOrm(access, context)) return;
  const value = optionValue(listOptionsArgument(call, access.name, context.checker), optionSite.option);
  if (value !== 'unknown') return value;
}

function limitMessage(label: string): string {
  return `${label} comes from request input with no upper cap, so one request can ask for the whole table and the response, memory use and query time grow with it. Cap the page size (e.g. \`Math.min(limit, 100)\`, or a \`max\` on the schema field).`;
}

function limitLabel(access: PropertyAccessExpression): string {
  return `The page size of ${access.name.text}()`;
}

// The page size `value` of a query, reported on `reportNode` when it comes from request input.
function checkHandlerPageSize(
  reportNode: Node,
  label: string,
  value: Expression,
  handler: RequestHandlerFunction,
  context: PerformanceRuleContext,
): void {
  const statuses = traceInputs(value, handler, requestInputOf(handler)).map((source) =>
    boundOf(source, handler, context),
  );
  if (statuses.includes('unbounded')) {
    return context.report(reportNode, RULE_ID, limitMessage(label));
  }
  if (!statuses.includes('unknown')) return;
  const reason = 'The request value is validated by a schema whose limit on this field could not be read.';
  context.report(reportNode, RULE_ID, limitMessage(label), reason);
}

function checkHandlerLimit(
  access: PropertyAccessExpression,
  value: Expression,
  handler: RequestHandlerFunction,
  context: PerformanceRuleContext,
): void {
  checkHandlerPageSize(access.name, limitLabel(access), value, handler, context);
}

function checkSearchWindow(
  call: CallExpression,
  handler: RequestHandlerFunction,
  context: PerformanceRuleContext,
): boolean {
  const access = call.expression;
  if (
    !ts.isPropertyAccessExpression(access) ||
    access.name.text !== 'search' ||
    searchClientOwner(access, context) !== 'Elasticsearch'
  ) {
    return false;
  }
  const options = call.arguments[0];
  const body = optionValue(options, 'body');
  const requestInput = requestInputOf(handler);
  for (const parameter of ['size', 'from']) {
    const value = optionValue(options, parameter) ?? (body !== 'unknown' ? optionValue(body, parameter) : body);
    if (
      !value ||
      value === 'unknown' ||
      !traceInputs(value, handler, requestInput).some((source) => boundOf(source, handler, context) === 'unbounded')
    ) {
      continue;
    }
    const suggestion =
      parameter === 'from' ? 'Cap the offset or use cursor pagination.' : 'Cap the size to a supported page size.';
    context.report(
      value,
      RULE_ID,
      `Elasticsearch \`${parameter}\` comes from request input without a local upper bound. A large search window increases work on each shard. ${suggestion}`,
    );
  }
  return true;
}

// Memoized per method, which every handler calling it would otherwise walk again.
function limitCallsIn(method: FunctionWithBody, context: PerformanceRuleContext): readonly LimitCall[] {
  const cache = cacheWithin(limitCallsByChecker, context.checker);
  const known = cache.get(method);
  if (known) return known;
  const found: LimitCall[] = [];
  (function visit(node: Node): void {
    const value = ts.isCallExpression(node) ? limitValue(node, context) : undefined;
    if (ts.isCallExpression(node) && value) found.push({ call: node, value });
    if (!ts.isFunctionLike(node) || node === method) ts.forEachChild(node, visit);
  })(method);
  cache.set(method, found);
  return found;
}

// One hop: a service method that sets its page size from a parameter, called with request input.
function checkLimitOneHop(
  call: CallExpression,
  handler: RequestHandlerFunction,
  context: PerformanceRuleContext,
): boolean {
  const method = calledProjectMethod(call, context.checker);
  if (!method) return false;
  const parameterInput = (parameter: ParameterDeclaration) => ({
    parameterIndex: method.parameters.indexOf(parameter),
  });
  for (const site of limitCallsIn(method, context)) {
    const open = traceInputs(site.value, method, parameterInput).filter(
      (source) => boundOf(source, method, context) !== 'bounded',
    );
    for (const source of open) {
      const argument = call.arguments[source.parameterIndex];
      if (!argument) continue;
      const requestSources = traceInputs(argument, handler, requestInputOf(handler)).map((input) => ({
        ...input,
        name: source.name,
      }));
      if (!requestSources.some((input) => boundOf(input, handler, context) === 'unbounded')) continue;
      const reason =
        'The page size is applied in a service method this request handler calls, so a cap applied inside it or by the caller could not be ruled out.';
      const label = `The page size applied by ${unwrap(call.expression).getText()}()`;
      context.report(call, RULE_ID, limitMessage(label), reason);
      return true;
    }
  }
  return false;
}

export {
  RULE_ID,
  PG_PACKAGES,
  PG_RECEIVERS,
  SEQUELIZE_PACKAGES,
  calledProjectMethod,
  checkHandlerLimit,
  checkHandlerPageSize,
  checkLimitOneHop,
  checkSearchWindow,
  limitValue,
};
