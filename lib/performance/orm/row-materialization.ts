import { ts } from '../engine/compiler.js';
import { awaitedResult, clientSideQuery, firstElementRead, outsideWrappers } from '../query-loops/query-results.js';
import { checkCountForExistence } from './count-existence.js';
import { namesIdentity, selectsMongoIdentity } from './mongo-identity.js';
import { lengthRead } from './orm-result-uses.js';
import { rowSource } from './row-sources.js';
import { hasTypeormEntityDecorator, typeormRowTable } from '../schema/typeorm-schema.js';
import { sequelizeTableOf } from '../schema/sequelize-schema.js';
import { pinsTypeormKey } from './typeorm-row-key.js';
import { typeormReadableColumn } from './typeorm-projection.js';
import type {
  CallExpression,
  ClassDeclaration,
  Expression,
  MemberName,
  Node,
  ObjectLiteralExpression,
  PropertyDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';
import type { SchemaTable } from '../types/schema-model.js';
import type { FilterTerm, RowLibrary, RowSource } from '../types/row-source.js';

// Keys that hold one row per value whatever the schema says.
const keyNames = new Set(['id', '_id']);
const primaryKeyDecorators = new Set([
  'PrimaryGeneratedColumn',
  'PrimaryColumn',
  'ObjectIdColumn',
  'PrimaryKey',
  'SerializedPrimaryKey',
]);
const columnDecorators = new Set(['Column', 'Property']);
// Libraries whose explicit selection can be an aggregate (`count()`, Sequelize `fn('COUNT')`) that
// returns one row.
const aggregatingBuilders = new Set<RowLibrary>(['Knex', 'Kysely', 'Drizzle', 'Objection', 'Sequelize']);

const firstAdvice: Record<RowLibrary, string> = {
  TypeORM:
    'Keep `find()` and add `take: 1` to the existing options. Keep reading the first array element. SQL Server requires an order when using `take`.',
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

interface ModelUniqueKeys {
  uniqueSets: string[][];
  nonUniqueColumns: Set<string>;
}

function decoratorInfo(modifier: Node) {
  if (!ts.isDecorator(modifier)) return;
  const decorator = modifier.expression;
  const callee = ts.isCallExpression(decorator) ? decorator.expression : decorator;
  if (!ts.isIdentifier(callee)) return;
  return { name: callee.text, call: ts.isCallExpression(decorator) ? decorator : undefined };
}

function hasColumnOption(call: CallExpression | undefined, option: string): boolean {
  const options = call?.arguments.find(ts.isObjectLiteralExpression);
  return !!options?.properties.some(
    (property) =>
      ts.isPropertyAssignment(property) &&
      ts.isIdentifier(property.name) &&
      property.name.text === option &&
      property.initializer.kind === ts.SyntaxKind.TrueKeyword,
  );
}

function classUniqueColumns(decoratorCall: CallExpression | undefined): string[] | undefined {
  const array = decoratorCall?.arguments.find(ts.isArrayLiteralExpression);
  if (!array?.elements.length) return;
  const columns: string[] = [];
  for (const element of array.elements) {
    if (!ts.isStringLiteralLike(element)) return;
    columns.push(element.text);
  }
  return columns;
}

function collectClassUniqueSets(entity: ClassDeclaration, uniqueSets: string[][]): void {
  for (const modifier of entity.modifiers ?? []) {
    const info = decoratorInfo(modifier);
    if (info?.name !== 'Unique') continue;
    const columns = classUniqueColumns(info.call);
    if (columns) uniqueSets.push(columns);
  }
}

function collectMemberKeys(
  member: PropertyDeclaration,
  primaryKeys: string[],
  uniqueSets: string[][],
  nonUniqueColumns: Set<string>,
): void {
  if (!ts.isIdentifier(member.name)) return;
  const name = member.name.text;
  let isPrimary = false;
  let isUnique = false;
  let isColumn = false;
  for (const modifier of member.modifiers ?? []) {
    const info = decoratorInfo(modifier);
    if (!info) continue;
    if (primaryKeyDecorators.has(info.name)) isPrimary = true;
    else if (info.name === 'Unique') isUnique = true;
    else if (columnDecorators.has(info.name)) {
      isColumn = true;
      isPrimary ||= hasColumnOption(info.call, 'primary');
      isUnique ||= hasColumnOption(info.call, 'unique');
    }
  }
  if (isPrimary) primaryKeys.push(name);
  if (isUnique) uniqueSets.push([name]);
  else if (isColumn && !isPrimary) nonUniqueColumns.add(name);
}

function baseEntityClass(entity: ClassDeclaration, checker: CheckerAdapter): Node | undefined {
  const base = entity.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)?.types[0];
  if (!base || !ts.isIdentifier(base.expression)) return;
  return checker.getTypeAtLocation(base).getSymbol()?.valueDeclaration;
}

function modelUniqueKeys(row: TypeAdapter | undefined, checker: CheckerAdapter): ModelUniqueKeys {
  const uniqueSets: string[][] = [];
  const primaryKeys: string[] = [];
  const nonUniqueColumns = new Set<string>();
  const visited = new Set<Node>();
  let entity = row?.getSymbol()?.valueDeclaration;
  while (entity && ts.isClassDeclaration(entity) && !visited.has(entity)) {
    visited.add(entity);
    collectClassUniqueSets(entity, uniqueSets);
    for (const member of entity.members) {
      if (ts.isPropertyDeclaration(member)) collectMemberKeys(member, primaryKeys, uniqueSets, nonUniqueColumns);
    }
    entity = baseEntityClass(entity, checker);
  }
  if (primaryKeys.length) uniqueSets.push(primaryKeys);
  if (primaryKeys.length > 1) {
    for (const key of primaryKeys) {
      if (!uniqueSets.some((set) => set.length === 1 && set[0] === key)) nonUniqueColumns.add(key);
    }
  }
  return { uniqueSets, nonUniqueColumns };
}

const SCALAR_TYPE_FLAGS =
  ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike | ts.TypeFlags.BigIntLike | ts.TypeFlags.BooleanLike;

const SINGLE_VALUE_OBJECT_TYPES = new Set([
  'ObjectId',
  'UUID',
  'Date',
  'Binary',
  'Decimal128',
  'Long',
  'Int32',
  'Double',
  'Timestamp',
  'BSONRegExp',
  'Buffer',
  'Uint8Array',
]);

const OPERATOR_PROPERTIES = ['$in', '$nin', '$ne', '$gt', '$gte', '$lt', '$lte', '$regex', '$exists'];

type PredicateValueKind = 'single' | 'multi' | 'unknown';

function classifyPredicateType(type: TypeAdapter, checker: CheckerAdapter): PredicateValueKind {
  if (type.flags & SCALAR_TYPE_FLAGS) return 'single';
  if (type.isUnion() && type.types?.length) {
    const kinds = type.types.map((member) => classifyPredicateType(member, checker));
    if (kinds.every((kind) => kind === 'single')) return 'single';
    if (kinds.some((kind) => kind === 'multi')) return 'multi';
    return 'unknown';
  }
  if (type.flags & ts.TypeFlags.Intersection && type.types?.length) {
    const kinds = type.types.map((member) => classifyPredicateType(member, checker));
    if (kinds.some((kind) => kind === 'single')) return 'single';
    if (kinds.some((kind) => kind === 'multi')) return 'multi';
    return 'unknown';
  }
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.Undefined | ts.TypeFlags.Null)) {
    return 'multi';
  }
  if (type.flags & ts.TypeFlags.TypeParameter) return 'unknown';
  const symbolName = type.getSymbol()?.name ?? type.aliasSymbol?.name;
  if (symbolName && SINGLE_VALUE_OBJECT_TYPES.has(symbolName)) return 'single';
  if (checker.isArrayType(type) || Boolean(checker.isTupleType?.(type))) return 'multi';
  if (
    type.flags & ts.TypeFlags.Object &&
    (symbolName === '__type' || OPERATOR_PROPERTIES.some((prop) => Boolean(type.getProperty(prop))))
  ) {
    return 'multi';
  }
  return 'unknown';
}

