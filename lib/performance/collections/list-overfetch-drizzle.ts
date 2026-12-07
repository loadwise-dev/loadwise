// Drizzle list reads with no projection, `db.select().from(table)` and `db.query.<table>.findMany()`
// without `columns`, against a table whose definition has large columns.
import { ts } from '../engine/compiler.js';
import { isDrizzleRelationalList } from '../orm/drizzle.js';
import {
  calleeName,
  declarationInitializer,
  declaredInPackage,
  declaredTypeOf,
  initializerOf,
  objectProperty,
  propertyName,
  resolvedSymbol,
  stringValue,
} from '../schema/ts-helpers.js';
import { isQuietLimit, optionValue, readsOneRow, wideColumn } from './list-overfetch-shared.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';
import type { SchemaColumn } from '../types/schema-model.js';
import type { WideList } from './list-overfetch-shared.js';

// The large columns of one table definition, and the columns that identify a single row.
interface TableShape {
  definition: CallExpression;
  wide: SchemaColumn[];
  unique: Set<string>;
}

const DRIZZLE_PACKAGES = ['drizzle-orm'];
const TABLE_DIALECTS: Readonly<Record<string, string>> = {
  pgTable: 'pg',
  mysqlTable: 'mysql',
  sqliteTable: 'sqlite',
};
// Postgres `text` is the everyday string type and SQLite stores every string as text, so there only
// explicitly large builders count; in MySQL `text` is chosen over `varchar` on purpose.
const WIDE_BUILDERS: Readonly<Record<string, ReadonlySet<string>>> = {
  pg: new Set(['json', 'jsonb', 'bytea']),
  mysql: new Set(['json', 'text', 'mediumtext', 'longtext', 'blob', 'mediumblob', 'longblob']),
  sqlite: new Set(['blob']),
};
const WIDE_CUSTOM_TYPES = new Set([
  'json',
  'jsonb',
  'bytea',
  'blob',
  'mediumblob',
  'longblob',
  'mediumtext',
  'longtext',
]);
const SELECT_METHODS = new Set(['select', 'selectDistinct']);
// Steps after `.from(table)` that keep the query a plain list read; joins, grouping, subqueries and
// single-row terminals make it something else.
const LIST_STEPS = new Set(['where', 'orderBy', 'limit', 'offset', '$dynamic', 'prepare', 'execute', 'all']);
const UNIQUE_MODIFIERS = new Set(['primaryKey', 'unique']);
const SELECT_FIX = 'Pass `select()` a field map with only the fields the list needs';
const RELATIONAL_FIX = 'Add `columns` with only the fields the list needs';

// `json('meta').notNull().default({})` -> [json('meta'), .notNull(), .default({})].
function builderChain(expression: Expression): CallExpression[] {
  const calls: CallExpression[] = [];
  let current: Expression = ts.skipOuterExpressions(expression);
  while (ts.isCallExpression(current)) {
    calls.unshift(current);
    if (!ts.isPropertyAccessExpression(current.expression)) break;
    current = ts.skipOuterExpressions(current.expression.expression);
  }
  return calls;
}

function returnedString(body: Node | undefined): string | undefined {
  if (!body) return;
  if (!ts.isBlock(body)) return stringValue(body);
  const [statement] = body.statements;
  return body.statements.length === 1 && ts.isReturnStatement(statement)
    ? stringValue(statement.expression)
    : undefined;
}

// `const bytea = customType<{ data: Buffer }>({ dataType() { return 'bytea'; } })`.
function customDataType(callee: Expression, checker: CheckerAdapter): string | undefined {
  const definition = initializerOf(callee, checker);
  if (!definition || !ts.isCallExpression(definition) || calleeName(definition) !== 'customType') return;
  if (!declaredInPackage(definition.expression, checker, DRIZZLE_PACKAGES)) return;
  const options = definition.arguments[0] && ts.skipOuterExpressions(definition.arguments[0]);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  const member = options.properties.find((property) => propertyName(property) === 'dataType');
  if (member && ts.isMethodDeclaration(member)) return returnedString(member.body);
  const value = member && ts.isPropertyAssignment(member) ? ts.skipOuterExpressions(member.initializer) : undefined;
  if (value && (ts.isArrowFunction(value) || ts.isFunctionExpression(value))) return returnedString(value.body);
}

