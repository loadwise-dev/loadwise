import { isFunctionWithBody } from '../analysis/call-syntax.js';
import { ts } from '../../shared/analysis/compiler.js';
import { prismaModelName } from './prisma.js';
import { awaitedResult, outsideWrappers } from '../query-loops/query-results.js';
import { prismaTableFor, repositoryEntity } from '../schema/query-sites.js';
import { typeormTableOf } from '../schema/typeorm-schema.js';
import { projectRootOf, migrationIndexes, tableKey } from '../schema/project-indexes.js';
import { declaredInPackage, resolvedSymbol } from '../schema/ts-helpers.js';
import { builderCreationOf, builderLookupOf } from './find-then-create-builders.js';
import { normalized, objectFields, optionProperty, plainValue, whereFields } from './find-then-create-fields.js';
import { modelCreationOf, modelLookupOf } from './find-then-create-models.js';
import { redisCreationOf, redisLookupOf } from './find-then-create-redis.js';
import { cacheWithin } from './scoped-caches.js';
import type { CallExpression, Expression, Node, SignatureDeclaration, Statement } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { MethodCall } from '../types/method-call.js';
import type { SchemaIndex, SchemaTable } from '../types/schema-model.js';
import type { CreationSite, FindCreateLibrary, LookupSite } from './find-then-create-fields.js';

/** An index-like value whose keys name columns: a declared index or one a migration creates. */
interface KeyedIndex {
  keys: readonly { column?: string }[];
}

interface UniquenessVerdict {
  enforced?: boolean;
  reason?: string;
}

const isMethodCall = (call: CallExpression): call is MethodCall => ts.isPropertyAccessExpression(call.expression);