function classifyPredicateValue(expression: Expression, checker: CheckerAdapter): PredicateValueKind {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isObjectLiteralExpression(value) || ts.isArrayLiteralExpression(value)) return 'multi';
  return classifyPredicateType(checker.getTypeAtLocation(value), checker);
}

function objectEqualityKeys(filter: ObjectLiteralExpression, checker: CheckerAdapter): Set<string> | undefined {
  const keys = new Set<string>();
  for (const property of filter.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    if (ts.isComputedPropertyName(property.name)) return;
    const value = ts.isPropertyAssignment(property) ? property.initializer : property.name;
    const kind = classifyPredicateValue(value, checker);
    if (kind === 'unknown') return;
    if (kind === 'single') keys.add(property.name.text);
  }
  return keys;
}

function pinsAnyUniqueKey(
  pinnedKeys: Set<string>,
  uniqueSets: string[][],
  nonUniqueColumns: Set<string>,
  allowIdFallback = true,
): boolean {
  if (uniqueSets.some((keySet) => keySet.every((key) => pinnedKeys.has(key)))) return true;
  for (const key of pinnedKeys) {
    if ((key === '_id' || (allowIdFallback && keyNames.has(key))) && !nonUniqueColumns.has(key)) return true;
  }
  return false;
}

function opaqueAlternativesPinKey(
  alternatives: readonly ObjectLiteralExpression[] | undefined,
  keysModel: ModelUniqueKeys,
  checker: CheckerAdapter,
  allowIdFallback: boolean,
): boolean | undefined {
  if (!alternatives) return undefined;
  if (alternatives.length !== 1) {
    return alternatives.some((alt) => !objectEqualityKeys(alt, checker)) ? undefined : false;
  }
  const keys = objectEqualityKeys(alternatives[0], checker);
  if (!keys) return undefined;
  return pinsAnyUniqueKey(keys, keysModel.uniqueSets, keysModel.nonUniqueColumns, allowIdFallback);
}