function builderOption(builder: CallExpression, name: string): Expression | undefined {
  const options = builder.arguments.find((argument) => ts.isObjectLiteralExpression(ts.skipOuterExpressions(argument)));
  return options && objectProperty(ts.skipOuterExpressions(options), name);
}

// The large type a column builder declares, or undefined for an ordinary or unreadable one.
function wideBuilderType(builder: CallExpression, dialect: string, checker: CheckerAdapter): string | undefined {
  const callee = builder.expression;
  if (!ts.isIdentifier(callee)) return;
  if (!declaredInPackage(callee, checker, DRIZZLE_PACKAGES)) {
    const dataType = customDataType(callee, checker)?.toLowerCase();
    return dataType && WIDE_CUSTOM_TYPES.has(dataType) ? dataType : undefined;
  }
  const name = resolvedSymbol(callee, checker)?.name;
  if (!name || builderOption(builder, 'enum')) return;
  const mode = stringValue(builderOption(builder, 'mode'));
  // SQLite keeps JSON in a text column; a bigint blob is eight bytes.
  if (dialect === 'sqlite' && name === 'text') return mode === 'json' ? 'text json' : undefined;
  if (dialect === 'sqlite' && name === 'blob' && mode === 'bigint') return;
  return WIDE_BUILDERS[dialect].has(name) ? name : undefined;
}

function tableDialect(definition: CallExpression, checker: CheckerAdapter): string | undefined {
  const callee = definition.expression;
  if (!ts.isIdentifier(callee) || !declaredInPackage(callee, checker, DRIZZLE_PACKAGES)) return;
  const name = resolvedSymbol(callee, checker)?.name;
  return name && Object.hasOwn(TABLE_DIALECTS, name) ? TABLE_DIALECTS[name] : undefined;
}

function shapeOf(definition: CallExpression, checker: CheckerAdapter): TableShape | undefined {
  const dialect = tableDialect(definition, checker);
  const columns = definition.arguments[1] && ts.skipOuterExpressions(definition.arguments[1]);
  if (!dialect || !columns || !ts.isObjectLiteralExpression(columns)) return;
  const shape: TableShape = { definition, wide: [], unique: new Set() };
  for (const property of columns.properties) {
    const name = propertyName(property);
    if (!name || !ts.isPropertyAssignment(property)) continue;
    const [builder, ...modifiers] = builderChain(property.initializer);
    if (!builder) continue;
    const type = wideBuilderType(builder, dialect, checker);
    if (type) shape.wide.push(wideColumn(name, type));
    if (modifiers.some((modifier) => UNIQUE_MODIFIERS.has(calleeName(modifier) ?? ''))) shape.unique.add(name);
  }
  return shape;
}

// `posts` or `schema.posts` -> the shape of the `pgTable(...)` it names.
function tableShape(expression: Expression | undefined, checker: CheckerAdapter): TableShape | undefined {
  const value = expression && ts.skipOuterExpressions(expression);
  if (!value || (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value))) return;
  const definition = initializerOf(value, checker);
  return definition && ts.isCallExpression(definition) ? shapeOf(definition, checker) : undefined;
}

function isDrizzleFunction(call: CallExpression, name: string, checker: CheckerAdapter): boolean {
  return (
    ts.isIdentifier(call.expression) &&
    declaredInPackage(call.expression, checker, DRIZZLE_PACKAGES) &&
    resolvedSymbol(call.expression, checker)?.name === name
  );
}

