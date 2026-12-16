// orm-unfiltered-write: an UPDATE or DELETE with no filter rewrites or removes every row. Only a
// statement written in one expression is read: a builder kept in a variable may gain its filter
// later, so it stays quiet.
import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { declaredInPackage, initializerOf } from '../schema/ts-helpers.js';
import { consumesLazyQuery } from '../query-loops/query-results.js';
import { hasStrictUndefinedChecks, prismaModelName } from './prisma.js';
import { prismaClientReceiver } from '../models/client-imports.js';
import { knexDatabaseTypes } from './knex-loop-operations.js';
import { MIKRO_ORM_PACKAGES } from './mikro-orm-packages.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { mainStatement, sqlCode } from './sql-statement-text.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression, TaggedTemplateExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

/** What an unfiltered statement is reported as: the library, the operation and what it changes. */
interface UnfilteredWrite {
  library: string;
  operation: 'update' | 'delete';
  unit: 'row' | 'document';
}

/** The method names chained on a call, read outwards up to the statement's outermost call. */
interface StepsAbove {
  steps: string[];
  outer: CallExpression;
}

/** The method names chained below a call, read inwards down to the call that starts the chain. */
interface StepsBelow {
  steps: string[];
  base: CallExpression | undefined;
}

const RULE_ID = 'orm-unfiltered-write';
const PRISMA_WRITES = new Map<string, UnfilteredWrite['operation']>([
  ['updateMany', 'update'],
  ['updateManyAndReturn', 'update'],
  ['deleteMany', 'delete'],
]);
const MONGO_WRITES = new Map<string, UnfilteredWrite['operation']>([
  ['updateMany', 'update'],
  ['deleteMany', 'delete'],
]);
const MIKRO_ORM_WRITES = new Map<string, UnfilteredWrite['operation']>([
  ['nativeUpdate', 'update'],
  ['nativeDelete', 'delete'],
]);
// Mongoose query options that leave the filter unchanged; any other chained call, such as
// `.where()`, may add one.
const MONGOOSE_OPTION_STEPS = new Set(['session', 'setOptions']);
const PROMISE_METHODS = new Set(['then', 'catch', 'finally']);
const KNEX_WRITES = new Map<string, UnfilteredWrite['operation']>([
  ['update', 'update'],
  ['del', 'delete'],
  ['delete', 'delete'],
]);
const KNEX_STEPS = new Set(['update', 'del', 'delete', 'returning', 'transacting', 'timeout', 'debug', 'options']);
const KNEX_TABLE_STARTS = new Set(['table', 'from', 'into']);
const OBJECTION_WRITES = new Map<string, UnfilteredWrite['operation']>([
  ['patch', 'update'],
  ['update', 'update'],
  ['delete', 'delete'],
]);
const OBJECTION_STEPS = new Set([
  'patch',
  'update',
  'delete',
  'returning',
  'context',
  'transacting',
  'timeout',
  'debug',
]);
const KYSELY_WRITES = new Map<string, UnfilteredWrite['operation']>([
  ['updateTable', 'update'],
  ['deleteFrom', 'delete'],
]);
const KYSELY_RUNNERS = new Set(['execute', 'executeTakeFirst', 'executeTakeFirstOrThrow']);
const KYSELY_STEPS = new Set(['set', 'returning', 'returningAll', ...KYSELY_RUNNERS]);
const TYPEORM_WRITES = new Map<string, UnfilteredWrite['operation']>([
  ['update', 'update'],
  ['delete', 'delete'],
  ['softDelete', 'update'],
]);
const TYPEORM_STEPS = new Set([
  'update',
  'delete',
  'softDelete',
  'set',
  'from',
  'returning',
  'output',
  'callListeners',
  'updateEntity',
  'useTransaction',
  'execute',
]);
const DRIVER_PACKAGES = [
  'pg',
  '@types/pg',
  'pg-pool',
  '@types/pg-pool',
  'mysql2',
  'better-sqlite3',
  '@types/better-sqlite3',
];
const MYSQL_DRIVER_PACKAGES = ['mysql2'];
const DRIVER_RUNNERS = new Set(['query', 'execute', 'exec']);
const SQLITE_PACKAGES = ['better-sqlite3', '@types/better-sqlite3'];
const POSTGRES_JS_PACKAGES = ['postgres'];
const SQL_DELETE = /^delete\s+from\s+\S/i;
// SQLite `UPDATE OR IGNORE users SET ...` is still an UPDATE of every row.
const SQL_UPDATE = /^update\s+(?:or\s+(?:rollback|abort|replace|fail|ignore)\s+)?\S+(?:\s+(?:as\s+)?\w+)?\s+set\s/i;
// A top-level WHERE, or a LIMIT on a batched purge, keeps the statement quiet; one inside a
// subquery of SET filters only that subquery.
const SQL_FILTER = /\b(?:where|limit)\b/i;
// postgres.js values bound in SET are safe; any other interpolation may be the filter itself.
const POSTGRES_JS_VALUE_SLOT = /(?:=|\bset)\s*$/i;
const SQL_DOLLAR_QUOTE = /\$\w*\$/;
const SQL_BACKSLASH_QUOTE = /\\['"]/;
const SEED_OR_MIGRATION_PATH =
  /(?:\/(?:seeds?|seeders?|seeding|migrations?)\/)|(?:\/[^/]*(?:seed|migration)[^/]*\.[cm]?[jt]sx?$)/i;

function isEmptyObject(node: Node | undefined): boolean {
  if (!node) return false;
  const value = ts.skipOuterExpressions(node);
  return ts.isObjectLiteralExpression(value) && value.properties.length === 0;
}

// A literal `undefined`, which Prisma and the MongoDB delete calls read as no filter at all.
function isUndefinedLiteral(node: Node | undefined, checker: CheckerAdapter): boolean {
  const value = node && ts.skipOuterExpressions(node);
  return !!value && isUnshadowedGlobal(value, 'undefined', checker);
}

// A property written as `name: value` or `name`, with a plain identifier or string name.
function plainPropertyName(property: Node): string | undefined {
  if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
  if (ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) return property.name.text;
}

// Prisma options without `where`, or with `where: {}`. A spread, method or computed name may carry
// the filter. With `strictUndefinedChecks`, an explicit `undefined` filter is rejected before SQL runs.
function lacksPrismaWhere(options: Expression | undefined, checker: CheckerAdapter, strictUndefined = false): boolean {
  if (!options || (!strictUndefined && isUndefinedLiteral(options, checker))) return true;
  const value = ts.skipOuterExpressions(options);
  if (!ts.isObjectLiteralExpression(value)) return false;
  if (value.properties.some((property) => plainPropertyName(property) === undefined)) return false;
  const where = value.properties.find((property) => plainPropertyName(property) === 'where');
  if (!where) return true;
  return (
    ts.isPropertyAssignment(where) &&
    (isEmptyObject(where.initializer) || (!strictUndefined && isUndefinedLiteral(where.initializer, checker)))
  );
}

function stepsAbove(call: CallExpression): StepsAbove {
  const steps: string[] = [];
  let outer = call;
  while (
    ts.isPropertyAccessExpression(outer.parent) &&
    outer.parent.expression === outer &&
    ts.isCallExpression(outer.parent.parent) &&
    outer.parent.parent.expression === outer.parent
  ) {
    const name = outer.parent.name.text;
    if (PROMISE_METHODS.has(name)) break;
    steps.push(name);
    outer = outer.parent.parent;
  }
  return { steps, outer };
}

function stepsBelow(access: PropertyAccessExpression): StepsBelow {
  const steps: string[] = [];
  let receiver = ts.skipOuterExpressions(access.expression);
  while (ts.isCallExpression(receiver)) {
    const callee = receiver.expression;
    if (!ts.isPropertyAccessExpression(callee) || !ts.isCallExpression(ts.skipOuterExpressions(callee.expression)))
      return { steps, base: receiver };
    steps.unshift(callee.name.text);
    receiver = ts.skipOuterExpressions(callee.expression);
  }
  return { steps, base: undefined };
}

// Awaited, returned from an async function, handed to a promise combinator, or followed by `.then`.
function runsChain(outer: Expression, context: PerformanceRuleContext): boolean {
  const next = outer.parent;
  if (
    ts.isPropertyAccessExpression(next) &&
    next.expression === outer &&
    PROMISE_METHODS.has(next.name.text) &&
    ts.isCallExpression(next.parent) &&
    next.parent.expression === next
  )
    return true;
  return consumesLazyQuery(outer, context.checker);
}

// Awaited, returned, `.exec()`-ed or `.then`-ed, past option steps such as `.session()`.
function runsMongooseQuery(call: CallExpression, context: PerformanceRuleContext): boolean {
  let outer = call;
  for (;;) {
    const next = outer.parent;
    if (!ts.isPropertyAccessExpression(next) || next.expression !== outer) break;
    if (!ts.isCallExpression(next.parent) || next.parent.expression !== next) return false;
    const name = next.name.text;
    if (name === 'exec' || PROMISE_METHODS.has(name)) return true;
    if (!MONGOOSE_OPTION_STEPS.has(name)) return false;
    outer = next.parent;
  }
  return consumesLazyQuery(outer, context.checker);
}

// A generated delegate declaration, or a client from a verified `@prisma/client` import; the
// name-and-schema fallback alone is not evidence enough for this rule.
function isPrismaDelegateCall(access: PropertyAccessExpression, context: PerformanceRuleContext): boolean {
  if (!prismaModelName(access.name, context.checker)) return false;
  if (context.checker.getSymbolAtLocation(access.name)?.declarations?.length) return true;
  const delegate = ts.skipOuterExpressions(access.expression);
  return ts.isPropertyAccessExpression(delegate) && prismaClientReceiver(delegate.expression, context.checker);
}

function prismaWrite(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const operation = PRISMA_WRITES.get(access.name.text);
  if (!operation || !isPrismaDelegateCall(access, context)) return;
  const strictUndefined = hasStrictUndefinedChecks(access, context.checker);
  if (!lacksPrismaWhere(call.arguments[0], context.checker, strictUndefined)) return;
  // `updateMany()` without data does not compile, so only `deleteMany()` may omit its options.
  if (operation === 'update' && (!call.arguments[0] || isUndefinedLiteral(call.arguments[0], context.checker))) return;
  return { library: 'Prisma', operation, unit: 'row' } satisfies UnfilteredWrite;
}

function mongoWrite(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const operation = MONGO_WRITES.get(access.name.text);
  if (!operation) return;
  // `deleteMany(undefined)` deletes everything; `updateMany(undefined, ...)` is rejected by the driver.
  const filter = call.arguments[0];
  const noFilter = !filter || isUndefinedLiteral(filter, context.checker);
  if (noFilter ? operation === 'update' : !isEmptyObject(filter)) return;
  if (declaredInPackage(access, context.checker, ['mongodb'])) {
    return { library: 'MongoDB', operation, unit: 'document' } satisfies UnfilteredWrite;
  }
  // A Mongoose query is lazy and mutable: one built from another query, kept in a variable or
  // followed by `.where()` may still be filtered, so only a directly executed query counts.
  if (ts.isCallExpression(ts.skipOuterExpressions(access.expression))) return;
  if (!runsMongooseQuery(call, context)) return;
  if (!declaredInPackage(access, context.checker, ['mongoose'])) return;
  return { library: 'Mongoose', operation, unit: 'document' } satisfies UnfilteredWrite;
}

// `em.nativeDelete(Entity, {})` takes the filter second; `repository.nativeDelete({})` first.
function mikroOrmWrite(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const operation = MIKRO_ORM_WRITES.get(access.name.text);
  if (!operation || !declaredInPackage(access, context.checker, MIKRO_ORM_PACKAGES)) return;
  const owner = context.checker.getSymbolAtLocation(access.name)?.declarations?.[0]?.parent;
  const ownerName = owner && (ts.isClassLike(owner) || ts.isInterfaceDeclaration(owner)) ? owner.name?.text : undefined;
  if (!ownerName) return;
  const filter = call.arguments[ownerName.includes('Repository') ? 0 : 1];
  if (!isEmptyObject(filter)) return;
  return { library: 'MikroORM', operation, unit: 'row' } satisfies UnfilteredWrite;
}

function knexWrite(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const operation = KNEX_WRITES.get(access.name.text);
  if (!operation) return;
  const below = stepsBelow(access);
  const above = stepsAbove(call);
  const base = below.base?.expression;
  if (!base || !below.base?.arguments.length) return;
  if (![...below.steps, ...above.steps].every((step) => KNEX_STEPS.has(step))) return;
  if (!declaredInPackage(access, context.checker, ['knex'])) return;
  // `knex('users')`, `this.knex('users')` or `db.table('users')` on a Knex instance. A project
  // factory such as `scoped('users')` may already filter, and `knex.where(...)` does.
  const connection =
    ts.isPropertyAccessExpression(base) && KNEX_TABLE_STARTS.has(base.name.text) ? base.expression : base;
  if (!context.isPackageType(connection, ['knex'], knexDatabaseTypes)) return;
  if (!runsChain(above.outer, context)) return;
  return { library: 'Knex', operation, unit: 'row' } satisfies UnfilteredWrite;
}

// Only the static `Model.query()`: `$query()` and `$relatedQuery()` are already scoped to rows.
function objectionWrite(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const operation = OBJECTION_WRITES.get(access.name.text);
  if (!operation) return;
  const below = stepsBelow(access);
  const above = stepsAbove(call);
  const base = below.base?.expression;
  if (!base || !ts.isPropertyAccessExpression(base) || base.name.text !== 'query') return;
  if (![...below.steps, ...above.steps].every((step) => OBJECTION_STEPS.has(step))) return;
  // A model that overrides `query()` may add a default scope.
  if (!declaredInPackage(access, context.checker, ['objection'])) return;
  if (!declaredInPackage(base, context.checker, ['objection'])) return;
  if (!runsChain(above.outer, context)) return;
  return { library: 'Objection', operation, unit: 'row' } satisfies UnfilteredWrite;
}

function kyselyWrite(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const operation = KYSELY_WRITES.get(access.name.text);
  if (!operation) return;
  const { steps } = stepsAbove(call);
  if (!KYSELY_RUNNERS.has(steps.at(-1) ?? '') || !steps.every((step) => KYSELY_STEPS.has(step))) return;
  if (!declaredInPackage(access, context.checker, ['kysely'])) return;
  return { library: 'Kysely', operation, unit: 'row' } satisfies UnfilteredWrite;
}

function typeormWrite(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const operation = TYPEORM_WRITES.get(access.name.text);
  if (!operation) return;
  const below = stepsBelow(access);
  const above = stepsAbove(call);
  const base = below.base?.expression;
  if (!base || !ts.isPropertyAccessExpression(base) || base.name.text !== 'createQueryBuilder') return;
  if (above.steps.at(-1) !== 'execute') return;
  if (![...below.steps, ...above.steps].every((step) => TYPEORM_STEPS.has(step))) return;
  if (!declaredInPackage(access, context.checker, ['typeorm'])) return;
  if (!declaredInPackage(base, context.checker, ['typeorm'])) return;
  return { library: 'TypeORM query builder', operation, unit: 'row' } satisfies UnfilteredWrite;
}

// Every statement of a literal script; a statement that is not a plain DELETE or UPDATE is skipped.
function unfilteredSqlOperation(text: string, mysql = false): UnfilteredWrite['operation'] | undefined {
  // A backslash before a quote is an escape in MySQL but not in standard SQL, so string bounds are unsure.
  if (SQL_DOLLAR_QUOTE.test(text) || SQL_BACKSLASH_QUOTE.test(text)) return;
  for (const statement of sqlCode(text, mysql).split(';')) {
    const trimmed = mainStatement(statement);
    if (trimmed === undefined || SQL_FILTER.test(trimmed)) continue;
    if (SQL_DELETE.test(trimmed)) return 'delete';
    if (SQL_UPDATE.test(trimmed)) return 'update';
  }
}

function literalText(node: Node | undefined): string | undefined {
  if (!node) return;
  const value = ts.skipOuterExpressions(node);
  if (ts.isStringLiteral(value) || ts.isNoSubstitutionTemplateLiteral(value)) return value.text;
}

// pg's query config `{ text: 'DELETE FROM t', values }`; a spread or computed name may replace the text.
function queryConfigText(node: Node | undefined, checker: CheckerAdapter): string | undefined {
  const value = node && ts.skipOuterExpressions(node);
  if (!value || !ts.isObjectLiteralExpression(value)) return;
  if (value.properties.some((property) => plainPropertyName(property) === undefined)) return;
  const text = value.properties.find((property) => plainPropertyName(property) === 'text');
  if (!text) return;
  if (ts.isPropertyAssignment(text)) return literalText(text.initializer);
  if (!ts.isShorthandPropertyAssignment(text)) return;
  const declaration = checker.getShorthandAssignmentValueSymbol(text)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  )
    return;
  return literalText(declaration.initializer);
}

