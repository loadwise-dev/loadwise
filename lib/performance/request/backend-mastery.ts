// Backend mastery rules, each decided from the receiver's package rather than from names:
// - sql-select-star-in-query
// - sequential-http-in-loop
// - check-then-update-race
// - payment-missing-idempotency-key
// - webhook-missing-idempotency-check
import { ts } from '../engine/compiler.js';
import { isTestSource } from '../analysis/review-context.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { enclosingRequestHandler } from './request-handlers.js';
import { enclosingWebhookHandler, fileRouteWebhooks, reportWebhookInsert } from './webhook-frameworks.js';
import { checkWebhookIdempotency } from './webhook-route-prefixes.js';
import { checkSequentialHttp } from './sequential-http.js';
import { returnsWhenClaimEmpty } from './webhook-claims.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { calleeName } from '../analysis/call-syntax.js';
import { topLevelInsertValues, topLevelSelectStar } from './sql-select-star.js';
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
  ObjectLiteralExpression,
  PropertyAccessExpression,
  PropertyAssignment,
  SourceFile,
  VariableDeclaration,
  ShorthandPropertyAssignment,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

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
const SQL_QUERY_METHODS = new Set(['query', 'execute', 'raw', '$queryRawUnsafe', 'rawQuery']);
const SINGLE_ROW_RE = /\bwhere\b[\s\S]*\bid\s*=|\blimit\s+1\b/i;

const TRANSACTION_CALLBACK_METHODS = new Set(['transaction', 'transactional', 'withTransaction']);
const QUERY_CHAIN_PROXIES = new Set(['session', 'lean', 'select', 'exec', 'populate']);
const compoundArithmetic = () => new Set([ts.SyntaxKind.PlusEqualsToken, ts.SyntaxKind.MinusEqualsToken]);
const arithmetic = () => new Set([ts.SyntaxKind.PlusToken, ts.SyntaxKind.MinusToken]);

const DATABASE_PACKAGES = [
  ...SQL_QUERY_PACKAGES,
  'mongoose',
  'sequelize',
  'typeorm',
  'drizzle-orm',
  'mongodb',
  '@adonisjs/lucid',
];
// Lucid's `firstOrCreate` and `updateOrCreate` look the row up before inserting it, so concurrent
// deliveries can both pass the lookup.
const INSERT_METHODS = new Set([
  'create',
  'createMany',
  'insert',
  'insertOne',
  'insertMany',
  'bulkCreate',
  'firstOrCreate',
  'updateOrCreate',
]);
const INSERT_SQL_RE = /^\s*insert\b/i;
const IDEMPOTENT_INSERT_SQL_RE = /\bon\s+conflict\s*\(\s*"?(event_?id)"?\s*\)\s+do\s+nothing\b/i;
const eventIdFields = new Set(['eventId', 'event_id']);
const generatedSqlId = /^(?:pg_catalog\.)?(?:gen_random_uuid|uuid_generate_v4|uuidv4)\s*\(\s*\)$/i;
const drizzlePackages = ['drizzle-orm'];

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
  if (!ts.isBinaryExpression(value) || !arithmetic().has(value.operatorToken.kind)) return false;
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
function hasEventConflictTarget(
  insert: CallExpression,
  context: PerformanceRuleContext,
  requestSymbol?: SymbolAdapter,
): boolean {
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
    if (!value || value === 'unknown' || (!ts.isPropertyAssignment(value) && !ts.isShorthandPropertyAssignment(value)))
      return false;
    if (!requestSymbol) return true;
    const written = ts.isPropertyAssignment(value) ? value.initializer : value.name;
    return isStableRequestEventId(written, requestSymbol, context.checker);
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
  if (!sql || !INSERT_SQL_RE.test(sql)) return false;
  const conflictMatch = IDEMPOTENT_INSERT_SQL_RE.exec(sql);
  if (!conflictMatch) return true;
  if (callee.name.text !== 'rawQuery') return false;
  const conflictTarget = conflictMatch[1].toLowerCase();
  const insert = topLevelInsertValues(sql);
  const eventId = insert?.columns.indexOf(conflictTarget) ?? -1;
  return eventId >= 0 && generatedSqlId.test(insert?.values[eventId] ?? '');
}

