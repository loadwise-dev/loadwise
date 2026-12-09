import { ts } from '../engine/compiler.js';
import { unchangedConstant } from '../collections/collection-bindings.js';
import { awaitedResult, clientSideQuery, firstElementRead, outsideWrappers } from '../query-loops/query-results.js';
import { checkCountForExistence } from './count-existence.js';
import { lengthRead } from './orm-result-uses.js';
import { rowSource } from './row-sources.js';
import { hasTypeormEntityDecorator, typeormRowTable } from '../schema/typeorm-schema.js';
import { pinsTypeormKey } from './typeorm-row-key.js';
import type { CallExpression, Expression, MemberName, Node, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';
import type { RowLibrary, RowSource } from '../types/row-source.js';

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

const hexObjectIdPattern = /^[0-9a-f]{24}$/i;

function literalIdentityKey(node: Expression, mongoose: boolean): string | undefined {
  const inner = ts.skipOuterExpressions(node);
  if (ts.isStringLiteral(inner) || ts.isNoSubstitutionTemplateLiteral(inner)) {
    return mongoose && hexObjectIdPattern.test(inner.text) ? `oid:${inner.text.toLowerCase()}` : `s:${inner.text}`;
  }
  if (ts.isNumericLiteral(inner)) return `n:${Number(inner.text)}`;
  if (
    ts.isPrefixUnaryExpression(inner) &&
    inner.operator === ts.SyntaxKind.MinusToken &&
    ts.isNumericLiteral(inner.operand)
  ) {
    return `n:${-Number(inner.operand.text)}`;
  }
  if (ts.isBigIntLiteral(inner)) return `b:${inner.text}`;
  if (inner.kind === ts.SyntaxKind.TrueKeyword) return 'true';
  if (inner.kind === ts.SyntaxKind.FalseKeyword) return 'false';
  if (inner.kind === ts.SyntaxKind.NullKeyword) return 'null';
  return undefined;
}

function isRegexExpression(node: Expression, checker: CheckerAdapter): boolean {
  const inner = ts.skipOuterExpressions(node);
  if (ts.isRegularExpressionLiteral(inner)) return true;
  if (ts.isNewExpression(inner) && ts.isIdentifier(inner.expression) && inner.expression.text === 'RegExp') {
    return true;
  }
  return checker.getTypeAtLocation(inner).getSymbol()?.name === 'RegExp';
}

function selectsMongoIdentity(
  filter: ObjectLiteralExpression,
  checker: CheckerAdapter,
  mongoose: boolean,
): boolean | undefined {
  const keys = objectKeys(filter);
  if (!keys) return;
  if (!keys.includes('_id')) return false;
  const identity = filter.properties.findLast(
    (property) => property.name && !ts.isComputedPropertyName(property.name) && property.name.text === '_id',
  );
  if (!identity || !ts.isPropertyAssignment(identity)) return true;
  const value = ts.skipOuterExpressions(identity.initializer);
  if (isRegexExpression(value, checker)) return false;
  if (!ts.isObjectLiteralExpression(value)) return true;
  const operators = objectKeys(value);
  if (!operators) return;
  if (operators.includes('$eq') || operators.every((key) => !key.startsWith('$'))) return true;
  if (!operators.includes('$in')) return false;
  const hasExcludingSibling = operators.some((key) => key.startsWith('$') && key !== '$in' && key !== '$exists');
  const membership = value.properties.findLast(
    (property) => property.name && !ts.isComputedPropertyName(property.name) && property.name.text === '$in',
  );
  if (!membership || !ts.isPropertyAssignment(membership)) return undefined;
  const rawValues = ts.skipOuterExpressions(membership.initializer);
  const initializer = ts.isIdentifier(rawValues)
    ? unchangedConstant(rawValues, checker)?.binding.initializer
    : rawValues;
  const resolved = initializer && ts.skipOuterExpressions(initializer);
  if (!resolved || !ts.isArrayLiteralExpression(resolved)) return undefined;
  if (resolved.elements.some(ts.isSpreadElement)) return undefined;
  if (resolved.elements.some((element) => isRegexExpression(element, checker))) return false;
  if (resolved.elements.length <= 1) return true;
  const literalKeys = resolved.elements.map((element) => literalIdentityKey(element, mongoose));
  const definedKeys = literalKeys.filter((key): key is string => key !== undefined);
  if (new Set(definedKeys).size > 1) return hasExcludingSibling ? undefined : false;
  if (definedKeys.length < literalKeys.length) return undefined;
  return true;
}

// True when the filter fixes a key column, false when it visibly does not, and undefined when the
// filter cannot be read.
function pinsUniqueKey(source: RowSource, row: TypeAdapter | undefined, checker: CheckerAdapter) {
  if (source.library === 'TypeORM') {
    const entity = row?.getSymbol()?.declarations?.find(ts.isClassDeclaration);
    const table = typeormRowTable(entity, checker);
    if (table) {
      const pinned = pinsTypeormKey(table, source.filters[0], checker);
      return pinned === false && !table.complete ? undefined : pinned;
    }
    if (hasTypeormEntityDecorator(entity, checker)) return undefined;
  }
  const unique = (key: string) =>
    keyNames.has(key) || !!(row && checker.getPropertyOfType(row, key)?.declarations?.some(declaresUniqueColumn));
  const mongo = source.library === 'MongoDB' || source.library === 'Mongoose';
  for (const term of source.filters) {
    if (term.kind === 'opaque') return undefined;
    if (mongo && term.kind === 'object') {
      return selectsMongoIdentity(term.node, checker, source.library === 'Mongoose');
    }
    const keys = term.kind === 'object' ? objectKeys(term.node) : term.equality ? [term.name] : [];
    if (!keys) return undefined;
    if (keys.some(unique)) return true;
  }
  return false;
}

// The query's own filter already names the field, so the JavaScript test may repeat or narrow it.
function filtersField(source: RowSource, field: string): boolean {
  return source.filters.some((term) =>
    term.kind === 'object' ? !!objectKeys(term.node)?.includes(field) : term.kind === 'column' && term.name === field,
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
  if (
    source.projected ||
    source.joined ||
    !storedField(rowType(result, context.checker), clientSide.field, context.checker)
  )
    return;
  if (clientSide.method.text === 'filter') {
    if (filtersField(source, clientSide.field)) return;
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
