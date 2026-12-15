// A Prisma read without a projection whose local result is only read through fields that leave the
// model's large columns untouched.
import { ts } from '../../shared/analysis/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { prismaTableFor, supportsPrismaQueries } from '../schema/query-sites-prisma.js';
import { objectProperty } from '../schema/ts-helpers.js';
import { awaitedResult } from '../query-loops/query-results.js';
import { hasFunctionBody } from '../analysis/function-kinds.js';
import {
  SMALL_JSON_REASON,
  columnLabel,
  isSmallPage,
  isWidePrismaColumn,
  looksLikeSmallJson,
} from '../collections/list-overfetch.js';
import { bindingReferences, followRowReference, readsArguments, rowFieldsRead } from './prisma-row-fields.js';
import type {
  ArrowFunction,
  CallExpression,
  FunctionExpression,
  Identifier,
  NewExpression,
  Node,
  ObjectLiteralExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';

const RULE_ID = 'prisma-wide-projection';
const LIST_RULE_ID = 'list-query-overfetch';
const LIST_READ = 'findMany';
const READ_METHODS = new Set(['findUnique', 'findUniqueOrThrow', 'findFirst', 'findFirstOrThrow', LIST_READ]);
// Additional providers where this rule can inspect Json and Bytes columns directly.
const EXTRA_PROJECTION_PROVIDERS = new Set(['sqlite', 'mongodb']);
const TAKE_KEY = 'take';

const CLIENT_CLASS = 'PrismaClient';
const OMIT_KEY = 'omit';
const clientOmitByProgram = new WeakMap<ProgramAdapter, boolean>();

// The query options this rule can read: the columns `omit` drops and the literal itself.
interface ReadOptions {
  options?: ObjectLiteralExpression;
  omitted: Set<string>;
}

function literalKey(name: Node): string | undefined {
  return ts.isIdentifier(name) || ts.isStringLiteral(name) ? name.text : undefined;
}

// `omit: { body: true }` as written, or undefined when any entry is not a literal `true` or `false`.
function omittedColumns(omit: Node): Set<string> | undefined {
  if (!ts.isObjectLiteralExpression(omit)) return;
  const names = new Set<string>();
  for (const property of omit.properties) {
    if (!ts.isPropertyAssignment(property)) return;
    const name = literalKey(property.name);
    const value = unwrap(property.initializer).kind;
    if (!name || (value !== ts.SyntaxKind.TrueKeyword && value !== ts.SyntaxKind.FalseKeyword)) return;
    if (value === ts.SyntaxKind.TrueKeyword) names.add(name);
  }
  return names;
}

// Undefined when the options cannot be read, select a projection or include relations.
function readOptions(call: CallExpression): ReadOptions | undefined {
  if (call.arguments.length > 1) return;
  const options = unwrap(call.arguments[0]);
  if (!options) return { omitted: new Set() };
  if (!ts.isObjectLiteralExpression(options)) return;
  for (const property of options.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    const name = literalKey(property.name);
    if (!name || name === 'select' || name === 'include') return;
    if (name === 'omit' && !ts.isPropertyAssignment(property)) return;
  }
  const omit = objectProperty(options, 'omit');
  const omitted = omit ? omittedColumns(omit) : new Set<string>();
  return omitted && { options, omitted };
}

// The array parameter, a function's `arguments` or a `thisArg` would hand whole rows on, so only a
// one-parameter arrow, or a function expression that does neither, is followed.
function isFollowedMapCallback(
  call: CallExpression,
  callback: Node | undefined,
): callback is ArrowFunction | FunctionExpression {
  if (!callback || !(ts.isArrowFunction(callback) || ts.isFunctionExpression(callback))) return false;
  if (callback.parameters.length !== 1) return false;
  return ts.isArrowFunction(callback) || (call.arguments.length === 1 && !readsArguments(callback.body));
}

// Only `.length`, `for…of` and `map` keep every row local; `filter` or `find` hand rows on whole.
function followListUse(use: Identifier, fields: Set<string>, checker: CheckerAdapter): boolean {
  const parent = use.parent;
  if (ts.isForOfStatement(parent) && parent.expression === use) {
    const list = parent.initializer;
    // A `var` row outlives the loop, so reads after it would not be followed.
    if (!ts.isVariableDeclarationList(list) || !(list.flags & ts.NodeFlags.BlockScoped)) return false;
    const [declaration] = list.declarations;
    return !!declaration && rowFieldsRead(declaration.name, parent.statement, fields, checker);
  }
  if (!ts.isPropertyAccessExpression(parent) || parent.expression !== use) return false;
  if (parent.name.text === 'length') return true;
  const call = parent.parent;
  if (parent.name.text !== 'map' || !ts.isCallExpression(call) || call.expression !== parent) return false;
  const callback = unwrap(call.arguments[0]);
  if (!isFollowedMapCallback(call, callback)) return false;
  const [row] = callback.parameters;
  return rowFieldsRead(row.name, callback.body, fields, checker);
}

// The fields read from a `const` result, or undefined when the result is used in a way that cannot
// be followed.
function fieldsRead(call: CallExpression, isList: boolean, checker: CheckerAdapter): Set<string> | undefined {
  const awaited = awaitedResult(call);
  const declaration = awaited?.parent;
  if (!declaration || !ts.isVariableDeclaration(declaration) || declaration.initializer !== awaited) return;
  const list = declaration.parent;
  if (!ts.isIdentifier(declaration.name) || !ts.isVariableDeclarationList(list) || !(list.flags & ts.NodeFlags.Const))
    return;
  const scope = ts.findAncestor(call, hasFunctionBody)?.body;
  if (!scope) return;
  const fields = new Set<string>();
  // A delegate such as `prisma.user` shares the result's name, so only references to its symbol count.
  const uses = bindingReferences(declaration.name, scope, checker);
  const followed = uses?.every((use) =>
    isList ? followListUse(use, fields, checker) : followRowReference(use, fields),
  );
  return followed ? fields : undefined;
}

// Options that set `omit`, or spread in options that might carry one when spreads count.
function mayCarryOmit(options: Node | undefined, spreadCounts: boolean): boolean {
  return (
    !!options &&
    ts.isObjectLiteralExpression(options) &&
    options.properties.some((property) =>
      ts.isSpreadAssignment(property)
        ? spreadCounts
        : property.name !== undefined && literalKey(property.name) === OMIT_KEY,
    )
  );
}

function namesClientClass(construction: NewExpression | CallExpression): boolean {
  const callee = unwrap(construction.expression);
  const name = ts.isPropertyAccessExpression(callee) ? callee.name.text : ts.isIdentifier(callee) && callee.text;
  return name === CLIENT_CLASS;
}

// Options held in a variable count through its object literal initializer; any other value may carry
// an omit, so a constructor named PrismaClient that receives it is assumed to.
function variableMayCarryOmit(
  construction: NewExpression | CallExpression,
  argument: Identifier,
  spreadCounts: boolean,
  checker: CheckerAdapter,
): boolean {
  const declaration = checker.getSymbolAtLocation(argument)?.valueDeclaration;
  const initializer =
    declaration && ts.isVariableDeclaration(declaration) ? unwrap(declaration.initializer) : undefined;
  return initializer && ts.isObjectLiteralExpression(initializer)
    ? mayCarryOmit(initializer, spreadCounts)
    : namesClientClass(construction);
}

// Any `new Client({ omit })` or `super({ omit })`, whatever the class is called, since an aliased
// import, a re-export or a subclass would hide the PrismaClient name.
function constructsClientWithOmit(node: Node, spreadCounts: boolean, checker: CheckerAdapter): boolean {
  if (ts.isNewExpression(node) || (ts.isCallExpression(node) && node.expression.kind === ts.SyntaxKind.SuperKeyword)) {
    const argument = unwrap(node.arguments?.[0]);
    if (mayCarryOmit(argument, spreadCounts)) return true;
    if (argument && ts.isIdentifier(argument) && variableMayCarryOmit(node, argument, spreadCounts, checker))
      return true;
  }
  return ts.forEachChild(node, (child) => constructsClientWithOmit(child, spreadCounts, checker)) ?? false;
}

// A client-level omit already drops columns from every read, and which client a call uses is not
// tracked across files, so any such client in the project keeps the rule quiet. Spread options count
// only in files that name PrismaClient.
function projectSetsClientOmit(program: ProgramAdapter): boolean {
  const known = clientOmitByProgram.get(program);
  if (known !== undefined) return known;
  const sources = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  const found = sources.some((source) => {
    if (source.isDeclarationFile || /[\\/]node_modules[\\/]/.test(source.fileName)) return false;
    const namesClient = source.text.includes(CLIENT_CLASS);
    return (
      (namesClient || source.text.includes(OMIT_KEY)) &&
      constructsClientWithOmit(source, namesClient, program.getTypeChecker())
    );
  });
  clientOmitByProgram.set(program, found);
  return found;
}

// list-query-overfetch reports a findMany with inline options, no `omit` and a large page itself, unless
// it is turned off for the file.
function leftToListRule(method: string, options: ObjectLiteralExpression | undefined, context: PerformanceRuleContext) {
  return (
    method === LIST_READ &&
    !!options &&
    !objectProperty(options, OMIT_KEY) &&
    !isSmallPage(options) &&
    context.isRuleEnabled?.(LIST_RULE_ID) !== false
  );
}

// `take: 0` loads no rows at all.
function takesNoRows(options: ObjectLiteralExpression | undefined): boolean {
  const take = options && objectProperty(options, TAKE_KEY);
  return !!take && ts.isNumericLiteral(take) && Number(take.text) === 0;
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || !READ_METHODS.has(access.name.text)) return;
  const method = access.name.text;
  const read = readOptions(call);
  if (!read || takesNoRows(read.options)) return;
  const table = prismaTableFor(access, context.checker, EXTRA_PROJECTION_PROVIDERS);
  if (!table || (supportsPrismaQueries(table) && leftToListRule(method, read.options, context))) return;
  if (projectSetsClientOmit(context.program)) return;
  const loaded = [...table.columns.values()].filter(
    (column) => isWidePrismaColumn(column) && !read.omitted.has(column.name),
  );
  if (!loaded.length) return;
  const fields = fieldsRead(call, method === LIST_READ, context.checker);
  if (!fields?.size || [...fields].some((field) => !table.columns.has(field))) return;
  const unused = loaded.filter((column) => !fields.has(column.name));
  if (!unused.length) return;
  const selection = [...fields].map((field) => field + ': true').join(', ');
  const omission = unused.map((column) => column.name + ': true').join(', ');
  context.report(
    access.name,
    RULE_ID,
    `${method}() loads large columns the code never reads (${unused.map(columnLabel).join(', ')}). Use select: { ${selection} } for the fields it reads, or omit: { ${omission} }.`,
    unused.every(looksLikeSmallJson) ? SMALL_JSON_REASON : undefined,
  );
}

export { check };
