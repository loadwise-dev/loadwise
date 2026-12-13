// A list query with no projection that drags large columns or deeply nested relations along with
// every row.
import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal, unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { identifiersByName } from '../../shared/analysis/ast-const-references.js';
import { prismaModelName } from '../orm/prisma.js';
import { querySite } from '../schema/query-sites.js';
import { declaredInPackage, objectProperty } from '../schema/ts-helpers.js';
import { awaitedResult } from '../query-loops/query-results.js';
import { returnedRowMap, wideTypes } from '../orm/typeorm-projection.js';
import { hasFunctionBody } from '../analysis/function-kinds.js';
import { checkSequelize } from './list-overfetch-sequelize.js';
import { checkMongoose } from './list-overfetch-mongoose.js';
import { drizzleWideList } from './list-overfetch-drizzle.js';
import { mikroOrmWideList } from './list-overfetch-mikroorm.js';
import type {
  BindingName,
  CallExpression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { SchemaColumn, SchemaTable } from '../types/schema-model.js';
import { SMALL_PAGE_ROWS } from './list-overfetch-shared.js';
import type { WideList } from './list-overfetch-shared.js';

const RULE_ID = 'list-query-overfetch';
const MIN_NESTED_RELATIONS = 2;
const PRISMA_WIDE_TYPES = new Set(['Json', 'Bytes']);
const PRISMA_WIDE_NATIVE_TYPES = new Set(['Text', 'MediumText', 'LongText', 'Xml']);
const SMALL_JSON_COLUMN_NAME = /^(?:meta|metadata|settings|tags|config|preferences)$/i;
const SMALL_JSON_REASON = "The column's name suggests a small JSON value, so it may not make the rows heavy.";
const UNFOLLOWED_ROWS_REASON =
  'The rows are returned or passed on whole, so whether the large columns are used downstream could not be shown.';
const ROW_CALLBACK_METHODS = new Set(['map', 'filter', 'forEach', 'some', 'every', 'find', 'flatMap']);
const NO_SCHEMA_REASON = 'No schema was found for this model, so the loaded columns could not be checked.';

// The large columns the code never reads, and whether the rows were followed far enough to say so.
interface UnreadColumns {
  columns: SchemaColumn[];
  followed?: boolean;
}

function objectArgument(call: CallExpression): ObjectLiteralExpression | undefined {
  const options = unwrap(call.arguments[0]);
  return options && ts.isObjectLiteralExpression(options) ? options : undefined;
}

// A missing or explicitly undefined argument cannot carry a projection.
function hasUnreadableOptions(
  call: CallExpression,
  options: ObjectLiteralExpression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (options || !call.arguments.length) return false;
  return !isUnshadowedGlobal(unwrap(call.arguments[0]), 'undefined', checker);
}

function isSmallPage(options: Node | undefined): boolean {
  const take = objectProperty(options, 'take');
  return !!take && ts.isNumericLiteral(take) && Number(take.text) <= SMALL_PAGE_ROWS;
}

function wideColumns(table: SchemaTable, isWide: (column: SchemaColumn) => boolean): SchemaColumn[] {
  return [...table.columns.values()].filter(isWide);
}

function columnLabel(column: SchemaColumn): string {
  return `${column.name} (${column.nativeType ?? column.type})`;
}

function isWidePrismaColumn(column: SchemaColumn): boolean {
  return (
    PRISMA_WIDE_TYPES.has((column.type ?? '').replace('[]', '')) ||
    (column.type === 'String' && column.nativeType !== undefined && PRISMA_WIDE_NATIVE_TYPES.has(column.nativeType))
  );
}

// A Json[] list or a Json column named like a small blob is probably not what makes rows large.
function looksLikeSmallJson(column: SchemaColumn): boolean {
  return column.type === 'Json[]' || (column.type === 'Json' && SMALL_JSON_COLUMN_NAME.test(column.name));
}

function isWideTypeormColumn(column: SchemaColumn): boolean {
  return !column.array && column.type !== undefined && wideTypes.has(column.type.toLowerCase());
}

// `include` inside `include`: how many relation levels one query loads.
function prismaIncludeDepth(options: Node | undefined): number {
  const include = objectProperty(options, 'include');
  if (!include || !ts.isObjectLiteralExpression(include)) return 0;
  const nested = include.properties.map((property) => {
    const value = ts.isPropertyAssignment(property) && unwrap(property.initializer);
    return value && ts.isObjectLiteralExpression(value) ? prismaIncludeDepth(value) : 0;
  });
  return 1 + Math.max(0, ...nested);
}

function relationObjectDepth(relations: ObjectLiteralExpression): number {
  const nested = relations.properties.map((property) => {
    const value = ts.isPropertyAssignment(property) && unwrap(property.initializer);
    return value && ts.isObjectLiteralExpression(value) ? relationObjectDepth(value) : 0;
  });
  return 1 + Math.max(0, ...nested);
}

// 'a.b' in the array form and `{ a: { b: true } }` in the object form both load two levels.
function typeormRelationDepth(options: Node | undefined): number {
  const relations = objectProperty(options, 'relations');
  if (!relations) return 0;
  if (ts.isObjectLiteralExpression(relations)) return relationObjectDepth(relations);
  if (!ts.isArrayLiteralExpression(relations)) return 0;
  const depths = relations.elements.map((element) =>
    ts.isStringLiteralLike(element) ? element.text.split('.').length : 0,
  );
  return Math.max(0, ...depths);
}

function bodyUsesOnlyFields(name: BindingName, body: Node, fields: Set<string>): boolean {
  if (ts.isObjectBindingPattern(name)) {
    for (const element of name.elements) {
      const field = element.propertyName ?? element.name;
      if (element.dotDotDotToken || !ts.isIdentifier(field)) return false;
      fields.add(field.text);
    }
    return true;
  }
  if (!ts.isIdentifier(name)) return false;
  return identifierUses(body, name.text, name).every((use) => {
    const access = use.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== use) return false;
    fields.add(access.name.text);
    return true;
  });
}

