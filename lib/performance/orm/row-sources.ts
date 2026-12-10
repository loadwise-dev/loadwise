import { ts } from '../engine/compiler.js';
import { constInitializer, isUnshadowedGlobal, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { executedQuery } from './drizzle.js';
import { knexDatabaseTypes } from './knex-loop-operations.js';
import { declaredMikroOrmOwner, declaredTypeormOwner, methodOwner } from './orm-owners.js';
import { sqlCodeWithIdentifiers } from './sql-statement-text.js';
import type {
  CallExpression,
  Expression,
  MemberName,
  ObjectLiteralElementLike,
  PropertyAccessExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';
import type { FilterTerm, RowLibrary, RowSource } from '../types/row-source.js';

const KNEX_PACKAGES = ['knex'];
const OBJECTION_PACKAGES = ['objection'];
const MONGODB_PACKAGES = ['mongodb'];
const mongoCountUnsupportedOperators = new Set(['$where', '$near', '$nearSphere']);
const SQLITE_PACKAGES = ['better-sqlite3', '@types/better-sqlite3'];
const builderFilters = new Set(['where', 'andWhere', 'orWhere', 'whereIn', 'whereNull', 'whereNotNull']);
const builderJoins = new Set(['join', 'innerJoin', 'leftJoin']);
const mongooseSteps = new Set(['lean', 'exec', 'sort', 'select', 'populate']);
const drizzleSteps = new Set(['from', 'where', 'orderBy', 'execute', 'all', ...builderJoins]);
const kyselySteps = new Set(['selectAll', 'select', 'where', 'orderBy', ...builderJoins]);
const objectionSteps = new Set([...builderFilters, 'orderBy', 'select', 'withGraphFetched']);
// A LIMIT, scalar aggregate, or an equality on the conventional key `id` without joins or OR
// branches keeps the statement to one row. Raw SQL text carries no schema, so uniqueness cannot be
// proved here; ORM sources prove it from their decorators and metadata instead.
const joinSql = /\bjoin\b|\bfrom\s+[a-z_][a-z0-9_$]*(?:\s+(?:as\s+)?[a-z_][a-z0-9_$]*)?\s*,/i;
const orSql = /\bor\b/i;
const keyEqualitySql = /\b(?:where|and)\s+(?:\w+\.)?id\s*=/i;
const aggregateCallSql = /\b(?:count|sum|avg|min|max|total|group_concat)\s*\(/i;
// A window aggregate (`count(*) OVER ()`) returns one row per input row, and a set operation can add
// rows after the first SELECT, so neither is a scalar aggregate.
const windowSql = /\bover\b/i;
const setOperationSql = /\b(?:union|intersect|except)\b/i;
// The clause after an outer LIMIT. A quoted identifier named `limit` is masked, the comma form
// (`LIMIT offset, count`) puts the count last, and `LIMIT -1` has no upper bound.
const limitSql = /\blimit\b([\s\S]*)$/i;

function maskSqlLiteralsAndComments(sql: string): string {
  // SQLite also quotes identifiers with `[...]` and `` `...` ``, which are not clause keywords.
  return sqlCodeWithIdentifiers(sql).replaceAll(/\[[^\]]*\]|`[^`]*`/g, '""');
}

function stripParenthesizedSql(maskedSql: string): string {
  let result = '';
  let depth = 0;
  for (const ch of maskedSql) {
    if (ch === '(') {
      if (depth === 0) result += '(';
      depth++;
    } else if (ch === ')') {
      if (depth > 0) depth--;
      if (depth === 0) result += ')';
    } else if (depth === 0) {
      result += ch;
    }
  }
  return result;
}

function maskOuterSql(sql: string): string {
  return stripParenthesizedSql(maskSqlLiteralsAndComments(sql));
}

function splitTopLevelCommas(text: string): string[] {
  const parts: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch === '(') depth++;
    else if (ch === ')' && depth > 0) depth--;
    else if (ch === ',' && depth === 0) {
      parts.push(text.slice(start, i));
      start = i + 1;
    }
  }
  parts.push(text.slice(start));
  return parts;
}

function isScalarAggregateSql(maskedSql: string, outerSql: string): boolean {
  if (/\bgroup\s+by\b/i.test(maskedSql) || setOperationSql.test(outerSql)) return false;
  const match = /^\s*select\s+(?:all\s+|distinct\s+)?([\s\S]+?)\s+from\b/i.exec(maskedSql);
  if (!match) return false;
  const items = splitTopLevelCommas(match[1]);
  return items.length > 0 && items.every((item) => aggregateCallSql.test(item) && !windowSql.test(item));
}

function boundedLimitSql(outerSql: string): boolean {
  const clause = limitSql.exec(outerSql)?.[1];
  if (clause === undefined) return false;
  // Anything but a readable negative count is a bound: an opaque expression such as `abs(1)` or a
  // bound parameter cannot be proved unbounded, so the statement stays quiet.
  const count = splitTopLevelCommas(clause.split(';')[0]).at(-1)?.trim() ?? '';
  return !count.startsWith('-');
}

function isSingleRowSql(sql: string): boolean {
  const masked = maskSqlLiteralsAndComments(sql);
  const outer = stripParenthesizedSql(masked);
  if (isScalarAggregateSql(masked, outer)) return true;
  return boundedLimitSql(outer) || (!joinSql.test(outer) && !orSql.test(outer) && keyEqualitySql.test(outer));
}

interface ChainState {
  filters: FilterTerm[];
  projected: boolean;
  aggregated: boolean;
  joined: boolean;
  method: MemberName | undefined;
}

function source(library: RowLibrary, method: MemberName, state: Partial<ChainState> = {}): RowSource {
  return {
    library,
    method,
    filters: state.filters ?? [],
    projected: state.projected ?? false,
    aggregated: state.aggregated,
    joined: state.joined ?? false,
  };
}

// The keys of a plain options literal, or undefined when it has spreads, computed keys or keys
// outside `allowed`.
function optionsOf(argument: Expression | undefined, allowed: readonly string[]): Map<string, Expression> | undefined {
  const options = new Map<string, Expression>();
  if (!argument) return options;
  const literal = ts.skipOuterExpressions(argument);
  if (!ts.isObjectLiteralExpression(literal)) return;
  for (const property of literal.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    if (ts.isComputedPropertyName(property.name) || !allowed.includes(property.name.text)) return;
    options.set(property.name.text, ts.isPropertyAssignment(property) ? property.initializer : property.name);
  }
  return options;
}

function onlyOptionKeys(args: readonly Expression[], allowed: readonly string[]): boolean {
  return args.length <= 1 && !!optionsOf(args[0], allowed);
}

function filterTerm(filter: Expression, readAlternatives = false): FilterTerm {
  const value = ts.skipOuterExpressions(filter);
  if (ts.isObjectLiteralExpression(value)) return { kind: 'object', node: value };
  if (
    readAlternatives &&
    ts.isArrayLiteralExpression(value) &&
    value.elements.length &&
    value.elements.every(ts.isObjectLiteralExpression)
  )
    return { kind: 'opaque', readableAlternatives: value.elements };
  return { kind: 'opaque' };
}

// The class or interface declaring the called method, such as `EntityManager`.
function declaringType(name: MemberName, checker: CheckerAdapter): string | undefined {
  const owner = checker.getSymbolAtLocation(name)?.declarations?.[0]?.parent;
  if (owner && (ts.isClassDeclaration(owner) || ts.isInterfaceDeclaration(owner))) return owner.name?.text;
}

function ormOwner(access: PropertyAccessExpression, checker: CheckerAdapter): string | undefined {
  const owner = methodOwner(access.name, checker);
  if (owner || checker.getSymbolAtLocation(access.name)) return owner;
  return declaredTypeormOwner(access.expression, checker) ?? declaredMikroOrmOwner(access.expression, checker);
}

function typeormSource(call: CallExpression, access: PropertyAccessExpression, checker: CheckerAdapter) {
  const name = access.name.text;
  if ((name !== 'find' && name !== 'findBy') || ormOwner(access, checker) !== 'TypeORM') return;
  if (name === 'findBy')
    return call.arguments.length === 1
      ? source('TypeORM', access.name, { filters: [filterTerm(call.arguments[0], true)] })
      : undefined;
  if (call.arguments.length > 1) return;
  const options = optionsOf(call.arguments[0], ['where', 'order', 'relations', 'select']);
  if (!options) return;
  const where = options.get('where');
  return source('TypeORM', access.name, {
    filters: where ? [filterTerm(where, true)] : [],
    projected: options.has('select'),
    joined: options.has('relations'),
  });
}

const plainColumnPattern = /^(?:\*|[a-z_][a-z0-9_$.]*(?:\s+as\s+[a-z_][a-z0-9_$]*)?)$/i;

function isPlainColumnString(expression: Expression): boolean {
  const value = ts.skipOuterExpressions(expression);
  return ts.isStringLiteralLike(value) && plainColumnPattern.test(value.text.trim());
}

function isPlainSequelizeAttributes(expression: Expression): boolean {
  const value = ts.skipOuterExpressions(expression);
  return ts.isArrayLiteralExpression(value) && value.elements.every(isPlainColumnString);
}

function isPlainBuilderSelect(args: readonly Expression[]): boolean {
  return (
    args.length > 0 &&
    args.every((arg) => {
      const value = ts.skipOuterExpressions(arg);
      if (isPlainColumnString(value)) return true;
      return ts.isArrayLiteralExpression(value) && value.elements.every(isPlainColumnString);
    })
  );
}

const DRIZZLE_COLUMN_TYPES = /(?:^|Pg|MySql|SQLite|Any|AnyPg|AnyMySql|AnySQLite)Column$/;

function isDrizzleColumnType(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const symbolName = type.getSymbol()?.name ?? type.aliasSymbol?.name;
  if (symbolName && DRIZZLE_COLUMN_TYPES.test(symbolName)) return true;
  if (type.flags & ts.TypeFlags.Object) {
    return checker.getBaseTypes(type).some((base) => {
      const baseName = base.getSymbol()?.name ?? base.aliasSymbol?.name;
      return Boolean(baseName && DRIZZLE_COLUMN_TYPES.test(baseName));
    });
  }
  return false;
}

function isSqlOrAggregateType(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const symbolName = type.getSymbol()?.name ?? type.aliasSymbol?.name;
  if (symbolName === 'SQL' || symbolName === 'Aliased') return true;
  if (type.getCallSignatures().length > 0) return true;
  if (type.flags & ts.TypeFlags.Object) {
    return checker.getBaseTypes(type).some((base) => {
      const baseName = base.getSymbol()?.name ?? base.aliasSymbol?.name;
      return baseName === 'SQL' || baseName === 'Aliased';
    });
  }
  return false;
}

function isDrizzleColumnExpression(
  expression: Expression,
  fromTables: ReadonlySet<string>,
  fromSymbols: ReadonlySet<object>,
  checker: CheckerAdapter,
): boolean {
  let expr = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(expr)) {
    const type = checker.getTypeAtLocation(expr);
    if (isDrizzleColumnType(type, checker)) return true;
    const resolved = constInitializer(expr, checker);
    if (!resolved) return false;
    expr = ts.skipOuterExpressions(resolved);
  }
  if (!ts.isPropertyAccessExpression(expr)) return false;
  const type = checker.getTypeAtLocation(expr);
  if (isDrizzleColumnType(type, checker)) return true;
  if (isSqlOrAggregateType(type, checker)) return false;
  const target = ts.skipOuterExpressions(expr.expression);
  const targetSymbol = checker.getSymbolAtLocation(target);
  return (
    (targetSymbol !== undefined && fromSymbols.has(targetSymbol)) ||
    (ts.isIdentifier(target) && fromTables.has(target.text))
  );
}

function isPlainDrizzleSelect(
  args: readonly Expression[],
  fromTables: ReadonlySet<string>,
  fromSymbols: ReadonlySet<object>,
  checker: CheckerAdapter,
): boolean {
  if (args.length === 0) return true;
  if (args.length !== 1) return false;
  const value = ts.skipOuterExpressions(args[0]);
  if (!ts.isObjectLiteralExpression(value)) return false;
  return value.properties.every((property) => {
    if (ts.isPropertyAssignment(property)) {
      return isDrizzleColumnExpression(property.initializer, fromTables, fromSymbols, checker);
    }
    if (ts.isShorthandPropertyAssignment(property)) {
      return isDrizzleColumnExpression(property.name, fromTables, fromSymbols, checker);
    }
    return false;
  });
}

function sequelizeSource(call: CallExpression, access: PropertyAccessExpression, checker: CheckerAdapter) {
  if (access.name.text !== 'findAll' || ormOwner(access, checker) !== 'Sequelize' || call.arguments.length > 1) return;
  const options = optionsOf(call.arguments[0], ['where', 'order', 'attributes', 'include', 'raw']);
  if (!options) return;
  const where = options.get('where');
  const attributes = options.get('attributes');
  return source('Sequelize', access.name, {
    filters: where ? [filterTerm(where)] : [],
    projected: !!attributes,
    aggregated: !!attributes && !isPlainSequelizeAttributes(attributes),
    joined: options.has('include'),
  });
}

// `Model.find(filter)`, optionally chained through lean, sort, select, populate and exec.
function mongooseSource(call: CallExpression, checker: CheckerAdapter) {
  const state: Partial<ChainState> = {};
  let current: Expression = call;
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    const access = current.expression;
    const owner = methodOwner(access.name, checker);
    if (access.name.text === 'find' && owner === 'Mongoose Model') {
      const [filter, projection] = current.arguments;
      if (current.arguments.length > 2) return;
      return source('Mongoose', access.name, {
        ...state,
        filters: filter ? [filterTerm(filter)] : [],
        projected: state.projected || !!projection,
      });
    }
    if (!mongooseSteps.has(access.name.text) || owner !== 'Mongoose Query') return;
    if (access.name.text === 'select') state.projected = true;
    if (access.name.text === 'populate') state.joined = true;
    current = ts.skipOuterExpressions(access.expression);
  }
}

// EntityManager takes an entity first. findAll carries its optional filter inside the options.
function mikroOrmSource(call: CallExpression, access: PropertyAccessExpression, checker: CheckerAdapter) {
  const name = access.name.text;
  if ((name !== 'find' && name !== 'findAll') || ormOwner(access, checker) !== 'MikroORM') return;
  const owner = declaringType(access.name, checker) ?? '';
  const entityArguments = owner.endsWith('EntityManager') ? 1 : owner.endsWith('EntityRepository') ? 0 : -1;
  if (entityArguments < 0) return;
  const optionsIndex = entityArguments + (name === 'find' ? 1 : 0);
  if (call.arguments.length < optionsIndex || call.arguments.length > optionsIndex + 1) return;
  const allowed = ['orderBy', 'populate', 'fields'];
  if (name === 'findAll') allowed.push('where');
  const options = optionsOf(call.arguments[optionsIndex], allowed);
  if (!options) return;
  const where = name === 'findAll' ? options.get('where') : call.arguments[entityArguments];
  return source('MikroORM', access.name, {
    filters: where ? [filterTerm(where)] : [],
    projected: options.has('fields'),
    joined: options.has('populate'),
  });
}

function literalText(argument: Expression | undefined): string | undefined {
  const value = argument && ts.skipOuterExpressions(argument);
  return value && ts.isStringLiteralLike(value) ? value.text : undefined;
}

// A `where` call of Knex, Objection or Kysely: an object filter, `(column, value)`, or `(column, op,
// value)`.
function builderFilter(where: CallExpression, name: string): FilterTerm {
  if (name === 'whereNull' || name === 'whereNotNull') return { kind: 'null-predicate' };
  const [first] = where.arguments;
  const column = literalText(first);
  if (column === undefined)
    return first && name === 'where' && where.arguments.length === 1 ? filterTerm(first) : { kind: 'opaque' };
  const operator = where.arguments.length === 3 ? literalText(where.arguments[1]) : '=';
  const equality = name !== 'whereIn' && operator === '=';
  const value = equality ? (where.arguments.length === 3 ? where.arguments[2] : where.arguments[1]) : undefined;
  return { kind: 'column', name: column.split('.').at(-1) ?? column, equality, value };
}

// Records one builder step; false when the step may change cardinality or the step is unknown.
function recordBuilderStep(state: ChainState, step: CallExpression, name: string): boolean {
  if (builderFilters.has(name)) {
    const alternative = name === 'orWhere';
    const term = builderFilter(step, alternative ? 'where' : name);
    if (alternative && term.kind === 'opaque') return false;
    if (term.kind === 'object' && !term.node.properties.length) return true;
    state.filters.push(term);
    // Call chains are walked backwards. This separates the current group from earlier conditions.
    if (alternative) state.filters.push({ kind: 'or' });
  } else if (name === 'select') {
    const selectsColumns = step.arguments.some((argument) => literalText(argument) !== '*');
    state.projected ||= selectsColumns;
    if (selectsColumns && !isPlainBuilderSelect(step.arguments)) state.aggregated = true;
  } else if (builderJoins.has(name) || name === 'withGraphFetched') state.joined = true;
  else if (name !== 'orderBy' && name !== 'selectAll' && name !== 'from' && name !== 'table' && name !== 'execute')
    return false;
  return true;
}

function emptyState(): ChainState {
  return { filters: [], projected: false, aggregated: false, joined: false, method: undefined };
}

// `knex('table')...` or `knex.select(...).from('table')...`, awaited.
function knexSource(call: CallExpression, context: PerformanceRuleContext) {
  const state = emptyState();
  let table = false;
  let current: Expression = call;
  while (ts.isCallExpression(current)) {
    const callee = current.expression;
    if (ts.isIdentifier(callee)) {
      if (!literalText(current.arguments[0]) || current.arguments.length !== 1) return;
      if (!context.isPackageType(callee, KNEX_PACKAGES, knexDatabaseTypes)) return;
      return source('Knex', state.method ?? callee, state);
    }
    if (!ts.isPropertyAccessExpression(callee) || methodOwner(callee.name, context.checker) !== 'Knex') return;
    const name = callee.name.text;
    state.method ??= callee.name;
    if (name === 'from' || name === 'table')
      table = current.arguments.length === 1 && !!literalText(current.arguments[0]);
    if (!recordBuilderStep(state, current, name)) return;
    if (context.isPackageType(callee.expression, KNEX_PACKAGES, knexDatabaseTypes))
      return table ? source('Knex', state.method, state) : undefined;
    current = ts.skipOuterExpressions(callee.expression);
  }
}

// `db.selectFrom('table').selectAll().where(...).execute()`.
function kyselySource(call: CallExpression, access: PropertyAccessExpression, checker: CheckerAdapter) {
  if (access.name.text !== 'execute' || methodOwner(access.name, checker) !== 'Kysely') return;
  const state = emptyState();
  let selected = false;
  let current = ts.skipOuterExpressions(access.expression);
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    const step = current.expression;
    if (methodOwner(step.name, checker) !== 'Kysely') return;
    const name = step.name.text;
    if (name === 'selectFrom')
      return selected && current.arguments.length === 1 && literalText(current.arguments[0])
        ? source('Kysely', access.name, state)
        : undefined;
    if (!kyselySteps.has(name) || !recordBuilderStep(state, current, name)) return;
    selected ||= name === 'select' || name === 'selectAll';
    current = ts.skipOuterExpressions(step.expression);
  }
}

// The terms of a Drizzle `where`: `eq(table.column, value)`, possibly inside `and(...)`.
function drizzleFilter(condition: Expression, filters: FilterTerm[]): void {
  const value = ts.skipOuterExpressions(condition);
  if (ts.isCallExpression(value) && ts.isIdentifier(value.expression)) {
    const [column] = value.arguments;
    if (value.expression.text === 'and') {
      for (const argument of value.arguments) drizzleFilter(argument, filters);
      return;
    }
    if (value.expression.text === 'eq' && column && ts.isPropertyAccessExpression(column)) {
      filters.push({ kind: 'column', name: column.name.text, equality: true, value: value.arguments[1] });
      return;
    }
  }
  filters.push({ kind: 'opaque' });
}

function drizzleSource(call: CallExpression, checker: CheckerAdapter) {
  const query = executedQuery(call, checker);
  if (!query || query.root.text !== 'select' || query.hasSetOperation) return;
  const state = emptyState();
  const fromTables = new Set<string>();
  const fromSymbols = new Set<object>();
  for (const step of query.steps) {
    if (!drizzleSteps.has(step.name)) return;
    if (builderJoins.has(step.name)) state.joined = true;
    if (step.name === 'from' && step.call.arguments[0]) {
      const table = ts.skipOuterExpressions(step.call.arguments[0]);
      if (ts.isIdentifier(table)) fromTables.add(table.text);
      const symbol = checker.getSymbolAtLocation(table);
      if (symbol) fromSymbols.add(symbol);
    }
    if (step.name === 'where' && step.call.arguments[0]) drizzleFilter(step.call.arguments[0], state.filters);
  }
  const selectArgs = query.root.parent.parent.arguments;
  state.projected = selectArgs.length > 0;
  state.aggregated = state.projected && !isPlainDrizzleSelect(selectArgs, fromTables, fromSymbols, checker);
  return source('Drizzle', query.root, state);
}

// `Model.query().where(...).orderBy(...)`, awaited.
function objectionSource(call: CallExpression, context: PerformanceRuleContext) {
  if (!context.isPackageType(call, OBJECTION_PACKAGES, ['QueryBuilder'])) return;
  const state = emptyState();
  let current: Expression = call;
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    const step = current.expression;
    const name = step.name.text;
    state.method ??= step.name;
    if (name === 'query') return current.arguments.length <= 1 ? source('Objection', state.method, state) : undefined;
    if (!objectionSteps.has(name) || !recordBuilderStep(state, current, name)) return;
    current = ts.skipOuterExpressions(step.expression);
  }
}

// `collection.find(filter).sort(...).toArray()`.
function mongoCountProjection(options: Expression): boolean {
  const projection = optionsOf(options, ['projection'])?.get('projection');
  if (!projection) return false;
  const literal = ts.skipOuterExpressions(projection);
  if (!ts.isObjectLiteralExpression(literal)) return false;
  const modes = new Set<string>();
  for (const property of literal.properties) {
    if (!ts.isPropertyAssignment(property) || ts.isComputedPropertyName(property.name)) return false;
    const flag = ts.skipOuterExpressions(property.initializer);
    if (!ts.isNumericLiteral(flag) || (flag.text !== '0' && flag.text !== '1')) return false;
    if (property.name.text !== '_id') modes.add(flag.text);
  }
  return modes.size <= 1;
}

// A filter can name the same alias twice (`{ $and: [f0, f0] }`) and each name would otherwise walk
// that initializer again, so completed results are cached; `active` still tracks the current path so
// a self-referential alias cannot recurse forever.
interface MongoCountScan {
  active: Map<Expression, number>;
  results: Map<Expression, boolean>;
  cycleDepth: number;
}

function isSafeMongoCountProperty(
  property: ObjectLiteralElementLike,
  projected: boolean,
  checker: CheckerAdapter,
  scan: MongoCountScan,
): boolean {
  if (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) {
    const name = staticPropertyName(property.name);
    if (name === undefined ? projected : mongoCountUnsupportedOperators.has(name)) return false;
    const next = ts.isPropertyAssignment(property) ? property.initializer : property.name;
    return isSafeMongoCountValue(next, projected, checker, scan);
  }
  if (ts.isSpreadAssignment(property)) {
    return !projected && isSafeMongoCountValue(property.expression, projected, checker, scan);
  }
  if (projected) return false;
  const name = staticPropertyName(property.name);
  return name === undefined || !mongoCountUnsupportedOperators.has(name);
}

function isSafeMongoCountPrimitive(value: Expression): boolean {
  return (
    ts.isStringLiteral(value) ||
    ts.isNoSubstitutionTemplateLiteral(value) ||
    ts.isTemplateExpression(value) ||
    ts.isNumericLiteral(value) ||
    ts.isBigIntLiteral(value) ||
    ts.isRegularExpressionLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

function isSafeMongoCountValue(
  expression: Expression,
  projected: boolean,
  checker: CheckerAdapter,
  scan: MongoCountScan,
  fromAlias = false,
): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isObjectLiteralExpression(value)) {
    return (
      (!fromAlias || !projected) &&
      value.properties.every((property) => isSafeMongoCountProperty(property, projected, checker, scan))
    );
  }
  if (ts.isArrayLiteralExpression(value)) {
    return (
      (!fromAlias || !projected) &&
      value.elements.every((element) =>
        ts.isSpreadElement(element)
          ? !projected && isSafeMongoCountValue(element.expression, projected, checker, scan)
          : isSafeMongoCountValue(element, projected, checker, scan),
      )
    );
  }
  if (ts.isIdentifier(value)) {
    if (isUnshadowedGlobal(value, 'undefined', checker)) return true;
    const initializer = constInitializer(value, checker);
    if (!initializer) return !projected;
    const activeDepth = scan.active.get(initializer);
    if (activeDepth !== undefined) {
      scan.cycleDepth = Math.min(scan.cycleDepth, activeDepth);
      return !projected;
    }
    const completed = scan.results.get(initializer);
    if (completed !== undefined) return completed;
    const myDepth = scan.active.size;
    const savedCycleDepth = scan.cycleDepth;
    scan.cycleDepth = Number.POSITIVE_INFINITY;
    scan.active.set(initializer, myDepth);
    const safe = isSafeMongoCountValue(initializer, projected, checker, scan, true);
    scan.active.delete(initializer);
    const subtreeCycleDepth = scan.cycleDepth;
    scan.cycleDepth = Math.min(savedCycleDepth, subtreeCycleDepth);
    // Cache results unless this node's traversal depended on a strict ancestor in `scan.active`.
    if (subtreeCycleDepth >= myDepth) scan.results.set(initializer, safe);
    return safe;
  }
  if (!projected) return true;
  if (isSafeMongoCountPrimitive(value)) return true;
  if (ts.isPrefixUnaryExpression(value)) {
    return isSafeMongoCountValue(value.operand, projected, checker, scan, fromAlias);
  }
  return false;
}

function mongoCountFilter(filter: Expression, projected: boolean, checker: CheckerAdapter): boolean {
  const scan: MongoCountScan = { active: new Map(), results: new Map(), cycleDepth: Number.POSITIVE_INFINITY };
  return isSafeMongoCountValue(filter, projected, checker, scan);
}

function mongodbSource(
  call: CallExpression,
  access: PropertyAccessExpression,
  context: PerformanceRuleContext,
  countOnly: boolean,
) {
  if (access.name.text !== 'toArray' || call.arguments.length) return;
  let projected = false;
  let current = ts.skipOuterExpressions(access.expression);
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    const step = current.expression;
    if (step.name.text === 'find') {
      if (!context.isPackageType(step.expression, MONGODB_PACKAGES, ['Collection'])) return;
      const [filter, options] = current.arguments;
      if (current.arguments.length > 2 || (options && (!countOnly || !mongoCountProjection(options)))) return;
      projected ||= options !== undefined;
      if (countOnly && filter && !mongoCountFilter(filter, projected, context.checker)) return;
      return source('MongoDB', step.name, { filters: filter ? [filterTerm(filter)] : [], projected });
    }
    if (step.name.text === 'project') projected = true;
    else if (step.name.text !== 'sort') return;
    current = ts.skipOuterExpressions(step.expression);
  }
}

// `statement.all(...)` whose `prepare(sql)` is inline or a const binding; a LIMIT or an id equality
// already reads one row, and a statement whose SQL is not visible stays quiet.
function sqliteSource(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (access.name.text !== 'all' || !context.isPackageType(access.expression, SQLITE_PACKAGES, ['Statement'])) return;
  const receiver = ts.skipOuterExpressions(access.expression);
  const statement = ts.isIdentifier(receiver) ? constInitializer(receiver, context.checker) : receiver;
  const sql =
    statement && ts.isCallExpression(statement) && ts.isPropertyAccessExpression(statement.expression)
      ? literalText(statement.arguments[0])
      : undefined;
  if (sql === undefined || isSingleRowSql(sql)) return;
  return source('better-sqlite3', access.name);
}

function rowSource(call: CallExpression, context: PerformanceRuleContext, countOnly: boolean): RowSource | undefined {
  const { checker } = context;
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access)) return ts.isIdentifier(access) ? knexSource(call, context) : undefined;
  return (
    typeormSource(call, access, checker) ??
    sequelizeSource(call, access, checker) ??
    mikroOrmSource(call, access, checker) ??
    mongooseSource(call, checker) ??
    kyselySource(call, access, checker) ??
    mongodbSource(call, access, context, countOnly) ??
    sqliteSource(call, access, context) ??
    drizzleSource(call, checker) ??
    knexSource(call, context) ??
    objectionSource(call, context)
  );
}

export { declaringType, maskOuterSql, maskSqlLiteralsAndComments, onlyOptionKeys, rowSource };