function driverWrite(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const method = access.name.text;
  let text: string | undefined;
  if (DRIVER_RUNNERS.has(method)) {
    text =
      literalText(call.arguments[0]) ??
      (method === 'query' ? queryConfigText(call.arguments[0], context.checker) : undefined);
    if (text === undefined || !declaredInPackage(access, context.checker, DRIVER_PACKAGES)) return;
  } else if (method === 'run') {
    // better-sqlite3: `db.prepare('DELETE FROM t').run()`, or `.run(values)` for SET placeholders.
    const prepared = ts.skipOuterExpressions(access.expression);
    if (!ts.isCallExpression(prepared) || !ts.isPropertyAccessExpression(prepared.expression)) return;
    if (prepared.expression.name.text !== 'prepare') return;
    text = literalText(prepared.arguments[0]);
    if (text === undefined || !declaredInPackage(prepared.expression, context.checker, SQLITE_PACKAGES)) return;
  } else {
    return;
  }
  const operation = unfilteredSqlOperation(text, declaredInPackage(access, context.checker, MYSQL_DRIVER_PACKAGES));
  if (operation) return { library: 'SQL', operation, unit: 'row' } satisfies UnfilteredWrite;
}

function copiesColumnDuringSchemaChange(call: CallExpression): boolean {
  const update = call.expression;
  const reference = call.arguments[1];
  if (
    !ts.isPropertyAccessExpression(update) ||
    !ts.isCallExpression(update.expression) ||
    !reference ||
    !ts.isCallExpression(reference) ||
    !ts.isPropertyAccessExpression(reference.expression) ||
    reference.expression.name.text !== 'ref'
  )
    return false;
  const table = update.expression.arguments[0];
  const db = update.expression.expression.getText();
  if (!table || reference.expression.expression.getText() !== db) return false;
  const statement = ts.findAncestor(call, ts.isExpressionStatement);
  if (!statement || !ts.isBlock(statement.parent)) return false;
  const siblings = statement.parent.statements;
  const index = siblings.indexOf(statement);
  return [siblings[index - 1], siblings[index + 1]].every((step) => {
    if (!step || !ts.isExpressionStatement(step) || !ts.isAwaitExpression(step.expression)) return false;
    const change = step.expression.expression;
    return (
      ts.isCallExpression(change) &&
      change.expression.getText() === db + '.schema.alterTable' &&
      change.arguments[0]?.getText() === table.getText()
    );
  });
}