// Every identifier spelled `name` under `root` except the declaration itself, by text and not by symbol.
function identifierUses(root: Node, name: string, declaration?: Node): Identifier[] {
  return (identifiersByName(root).get(name) ?? []).filter((use) => use !== declaration);
}

// How one use of the result list touches its rows: only counts and per-row field reads can be
// followed.
function followRowUse(use: Identifier, fields: Set<string>): boolean {
  const parent = use.parent;
  if (ts.isForOfStatement(parent) && parent.expression === use) {
    const [declaration] = ts.isVariableDeclarationList(parent.initializer) ? parent.initializer.declarations : [];
    return !!declaration && bodyUsesOnlyFields(declaration.name, parent.statement, fields);
  }
  if (!ts.isPropertyAccessExpression(parent) || parent.expression !== use) return false;
  if (parent.name.text === 'length') return true;
  const call = parent.parent;
  const callback = ts.isCallExpression(call) && call.expression === parent ? unwrap(call.arguments[0]) : undefined;
  if (!callback || !ROW_CALLBACK_METHODS.has(parent.name.text) || !hasFunctionBody(callback)) return false;
  const [row] = callback.parameters;
  return !row || bodyUsesOnlyFields(row.name, callback.body, fields);
}

// The row fields read from the awaited result, or undefined when the rows are used in a way that
// cannot be followed.
function fieldsRead(call: CallExpression): Set<string> | undefined {
  const awaited = awaitedResult(call);
  const declaration = awaited && ts.isParenthesizedExpression(awaited.parent) ? undefined : awaited?.parent;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const scope = ts.findAncestor(call, hasFunctionBody)?.body;
  if (!scope) return;
  const fields = new Set<string>();
  const followed = identifierUses(scope, declaration.name.text, declaration.name).every((use) =>
    followRowUse(use, fields),
  );
  return followed ? fields : undefined;
}

// Large columns the code provably never reads, and whether the rows were followed far enough to say
// so.
function unreadWide(call: CallExpression, wide: SchemaColumn[]): UnreadColumns {
  const read = fieldsRead(call);
  return read ? { columns: wide.filter((column) => !read.has(column.name)), followed: true } : { columns: wide };
}

function describe(wide: readonly SchemaColumn[], depth: number, relationNoun: string): string {
  const parts: string[] = [];
  if (wide.length) parts.push(`loads large columns for every row (${wide.map(columnLabel).join(', ')})`);
  if (depth >= MIN_NESTED_RELATIONS) parts.push(`${relationNoun} ${depth} relation levels deep`);
  return parts.join(' and ');
}

