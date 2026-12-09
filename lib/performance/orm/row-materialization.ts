import { ts } from '../engine/compiler.js';
import {
  awaitedResult,
  clientSideQuery,
  firstElementRead,
  literalComparisonValue,
  outsideWrappers,
} from '../query-loops/query-results.js';
import { checkCountForExistence } from './count-existence.js';
import { lengthRead } from './orm-result-uses.js';
import { rowSource } from './row-sources.js';
import type { CallExpression, Expression, MemberName, Node, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';
import type { FilterTerm, RowLibrary, RowSource } from '../types/row-source.js';

// Keys that hold one row per value whatever the schema says.
const keyNames = new Set(['id', '_id']);
const primaryKeyDecorators = new Set([
  'PrimaryGeneratedColumn',
  'PrimaryColumn',
  'ObjectIdColumn',
  'PrimaryKey',
  'SerializedPrimaryKey',
  'Unique',
]);
const columnDecorators = new Set(['Column', 'Property']);
const uniqueColumnOptions = new Set(['unique', 'primary']);
// Libraries whose explicit selection can be an aggregate (`count()`, Sequelize `fn('COUNT')`) that
// returns one row.
const aggregatingBuilders = new Set<RowLibrary>(['Knex', 'Kysely', 'Drizzle', 'Objection', 'Sequelize']);

const firstAdvice: Record<RowLibrary, string> = {
  TypeORM:
    'Use `findOne()` and keep the existing filter, order, selected columns and relations. It adds LIMIT 1 and returns null for an empty result.',
  Sequelize:
    'Use `findOne()` with the existing where, order, attributes and include options. Keep `raw: true` if the original query sets it. It adds LIMIT 1 and returns null for an empty result.',
  Mongoose:
    'Use `findOne()` with the same filter, sort, projection and population. Keep query modifiers such as `lean()`. The query returns null for an empty result.',
  MikroORM: 'Set `limit: 1` on the existing `find()` options, keeping the filter, orderBy, fields and populate.',
  MongoDB:
    'Use `findOne()` with the same filter, sort and projection. It reads one document and returns null for an empty result.',
  Knex: 'Use `.first()`, which adds LIMIT 1 and keeps undefined for an empty result.',
  Kysely: 'Add `.limit(1)` and use `executeTakeFirst()`; `executeTakeFirst()` alone adds no LIMIT.',
  Drizzle: 'Add `.limit(1)`, and keep a deterministic `orderBy` when the chosen row matters.',
  Objection:
    "Add `.limit(1)` and use `.first()`; Objection's `first()` adds no LIMIT unless the model sets `useLimitInFirst`.",
  'better-sqlite3': 'Use `.get()`, which steps to the first row only and returns undefined when nothing matches.',
};

// `findBy` takes no order, so its one-row form keeps the filter only.
const typeormFindByAdvice =
  'Use `findOneBy(where)`, which adds LIMIT 1; it returns null, not undefined, when nothing matches.';

const countAdvice: Partial<Record<RowLibrary, string>> = {
  Drizzle: 'Use `db.$count(table, where)` or `select({ total: count() })` with the same filter',
  MikroORM: 'Use `count()` on the same EntityManager or repository with the same filter',
  Objection: 'Use `.resultSize()` on the same query',
  MongoDB: 'Use `collection.countDocuments(filter)` with the same filter',
};

function filterAdvice(library: RowLibrary, field: string): string {
  switch (library) {
    case 'TypeORM':
      return `add \`${field}: value\` to every OR alternative when \`where\` is an array, and combine it with \`And()\` wherever the filter already constrains that field`;
    case 'Sequelize':
      return `\`where: { [Op.and]: [where, { ${field}: value }] }\``;
    case 'Drizzle':
      return `\`and(where, eq(table.${field}, value))\``;
    case 'Kysely':
      return `\`.where('${field}', '=', value)\``;
    case 'Knex':
    case 'Objection':
      return `\`.where('${field}', value)\``;
    default:
      return `\`{ $and: [filter, { ${field}: value }] }\``;
  }
}

function topKAdvice(library: RowLibrary, field: string, ascending: boolean): string {
  const upper = ascending ? 'ASC' : 'DESC';
  const lower = upper.toLowerCase();
  switch (library) {
    case 'TypeORM':
      return `\`order: { ${field}: '${upper}' }, take: limit\``;
    case 'Sequelize':
      return `\`order: [['${field}', '${upper}']], limit\``;
    case 'MikroORM':
      return `\`orderBy: { ${field}: '${lower}' }, limit\``;
    case 'Mongoose':
    case 'MongoDB':
      return `\`.sort({ ${field}: ${ascending ? 1 : -1} }).limit(limit)\``;
    case 'Drizzle':
      return `\`.orderBy(${lower}(table.${field})).limit(limit)\``;
    default:
      return `\`.orderBy('${field}', '${lower}').limit(limit)\``;
  }
}

// `const [row] = await query`: one binding, no rest element.
function destructuredFirst(result: Expression): Node | undefined {
  const value = outsideWrappers(result);
  const declaration = value.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== value) return;
  const pattern = declaration.name;
  if (!ts.isArrayBindingPattern(pattern) || pattern.elements.length !== 1) return;
  const [element] = pattern.elements;
  if (ts.isBindingElement(element) && !element.dotDotDotToken) return element;
}