function dropsOwnCollections(node: Node, checker: CheckerAdapter): boolean {
  const access = node.parent;
  if (!ts.isPropertyAccessExpression(access)) return false;
  const collection = ts.isIdentifier(access.expression) ? initializerOf(access.expression, checker) : access.expression;
  if (
    !collection ||
    !ts.isCallExpression(collection) ||
    !ts.isPropertyAccessExpression(collection.expression) ||
    collection.expression.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    collection.expression.name.text !== 'collection'
  )
    return false;
  const callback = ts.findAncestor(node, ts.isFunctionLike);
  if (!callback || !ts.isArrowFunction(callback) || !ts.isCallExpression(callback.parent)) return false;
  const map = callback.parent.expression;
  const name = collection.arguments[0];
  const parameter = callback.parameters[0];
  if (
    !ts.isPropertyAccessExpression(map) ||
    map.name.text !== 'map' ||
    !ts.isIdentifier(map.expression) ||
    !name ||
    !ts.isPropertyAccessExpression(name) ||
    name.name.text !== 'name' ||
    !parameter ||
    !checker.getSymbolAtLocation(name.expression)?.declarations?.includes(parameter)
  )
    return false;
  const list = initializerOf(map.expression, checker);
  if (!list || !ts.isAwaitExpression(list) || list.expression.getText() !== 'this.listCollections().toArray()')
    return false;
  const owner = ts.findAncestor(callback.parent, ts.isFunctionLike);
  if (!owner || !ts.isFunctionExpression(owner) || ts.findAncestor(list, ts.isFunctionLike) !== owner) return false;
  const assignment = owner.parent;
  return (
    ts.isBinaryExpression(assignment) &&
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isPropertyAccessExpression(assignment.left) &&
    assignment.left.name.text === 'dropDatabase'
  );
}