// TypeORM: the schema reader knows which columns a composite @JoinColumn or a partial index covers,
// so the keys an entity declares decide. A term it cannot see leaves the answer open.
function pinsTypeormFilters(
  table: SchemaTable,
  filters: readonly FilterTerm[],
  checker: CheckerAdapter,
): boolean | undefined {
  let inconclusive = false;
  for (const term of filters) {
    const alternatives =
      term.kind === 'object' ? [term.node] : term.kind === 'opaque' ? term.readableAlternatives : undefined;
    if (!alternatives?.length) {
      inconclusive = true;
      continue;
    }
    // Any alternative can be the runtime filter, so every one of them has to pin a key.
    let pinned = true;
    for (const node of alternatives) {
      const alternative = pinsTypeormKey(table, { kind: 'object', node }, checker);
      if (alternative === true) continue;
      pinned = false;
      if (alternative === undefined) inconclusive = true;
    }
    if (pinned) return true;
  }
  // A declaration the reader could not follow may hide the key that makes this a one-row read.
  return inconclusive || !table.complete ? undefined : false;
}

// True when the filter fixes a key column (or full composite key), false when it visibly does not,
// and undefined when the filter cannot be read.
function pinsUniqueKey(source: RowSource, row: TypeAdapter | undefined, checker: CheckerAdapter) {
  if (source.library === 'TypeORM') {
    const entity = row?.getSymbol()?.declarations?.find(ts.isClassDeclaration);
    const table = typeormRowTable(entity, checker);
    if (table) return pinsTypeormFilters(table, source.filters, checker);
    if (hasTypeormEntityDecorator(entity, checker)) return undefined;
  }
  const keysModel = modelUniqueKeys(row, checker);
  const mongo = source.library === 'MongoDB' || source.library === 'Mongoose';
  const allowIdFallback = source.library !== 'MongoDB';
  const columnEqualities = new Set<string>();
  for (const term of source.filters) {
    if (term.kind === 'opaque') {
      const pinned = opaqueAlternativesPinKey(term.readableAlternatives, keysModel, checker, allowIdFallback);
      if (pinned !== false) return pinned;
      continue;
    }
    if (term.kind === 'object') {
      // `_id: {$in: [...]}` pins a row only while the predicate names one identity.
      if (mongo && namesIdentity(term.node)) {
        return selectsMongoIdentity(term.node, checker, source.library === 'Mongoose');
      }
      const keys = objectEqualityKeys(term.node, checker);
      if (!keys) return undefined;
      if (pinsAnyUniqueKey(keys, keysModel.uniqueSets, keysModel.nonUniqueColumns, allowIdFallback)) return true;
      continue;
    }
    if (term.equality) columnEqualities.add(term.name);
  }
  return pinsAnyUniqueKey(columnEqualities, keysModel.uniqueSets, keysModel.nonUniqueColumns, allowIdFallback);
}

