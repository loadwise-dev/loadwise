// Backend mastery rules, each decided from the receiver's package rather than from names:
// - sql-select-star-in-query
// - sequential-http-in-loop
// - check-then-update-race
// - payment-missing-idempotency-key
// - webhook-missing-idempotency-check
import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import { isTestSource } from '../analysis/review-context.js';
import { enclosingRequestHandler } from './request-handlers.js';
import { checkSequentialHttp } from './sequential-http.js';
import { checkWebhookRules, checkFileRouteWebhooks } from './webhook-idempotency.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { calleeName } from '../analysis/call-syntax.js';
import { SQL_QUERY_METHODS, SQL_QUERY_PACKAGES, staticSqlText } from './sql-call-shapes.js';
import { checkBuilderSelectStar, topLevelSelectStar } from './sql-select-star.js';
import { checkPaymentIdempotency } from './payment-idempotency.js';
import { checkRawHttpPaymentIdempotency } from './payment-raw-http.js';
import {
  computedValue,
  flushedLibrary,
  hasTransactionOption,
  hasVersionColumn,
  isAnyType,
  isEntityWrite,
  propertyAccessCallee,
  writtenValueIndex,
  readLibrary,
  sameManager,
  savedEntityArguments,
  writtenProperties,
  writtenValue,
  type ReadModifyWriteLibrary,
} from './read-modify-write-libraries.js';
import { isRedisReadModifyWrite } from './read-modify-write-redis.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
  PropertyAssignment,
  VariableDeclaration,
  ShorthandPropertyAssignment,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const SINGLE_ROW_RE = /\bwhere\b[\s\S]*\bid\s*=|\blimit\s+1\b/i;

const TRANSACTION_CALLBACK_METHODS = new Set(['transaction', 'transactional', 'withTransaction']);
const QUERY_CHAIN_PROXIES = new Set(['session', 'lean', 'select', 'exec', 'populate']);
const compoundArithmetic = syntaxKindSet(() => [ts.SyntaxKind.PlusEqualsToken, ts.SyntaxKind.MinusEqualsToken]);
const arithmetic = syntaxKindSet(() => [ts.SyntaxKind.PlusToken, ts.SyntaxKind.MinusToken]);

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

// `const account = await Account.findById(id)`, `const row = await knex('accounts').first()` and
// the like: one record read outside an evidenced transaction or lock, from an entity without an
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

function transactionCallback(node: Node): Node | undefined {
  const callback = ts.findAncestor(node, ts.isFunctionLike);
  if (!callback) return;
  let argument: Node = callback;
  while (argument.parent && ts.skipOuterExpressions(argument.parent) === callback) argument = argument.parent;
  const call = argument.parent;
  if (ts.isCallExpression(call) && call.arguments.some((item) => item === argument) && isTransactionCallbackCall(call))
    return callback;
}

function sharesTransactionCallback(record: Identifier, write: CallExpression, checker: CheckerAdapter): boolean {
  const callback = transactionCallback(write);
  const read = declarationOfIdentifier(record, checker)?.declaration.initializer;
  return !!callback && !!read && transactionCallback(read) === callback;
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
  const value = computedValue(expression, checker);
  if (!ts.isBinaryExpression(value) || !arithmetic.has(value.operatorToken.kind)) return false;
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
  if (compoundArithmetic.has(node.operatorToken.kind)) return field;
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
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (callee.name.text === 'save' && ts.isIdentifier(receiver) && isUnlockedModelRead(receiver, checker))
    return sameSymbol(receiver, checker);
  if (isEntityWrite(callee, checker)) {
    const records = savedEntityArguments(call).filter(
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
  if (!records) return false;
  return modifiesNumericFieldBefore(
    call,
    (record) => records(record) && !sharesTransactionCallback(record, call, context.checker),
    context.checker,
  );
}

// `{ balance: row.balance - amount }` writes back arithmetic on the same numeric field it read; a
// value derived into another column (`{ previousBalance: row.balance - amount }`) loses nothing. An
// untyped row (plain Knex) counts when the other operand is a number.
function writesArithmeticOnRead(
  property: PropertyAssignment | ShorthandPropertyAssignment,
  write: CallExpression,
  checker: CheckerAdapter,
): boolean {
  const value = writtenValue(property, checker);
  if (!ts.isBinaryExpression(value) || !arithmetic.has(value.operatorToken.kind)) return false;
  return [
    [value.left, value.right],
    [value.right, value.left],
  ].some(([read, other]) => {
    const field = fieldOfReadModel(read, checker);
    const name = property.name;
    const sameColumn = !!field && (ts.isIdentifier(name) || ts.isStringLiteral(name)) && name.text === field.name.text;
    if (!field || !sameColumn) return false;
    const record = receiverOf(field);
    if (record && sharesTransactionCallback(record, write, checker)) return false;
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
  if (!values) return false;
  return writtenProperties(values).some((property) => writesArithmeticOnRead(property, call, context.checker));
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

function checkBackendMasteryCall(call: CallExpression, context: PerformanceRuleContext): void {
  checkSequentialHttp(call, context);
  if (isTestSource(call.getSourceFile().fileName)) return;
  checkSelectStar(call, context);
  checkBuilderSelectStar(call, context);
  checkCheckThenUpdateRace(call, context);
  checkPaymentIdempotency(call, context);
  checkRawHttpPaymentIdempotency(call, context);
  checkWebhookRules(call, context);
}

export { checkBackendMasteryCall as check, checkFileRouteWebhooks };