function writeContext(node: Node, write: UnfilteredWrite, checker: CheckerAdapter): string | undefined {
  if (
    write.library === 'Knex' &&
    write.operation === 'update' &&
    ts.isCallExpression(node.parent.parent) &&
    copiesColumnDuringSchemaChange(node.parent.parent)
  )
    return 'A column copy between schema changes on this table may need to include every row.';
  if (write.library === 'MongoDB' && write.operation === 'delete' && dropsOwnCollections(node, checker))
    return 'This database removal implementation may intentionally erase every document. Verify the target database.';
  if (SEED_OR_MIGRATION_PATH.test(normalizeSlashes(node.getSourceFile().fileName))) {
    return 'Write in a seed or migration source. Verify the table is meant to be cleared or rewritten.';
  }
}

function report(node: Node, write: UnfilteredWrite, context: PerformanceRuleContext): void {
  const effect = write.operation === 'delete' ? 'deletes' : 'rewrites';
  const scope = write.unit === 'row' ? 'table' : 'collection';
  context.report(
    node,
    RULE_ID,
    `This ${write.library} ${write.operation} has no filter, so it ${effect} every ${write.unit} in the ${scope}. Add the missing filter; if the whole ${scope} is meant to change, mark the line as reviewed.`,
    writeContext(node, write, context.checker),
  );
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access)) return;
  const write =
    prismaWrite(call, access, context) ??
    mongoWrite(call, access, context) ??
    mikroOrmWrite(call, access, context) ??
    knexWrite(call, access, context) ??
    objectionWrite(call, access, context) ??
    kyselyWrite(call, access, context) ??
    typeormWrite(call, access, context) ??
    driverWrite(call, access, context);
  if (write) report(access.name, write, context);
}

