// Backend mastery rules, each decided from the receiver's package rather than from names:
// - sql-select-star-in-query
// - sequential-http-in-loop
// - check-then-update-race
// - payment-missing-idempotency-key
// - webhook-missing-idempotency-check
import { ts } from '../engine/compiler.js';
import { isTestSource } from '../analysis/review-context.js';
import { effectiveProperty, isEffectivelySet } from '../../shared/analysis/ast-semantics.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { enclosingRequestHandler } from './request-handlers.js';
import { findRepeatOwner } from '../collections/repeated.js';
import { describeCall, isDefaultAxios, isGlobalFetch } from './http-timeouts.js';
import { isSequentialByDesign, iteratesArrayLiteral, loopReviewReason } from '../query-loops/sequential-loops.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { importedFrom } from '../../security/bindings.js';
import { calleeName, isFunctionWithBody } from '../analysis/call-syntax.js';
import { createReferenceChecks } from '../engine/reference-checks.js';
import { checkBuilderSelectStar, topLevelSelectStar } from './sql-select-star.js';
import {
  flushedLibrary,
  hasVersionColumn,
  isAnyType,
  isEntityWrite,
  isRedisReadModifyWrite,
  writtenValueIndex,
  readLibrary,
  sameManager,
  writesThroughTransaction,
  writtenProperties,
  type ReadModifyWriteLibrary,
} from './read-modify-write-libraries.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  PropertyAssignment,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { RepeatOwner } from '../types/repeat-owner.js';
import { isLoopStatement, type LoopStatement } from '../../shared/analysis/ast-helpers.js';

let cachedRefChecksTs: typeof ts | undefined;
let cachedRefChecks: ReturnType<typeof createReferenceChecks> | undefined;

function mentionsIdentifier(node: Node, name: string): boolean {
  if (cachedRefChecksTs !== ts || !cachedRefChecks) {
    cachedRefChecksTs = ts;
    cachedRefChecks = createReferenceChecks(ts);
  }
  return cachedRefChecks.mentionsIdentifier(node, name);
}

const SQL_QUERY_PACKAGES = [
  'pg',
  '@types/pg',
  'pg-pool',
  '@types/pg-pool',
  'mysql2',
  'knex',
  '@prisma/client',
  '.prisma',
];
const SQL_QUERY_METHODS = new Set(['query', 'execute', 'raw', '$queryRawUnsafe']);
const SINGLE_ROW_RE = /\bwhere\b[\s\S]*\bid\s*=|\blimit\s+1\b/i;

const HTTP_MODULES = new Set(['got', 'ky', 'undici', 'node-fetch', 'axios']);
const HTTP_CLIENT_METHODS = new Set(['get', 'post', 'put', 'patch', 'delete', 'request', 'head']);
const AXIOS_TYPES = ['AxiosInstance', 'AxiosStatic'];
const JSX_FILE_RE = /\.[jt]sx$/i;

const TRANSACTION_CALLBACK_METHODS = new Set(['transaction', 'transactional', 'withTransaction']);
const TRANSACTION_OPTIONS = ['session', 'transaction', 'lock', 'lockMode'];
const QUERY_CHAIN_PROXIES = new Set(['session', 'lean', 'select', 'exec', 'populate']);
const compoundArithmetic = () => new Set([ts.SyntaxKind.PlusEqualsToken, ts.SyntaxKind.MinusEqualsToken]);
const arithmetic = () => new Set([ts.SyntaxKind.PlusToken, ts.SyntaxKind.MinusToken]);

const STRIPE_PACKAGES = ['stripe'];
const STRIPE_MONEY_RESOURCES = new Set(['paymentIntents', 'charges', 'refunds', 'transfers', 'payouts']);