const rule = 'find-then-create-race';
const prismaLookups = new Set(['findFirst', 'findUnique']);
const typeormLookups = new Set(['findOne', 'findOneBy']);
const typeormCreates = new Set(['save', 'insert']);
// Text that shows the function already serializes the check or handles the duplicate: a
// serializable transaction, a row or advisory lock, a Redis WATCH, or code that catches the unique
// violation (Prisma P2002, Postgres 23505, MySQL 1062, MongoDB 11000, Sequelize
// UniqueConstraintError, MikroORM UniqueConstraintViolationException).
const protectionPattern =
  /serializable|for\s+(?:update|share)|pessimistic_|pg_advisory|forUpdate|\bP2002\b|\b23505\b|ER_DUP_ENTRY|\bE?11000\b|duplicate key|unique\s*constraint|\.watch\(/i;
// A lookup's table comes from an entity or schema file, which can change while the function's file does not.
const lookupsByChecker = new WeakMap<CheckerAdapter, WeakMap<Node, LookupSite[]>>();
const mongodbReason =
  'The MongoDB driver creates indexes at runtime (`createIndex`), so whether this key already has a unique index is unknown here.';
// The fix each library offers besides a unique constraint the insert can fail on.
const fixAdvice: Record<Exclude<FindCreateLibrary, 'redis'>, (key: string) => string> = {
  prisma: sqlAdvice,
  typeorm: sqlAdvice,
  sequelize: (key) =>
    `Add a unique constraint on ${key} and let the insert fail (catch \`UniqueConstraintError\`), or use \`findOrCreate\` / \`upsert\` backed by that constraint. `,
  mongoose: mongoAdvice,
  mongodb: mongoAdvice,
  'mikro-orm': (key) =>
    `Add a unique constraint on ${key} and let the insert fail (catch \`UniqueConstraintViolationException\`) or use \`em.upsert\`. `,
  knex: builderAdvice,
  objection: builderAdvice,
  kysely: (key) =>
    `Add a unique constraint on ${key} and use \`.onConflict((oc) => oc.columns([...]).doNothing())\` (MySQL: \`.ignore()\`), or let the insert fail and catch Postgres 23505 or MySQL ER_DUP_ENTRY. `,
};

function sqlAdvice(key: string): string {
  return `Add a unique constraint on ${key} and let the insert fail (catch Prisma P2002 or Postgres 23505) or use \`upsert\` / \`INSERT ... ON CONFLICT DO NOTHING\`. `;
}

function mongoAdvice(key: string): string {
  return `Add a unique index on ${key} and let the insert fail (catch duplicate key error 11000), or write it as one \`findOneAndUpdate(filter, { $setOnInsert: doc }, { upsert: true })\` backed by that index. `;
}

function builderAdvice(key: string): string {
  return `Add a unique constraint on ${key} and use \`.onConflict([...]).ignore()\` or \`.merge()\`, or let the insert fail and catch Postgres 23505 or MySQL ER_DUP_ENTRY. `;
}

// The entity and the arguments after it, for a Repository call or an EntityManager call that names
// the entity first.
function typeormTarget(call: MethodCall, checker: CheckerAdapter) {
  const access = call.expression;
  if (!declaredInPackage(access, checker, ['typeorm'])) return;
  const owner = resolvedSymbol(access, checker)?.declarations?.[0]?.parent;
  const ownerName = owner && ts.isClassDeclaration(owner) ? owner.name?.text : undefined;
  if (ownerName === 'BaseEntity') return;
  const args = [...call.arguments];
  const entity = ownerName === 'EntityManager' ? args.shift() : repositoryEntity(access.expression, checker);
  if (!entity) return;
  const table = typeormTableOf(entity, checker);
  return { library: 'typeorm' as const, entity, args, table, model: 'typeorm:' + (table?.name ?? normalized(entity)) };
}

function prismaTarget(call: MethodCall, checker: CheckerAdapter) {
  const access = call.expression;
  const modelName = prismaModelName(access.name, checker);
  if (!modelName) return;
  return { library: 'prisma' as const, table: prismaTableFor(access, checker), model: 'prisma:' + modelName };
}

function lookupOf(call: CallExpression, checker: CheckerAdapter): LookupSite | undefined {
  return (
    ormLookupOf(call, checker) ??
    modelLookupOf(call, checker) ??
    builderLookupOf(call, checker) ??
    redisLookupOf(call, checker)
  );
}

function ormLookupOf(call: CallExpression, checker: CheckerAdapter): LookupSite | undefined {
  if (!isMethodCall(call)) return;
  const method = call.expression.name.text;
  if (prismaLookups.has(method)) {
    const target = prismaTarget(call, checker);
    const fields = target && whereFields(optionProperty(call.arguments[0], 'where'), checker);
    return fields && { ...target, call, method, fields };
  }
  if (!typeormLookups.has(method)) return;
  const target = typeormTarget(call, checker);
  if (!target) return;
  const [first] = target.args;
  if (method === 'findOne' && optionProperty(first, 'lock')) return;
  const where = method === 'findOneBy' ? first && ts.skipOuterExpressions(first) : optionProperty(first, 'where');
  const fields = whereFields(where, checker);
  return fields && { ...target, call, method, fields };
}

// `repo.create({...})` builds the entity in memory, so `save(repo.create({...}))` writes what the
// literal holds.
function entityLiteral(argument: Expression | undefined): Expression | undefined {
  const value = argument && ts.skipOuterExpressions(argument);
  if (
    value &&
    ts.isCallExpression(value) &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'create'
  )
    return value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
  return value;
}

function creationOf(call: CallExpression, checker: CheckerAdapter): CreationSite | undefined {
  return (
    ormCreationOf(call, checker) ??
    modelCreationOf(call, checker) ??
    builderCreationOf(call, checker) ??
    redisCreationOf(call, checker)
  );
}

function ormCreationOf(call: CallExpression, checker: CheckerAdapter): CreationSite | undefined {
  if (!isMethodCall(call)) return;
  const access = call.expression;
  const method = access.name.text;
  if (method === 'create') {
    const target = prismaTarget(call, checker);
    const fields = target && objectFields(optionProperty(call.arguments[0], 'data'), plainValue);
    if (fields) return { ...target, fields, node: access.name, method };
  }
  if (!typeormCreates.has(method)) return;
  const target = typeormTarget(call, checker);
  const fields = target && objectFields(entityLiteral(target.args[0]), plainValue);
  return fields && { ...target, fields, node: access.name, method };
}

function lookupsIn(owner: FunctionWithBody, checker: CheckerAdapter): LookupSite[] {
  const lookupsByFunction = cacheWithin(lookupsByChecker, checker);
  const known = lookupsByFunction.get(owner);
  if (known) return known;
  const lookups: LookupSite[] = [];
  (function visit(node: Node): void {
    if (node !== owner && ts.isFunctionLike(node)) return;
    const lookup = ts.isCallExpression(node) ? lookupOf(node, checker) : undefined;
    if (lookup) lookups.push(lookup);
    ts.forEachChild(node, visit);
  })(owner.body);
  lookupsByFunction.set(owner, lookups);
  return lookups;
}

function boundNames(call: CallExpression): Set<string> {
  const awaited = awaitedResult(call);
  const parent = outsideWrappers(awaited ?? call).parent;
  return ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name)
    ? new Set([parent.name.text])
    : new Set<string>();
}

