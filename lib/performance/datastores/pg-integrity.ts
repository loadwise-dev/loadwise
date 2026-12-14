import { ts } from '../../shared/analysis/compiler.js';

import { analyzeFragment } from './pg-fragments.js';
import { checkMysqlSession } from './mysql-session.js';
import { effectsAtOrdinaryRelease } from './pg-session-release.js';
import { newSessionEffects, recordSessionEffects, sessionSqlCandidate } from './pg-session-sql.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, MemberName, Node, PropertyName, StringLiteralLike } from 'typescript';
import type { RuleContext } from '../../shared/types.js';
import { declaringPackageFolder, PG_PACKAGES } from './package-declarations.js';

const poolTypes = ['Pool'];
const queryTypes = ['Pool', 'Client', 'ClientBase', 'PoolClient'];
const mode =
  '(?:isolation level (?:serializable|repeatable read|read (?:un)?committed)|read (?:write|only)|(?:not )?deferrable)';
const modes = `${mode}(?:(?:,| )${mode})*`;
const transactionStart = new RegExp(`^(?:begin(?: work| transaction)?|start transaction)(?: ${modes})?$`, 'i');
const setTransaction = new RegExp(`^set transaction ${modes}$`, 'i');
const transactionEnd = /^(?:end|abort|commit|rollback)(?: work| transaction)?(?: and (?:no )?chain)?$/i;
const savepoint =
  /^(?:savepoint|release(?: savepoint)?|rollback(?: work| transaction)? to(?: savepoint)?) [a-z_][a-z0-9_$]*$/i;

// Even a SELECT can change session state through a function. Only rewrite a
// fixed scalar projection with no table, function, or additional statement.
const independentSelect = /^select\s+(?:[0-9]+|\$[1-9][0-9]*|null|true|false)\s*;?$/i;

export function isSessionIndependentCheckoutQuery(call: CallExpression): boolean {
  const argument = call.arguments[0];
  return !!argument && ts.isStringLiteralLike(argument) && independentSelect.test(argument.text.trim());
}