const ROUTER_PACKAGES = [
  'express',
  '@types/express',
  '@types/express-serve-static-core',
  'fastify',
  'hono',
  '@koa/router',
  'koa-router',
  '@types/koa-router',
  '@types/koa__router',
];
const DATABASE_PACKAGES = [...SQL_QUERY_PACKAGES, 'mongoose', 'sequelize', 'typeorm', 'drizzle-orm', 'mongodb'];
const WEBHOOK_PATH_RE = /webhook/i;
const INSERT_METHODS = new Set(['create', 'createMany', 'insert', 'insertOne', 'insertMany', 'bulkCreate']);
const INSERT_SQL_RE = /^\s*insert\b/i;
const IDEMPOTENT_INSERT_SQL_RE = /\bon\s+conflict\s*\(\s*"?event_?id"?\s*\)\s+do\s+nothing\b/i;
const eventIdFields = new Set(['eventId', 'event_id']);
const drizzlePackages = ['drizzle-orm'];

function propertyAccessCallee(call: CallExpression): PropertyAccessExpression | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  return ts.isPropertyAccessExpression(callee) ? callee : undefined;
}

function staticSqlText(node: Node | undefined): string | undefined {
  if (!node) return;
  const expression = ts.skipOuterExpressions(node);
  if (ts.isStringLiteralLike(expression)) return expression.text;
  if (ts.isTemplateExpression(expression)) {
    return expression.head.text + expression.templateSpans.map((span) => ` ? ${span.literal.text}`).join('');
  }
}

// ---- sql-select-star-in-query ----

function checkSelectStar(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = propertyAccessCallee(call);
  if (!callee || !SQL_QUERY_METHODS.has(callee.name.text)) return;
  const sql = staticSqlText(call.arguments[0]);
  if (!sql) return;
  const parsed = topLevelSelectStar(sql);
  if (!parsed?.isSelectStar) return;
  if (!declaredInPackage(callee, context.checker, SQL_QUERY_PACKAGES)) return;
  context.report(
    call.arguments[0],
    'sql-select-star-in-query',
    'Raw SQL uses `SELECT *`, which transfers columns the code may not need, defeats covering-index scans, and exposes any column added later. List the columns you need.',
    SINGLE_ROW_RE.test(parsed.fromClause)
      ? 'A single-row lookup transfers little data; an explicit column list still keeps newly added sensitive columns out of the result.'
      : undefined,
  );
}

// ---- sequential-http-in-loop ----

function importedHttpModule(expression: Node, checker: CheckerAdapter): boolean {
  const module = importedFrom(expression, checker)?.module;
  return module !== undefined && HTTP_MODULES.has(module);
}

function isHttpRequest(call: CallExpression, context: PerformanceRuleContext): boolean {
  const described = describeCall(call);
  if (described?.library === 'fetch') return isGlobalFetch(described.receiver, context);
  if (described) return isDefaultAxios(described.receiver, context);
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return importedHttpModule(callee, context.checker);
  if (!ts.isPropertyAccessExpression(callee) || !HTTP_CLIENT_METHODS.has(callee.name.text)) return false;
  return (
    context.isPackageType(callee.expression, ['axios'], AXIOS_TYPES) ||
    importedHttpModule(callee.expression, context.checker)
  );
}

// `await fetch(url)`, `(await fetch(url)).json()` and `await fetch(url).then(parse)` all wait for
// the request.
function isAwaitedRequest(call: CallExpression): boolean {
  let node: Node = call;
  for (;;) {
    const parent = node.parent;
    if (ts.isParenthesizedExpression(parent)) node = parent;
    else if (ts.isPropertyAccessExpression(parent) && parent.expression === node && ts.isCallExpression(parent.parent))
      node = parent.parent;
    else return ts.isAwaitExpression(parent);
  }
}

// A return or break after one response is a fallback chain: the next request only runs if this one
// fails.
function leavesLoopEarly(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isReturnStatement(node) || ts.isBreakStatement(node)) return true;
  return !!ts.forEachChild(node, (child) => leavesLoopEarly(child) || undefined);
}

function collectAssignedNames(node: Node, names: Set<string>): void {
  if (ts.isFunctionLike(node)) return;
  if (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    node.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
    ts.isIdentifier(node.left)
  )
    names.add(node.left.text);
  ts.forEachChild(node, (child) => collectAssignedNames(child, names));
}