function rowType(result: Expression, checker: CheckerAdapter): TypeAdapter | undefined {
  const type = checker.getTypeAtLocation(result);
  return checker.isArrayType(type) ? checker.getTypeArguments(type)[0] : undefined;
}

function declaresUniqueColumn(declaration: Node): boolean {
  const modifiers = ts.canHaveModifiers(declaration) ? declaration.modifiers : undefined;
  return (modifiers ?? []).some((modifier) => {
    if (!ts.isDecorator(modifier)) return false;
    const decorator = modifier.expression;
    const callee = ts.isCallExpression(decorator) ? decorator.expression : decorator;
    if (!ts.isIdentifier(callee)) return false;
    if (primaryKeyDecorators.has(callee.text)) return true;
    const options = ts.isCallExpression(decorator) ? decorator.arguments.find(ts.isObjectLiteralExpression) : undefined;
    return (
      columnDecorators.has(callee.text) &&
      !!options?.properties.some(
        (property) =>
          ts.isPropertyAssignment(property) &&
          ts.isIdentifier(property.name) &&
          uniqueColumnOptions.has(property.name.text) &&
          property.initializer.kind === ts.SyntaxKind.TrueKeyword,
      )
    );
  });
}

function objectKeys(filter: ObjectLiteralExpression): string[] | undefined {
  const keys: string[] = [];
  for (const property of filter.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    if (ts.isComputedPropertyName(property.name)) return;
    keys.push(property.name.text);
  }
  return keys;
}

type FilterCondition = Exclude<FilterTerm, { kind: 'or' }>;

function filterGroups(terms: readonly FilterTerm[]): FilterCondition[][] {
  const groups: FilterCondition[][] = [];
  let group: FilterCondition[] = [];
  for (const term of terms) {
    if (term.kind !== 'or') group.push(term);
    else if (group.length) {
      groups.push(group);
      group = [];
    }
  }
  if (group.length) groups.push(group);
  return groups;
}

function groupPinsKey(group: readonly FilterCondition[], unique: (key: string) => boolean) {
  for (const term of group) {
    if (term.kind === 'opaque') return undefined;
    const keys = term.kind === 'object' ? objectKeys(term.node) : term.equality ? [term.name] : [];
    if (!keys) return undefined;
    if (keys.some(unique)) return true;
  }
  return false;
}

function integerKeyEquality(term: FilterCondition): { name: string; value: number } | undefined {
  let name: string | undefined;
  let value: string | number | boolean | undefined;
  if (term.kind === 'column') {
    if (!term.equality) return;
    name = term.name;
    value = literalComparisonValue(term.value);
  } else if (term.kind === 'object') {
    const keys = objectKeys(term.node);
    const [property] = term.node.properties;
    if (keys?.length !== 1 || !property || !ts.isPropertyAssignment(property)) return;
    [name] = keys;
    value = literalComparisonValue(property.initializer);
  }
  if (name === undefined || typeof value !== 'number' || !Number.isSafeInteger(value)) return;
  return { name, value };
}