function mentions(root: Node, names: ReadonlySet<string>, call: CallExpression): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if (node === call || (ts.isIdentifier(node) && names.has(node.text))) found = true;
    else ts.forEachChild(node, visit);
  })(root);
  return found;
}

function exitsEarly(statement: Statement): boolean {
  const last = ts.isBlock(statement) ? statement.statements.at(-1) : statement;
  return last !== undefined && (ts.isReturnStatement(last) || ts.isThrowStatement(last));
}

const isNothing = (expression: Expression): boolean =>
  expression.kind === ts.SyntaxKind.NullKeyword ||
  (ts.isIdentifier(expression) && expression.text === 'undefined') ||
  (ts.isNumericLiteral(expression) && expression.text === '0');

// The value a condition has when the lookup found nothing: `found` and `await lookup()` are false,
// `!found` and `found === null` are true, `&&` / `||` combine their sides, and anything else is
// unknown (undefined).
function valueOnMiss(condition: Expression, names: ReadonlySet<string>, call: CallExpression): boolean | undefined {
  const expression = ts.skipOuterExpressions(condition);
  if (expression === call || (ts.isIdentifier(expression) && names.has(expression.text))) return false;
  if (ts.isAwaitExpression(expression)) return valueOnMiss(expression.expression, names, call);
  if (ts.isPrefixUnaryExpression(expression) && expression.operator === ts.SyntaxKind.ExclamationToken) {
    const inner = valueOnMiss(expression.operand, names, call);
    return inner === undefined ? undefined : !inner;
  }
  if (!ts.isBinaryExpression(expression)) return;
  const operator = expression.operatorToken.kind;
  if (operator === ts.SyntaxKind.AmpersandAmpersandToken || operator === ts.SyntaxKind.BarBarToken) {
    const sides = [valueOnMiss(expression.left, names, call), valueOnMiss(expression.right, names, call)];
    // A false side settles `&&` and a true side settles `||`.
    const decisive = operator === ts.SyntaxKind.BarBarToken;
    if (sides.includes(decisive)) return decisive;
    return sides.every((side) => side === !decisive) ? !decisive : undefined;
  }
  const isEquality = operator === ts.SyntaxKind.EqualsEqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsToken;
  const isInequality =
    operator === ts.SyntaxKind.ExclamationEqualsEqualsToken || operator === ts.SyntaxKind.ExclamationEqualsToken;
  const [left, right] = [ts.skipOuterExpressions(expression.left), ts.skipOuterExpressions(expression.right)];
  const tested = isNothing(right) ? left : isNothing(left) ? right : undefined;
  if (!tested || valueOnMiss(tested, names, call) !== false || !(isEquality || isInequality)) return;
  return isEquality;
}