// A variable the loop reassigns and the request reads (a cursor, a token) carries one iteration
// into the next.
function readsLoopCarriedValue(call: CallExpression, loop: LoopStatement): boolean {
  const assigned = new Set<string>();
  collectAssignedNames(loop.statement, assigned);
  return [...assigned].some((name) => call.arguments.some((argument) => mentionsIdentifier(argument, name)));
}

function isIndependentRequestLoop(call: CallExpression, loop: RepeatOwner | undefined): boolean {
  if (!loop || !isLoopStatement(loop)) return false;
  if (ts.isForOfStatement(loop) && loop.awaitModifier) return false;
  if (isSequentialByDesign(call, loop) || iteratesArrayLiteral(loop)) return false;
  return !leavesLoopEarly(loop.statement) && !readsLoopCarriedValue(call, loop);
}

function checkSequentialHttp(call: CallExpression, context: PerformanceRuleContext): void {
  const sourceFile = call.getSourceFile();
  if (JSX_FILE_RE.test(sourceFile.fileName)) return;
  if (!isAwaitedRequest(call) || !isHttpRequest(call, context)) return;
  const loop = findRepeatOwner(call, context.checker);
  if (!isIndependentRequestLoop(call, loop)) return;
  const testReason =
    isTestSource(sourceFile.fileName) || classifyExecutionContext(sourceFile).runtime === 'test-fixture'
      ? 'Runs in a test or evaluation source rather than a request path.'
      : undefined;
  context.report(
    call,
    'sequential-http-in-loop',
    'Awaiting an HTTP request inside a loop runs the requests one after another, so total latency grows with the number of items. Start independent requests together with `Promise.all`, or with a bounded pool such as `p-limit` when the list can be large or the API rate-limits.',
    testReason ?? loopReviewReason(call, loop, context.checker, 'sequential-http-in-loop'),
  );
}

// ---- check-then-update-race ----

interface RecordDeclaration {
  declaration: VariableDeclaration;
  /** `const [row] = await query`: the variable is the first row of the result. */
  destructuredFirst: boolean;
}

function declarationOfIdentifier(identifier: Identifier, checker: CheckerAdapter): RecordDeclaration | undefined {
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration) return;
  if (ts.isVariableDeclaration(declaration)) return { declaration, destructuredFirst: false };
  if (!ts.isBindingElement(declaration) || declaration.dotDotDotToken || declaration.propertyName) return;
  const pattern = declaration.parent;
  if (!ts.isArrayBindingPattern(pattern) || pattern.elements[0] !== declaration) return;
  return ts.isVariableDeclaration(pattern.parent)
    ? { declaration: pattern.parent, destructuredFirst: true }
    : undefined;
}

// The call a query chain starts at, past the proxy methods (`session`, `lean`, ...) it went through.
function chainBase(expression: Expression): CallExpression | undefined {
  let current = ts.skipOuterExpressions(expression);
  if (ts.isAwaitExpression(current)) current = ts.skipOuterExpressions(current.expression);
  while (ts.isCallExpression(current)) {
    const callee = ts.skipOuterExpressions(current.expression);
    if (!ts.isPropertyAccessExpression(callee)) return;
    const inner = ts.skipOuterExpressions(callee.expression);
    if (!(ts.isCallExpression(inner) && QUERY_CHAIN_PROXIES.has(callee.name.text))) break;
    current = inner;
  }
  return ts.isCallExpression(current) ? current : undefined;
}

function hasTransactionOption(argument: Expression, checker: CheckerAdapter): boolean {
  const options = ts.skipOuterExpressions(argument);
  return (
    ts.isObjectLiteralExpression(options) &&
    TRANSACTION_OPTIONS.some((key) => isEffectivelySet(options, key, checker) !== false)
  );
}