function distinctIntegerKeyBranches(groups: readonly (readonly FilterCondition[])[]): boolean {
  // Other predicates may make a branch contradictory. Compare only a lone equality in each branch.
  const first = groups[0]?.length === 1 ? integerKeyEquality(groups[0][0]) : undefined;
  if (!first) return false;
  const values = new Set<number>();
  for (const group of groups) {
    const entry = group.length === 1 ? integerKeyEquality(group[0]) : undefined;
    if (!entry || entry.name !== first.name) return false;
    values.add(entry.value);
  }
  return values.size > 1;
}

// A visible branch without a key restriction can return multiple rows. When all alternatives
// pin keys, a report requires distinct values on the same key in simple readable branches.
function pinsUniqueKey(source: RowSource, row: TypeAdapter | undefined, checker: CheckerAdapter) {
  const unique = (key: string) =>
    keyNames.has(key) || !!(row && checker.getPropertyOfType(row, key)?.declarations?.some(declaresUniqueColumn));
  const groups = filterGroups(source.filters);
  if (!groups.length) return false;
  if (groups.length === 1) return groupPinsKey(groups[0], unique);
  if (groups.some((group) => groupPinsKey(group, unique) === false)) return false;
  // A predicate the source omits can narrow its branch arbitrarily, so the visible branches are
  // not the whole filter and their distinct keys prove nothing.
  if (!source.joined && !source.omittedPredicate && distinctIntegerKeyBranches(groups)) return false;
}

function mongoEqualityValue(expression: Expression): string | number | boolean | undefined {
  const direct = literalComparisonValue(expression);
  if (direct !== undefined) return direct;
  const unwrapped = ts.skipOuterExpressions(expression);
  if (!ts.isObjectLiteralExpression(unwrapped)) return;
  // Reject spreads or computed keys because they could override `$eq` at runtime.
  if (
    !unwrapped.properties.every(
      (property) =>
        (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
        !ts.isComputedPropertyName(property.name),
    )
  ) {
    return;
  }
  const eqProperty = unwrapped.properties.findLast(
    (property) =>
      ts.isPropertyAssignment(property) && !ts.isComputedPropertyName(property.name) && property.name.text === '$eq',
  );
  if (eqProperty && ts.isPropertyAssignment(eqProperty)) {
    return literalComparisonValue(eqProperty.initializer);
  }
}

function fieldEquality(term: FilterCondition, field: string, library: RowLibrary) {
  if (term.kind === 'column' && term.name === field && term.equality) return literalComparisonValue(term.value);
  if (term.kind !== 'object' || !objectKeys(term.node)?.includes(field)) return;
  const property = term.node.properties.findLast(
    (entry) =>
      (ts.isPropertyAssignment(entry) || ts.isShorthandPropertyAssignment(entry)) &&
      !ts.isComputedPropertyName(entry.name) &&
      entry.name.text === field,
  );
  if (property && ts.isPropertyAssignment(property)) {
    return library === 'MongoDB' || library === 'Mongoose'
      ? mongoEqualityValue(property.initializer)
      : literalComparisonValue(property.initializer);
  }
}

// A comparison repeated only in some OR branches does not constrain the entire query result.
function filtersField(source: RowSource, field: string, value: string | number | boolean | undefined): boolean {
  if (value === undefined) return false;
  const groups = filterGroups(source.filters);
  return (
    groups.length > 0 &&
    groups.every((group) => group.some((term) => fieldEquality(term, field, source.library) === value))
  );
}

function isArrayLikeType(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const members = type.isUnion() ? (type.types ?? [type]) : [type];
  return members.some(
    (member) =>
      Boolean(member.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown)) ||
      checker.isArrayType(member) ||
      checker.isTupleType?.(member) === true,
  );
}

// A field JavaScript reads from the loaded row that the database also stores: not a getter or method.
function storedField(row: TypeAdapter | undefined, field: string, checker: CheckerAdapter): boolean {
  if (!row || row.flags & ts.TypeFlags.Any) return true;
  const symbol = checker.getPropertyOfType(row, field);
  return (
    !!symbol &&
    !symbol.declarations?.some(
      (declaration) =>
        ts.isGetAccessorDeclaration(declaration) ||
        ts.isMethodDeclaration(declaration) ||
        ts.isMethodSignature(declaration),
    )
  );
}