// The creation runs when the lookup found nothing: it sits in the branch of an `if` on the result
// that a miss takes, or follows an `if` that returns or throws but is false on a miss.
function dependsOnLookup(lookup: LookupSite, creation: CreationSite, owner: FunctionWithBody): boolean {
  const names = boundNames(lookup.call);
  const within = (node: Node | undefined) =>
    node !== undefined && node.pos <= creation.node.pos && creation.node.end <= node.end;
  let gated = false;
  (function visit(node: Node): void {
    if (gated || (node !== owner && ts.isFunctionLike(node))) return;
    if (ts.isIfStatement(node) && mentions(node.expression, names, lookup.call)) {
      // An unknown value proves nothing, so the creation must be reached whenever the lookup misses.
      const onMiss = valueOnMiss(node.expression, names, lookup.call);
      const whenTrue = within(node.thenStatement) && onMiss === true;
      const whenFalse = within(node.elseStatement) && onMiss === false;
      const guardsRest =
        !node.elseStatement && node.end <= creation.node.pos && exitsEarly(node.thenStatement) && onMiss === false;
      gated = whenTrue || whenFalse || guardsRest;
    }
    ts.forEachChild(node, visit);
  })(owner.body);
  return gated;
}

function outermostFunction(node: Node): SignatureDeclaration | undefined {
  let outer: SignatureDeclaration | undefined;
  for (
    let current = ts.findAncestor(node, ts.isFunctionLike);
    current;
    current = ts.findAncestor(current.parent, ts.isFunctionLike)
  )
    outer = current;
  return outer;
}

// The source of a node without its comments. String and template literals stay, because an error-code
// comparison or a raw `FOR UPDATE` query states the protection in a literal. Comments are blanked in
// place so the code keeps its own spacing (`redis.watch(` must still read as written).
function codeWithoutComments(node: Node): string {
  const sourceFile = node.getSourceFile();
  const start = node.getStart(sourceFile);
  const characters = node.getText(sourceFile).split('');
  (function blankComments(current: Node): void {
    if (ts.isJSDoc(current)) return;
    const children = current.getChildren(sourceFile);
    if (children.length > 0) return children.forEach(blankComments);
    // A comment after the code on the same line is trailing, so it is not among the next token's leading ones.
    const comments = [
      ...(ts.getLeadingCommentRanges(sourceFile.text, current.pos) ?? []),
      ...(ts.getTrailingCommentRanges(sourceFile.text, current.end) ?? []),
    ];
    for (const comment of comments)
      for (let index = comment.pos; index < comment.end; index++)
        if (index >= start && index - start < characters.length) characters[index - start] = ' ';
  })(node);
  return characters.join('');
}

// Memoized per outermost function so many writes in one function (a seed script) do not each rescan
// its text.
const protectedFunctions = new WeakMap<Node, boolean>();

function isProtected(call: CallExpression): boolean {
  const outer = outermostFunction(call);
  if (!outer) return false;
  let result = protectedFunctions.get(outer);
  if (result === undefined) {
    result = protectionPattern.test(codeWithoutComments(outer));
    protectedFunctions.set(outer, result);
  }
  return result;
}

// True when a unique index or primary key of the table is made only of looked-up fields: two rows
// with the same key cannot exist, so the second insert fails instead of duplicating.
function enforcesUnique(table: SchemaTable, fieldNames: readonly string[]): boolean {
  const fieldMatches = (column: string | undefined) =>
    column !== undefined && fieldNames.some((field) => field === column || table.columns.get(field)?.dbName === column);
  return table.indexes.some(
    (index) =>
      (index.unique || index.primary) && index.keys.length > 0 && index.keys.every((key) => fieldMatches(key.column)),
  );
}

