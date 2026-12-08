// `mysql-session-on-pool`: session-scoped MySQL statements sent through a mysql2 or mysql pool. Each `pool.query()`
// borrows any idle connection and returns it at once, so a transaction, a named lock or a table lock started that way
// lives on a connection the next caller gets, and the statement that should end it may run somewhere else.
import { ts } from '../engine/compiler.js';
import { effectiveProperty, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression } from 'typescript';
import type { RuleContext } from '../../shared/types.js';

const mysqlPackages = ['mysql2', 'mysql', '@types/mysql'];
const poolTypes = ['Pool'];
const queryMethods: ReadonlySet<string> = new Set(['query', 'execute']);

const transactionControl =
  /^(?:begin(?: work)?|start transaction(?: (?:with consistent snapshot|read only|read write)(?:,\s*(?:with consistent snapshot|read only|read write))*)?|commit(?: work)?|rollback(?: work)?)$/i;
const autocommit =
  /^set (?:(?:session|local) |@@(?:(?:session|local)\.)?)?autocommit\s*:?=\s*(?:[01]|off|on|false|true)$/i;
const tableLock = /^lock tables? /i;
const namedLock = /\bget_lock\s*\(/i;

// The statement a query sends, when it is a fixed string: `pool.query('BEGIN')` or `pool.query({ sql: 'BEGIN' })`.
function statementText(argument: Expression | undefined): string | undefined {
  const value = argument && ts.skipOuterExpressions(argument);
  if (!value) return;
  if (ts.isStringLiteralLike(value)) return value.text;
  if (!ts.isObjectLiteralExpression(value)) return;
  const property = effectiveProperty(value, 'sql', { guardSpreadGetters: true });
  if (!property || property === 'unknown' || !ts.isPropertyAssignment(property)) return;
  const sql = ts.skipOuterExpressions(property.initializer);
  return ts.isStringLiteralLike(sql) ? sql.text : undefined;
}

// One statement with comments and a trailing semicolon removed; a batch keeps its own connection, so it is skipped.
function singleStatement(text: string): string | undefined {
  const statement = text
    .replaceAll(/--[^\r\n]*|#[^\r\n]*|\/\*[\s\S]*?\*\//g, ' ')
    .trim()
    .replace(/;$/, '')
    .trim()
    .replaceAll(/\s+/g, ' ');
  return statement.includes(';') ? undefined : statement;
}

function sessionProblem(statement: string): string | undefined {
  if (transactionControl.test(statement) || autocommit.test(statement))
    return 'Each pool query can run on a different connection, so this statement does not share a transaction with the queries around it.';
  if (tableLock.test(statement))
    return 'LOCK TABLES holds its locks on the connection this query borrowed, and the pool hands that connection to the next caller with the tables still locked.';
  if (/^select /i.test(statement) && namedLock.test(statement))
    return 'GET_LOCK takes a lock owned by the connection this query borrowed, so the pool hands the lock to the next caller and RELEASE_LOCK can run on another connection.';
}

function checkMysqlSession(call: CallExpression, context: RuleContext): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) return;
  const method = staticMemberName(access);
  if (method === undefined || !queryMethods.has(method)) return;
  const text = statementText(call.arguments[0]);
  const statement = text === undefined ? undefined : singleStatement(text);
  const problem = statement === undefined ? undefined : sessionProblem(statement);
  if (!problem || !context.isPackageType(access.expression, mysqlPackages, poolTypes)) return;
  context.report(
    ts.isPropertyAccessExpression(access) ? access.name : access.argumentExpression,
    'mysql-session-on-pool',
    `${problem} Check out one connection with \`pool.getConnection()\`, run every statement on it, and release it in finally.`,
  );
}

export { checkMysqlSession };