function isPostgresTemplate(node: Node, context: PerformanceRuleContext): boolean {
  return ts.isTaggedTemplateExpression(node) && context.isPackageType(node.tag, POSTGRES_JS_PACKAGES);
}

// A nested sql`...` fragment, written inline, held in a variable or typed as a postgres.js query, is
// inlined into the statement, so it may carry the WHERE. Another tag, such as `String.raw`, only
// builds a string, which postgres.js binds as a value.
function isPostgresFragment(expression: Expression, context: PerformanceRuleContext): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (isPostgresTemplate(value, context)) return true;
  if (ts.isIdentifier(value)) {
    const declaration = context.checker.getSymbolAtLocation(value)?.valueDeclaration;
    const initializer = declaration && ts.isVariableDeclaration(declaration) ? declaration.initializer : undefined;
    if (initializer && isPostgresTemplate(ts.skipOuterExpressions(initializer), context)) return true;
  }
  return context.isPackageType(value, POSTGRES_JS_PACKAGES);
}

// postgres.js: sql`DELETE FROM sessions`, executed when awaited.
function checkTemplate(node: TaggedTemplateExpression, context: PerformanceRuleContext): void {
  const template = node.template;
  let text: string;
  if (ts.isNoSubstitutionTemplateLiteral(template)) {
    text = template.text;
  } else {
    text = template.head.text;
    for (const span of template.templateSpans) {
      if (!POSTGRES_JS_VALUE_SLOT.test(text) || isPostgresFragment(span.expression, context)) return;
      text += '$1' + span.literal.text;
    }
  }
  // A stored or nested fragment runs only inside another statement, which may filter it.
  if (!runsChain(node, context)) return;
  const operation = unfilteredSqlOperation(text);
  if (!operation || !context.isPackageType(node.tag, POSTGRES_JS_PACKAGES)) return;
  report(node.tag, { library: 'SQL', operation, unit: 'row' }, context);
}

export { check, checkTemplate };