function constVariableInitializer(symbol: SymbolAdapter): Expression | undefined {
  let declaration: Node | undefined = symbol.valueDeclaration ?? symbol.declarations?.[0];
  while (
    declaration &&
    (ts.isBindingElement(declaration) ||
      ts.isObjectBindingPattern(declaration) ||
      ts.isArrayBindingPattern(declaration))
  ) {
    declaration = declaration.parent;
  }
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !declaration.initializer ||
    !(declaration.parent.flags & ts.NodeFlags.Const)
  )
    return;
  return ts.skipOuterExpressions(declaration.initializer);
}

function identifierReferencesSymbol(
  identifier: Identifier,
  target: SymbolAdapter,
  checker: CheckerAdapter,
  visited: Set<SymbolAdapter>,
): boolean {
  const symbol =
    ts.isShorthandPropertyAssignment(identifier.parent) && identifier.parent.name === identifier
      ? checker.getShorthandAssignmentValueSymbol(identifier.parent)
      : checker.getSymbolAtLocation(identifier);
  if (symbol === target) return true;
  if (!symbol || visited.has(symbol)) return false;
  const initializer = constVariableInitializer(symbol);
  if (!initializer) return false;
  visited.add(symbol);
  return valueReferencesSymbol(initializer, target, checker, visited);
}

function valueReferencesSymbol(
  node: Node,
  target: SymbolAdapter,
  checker: CheckerAdapter,
  visited = new Set<SymbolAdapter>(),
): boolean {
  let found = false;
  const visit = (current: Node): void => {
    if (found || ts.isFunctionLike(current)) return;
    if (ts.isIdentifier(current) && identifierReferencesSymbol(current, target, checker, visited)) {
      found = true;
      return;
    }
    ts.forEachChild(current, visit);
  };
  visit(node);
  return found;
}

const STABLE_EVENT_ID_NAME_RE =
  /^(?:id|(?:event|webhook|delivery|message|svix)[_-]?id|x-(?:github-delivery|webhook-id|event-id))$/i;

function bindingPropertyName(declaration: Node): string | undefined {
  if (!ts.isBindingElement(declaration)) return undefined;
  if (declaration.propertyName) {
    if (ts.isIdentifier(declaration.propertyName) || ts.isStringLiteral(declaration.propertyName))
      return declaration.propertyName.text;
    return undefined;
  }
  return ts.isIdentifier(declaration.name) ? declaration.name.text : undefined;
}

function isStableRequestEventId(
  node: Expression,
  requestSymbol: SymbolAdapter,
  checker: CheckerAdapter,
  visited = new Set<SymbolAdapter>(),
): boolean {
  const expr = ts.skipOuterExpressions(node);
  if (
    ts.isBinaryExpression(expr) &&
    (expr.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      expr.operatorToken.kind === ts.SyntaxKind.BarBarToken)
  ) {
    return (
      isStableRequestEventId(expr.left, requestSymbol, checker, visited) &&
      isStableRequestEventId(expr.right, requestSymbol, checker, visited)
    );
  }
  if (ts.isPropertyAccessExpression(expr)) {
    return (
      STABLE_EVENT_ID_NAME_RE.test(expr.name.text) &&
      valueReferencesSymbol(expr.expression, requestSymbol, checker, visited)
    );
  }
  if (ts.isElementAccessExpression(expr)) {
    const arg = ts.skipOuterExpressions(expr.argumentExpression);
    return (
      ts.isStringLiteral(arg) &&
      STABLE_EVENT_ID_NAME_RE.test(arg.text) &&
      valueReferencesSymbol(expr.expression, requestSymbol, checker, visited)
    );
  }
  if (!ts.isIdentifier(expr)) return false;
  const symbol =
    ts.isShorthandPropertyAssignment(expr.parent) && expr.parent.name === expr
      ? checker.getShorthandAssignmentValueSymbol(expr.parent)
      : checker.getSymbolAtLocation(expr);
  if (!symbol || symbol === requestSymbol || visited.has(symbol)) return false;
  visited.add(symbol);
  const declaration = symbol.valueDeclaration ?? symbol.declarations?.[0];
  const boundName = declaration ? bindingPropertyName(declaration) : undefined;
  if (boundName !== undefined) {
    const initializer = constVariableInitializer(symbol);
    return (
      STABLE_EVENT_ID_NAME_RE.test(boundName) &&
      initializer !== undefined &&
      valueReferencesSymbol(initializer, requestSymbol, checker, visited)
    );
  }
  const initializer = constVariableInitializer(symbol);
  return initializer !== undefined && isStableRequestEventId(initializer, requestSymbol, checker, visited);
}