function normalizeStatement(text: string): string {
  return text
    .replaceAll(/--[^\r\n]*|\/\*[\s\S]*?\*\//g, ' ')
    .trim()
    .replace(/;$/, '')
    .trimEnd()
    .replaceAll(/\s+/g, ' ')
    .replaceAll(/ ?, ?/g, ',');
}

// Only simple boundaries can be wrapped in one checkout. A chained transaction
// remains open, and a savepoint rollback leaves the enclosing transaction active.
export function poolTransactionBoundary(text: string) {
  if (/['"]/.test(text) && /--|\/\*/.test(text)) return 'ambiguous';
  const statement = normalizeStatement(text);
  if (transactionStart.test(statement)) return 'begin';
  if (transactionEnd.test(statement) && !/ and chain$/i.test(statement)) {
    return /^(?:rollback|abort)\b/i.test(statement) ? 'rollback' : 'commit';
  }
  if (setTransaction.test(statement)) return;
  if (
    statement.includes(';') ||
    !/^[a-z]/i.test(statement) ||
    /^(?:begin|start|set transaction|end|abort|commit|rollback|release|savepoint|prepare transaction)\b/i.test(
      statement,
    )
  )
    return 'ambiguous';
}

function transactionControl(text: string) {
  // Restrict recognition to one command. A complete transaction submitted in
  // one query uses one connection, and COMMIT PREPARED can use another session.
  if (!/^\s*(?:begin\b|start\b|set\b|end\b|abort\b|commit\b|rollback\b|release\b|savepoint\b|--|\/\*)/i.test(text))
    return false;
  if (/['"]/.test(text)) return false;
  const statement = normalizeStatement(text);
  return (
    transactionStart.test(statement) ||
    transactionEnd.test(statement) ||
    savepoint.test(statement) ||
    setTransaction.test(statement)
  );
}

// The name a property is written with; a computed name counts only when it is a string or number
// literal.
function propertyNameText(name: PropertyName): string | undefined {
  if (!ts.isComputedPropertyName(name)) return name.text;
  const key = ts.skipOuterExpressions(name.expression);
  return ts.isStringLiteralLike(key) || ts.isNumericLiteral(key) ? key.text : undefined;
}

function textArgument(argument: Expression): Expression | undefined {
  const options = ts.skipOuterExpressions(argument);
  if (!ts.isObjectLiteralExpression(options)) return options;

  let text: Expression | undefined;
  for (const property of options.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    const name = propertyNameText(property.name);
    if (name === undefined) return;
    // pg delegates to config.submit when it is callable. An unknown spread
    // anywhere, or a custom prototype, can supply that separate contract.
    if (name === 'submit' || name === '__proto__') return;
    if (name === 'text')
      text = ts.isPropertyAssignment(property) ? ts.skipOuterExpressions(property.initializer) : property.name;
  }
  return text;
}

function usesDriverQuery(call: CallExpression, receiver: Expression, types: readonly string[], context: RuleContext) {
  if (!context.isPackageType(receiver, PG_PACKAGES, types)) return false;
  const declaration = context.checker.getResolvedSignature(call)?.declaration;
  if (!declaration) return false;
  const declaringType = declaration.parent;
  const declaringName =
    ts.isClassLike(declaringType) || ts.isInterfaceDeclaration(declaringType) ? declaringType.name?.text : undefined;
  if (declaringName === undefined || !queryTypes.includes(declaringName)) return false;
  return declaringPackageFolder(declaration, PG_PACKAGES) !== undefined;
}

// The `query` name node of `client.query(...)` or `client['query'](...)`, or undefined.
function queryMethod(call: CallExpression): MemberName | StringLiteralLike | undefined {
  const access = call.expression;
  const method = ts.isPropertyAccessExpression(access)
    ? access.name
    : ts.isElementAccessExpression(access) && ts.isStringLiteralLike(access.argumentExpression)
      ? access.argumentExpression
      : undefined;
  return method?.text === 'query' && call.arguments.length ? method : undefined;
}

function querySql(call: CallExpression, receiver: Expression, context: RuleContext): string | undefined {
  if (!call.arguments[0]) return;
  const query = textArgument(call.arguments[0]);
  if (!query) return;
  if (ts.isStringLiteralLike(query)) return query.text;
  const concatenation = ts.isBinaryExpression(query) && query.operatorToken.kind === ts.SyntaxKind.PlusToken;
  const assembled = ts.isTemplateExpression(query) || concatenation;
  if (!assembled && !ts.isIdentifier(query)) return;
  if (assembled && !usesDriverQuery(call, receiver, queryTypes, context)) return;
  if (concatenation && !(context.checker.getTypeAtLocation(query).flags & ts.TypeFlags.StringLike)) return;
  const text = analyzeFragment(query, context.checker);
  return typeof text === 'string' ? text : undefined;
}

function reportEffects(
  effects: ReturnType<typeof newSessionEffects>,
  node: Node,
  context: RuleContext,
  source: 'pool' | 'release',
): void {
  const pool = source === 'pool';
  if (effects.advisoryLocks.size > 0) {
    const problem = pool
      ? 'This query can acquire a session advisory lock and return its connection to the pool.'
      : 'This release can return the connection to the pool with a session advisory lock still held.';
    context.report(
      node,
      'pg-advisory-lock-session',
      `${problem} Keep the same checked-out client throughout the protected work and unlock on that client before release. Discard the connection if cleanup fails.`,
    );
  }
  if (effects.subscriptions.size > 0) {
    const problem = pool
      ? 'LISTEN subscribes the connection used by this query, but pool.query() returns that connection to the pool.'
      : 'This release can return a PostgreSQL connection that is still subscribed to notifications.';
    context.report(
      node,
      'pg-listen-session',
      `${problem} Keep one checked-out client for the listener’s lifetime and unsubscribe on that client before release. Discard the connection if cleanup fails.`,
    );
  }
}

function checkSessionRelease(call: CallExpression, receiver: Expression, context: RuleContext): void {
  if (!ts.isIdentifier(receiver) || !usesDriverQuery(call, receiver, queryTypes, context)) return;
  const effects = effectsAtOrdinaryRelease(call, receiver, {
    context,
    isCheckout: (checkout, pool) => usesDriverQuery(checkout, pool, poolTypes, context),
    isClientQuery: (query, client) => usesDriverQuery(query, client, queryTypes, context),
    queryText: (query) => querySql(query, receiver, context),
  });
  if (effects) reportEffects(effects, call.expression, context, 'release');
}

function checkPgIntegrity(call: CallExpression, context: RuleContext) {
  checkMysqlSession(call, context);
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) return;
  if (staticMemberName(access) === 'release') checkSessionRelease(call, access.expression, context);
  const method = queryMethod(call);
  if (!method) return;
  const text = querySql(call, access.expression, context);
  if (text === undefined) return;

  if (transactionControl(text) && usesDriverQuery(call, access.expression, poolTypes, context)) {
    context.report(
      method,
      'pg-transaction-on-pool',
      'Each pool.query() can run on a different connection, so BEGIN and COMMIT do not share one transaction. Use `const client = await pool.connect()`, run every statement on `client`, and call `client.release()` in finally.',
    );
  }
  if (sessionSqlCandidate.test(text) && usesDriverQuery(call, access.expression, poolTypes, context)) {
    const effects = newSessionEffects();
    if (recordSessionEffects(text, effects)) reportEffects(effects, method, context, 'pool');
  }
}

export { checkPgIntegrity, queryMethod, textArgument, usesDriverQuery, queryTypes };