// TypeORM entities often omit indexes that a hand-written migration adds; a migration that touches
// the column silences the rule.
function migrationEnforcesUnique(table: SchemaTable, fieldNames: readonly string[]): boolean {
  const root = table.file && projectRootOf(table.file);
  const indexes = root && migrationIndexes(root);
  const entry =
    indexes && [tableKey(table.dbName), table.name.toLowerCase()].map((key) => indexes.get(key)).find(Boolean);
  if (!entry) return false;
  const columns = new Set(
    fieldNames
      .flatMap((field) => [field, table.columns.get(field)?.dbName])
      .filter((name): name is string => Boolean(name))
      .map((name) => name.toLowerCase()),
  );
  const hasColumn = (column: string | undefined) => column !== undefined && columns.has(column.toLowerCase());
  const covers = (index: KeyedIndex) => index.keys.every((key) => hasColumn(key.column));
  const touches = (index: KeyedIndex) => index.keys.some((key) => hasColumn(key.column));
  return (
    entry.indexes.some((index: SchemaIndex) => index.unique && covers(index)) ||
    entry.others.some(touches) ||
    [...columns].some((column) => entry.expressionColumns.has(column))
  );
}

function uniquenessVerdict(table: SchemaTable | undefined, fieldNames: readonly string[]): UniquenessVerdict {
  if (!table)
    return {
      reason: 'The schema is not available here, so whether this key already has a unique constraint is unknown.',
    };
  const readsMigrations = table.orm === 'typeorm' || table.orm === 'sql';
  if (enforcesUnique(table, fieldNames) || (readsMigrations && migrationEnforcesUnique(table, fieldNames)))
    return { enforced: true };
  // Query builders have no model to read indexes from; only a migration can prove the key unique.
  if (table.orm === 'sql')
    return {
      reason: `No model declares the indexes of \`${table.name}\` and no migration here adds a unique index on this key, so one may still exist.`,
    };
  if (table.complete === false)
    return { reason: 'Some entity indexes could not be read, so a unique constraint may exist on this key.' };
  return {};
}

function keyLabel(fieldNames: readonly string[]): string {
  return fieldNames.map((name) => `\`${name}\``).join(' and ');
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const creation = creationOf(call, context.checker);
  if (!creation) return;
  const owner = ts.findAncestor(call, ts.isFunctionLike);
  if (!isFunctionWithBody(owner) || isProtected(call)) return;
  const lookup = lookupsIn(owner, context.checker).find(
    (candidate) =>
      candidate.model === creation.model &&
      candidate.call.end <= call.pos &&
      [...candidate.fields].every(([name, value]) => creation.fields.get(name) === value) &&
      dependsOnLookup(candidate, creation, owner),
  );
  if (!lookup) return;
  if (creation.library === 'redis') {
    reportRedis(lookup, creation, context);
    return;
  }
  const fieldNames = [...lookup.fields.keys()];
  const verdict = uniquenessVerdict(lookup.table ?? creation.table, fieldNames);
  if (verdict.enforced) return;
  context.report(
    creation.node,
    rule,
    `\`${lookup.method}\` looks for ${keyLabel(fieldNames)} and \`${creation.method}\` inserts when nothing is found, but two requests can both find nothing and both insert, leaving a duplicate. ` +
      fixAdvice[creation.library](keyLabel(fieldNames)) +
      'Skip it only when a serializable transaction or a lock already guards the pair.',
    creation.library === 'mongodb' ? mongodbReason : verdict.reason,
  );
}

// Redis has no schema: the race is certain once the same key is read and then written as a claim.
function reportRedis(lookup: LookupSite, creation: CreationSite, context: PerformanceRuleContext): void {
  const key = lookup.fields.get('key') ?? '';
  // A template-literal key holds backticks, so it needs a longer code span.
  const keyCode = key.includes('`') ? `\`\` ${key} \`\`` : `\`${key}\``;
  context.report(
    creation.node,
    rule,
    `\`${lookup.method}\` checks ${keyCode} and \`set\` claims it when it is missing, but two requests can both see it missing and both claim it. ` +
      "Write it in one step with `set(key, value, 'NX')` (ioredis) or `set(key, value, { NX: true })` (node-redis) and act only when the reply is `OK`.",
  );
}

export { check };