// `const account = await Account.findById(id)`, `const row = await knex('accounts').first()` and
// the like: one record read outside any session, transaction or lock, from an entity without an
// optimistic version column.
function unlockedReadLibrary(identifier: Identifier, checker: CheckerAdapter): ReadModifyWriteLibrary | undefined {
  const record = declarationOfIdentifier(identifier, checker);
  const initializer = record?.declaration.initializer;
  const read = initializer && chainBase(initializer);
  if (!read || read.arguments.some((argument) => hasTransactionOption(argument, checker))) return;
  const library = readLibrary(initializer, read, record.destructuredFirst, checker);
  return library && !hasVersionColumn(identifier, checker) ? library : undefined;
}

function isUnlockedModelRead(identifier: Identifier, checker: CheckerAdapter): boolean {
  return !!unlockedReadLibrary(identifier, checker);
}

// Kysely runs the callback through `db.transaction().execute(async (trx) => ...)`.
function isTransactionCallbackCall(call: CallExpression): boolean {
  const name = calleeName(call);
  if (name !== undefined && TRANSACTION_CALLBACK_METHODS.has(name)) return true;
  const callee = propertyAccessCallee(call);
  const receiver = callee && ts.skipOuterExpressions(callee.expression);
  return (
    callee?.name.text === 'execute' &&
    !!receiver &&
    ts.isCallExpression(receiver) &&
    calleeName(receiver) === 'transaction'
  );
}

function isInsideTransactionCallback(node: Node): boolean {
  return !!ts.findAncestor(node, (ancestor) => {
    if (!ts.isCallExpression(ancestor)) return false;
    return (
      isTransactionCallbackCall(ancestor) &&
      ancestor.arguments.some((argument) => ts.isFunctionLike(ts.skipOuterExpressions(argument)))
    );
  });
}

function isTransactionalWrite(call: CallExpression, checker: CheckerAdapter): boolean {
  return (
    call.arguments.some((argument) => hasTransactionOption(argument, checker)) ||
    writesThroughTransaction(call) ||
    isInsideTransactionCallback(call)
  );
}

// `account!.balance` and `account.balance` both read the field of the variable `account`.
function receiverOf(access: PropertyAccessExpression): Identifier | undefined {
  const receiver = ts.skipOuterExpressions(access.expression);
  return ts.isIdentifier(receiver) ? receiver : undefined;
}

function fieldOfReadModel(expression: Expression, checker: CheckerAdapter): PropertyAccessExpression | undefined {
  const access = ts.skipOuterExpressions(expression);
  if (!ts.isPropertyAccessExpression(access)) return;
  const receiver = receiverOf(access);
  return receiver && isUnlockedModelRead(receiver, checker) ? access : undefined;
}

function isNumberType(node: Node, checker: CheckerAdapter): boolean {
  return (checker.getTypeAtLocation(node).flags & (ts.TypeFlags.NumberLike | ts.TypeFlags.BigIntLike)) !== 0;
}

function sameField(left: PropertyAccessExpression, right: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  const leftReceiver = receiverOf(left);
  const rightReceiver = receiverOf(right);
  if (!leftReceiver || !rightReceiver) return false;
  return (
    checker.getSymbolAtLocation(leftReceiver) === checker.getSymbolAtLocation(rightReceiver) &&
    left.name.text === right.name.text
  );
}

// `doc.balance - amount` or `amount + doc.balance`: arithmetic on the field that was read.
function arithmeticOn(expression: Expression, field: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (!ts.isBinaryExpression(value) || !arithmetic().has(value.operatorToken.kind)) return false;
  return [value.left, value.right].some((operand) => {
    const access = ts.skipOuterExpressions(operand);
    return ts.isPropertyAccessExpression(access) && sameField(access, field, checker);
  });
}