function literalEqualityValue(expression: Expression): string | number | boolean | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isStringLiteralLike(value)) return value.text;
  if (value.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (value.kind === ts.SyntaxKind.FalseKeyword) return false;
  let negative = false;
  let numeric = value;
  if (ts.isPrefixUnaryExpression(numeric) && numeric.operator === ts.SyntaxKind.MinusToken) {
    negative = true;
    numeric = ts.skipOuterExpressions(numeric.operand);
  }
  if (ts.isNumericLiteral(numeric) && Number.isFinite(Number(numeric.text))) {
    const parsed = Number(numeric.text);
    return negative ? -parsed : parsed;
  }
}

function objectFiltersField(
  filter: ObjectLiteralExpression,
  field: string,
  expectedValue: string | number | boolean | undefined,
  checker: CheckerAdapter,
): boolean {
  let matched = false;
  for (const property of filter.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return true;
    if (ts.isComputedPropertyName(property.name)) return true;
    if (property.name.text !== field) continue;
    const value = ts.isPropertyAssignment(property) ? property.initializer : property.name;
    if (classifyPredicateValue(value, checker) !== 'single') return false;
    const literal = literalEqualityValue(value);
    if (expectedValue !== undefined && literal !== expectedValue) return false;
    matched = true;
  }
  return matched;
}

// An unseen predicate may already constrain the field. Visible alternatives must each enforce the same equality.
function filtersField(
  source: RowSource,
  field: string,
  expectedValue: string | number | boolean | undefined,
  checker: CheckerAdapter,
): boolean {
  return source.filters.some((term) => {
    if (term.kind === 'column') {
      if (!term.equality || term.name !== field) return false;
      if (expectedValue === undefined) return true;
      return term.value !== undefined && literalEqualityValue(term.value) === expectedValue;
    }
    const filters = term.kind === 'object' ? [term.node] : term.readableAlternatives;
    return !filters || filters.every((filter) => objectFiltersField(filter, field, expectedValue, checker));
  });
}

const mikroOrmKeyDecorators = new Set(['PrimaryKey', 'SerializedPrimaryKey']);
const mikroOrmDecorators = new Set(['Entity', 'PrimaryKey', 'SerializedPrimaryKey', 'Property']);

function hasMikroOrmDecorator(entity: ClassDeclaration): boolean {
  if (
    (entity.modifiers ?? []).some((modifier) => {
      const info = decoratorInfo(modifier);
      return !!info && mikroOrmDecorators.has(info.name);
    })
  )
    return true;
  return entity.members.some(
    (member) =>
      ts.isPropertyDeclaration(member) &&
      (member.modifiers ?? []).some((modifier) => {
        const info = decoratorInfo(modifier);
        return !!info && mikroOrmDecorators.has(info.name);
      }),
  );
}