// `eq(posts.id, id)`, alone or inside `and(...)`, on a primary key or unique column picks one row.
function matchesOneRow(condition: Expression | undefined, shape: TableShape, checker: CheckerAdapter): boolean {
  const value = condition && ts.skipOuterExpressions(condition);
  if (!value || !ts.isCallExpression(value)) return false;
  if (isDrizzleFunction(value, 'and', checker)) {
    return value.arguments.some((argument) => matchesOneRow(argument, shape, checker));
  }
  const column = value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
  return (
    isDrizzleFunction(value, 'eq', checker) &&
    !!column &&
    ts.isPropertyAccessExpression(column) &&
    shape.unique.has(column.name.text) &&
    initializerOf(column.expression, checker) === shape.definition
  );
}

// `(posts, { eq }) => eq(posts.id, id)`, alone or inside `and(...)`: the relational query's callback
// form, whose table and operators are parameters.
function callbackMatchesOneRow(condition: Expression, table: string, shape: TableShape): boolean {
  const value = ts.skipOuterExpressions(condition);
  if (!ts.isCallExpression(value) || !ts.isIdentifier(value.expression)) return false;
  if (value.expression.text === 'and') {
    return value.arguments.some((argument) => callbackMatchesOneRow(argument, table, shape));
  }
  const column = value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
  return (
    value.expression.text === 'eq' &&
    !!column &&
    ts.isPropertyAccessExpression(column) &&
    ts.isIdentifier(column.expression) &&
    column.expression.text === table &&
    shape.unique.has(column.name.text)
  );
}

// The relational `where`: a filter expression, or a callback that returns one.
function whereMatchesOneRow(where: Expression | undefined, shape: TableShape, checker: CheckerAdapter): boolean {
  const value = where && ts.skipOuterExpressions(where);
  if (!value || (!ts.isArrowFunction(value) && !ts.isFunctionExpression(value)))
    return matchesOneRow(value, shape, checker);
  const table = value.parameters[0]?.name;
  if (!table || !ts.isIdentifier(table)) return false;
  let body: Node | undefined = value.body;
  if (ts.isBlock(body)) {
    const [statement] = body.statements;
    body = body.statements.length === 1 && ts.isReturnStatement(statement) ? statement.expression : undefined;
  }
  return !!body && ts.isExpression(body) && callbackMatchesOneRow(body, table.text, shape);
}

// The `.where(...).orderBy(...).limit(...)` steps after `.from(table)` and the call that ends the
// chain, or undefined when the chain does something other than read a list.
function listChain(from: CallExpression): { steps: Map<string, CallExpression>; query: CallExpression } | undefined {
  const steps = new Map<string, CallExpression>();
  let query = from;
  while (ts.isPropertyAccessExpression(query.parent) && query.parent.expression === query) {
    const call = query.parent.parent;
    if (!ts.isCallExpression(call) || call.expression !== query.parent) return;
    const name = query.parent.name.text;
    if (!LIST_STEPS.has(name) || steps.has(name)) return;
    steps.set(name, call);
    query = call;
  }
  return { steps, query };
}

function selectAll(call: CallExpression, access: PropertyAccessExpression, checker: CheckerAdapter) {
  if (access.name.text !== 'from' || call.arguments.length !== 1) return;
  const select = ts.skipOuterExpressions(access.expression);
  if (!ts.isCallExpression(select) || select.arguments.length || !SELECT_METHODS.has(calleeName(select) ?? '')) return;
  if (!declaredInPackage(access, checker, DRIZZLE_PACKAGES)) return;
  const shape = tableShape(call.arguments[0], checker);
  const chain = shape?.wide.length ? listChain(call) : undefined;
  if (!shape || !chain || readsOneRow(chain.query)) return;
  const limit = chain.steps.get('limit');
  if (limit && (!limit.arguments[0] || isQuietLimit(limit.arguments[0]))) return;
  if (matchesOneRow(chain.steps.get('where')?.arguments[0], shape, checker)) return;
  return { query: chain.query, node: access.name, label: 'select()', columns: shape.wide, fix: SELECT_FIX };
}

