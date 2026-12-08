// A Prisma read without a projection whose local result is only read through fields that leave the
// model's large columns untouched.
import { ts } from '../engine/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { prismaTableFor } from '../schema/query-sites.js';
import { objectProperty } from '../schema/ts-helpers.js';
import { awaitedResult } from '../query-loops/query-results.js';
import { hasFunctionBody } from '../analysis/function-kinds.js';
import {
  SMALL_JSON_REASON,
  bodyUsesOnlyFields,
  columnLabel,
  identifierUses,
  isSmallPage,
  isWidePrismaColumn,
  looksLikeSmallJson,
} from '../collections/list-overfetch.js';
import type { CallExpression, Identifier, NewExpression, Node, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';

const RULE_ID = 'prisma-wide-projection';
const LIST_READ = 'findMany';
const READ_METHODS = new Set(['findUnique', 'findUniqueOrThrow', 'findFirst', 'findFirstOrThrow', LIST_READ]);
const EQUALITY_OPERATORS = new Set([
  ts.SyntaxKind.EqualsEqualsToken,
  ts.SyntaxKind.EqualsEqualsEqualsToken,
  ts.SyntaxKind.ExclamationEqualsToken,
  ts.SyntaxKind.ExclamationEqualsEqualsToken,
]);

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

// `omit: { body: true }` as written, or undefined when any entry is not a literal `true`.
function omittedColumns(omit: Node): Set<string> | undefined {
  if (!ts.isObjectLiteralExpression(omit)) return;
  const names = new Set<string>();
  for (const property of omit.properties) {
    if (!ts.isPropertyAssignment(property)) return;
    const name = literalKey(property.name);
    if (!name || unwrap(property.initializer).kind !== ts.SyntaxKind.TrueKeyword) return;
    names.add(name);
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

// `!user`, `user == null` and `if (user)` test whether the row exists without reading it.
function isPresenceCheck(use: Identifier): boolean {
  const parent = use.parent;
  if (ts.isPrefixUnaryExpression(parent)) return parent.operator === ts.SyntaxKind.ExclamationToken;
  if (ts.isIfStatement(parent)) return parent.expression === use;
  if (ts.isConditionalExpression(parent)) return parent.condition === use;
  if (!ts.isBinaryExpression(parent) || !EQUALITY_OPERATORS.has(parent.operatorToken.kind)) return false;
  const other = parent.left === use ? parent.right : parent.left;
  return other.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(other) && other.text === 'undefined');
}

function followSingleRowUse(use: Identifier, fields: Set<string>): boolean {
  const parent = use.parent;
  if (ts.isPropertyAccessExpression(parent) && parent.expression === use) {
    fields.add(parent.name.text);
    return true;
  }
  return isPresenceCheck(use);
}

// Only `.length`, `for…of` and `map` keep every row local; `filter` or `find` hand rows on whole.
function followListUse(use: Identifier, fields: Set<string>): boolean {
  const parent = use.parent;
  if (ts.isForOfStatement(parent) && parent.expression === use) {
    const list = parent.initializer;
    // A `var` row outlives the loop, so reads after it would not be followed.
    if (!ts.isVariableDeclarationList(list) || !(list.flags & ts.NodeFlags.BlockScoped)) return false;
    const [declaration] = list.declarations;
    return !!declaration && bodyUsesOnlyFields(declaration.name, parent.statement, fields);
  }
  if (!ts.isPropertyAccessExpression(parent) || parent.expression !== use) return false;
  if (parent.name.text === 'length') return true;
  const call = parent.parent;
  if (parent.name.text !== 'map' || !ts.isCallExpression(call) || call.expression !== parent) return false;
  const callback = unwrap(call.arguments[0]);
  // The array parameter or a function's `arguments` would hand whole rows on, so only a one-parameter
  // arrow is followed.
  if (!callback || !ts.isArrowFunction(callback) || callback.parameters.length !== 1) return false;
  const [row] = callback.parameters;
  return bodyUsesOnlyFields(row.name, callback.body, fields);
}

// A shorthand `{ user }` names the property symbol; its value is the binding it references.
function referencedSymbol(use: Identifier, checker: CheckerAdapter) {
  const parent = use.parent;
  return ts.isShorthandPropertyAssignment(parent) && parent.name === use
    ? checker.getShorthandAssignmentValueSymbol(parent)
    : checker.getSymbolAtLocation(use);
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
  const follow = isList ? followListUse : followSingleRowUse;
  const result = checker.getSymbolAtLocation(declaration.name);
  if (!result) return;
  // A delegate such as `prisma.user` shares the result's name, so only references to its symbol count.
  const uses = identifierUses(scope, declaration.name.text, declaration.name).filter(
    (use) => referencedSymbol(use, checker) === result,
  );
  return uses.every((use) => follow(use, fields)) ? fields : undefined;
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

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || !READ_METHODS.has(access.name.text)) return;
  const method = access.name.text;
  const read = readOptions(call);
  if (!read) return;
  // list-query-overfetch already reports a findMany with options, no projection and a large page.
  if (method === LIST_READ && read.options && !read.omitted.size && !isSmallPage(read.options)) return;
  const table = prismaTableFor(access, context.checker);
  if (!table || projectSetsClientOmit(context.program)) return;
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