function mikroOrmReadableColumn(row: TypeAdapter, field: string, checker: CheckerAdapter): boolean | undefined {
  const entity = row.getSymbol()?.valueDeclaration;
  if (
    !entity ||
    !ts.isClassDeclaration(entity) ||
    entity.getSourceFile().isDeclarationFile ||
    !hasMikroOrmDecorator(entity)
  )
    return undefined;
  const symbol = checker.getPropertyOfType(row, field);
  if (!symbol?.declarations?.length) return false;
  for (const declaration of symbol.declarations) {
    if (!ts.isPropertyDeclaration(declaration)) continue;
    for (const modifier of declaration.modifiers ?? []) {
      const info = decoratorInfo(modifier);
      if (!info) continue;
      if (mikroOrmKeyDecorators.has(info.name)) return true;
      if (info.name !== 'Property') continue;
      const options = info.call?.arguments.find(ts.isObjectLiteralExpression);
      const persistProp = options?.properties.find(
        (property) =>
          ts.isPropertyAssignment(property) && ts.isIdentifier(property.name) && property.name.text === 'persist',
      );
      return !(
        persistProp &&
        ts.isPropertyAssignment(persistProp) &&
        persistProp.initializer.kind === ts.SyntaxKind.FalseKeyword
      );
    }
  }
  return false;
}

function hasSequelizeRawTrue(call: CallExpression): boolean {
  const arg = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!arg || !ts.isObjectLiteralExpression(arg)) return false;
  return arg.properties.some(
    (property) =>
      ts.isPropertyAssignment(property) &&
      ts.isIdentifier(property.name) &&
      property.name.text === 'raw' &&
      ts.skipOuterExpressions(property.initializer).kind === ts.SyntaxKind.TrueKeyword,
  );
}

function sequelizeReadableColumn(call: CallExpression, field: string, checker: CheckerAdapter): boolean | undefined {
  if (!ts.isPropertyAccessExpression(call.expression)) return undefined;
  const table = sequelizeTableOf(call.expression.expression, checker);
  if (!table) return undefined;
  const column = table.columns.get(field);
  if (column?.type === 'virtual') return false;
  if (column?.getter && !hasSequelizeRawTrue(call)) return false;
  if (table.complete && !column) return false;
  return !!column;
}

function anyMayBeArray(type: TypeAdapter, checker: CheckerAdapter): boolean {
  if (checker.isArrayType(type) || Boolean(checker.isTupleType?.(type))) return true;
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown)) return true;
  if (type.isUnion() && type.types?.length) return type.types.some((member) => anyMayBeArray(member, checker));
  return false;
}

// Whether the field can hold an array, including when the row type gives no evidence either way.
function fieldMayBeArray(row: TypeAdapter, field: string, checker: CheckerAdapter): boolean {
  const symbol = checker.getPropertyOfType(row, field);
  if (!symbol?.declarations?.length) return true;
  return symbol.declarations.some((declaration) => anyMayBeArray(checker.getTypeAtLocation(declaration), checker));
}