// `drizzle(client, { schema })` or `db: NodePgDatabase<typeof schema>` -> `schema`.
function databaseSchema(database: Expression, checker: CheckerAdapter): Expression | undefined {
  const value = ts.skipOuterExpressions(database);
  const declaration = resolvedSymbol(value, checker)?.valueDeclaration;
  if (!declaration) return;
  const typed = declaredTypeOf(declaration);
  if (typed) {
    const [schemaType] = ts.isTypeReferenceNode(typed) ? (typed.typeArguments ?? []) : [];
    return schemaType && ts.isTypeQueryNode(schemaType) && ts.isIdentifier(schemaType.exprName)
      ? schemaType.exprName
      : undefined;
  }
  const initializer = declarationInitializer(declaration);
  const created = initializer && ts.skipOuterExpressions(initializer);
  if (!created || !ts.isCallExpression(created) || !declaredInPackage(created.expression, checker, DRIZZLE_PACKAGES))
    return;
  for (const argument of created.arguments) {
    const options = ts.skipOuterExpressions(argument);
    const schema = ts.isObjectLiteralExpression(options) ? optionValue(options, 'schema') : undefined;
    if (schema) return schema;
  }
}

// A schema member, such as an exported `posts` or a `{ posts: postsTable }` entry, -> its table.
function memberTable(member: SymbolAdapter, checker: CheckerAdapter): TableShape | undefined {
  const symbol = member.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(member) : member;
  const declaration = symbol.valueDeclaration;
  if (!declaration) return;
  if (ts.isShorthandPropertyAssignment(declaration)) {
    const target = checker.getShorthandAssignmentValueSymbol(declaration)?.valueDeclaration;
    return target && ts.isVariableDeclaration(target) && ts.isIdentifier(target.name)
      ? tableShape(target.name, checker)
      : undefined;
  }
  if (ts.isPropertyAssignment(declaration)) return tableShape(declaration.initializer, checker);
  if (ts.isVariableDeclaration(declaration) && ts.isIdentifier(declaration.name))
    return tableShape(declaration.name, checker);
}

// `db.query.posts` -> the `posts` table of the schema `db` was created with.
function relationalTable(access: PropertyAccessExpression, checker: CheckerAdapter): TableShape | undefined {
  const tableAccess = ts.skipOuterExpressions(access.expression);
  if (!ts.isPropertyAccessExpression(tableAccess)) return;
  const queryAccess = ts.skipOuterExpressions(tableAccess.expression);
  if (!ts.isPropertyAccessExpression(queryAccess) || queryAccess.name.text !== 'query') return;
  const schema = databaseSchema(queryAccess.expression, checker);
  const member = schema && checker.getPropertyOfType(checker.getTypeAtLocation(schema), tableAccess.name.text);
  return member && memberTable(member, checker);
}

function relationalFindMany(call: CallExpression, access: PropertyAccessExpression, checker: CheckerAdapter) {
  if (!isDrizzleRelationalList(access.name, checker)) return;
  const options = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (options && !ts.isObjectLiteralExpression(options)) return;
  // A spread may carry `columns`; a shorthand `limit` is not a literal.
  if (options && options.properties.some(ts.isSpreadAssignment)) return;
  if (options && (optionValue(options, 'columns') || isQuietLimit(optionValue(options, 'limit')))) return;
  const shape = relationalTable(access, checker);
  if (!shape?.wide.length || readsOneRow(call)) return;
  if (options && whereMatchesOneRow(optionValue(options, 'where'), shape, checker)) return;
  return { query: call, node: access.name, label: 'findMany()', columns: shape.wide, fix: RELATIONAL_FIX };
}

function drizzleWideList(
  call: CallExpression,
  access: PropertyAccessExpression,
  checker: CheckerAdapter,
): WideList | undefined {
  return selectAll(call, access, checker) ?? relationalFindMany(call, access, checker);
}

export { drizzleWideList };