function incrementedField(node: Node, checker: CheckerAdapter): PropertyAccessExpression | undefined {
  if (
    (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
    (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)
  )
    return fieldOfReadModel(node.operand, checker);
  if (!ts.isBinaryExpression(node)) return;
  const field = fieldOfReadModel(node.left, checker);
  if (!field) return;
  if (compoundArithmetic().has(node.operatorToken.kind)) return field;
  const isAssignment = node.operatorToken.kind === ts.SyntaxKind.EqualsToken;
  return isAssignment && arithmeticOn(node.right, field, checker) ? field : undefined;
}

// Whether a numeric field of a read record that `accepts` is changed in the function before `write`.
function modifiesNumericFieldBefore(
  write: CallExpression,
  accepts: (receiver: Identifier) => boolean,
  checker: CheckerAdapter,
): boolean {
  const scope = ts.findAncestor(write, ts.isFunctionLike);
  if (!scope) return false;
  return !!(function visit(node: Node): boolean | undefined {
    if (node.pos >= write.pos) return;
    const field = incrementedField(node, checker);
    const fieldReceiver = field && receiverOf(field);
    if (field && fieldReceiver && accepts(fieldReceiver) && isNumberType(field, checker)) return true;
    return ts.forEachChild(node, visit);
  })(scope);
}

function sameSymbol(identifier: Identifier, checker: CheckerAdapter): (receiver: Identifier) => boolean {
  const symbol = checker.getSymbolAtLocation(identifier);
  return (receiver) => checker.getSymbolAtLocation(receiver) === symbol;
}

// `em` in `const wallet = await em.findOne(Wallet, { id })`: the manager whose unit of work loaded
// the record.
function readManager(record: Identifier, checker: CheckerAdapter): Expression | undefined {
  const initializer = declarationOfIdentifier(record, checker)?.declaration.initializer;
  const read = initializer && chainBase(initializer);
  return read && propertyAccessCallee(read)?.expression;
}

// The records a save-style call writes back: `account.save()` writes `account`,
// `repository.save(account)` and `em.persistAndFlush(account)` write their arguments, and MikroORM's
// `em.flush()` writes every record it loaded.
function savedRecords(
  callee: PropertyAccessExpression,
  call: CallExpression,
  checker: CheckerAdapter,
): ((receiver: Identifier) => boolean) | undefined {
  if (
    callee.name.text === 'save' &&
    ts.isIdentifier(callee.expression) &&
    isUnlockedModelRead(callee.expression, checker)
  )
    return sameSymbol(callee.expression, checker);
  if (isEntityWrite(callee, checker)) {
    const records = call.arguments
      .map((argument) => ts.skipOuterExpressions(argument))
      .filter(
        (argument): argument is Identifier => ts.isIdentifier(argument) && isUnlockedModelRead(argument, checker),
      );
    if (records.length === 0) return;
    const matchers = records.map((record) => sameSymbol(record, checker));
    return (receiver) => matchers.some((matches) => matches(receiver));
  }
  const flushed = flushedLibrary(callee, checker);
  if (flushed)
    return (receiver) =>
      unlockedReadLibrary(receiver, checker) === flushed &&
      sameManager(readManager(receiver, checker), callee.expression, checker);
}

function checkSavedAfterNumericEdit(
  call: CallExpression,
  callee: PropertyAccessExpression,
  context: PerformanceRuleContext,
): boolean {
  const records = savedRecords(callee, call, context.checker);
  if (!records || isTransactionalWrite(call, context.checker)) return false;
  return modifiesNumericFieldBefore(call, records, context.checker);
}

// `{ balance: row.balance - amount }` writes back arithmetic on the same numeric field it read; a
// value derived into another column (`{ previousBalance: row.balance - amount }`) loses nothing. An
// untyped row (plain Knex) counts when the other operand is a number.
function writesArithmeticOnRead(property: PropertyAssignment, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(property.initializer);
  if (!ts.isBinaryExpression(value) || !arithmetic().has(value.operatorToken.kind)) return false;
  return [
    [value.left, value.right],
    [value.right, value.left],
  ].some(([read, other]) => {
    const field = fieldOfReadModel(read, checker);
    const name = property.name;
    const sameColumn = !!field && (ts.isIdentifier(name) || ts.isStringLiteral(name)) && name.text === field.name.text;
    if (!field || !sameColumn) return false;
    return isNumberType(field, checker) || (isAnyType(field, checker) && isNumberType(other, checker));
  });
}

// `Account.updateOne({ _id }, { balance: account.balance - amount })`: the new value is computed
// from the read.
function checkWriteFromReadValue(
  call: CallExpression,
  callee: PropertyAccessExpression,
  context: PerformanceRuleContext,
): boolean {
  const valueIndex = writtenValueIndex(callee, context.checker);
  const values = valueIndex === undefined ? undefined : call.arguments[valueIndex];
  if (!values || isTransactionalWrite(call, context.checker)) return false;
  return writtenProperties(values).some((property) => writesArithmeticOnRead(property, context.checker));
}

const RACE_MESSAGE =
  'A numeric field is read from the database, changed in JavaScript, and written back outside a transaction, so two concurrent requests can both start from the same value and one update is lost. Use an atomic update (`$inc`, `increment`, `UPDATE ... SET col = col - $1 WHERE col >= $1`) or lock the row inside a transaction.';
const REDIS_RACE_MESSAGE =
  'A Redis value is read, changed in JavaScript, and written back, so two concurrent requests can both start from the same value and one update is lost. Use `INCRBY`, `INCRBYFLOAT` or `HINCRBY`, or guard the read with `WATCH` and write inside `MULTI`.';

function checkCheckThenUpdateRace(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = propertyAccessCallee(call);
  if (!callee) return;
  let message: string;
  if (checkSavedAfterNumericEdit(call, callee, context) || checkWriteFromReadValue(call, callee, context))
    message = RACE_MESSAGE;
  else if (isRedisReadModifyWrite(call, context.checker)) message = REDIS_RACE_MESSAGE;
  else return;
  context.report(
    call,
    'check-then-update-race',
    message,
    enclosingRequestHandler(call)
      ? undefined
      : 'Not inside a request handler, so concurrent writers may not exist; confirm before changing.',
  );
}

// ---- payment-missing-idempotency-key ----

function hasIdempotencyKey(optionsArgument: Expression, checker: CheckerAdapter): boolean {
  const options = ts.skipOuterExpressions(optionsArgument);
  // Anything but a literal (a variable) may already carry the key.
  return !ts.isObjectLiteralExpression(options) || isEffectivelySet(options, 'idempotencyKey', checker) !== false;
}

function checkPaymentIdempotency(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = propertyAccessCallee(call);
  if (!callee || callee.name.text !== 'create') return;
  const resource = ts.skipOuterExpressions(callee.expression);
  if (!ts.isPropertyAccessExpression(resource) || !STRIPE_MONEY_RESOURCES.has(resource.name.text)) return;
  if (!declaredInPackage(callee, context.checker, STRIPE_PACKAGES)) return;
  if (call.arguments[1] && hasIdempotencyKey(call.arguments[1], context.checker)) return;
  context.report(
    call,
    'payment-missing-idempotency-key',
    `\`${resource.name.text}.create()\` moves money without an \`idempotencyKey\` option, so a retried request after a timeout can charge, refund or pay out twice. Pass \`{ idempotencyKey }\` derived from a stable order or attempt id.`,
  );
}

// ---- webhook-missing-idempotency-check ----

function isDatabaseCall(callee: PropertyAccessExpression, context: PerformanceRuleContext): boolean {
  return declaredInPackage(callee, context.checker, DATABASE_PACKAGES);
}

function unwrapConflictTarget(expr: Expression): Expression {
  const inner = ts.skipOuterExpressions(expr);
  return ts.isArrayLiteralExpression(inner) && inner.elements.length === 1
    ? ts.skipOuterExpressions(inner.elements[0])
    : inner;
}

function insertRows(arg: Expression | undefined): readonly ObjectLiteralExpression[] | undefined {
  if (!arg) return undefined;
  const expr = ts.skipOuterExpressions(arg);
  if (ts.isObjectLiteralExpression(expr)) return [expr];
  if (!ts.isArrayLiteralExpression(expr) || expr.elements.length === 0) return undefined;
  const rows: ObjectLiteralExpression[] = [];
  for (const el of expr.elements) {
    const inner = ts.skipOuterExpressions(el);
    if (!ts.isObjectLiteralExpression(inner)) return undefined;
    rows.push(inner);
  }
  return rows;
}

// Recognize the narrow Drizzle chain that inserts an event ID and ignores conflicts on that column.
function hasEventConflictTarget(insert: CallExpression, context: PerformanceRuleContext): boolean {
  const table = insert.arguments[0];
  const values = chainedCall(insert, 'values');
  const conflict = values && chainedCall(values, 'onConflictDoNothing');
  const options = conflict?.arguments[0] && ts.skipOuterExpressions(conflict.arguments[0]);
  const rows = insertRows(values?.arguments[0]);
  if (!table || !ts.isIdentifier(table) || !rows || !options || !ts.isObjectLiteralExpression(options)) return false;
  const target = effectiveProperty(options, 'target');
  if (!target || target === 'unknown' || !ts.isPropertyAssignment(target)) return false;
  const column = unwrapConflictTarget(target.initializer);
  if (
    !ts.isPropertyAccessExpression(column) ||
    !ts.isIdentifier(column.expression) ||
    !eventIdFields.has(column.name.text)
  )
    return false;
  const binding = context.checker.getSymbolAtLocation(table);
  if (!binding || binding !== context.checker.getSymbolAtLocation(column.expression)) return false;
  return rows.every((row) => {
    const value = effectiveProperty(row, column.name.text);
    return (
      !!value && value !== 'unknown' && (ts.isPropertyAssignment(value) || ts.isShorthandPropertyAssignment(value))
    );
  });
}

function chainedCall(call: CallExpression, method: string): CallExpression | undefined {
  const member = call.parent;
  if (!ts.isPropertyAccessExpression(member) || member.expression !== call || member.name.text !== method) return;
  return ts.isCallExpression(member.parent) && member.parent.expression === member ? member.parent : undefined;
}

function isInsertWithoutConflictHandling(
  call: CallExpression,
  callee: PropertyAccessExpression,
  context: PerformanceRuleContext,
): boolean {
  if (!isDatabaseCall(callee, context)) return false;
  if (INSERT_METHODS.has(callee.name.text))
    return !(
      callee.name.text === 'insert' &&
      declaredInPackage(callee, context.checker, drizzlePackages) &&
      hasEventConflictTarget(call, context)
    );
  if (!SQL_QUERY_METHODS.has(callee.name.text)) return false;
  const sql = staticSqlText(call.arguments[0]);
  return !!sql && INSERT_SQL_RE.test(sql) && !IDEMPOTENT_INSERT_SQL_RE.test(sql);
}

// `const claimed = await db.insert(t).values(..).onConflictDoNothing({target: t.eventId}).returning(..)`
function claimedEventVariable(statement: Node, context: PerformanceRuleContext): string | undefined {
  if (!ts.isVariableStatement(statement)) return;
  const [declaration] = statement.declarationList.declarations;
  if (statement.declarationList.declarations.length !== 1 || !ts.isIdentifier(declaration.name)) return;
  let chain = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  if (chain && ts.isAwaitExpression(chain)) chain = ts.skipOuterExpressions(chain.expression);
  const steps = ['returning', 'onConflictDoNothing', 'values', 'insert'];
  for (const step of steps) {
    const callee = chain && ts.isCallExpression(chain) ? propertyAccessCallee(chain) : undefined;
    if (!chain || !callee || !ts.isCallExpression(chain) || callee.name.text !== step) return;
    if (step === 'insert') {
      const claimsEvent =
        declaredInPackage(callee, context.checker, drizzlePackages) &&
        isDatabaseCall(callee, context) &&
        hasEventConflictTarget(chain, context);
      return claimsEvent ? declaration.name.text : undefined;
    }
    chain = ts.skipOuterExpressions(callee.expression);
  }
}

// True for `if (!claimed.length) return`, `if (claimed.length === 0) return` and `if (!claimed[0]) return`.
function returnsWhenClaimEmpty(statement: Node, claimed: string): boolean {
  if (!ts.isIfStatement(statement) || statement.elseStatement) return false;
  const exits = (branch: Node): boolean =>
    ts.isReturnStatement(branch) ||
    (ts.isBlock(branch) && branch.statements.length > 0 && exits(branch.statements[branch.statements.length - 1]));
  if (!exits(statement.thenStatement)) return false;
  const condition = ts.skipOuterExpressions(statement.expression);
  const isClaimLength = (node: Expression): boolean => {
    const inner = ts.skipOuterExpressions(node);
    return (
      ts.isPropertyAccessExpression(inner) &&
      inner.name.text === 'length' &&
      ts.isIdentifier(inner.expression) &&
      inner.expression.text === claimed
    );
  };
  if (ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken) {
    const operand = ts.skipOuterExpressions(condition.operand);
    return (
      isClaimLength(operand) ||
      (ts.isElementAccessExpression(operand) &&
        ts.isIdentifier(operand.expression) &&
        operand.expression.text === claimed)
    );
  }
  return (
    ts.isBinaryExpression(condition) &&
    condition.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    isClaimLength(condition.left) &&
    ts.isNumericLiteral(condition.right) &&
    condition.right.text === '0'
  );
}

// A prior lookup cannot enforce uniqueness across concurrent deliveries; an atomic claim that returns early when empty can.
function unguardedInsert(handler: FunctionWithBody, context: PerformanceRuleContext): CallExpression | undefined {
  function visitStatements(statements: readonly Node[]): CallExpression | undefined {
    for (let index = 0; index < statements.length; index++) {
      const found = visit(statements[index]);
      if (found) return found;
      const claimed = claimedEventVariable(statements[index], context);
      if (claimed && statements[index + 1] && returnsWhenClaimEmpty(statements[index + 1], claimed))
        // The empty-result branch itself still runs for duplicate deliveries, so inspect it before stopping.
        return visit(statements[index + 1]);
    }
  }
  function visit(node: Node): CallExpression | undefined {
    if (ts.isFunctionLike(node)) return;
    if (ts.isBlock(node)) return visitStatements(node.statements);
    if (ts.isCallExpression(node)) {
      const callee = propertyAccessCallee(node);
      if (callee && isInsertWithoutConflictHandling(node, callee, context)) return node;
    }
    return ts.forEachChild(node, visit);
  }
  return visit(handler.body);
}

function webhookHandler(call: CallExpression): FunctionWithBody | undefined {
  const handler =
    call.arguments.length > 1 ? ts.skipOuterExpressions(call.arguments[call.arguments.length - 1]) : undefined;
  return isFunctionWithBody(handler) ? handler : undefined;
}

function checkWebhookIdempotency(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = propertyAccessCallee(call);
  if (!callee || callee.name.text !== 'post') return;
  const route = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!route || !ts.isStringLiteralLike(route) || !WEBHOOK_PATH_RE.test(route.text)) return;
  if (!declaredInPackage(callee, context.checker, ROUTER_PACKAGES)) return;
  const handler = webhookHandler(call);
  const insert = handler && unguardedInsert(handler, context);
  if (!insert) return;
  context.report(
    insert,
    'webhook-missing-idempotency-check',
    `Webhook route \`${route.text}\` inserts a row without a visible atomic event-id guard. Concurrent deliveries can both pass a lookup. Enforce a unique event ID and handle duplicate events before applying the effect.`,
    'The check may live in middleware or the insert may be keyed by the event id through a unique index; confirm before changing.',
  );
}

function checkBackendMasteryCall(call: CallExpression, context: PerformanceRuleContext): void {
  checkSequentialHttp(call, context);
  if (isTestSource(call.getSourceFile().fileName)) return;
  checkSelectStar(call, context);
  checkBuilderSelectStar(call, context);
  checkCheckThenUpdateRace(call, context);
  checkPaymentIdempotency(call, context);
  checkWebhookIdempotency(call, context);
}

export { checkBackendMasteryCall as check };