// A field JavaScript reads from the loaded row that the database also stores: not a getter, method or transient/virtual field.
function storedField(
  source: RowSource,
  call: CallExpression,
  row: TypeAdapter | undefined,
  field: string,
  checker: CheckerAdapter,
): boolean {
  if (!row || row.flags & ts.TypeFlags.Any) return false;
  const typeormColumn = typeormReadableColumn(row, field, checker);
  if (typeormColumn !== undefined) return typeormColumn;
  if (source.library === 'MikroORM') {
    const mikroColumn = mikroOrmReadableColumn(row, field, checker);
    if (mikroColumn !== undefined) return mikroColumn;
  }
  if (source.library === 'Sequelize') {
    const seqColumn = sequelizeReadableColumn(call, field, checker);
    if (seqColumn !== undefined) return seqColumn;
  }
  // A document equality also matches array elements (`{ tags: 'a' }` matches `['a']`), so the query
  // predicate matches more rows than the JavaScript test unless the field cannot hold an array.
  if ((source.library === 'MongoDB' || source.library === 'Mongoose') && fieldMayBeArray(row, field, checker))
    return false;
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

function numericSortOperand(operand: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(operand);
  const members = type.isUnion() ? (type.types ?? [type]) : [type];
  return members.length > 0 && members.every((member) => Boolean(member.flags & ts.TypeFlags.NumberLike));
}

// `sort((a, b) => a.field - b.field)` sorts ascending; the mirrored comparator sorts descending.
function sortDirection(sort: MemberName, checker: CheckerAdapter): 'ASC' | 'DESC' | undefined {
  const call = sort.parent.parent;
  const callback = ts.isCallExpression(call) && call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return;
  const [first, second] = callback.parameters;
  const body = ts.isBlock(callback.body)
    ? callback.body.statements.find(ts.isReturnStatement)?.expression
    : callback.body;
  const difference = body && ts.skipOuterExpressions(body);
  if (
    !difference ||
    !ts.isBinaryExpression(difference) ||
    difference.operatorToken.kind !== ts.SyntaxKind.MinusToken ||
    !first ||
    !second ||
    !ts.isIdentifier(first.name) ||
    !ts.isIdentifier(second.name) ||
    first.name.text === second.name.text
  )
    return;
  const left = ts.skipOuterExpressions(difference.left);
  const right = ts.skipOuterExpressions(difference.right);
  // Subtraction coerces unknown values, which may not match database ordering.
  if (!numericSortOperand(left, checker) || !numericSortOperand(right, checker)) return;
  if (
    !ts.isPropertyAccessExpression(left) ||
    !ts.isIdentifier(left.expression) ||
    !ts.isPropertyAccessExpression(right) ||
    !ts.isIdentifier(right.expression) ||
    left.name.text !== right.name.text
  )
    return;
  if (left.expression.text === first.name.text && right.expression.text === second.name.text) return 'ASC';
  if (left.expression.text === second.name.text && right.expression.text === first.name.text) return 'DESC';
}

function reportClientSide(
  source: RowSource,
  call: CallExpression,
  result: Expression,
  clientSide: NonNullable<ReturnType<typeof clientSideQuery>>,
  context: PerformanceRuleContext,
) {
  const { library } = source;
  if (
    source.projected ||
    source.joined ||
    !storedField(source, call, rowType(result, context.checker), clientSide.field, context.checker)
  )
    return;
  if (clientSide.method.text === 'filter') {
    if (filtersField(source, clientSide.field, clientSide.value, context.checker)) return;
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
    `This ${library} query loads all rows that JavaScript then sorts and truncates. Sort and limit in the query, for example ${topKAdvice(library, clientSide.field, direction === 'ASC')}. Retain the existing query order as tie-break keys and preserve NULL and NaN ordering.`,
  );
}

function reportRowReads(call: CallExpression, result: Expression, context: PerformanceRuleContext) {
  const awaited = ts.isAwaitExpression(result) ? result : undefined;
  const length = awaited && lengthRead(awaited);
  const first = firstElementRead(result) ?? destructuredFirst(result);
  const clientSide = awaited && clientSideQuery(result, context.checker);
  if (!length && !first && !clientSide) return;
  const source = rowSource(call, context);
  if (!source) return;
  const sqlite = source.library === 'better-sqlite3';
  const counting = countAdvice[source.library];
  const aggregate = source.aggregated ?? (source.projected && aggregatingBuilders.has(source.library));
  // A projection can aggregate (`select({ total: count() })`), so its row count is not a plain count.
  if (length && counting && !source.joined && !aggregate) {
    context.report(
      length,
      'orm-count-materialization',
      `This ${source.library} query loads every matching record only to read its length. ${counting} so the database counts; check that scopes and the numeric result type still match.`,
    );
  }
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
  if (clientSide && !sqlite) reportClientSide(source, call, result, clientSide, context);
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