// `sort((a, b) => a.field - b.field)` sorts ascending; the mirrored comparator sorts descending.
function sortDirection(sort: MemberName, checker: CheckerAdapter): 'ASC' | 'DESC' | undefined {
  const call = sort.parent.parent;
  const callback = ts.isCallExpression(call) && call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return;
  const [first] = callback.parameters;
  const body = ts.isBlock(callback.body)
    ? callback.body.statements.find(ts.isReturnStatement)?.expression
    : callback.body;
  const difference = body && ts.skipOuterExpressions(body);
  if (!difference || !ts.isBinaryExpression(difference) || !first || !ts.isIdentifier(first.name)) return;
  const left = ts.skipOuterExpressions(difference.left);
  // SQL orders text lexically, while subtraction coerces text to numbers.
  const type = checker.getTypeAtLocation(left);
  const members = type.isUnion() ? (type.types ?? [type]) : [type];
  if (members.some((member) => member.flags & ts.TypeFlags.StringLike)) return;
  if (ts.isPropertyAccessExpression(left) && ts.isIdentifier(left.expression)) {
    return left.expression.text === first.name.text ? 'ASC' : 'DESC';
  }
}

function reportClientSide(
  source: RowSource,
  result: Expression,
  clientSide: NonNullable<ReturnType<typeof clientSideQuery>>,
  context: PerformanceRuleContext,
) {
  const { library } = source;
  if (source.projected || !storedField(rowType(result, context.checker), clientSide.field, context.checker)) return;
  if (clientSide.method.text === 'filter') {
    const mongoArrayField =
      (library === 'MongoDB' || library === 'Mongoose') &&
      !!clientSide.fieldNode &&
      isArrayLikeType(context.checker.getTypeAtLocation(clientSide.fieldNode), context.checker);
    if (!mongoArrayField && filtersField(source, clientSide.field, clientSide.value)) return;
    context.report(
      clientSide.method,
      'orm-filter-materialization',
      `This ${library} query loads rows that JavaScript then filters by one field. Move the test into the query, for example ${filterAdvice(library, clientSide.field)}; check NULL handling, collation and comparison semantics.`,
    );
    return;
  }
  const direction = sortDirection(clientSide.method, context.checker);
  if (!direction) return;
  context.report(
    clientSide.method,
    'orm-top-k-materialization',
    `This ${library} query loads all rows that JavaScript then sorts and truncates. Sort and limit in the query, for example ${topKAdvice(library, clientSide.field, direction === 'ASC')}. Retain the existing query order as tie-break keys and preserve NULL ordering.`,
  );
}

function reportRowReads(call: CallExpression, result: Expression, context: PerformanceRuleContext) {
  const awaited = ts.isAwaitExpression(result) ? result : undefined;
  const length = awaited && lengthRead(awaited);
  const first = firstElementRead(result) ?? destructuredFirst(result);
  const clientSide = awaited && clientSideQuery(result);
  if (!length && !first && !clientSide) return;
  const source = rowSource(call, context);
  if (!source) return;
  const sqlite = source.library === 'better-sqlite3';
  const counting = countAdvice[source.library];
  // A projection can aggregate (`select({ total: count() })`), so its row count is not a plain count.
  if (length && counting && !source.joined && !source.projected) {
    context.report(
      length,
      'orm-count-materialization',
      `This ${source.library} query loads every matching record only to read its length. ${counting} so the database counts; check that scopes and the numeric result type still match.`,
    );
  }
  const aggregate = source.projected && aggregatingBuilders.has(source.library);
  if (
    first &&
    !aggregate &&
    (sqlite || pinsUniqueKey(source, rowType(result, context.checker), context.checker) === false)
  ) {
    context.report(
      source.method,
      'orm-first-materialization',
      `This ${source.library} query loads every matching row but only the first is read. ${source.library === 'TypeORM' && source.method.text === 'findBy' ? typeormFindByAdvice : firstAdvice[source.library]}`,
    );
  }
  if (clientSide && !sqlite) reportClientSide(source, result, clientSide, context);
}

function checkRowReads(call: CallExpression, context: PerformanceRuleContext): void {
  checkCountForExistence(call, context);
  const access = call.expression;
  // better-sqlite3 reads synchronously, so its result is the call itself.
  const result =
    awaitedResult(call) ?? (ts.isPropertyAccessExpression(access) && access.name.text === 'all' ? call : undefined);
  if (result) reportRowReads(call, result, context);
}

export { checkRowReads, destructuredFirst };