function report(
  context: PerformanceRuleContext,
  node: Node,
  label: string,
  problem: string,
  contextualReason: string | undefined,
): void {
  context.report(
    node,
    RULE_ID,
    `${label} has no projection and ${problem}. Select only the fields the list needs (\`select\`, or \`omit\` for the large ones) and load details when one row is opened. Ignore if every field is shown.`,
    contextualReason,
  );
}

function prismaContextualReason(
  table: SchemaTable | undefined,
  wide: readonly SchemaColumn[],
  depth: number,
  onlyUnfollowedColumns: boolean,
): string | undefined {
  if (!table) return NO_SCHEMA_REASON;
  if (onlyUnfollowedColumns) return UNFOLLOWED_ROWS_REASON;
  const onlySmallJson = wide.length > 0 && depth < MIN_NESTED_RELATIONS && wide.every(looksLikeSmallJson);
  return onlySmallJson ? SMALL_JSON_REASON : undefined;
}

function isExportFunction(call: CallExpression): boolean {
  const fn = ts.findAncestor(call, hasFunctionBody);
  const name = fn && 'name' in fn && fn.name && ts.isIdentifier(fn.name) ? fn.name.text : '';
  return /^export/i.test(name);
}

function checkPrisma(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext): void {
  if (access.name.text !== 'findMany' || !prismaModelName(access.name, context.checker)) return;
  const options = objectArgument(call);
  if (
    hasUnreadableOptions(call, options, context.checker) ||
    objectProperty(options, 'select') ||
    objectProperty(options, 'omit')
  ) {
    return;
  }
  const table = querySite(call, context.checker)?.table;
  const found = table && !isSmallPage(options) ? wideColumns(table, isWidePrismaColumn) : [];
  const { columns: wide, followed } = unreadWide(call, found);
  const depth = prismaIncludeDepth(options);
  if (!wide.length && depth < MIN_NESTED_RELATIONS) return;
  const onlyUnfollowedColumns = !followed && depth < MIN_NESTED_RELATIONS;
  const reason = isExportFunction(call)
    ? 'Runs in an export function that may intentionally load full columns.'
    : prismaContextualReason(table, wide, depth, onlyUnfollowedColumns);
  report(context, access.name, 'findMany()', describe(wide, depth, 'includes'), reason);
}

function checkTypeorm(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext): void {
  if (access.name.text !== 'find' || !declaredInPackage(access, context.checker, ['typeorm'])) return;
  const options = objectArgument(call);
  if (hasUnreadableOptions(call, options, context.checker) || objectProperty(options, 'select')) return;
  const awaited = awaitedResult(call);
  if (awaited && returnedRowMap(awaited)) return;
  const table = querySite(call, context.checker)?.table;
  if (!table) return;
  const found = isSmallPage(options) ? [] : wideColumns(table, isWideTypeormColumn);
  const { columns: wide, followed } = unreadWide(call, found);
  const depth = typeormRelationDepth(options);
  if (!wide.length && depth < MIN_NESTED_RELATIONS) return;
  const onlyUnfollowedColumns = !followed && depth < MIN_NESTED_RELATIONS;
  report(
    context,
    access.name,
    'find()',
    describe(wide, depth, 'loads'),
    onlyUnfollowedColumns ? UNFOLLOWED_ROWS_REASON : undefined,
  );
}

// Drizzle and MikroORM reads found by their own files; only columns the code may read are reported.
function reportWideList(list: WideList | undefined, context: PerformanceRuleContext): void {
  if (!list) return;
  const { columns, followed } = unreadWide(list.query, list.columns);
  if (!columns.length) return;
  context.report(
    list.node,
    RULE_ID,
    `${list.label} has no projection and ${describe(columns, 0, 'loads')}. ${list.fix}, and load details when one row is opened. Ignore if every field is shown.`,
    followed ? undefined : UNFOLLOWED_ROWS_REASON,
  );
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access)) return;
  checkPrisma(call, access, context);
  checkTypeorm(call, access, context);
  checkSequelize(call, access, context);
  checkMongoose(call, access, context);
  reportWideList(drizzleWideList(call, access, context.checker), context);
  reportWideList(mikroOrmWideList(call, access, context.checker), context);
}

export { check, SMALL_JSON_REASON, columnLabel, identifierUses, isSmallPage, isWidePrismaColumn, looksLikeSmallJson };