function referencesSymbolAnywhere(node: Node, target: SymbolAdapter, checker: CheckerAdapter): boolean {
  let found = false;
  const visit = (current: Node): void => {
    if (found) return;
    if (ts.isIdentifier(current) && checker.getSymbolAtLocation(current) === target) {
      found = true;
      return;
    }
    ts.forEachChild(current, visit);
  };
  visit(node);
  return found;
}

// `const claimed = await db.insert(t).values(..).onConflictDoNothing({target: t.eventId}).returning(..)`
function claimedEventVariable(
  statement: Node,
  context: PerformanceRuleContext,
  requestSymbol?: SymbolAdapter,
): string | undefined {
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
        hasEventConflictTarget(chain, context, requestSymbol);
      return claimsEvent ? declaration.name.text : undefined;
    }
    chain = ts.skipOuterExpressions(callee.expression);
  }
}

// A prior lookup cannot enforce uniqueness across concurrent deliveries; an atomic claim that returns early when empty can.
function unguardedInsert(handler: FunctionWithBody, context: PerformanceRuleContext): CallExpression | undefined {
  const firstParam = handler.parameters[0];
  const requestSymbol =
    firstParam && ts.isIdentifier(firstParam.name) ? context.checker.getSymbolAtLocation(firstParam.name) : undefined;
  function visitStatements(statements: readonly Node[]): CallExpression | undefined {
    for (let index = 0; index < statements.length; index++) {
      const found = visit(statements[index]);
      if (found) return found;
      const claimed = claimedEventVariable(statements[index], context, requestSymbol);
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

function hasIdempotencyClaim(handler: FunctionWithBody, context: PerformanceRuleContext): boolean {
  if (!ts.isBlock(handler.body)) return false;
  const firstParam = handler.parameters[0];
  const requestSymbol =
    firstParam && ts.isIdentifier(firstParam.name) ? context.checker.getSymbolAtLocation(firstParam.name) : undefined;
  if (!requestSymbol) return false;
  const thirdParam = handler.parameters[2];
  const nextSymbol =
    thirdParam && ts.isIdentifier(thirdParam.name) ? context.checker.getSymbolAtLocation(thirdParam.name) : undefined;
  const { statements } = handler.body;
  for (let index = 0; index < statements.length; index++) {
    const claimed = claimedEventVariable(statements[index], context, requestSymbol);
    const nextStatement = statements[index + 1];
    if (
      claimed &&
      nextStatement &&
      returnsWhenClaimEmpty(nextStatement, claimed) &&
      !(nextSymbol && referencesSymbolAnywhere(nextStatement, nextSymbol, context.checker))
    )
      return true;
    if (nextSymbol && referencesSymbolAnywhere(statements[index], nextSymbol, context.checker)) return false;
  }
  return false;
}

// Nest controllers take their route from decorators, so the check starts at the insert.
function checkFrameworkWebhookInsert(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = propertyAccessCallee(call);
  if (!callee || !(INSERT_METHODS.has(callee.name.text) || SQL_QUERY_METHODS.has(callee.name.text))) return;
  const webhook = enclosingWebhookHandler(call, context.checker);
  if (webhook && unguardedInsert(webhook.handler, context) === call) reportWebhookInsert(call, webhook.route, context);
}

function checkBackendMasteryCall(call: CallExpression, context: PerformanceRuleContext): void {
  checkSequentialHttp(call, context);
  if (isTestSource(call.getSourceFile().fileName)) return;
  checkSelectStar(call, context);
  checkCheckThenUpdateRace(call, context);
  checkPaymentIdempotency(call, context);
  checkRawHttpPaymentIdempotency(call, context);
  checkWebhookIdempotency(
    call,
    context,
    (handler) => unguardedInsert(handler, context),
    (handler) => hasIdempotencyClaim(handler, context),
  );
  checkFrameworkWebhookInsert(call, context);
}

// File-routed handlers take their route from the file path. A handler exported from another module
// is reported at the export that routes it.
function checkFileRouteWebhooks(source: SourceFile, context: PerformanceRuleContext): void {
  const reported = new Set<Node>();
  for (const webhook of fileRouteWebhooks(source, context.checker)) {
    const insert = unguardedInsert(webhook.handler, context);
    const at = insert && (insert.getSourceFile() === source ? insert : webhook.at);
    if (!at || reported.has(at)) continue;
    reported.add(at);
    reportWebhookInsert(at, webhook.route, context);
  }
}

export { checkBackendMasteryCall as check, checkFileRouteWebhooks };
