// `mysql-session-on-pool`: session-scoped MySQL statements sent through a mysql2 or mysql pool. Each `pool.query()`
// borrows any idle connection and returns it at once, so a transaction, a named lock or a table lock started that way
// lives on a connection the next caller gets, and the statement that should end it may run somewhere else.
import { ts } from '../../shared/analysis/compiler.js';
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
const namedLock = /(?<![\w$.])get_lock\s*\(/gi;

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

const unterminatedQuote = Symbol('unterminated SQL quote');
const statementBatch = Symbol('multiple SQL statements');

function quotedEnd(text: string, start: number, backslashEscapes: boolean): number | undefined {
  const quote = text[start];
  for (let index = start + 1; index < text.length; index++) {
    const character = text[index];
    if (backslashEscapes && character === '\\' && quote !== '\x60') {
      index++;
    } else if (character === quote) {
      if (text[index + 1] !== quote) return index + 1;
      index++;
    }
  }
}

const executableComment = /^\/\*M?!(?:[0-9]{5,6})?/i;

function ordinaryCommentEnd(text: string, start: number): number | undefined {
  if (text.startsWith('/*', start)) {
    if (executableComment.test(text.slice(start))) return;
    const end = text.indexOf('*/', start + 2);
    return end === -1 ? undefined : end + 2;
  }
  const afterDash = text.charCodeAt(start + 2);
  const dashComment = text.startsWith('--', start) && (afterDash <= 32 || afterDash === 127);
  if (text[start] !== '#' && !dashComment) return;
  let end = start + 1;
  while (end < text.length && text[end] !== '\r' && text[end] !== '\n') end++;
  return end;
}

function skipSqlTrivia(text: string, start: number): number {
  let index = start;
  while (index < text.length) {
    if (/\s/.test(text[index])) {
      index++;
      continue;
    }
    const end = ordinaryCommentEnd(text, index);
    if (end === undefined) break;
    index = end;
  }
  return index;
}

function standaloneExecutableStatement(text: string): string | undefined {
  const start = skipSqlTrivia(text, 0);
  const marker = executableComment.exec(text.slice(start));
  if (!marker) return;
  const body = start + marker[0].length;
  const end = text.indexOf('*/', body);
  if (end === -1) return;
  const suffix = skipSqlTrivia(text, end + 2);
  const afterTerminator = text[suffix] === ';' ? skipSqlTrivia(text, suffix + 1) : suffix;
  if (afterTerminator === text.length) return text.slice(body, end);
}

function readQuotedValue(text: string, start: number, backslashEscapes: boolean) {
  let end = quotedEnd(text, start, backslashEscapes);
  if (end === undefined) return;
  if (text[start] === '\x60')
    return { end, keyword: /^get_lock$/i.test(text.slice(start + 1, end - 1)) ? 'get_lock' : '?' };
  let quoted = text.slice(start + 1, end - 1);
  while (end < text.length) {
    const next = skipSqlTrivia(text, end);
    if (text[next] !== "'" && text[next] !== '"') break;
    const closing = quotedEnd(text, next, backslashEscapes);
    if (closing === undefined) return;
    quoted += text.slice(next + 1, closing - 1);
    end = closing;
  }
  // Only escapes that could produce the enum letters matter. Keep every other pair intact.
  if (backslashEscapes)
    quoted = quoted.replaceAll(/\\([\s\S])/g, (pair: string, escaped: string) =>
      /^[oOfFN]$/.test(escaped) ? escaped : pair,
    );
  // MySQL accepts the string enum values OFF and ON for this boolean system variable.
  return { end, keyword: /^(?:off|on)$/i.test(quoted) ? quoted : '?' };
}

// Keep only the SQL syntax used by the session matcher. Quoted comments, semicolons and function
// names are data. A complete standalone executable comment can contain the fixed statement.
function singleStatement(
  text: string,
  backslashEscapes: boolean,
): string | typeof unterminatedQuote | typeof statementBatch | undefined {
  text = standaloneExecutableStatement(text) ?? text;
  let code = '';
  for (let index = 0; index < text.length;) {
    const character = text[index];
    if (character === "'" || character === '"' || character === '\x60') {
      const quote = readQuotedValue(text, index, backslashEscapes);
      if (!quote) return unterminatedQuote;
      if (quote.keyword !== '?' && character === "'") code = code.replace(/(?<![\w$])(?:n|_[a-z0-9_]+)$/i, '');
      code += ' ' + quote.keyword + ' ';
      index = quote.end;
      continue;
    }
    const commentEnd = ordinaryCommentEnd(text, index);
    if (commentEnd !== undefined) {
      code += ' ';
      index = commentEnd;
      continue;
    }
    if (text.startsWith('/*', index)) return;
    code += character;
    index++;
  }
  const statement = code.trim().replace(/;$/, '').trim().replaceAll(/\s+/g, ' ');
  return statement.includes(';') ? statementBatch : statement;
}

function hasUnqualifiedNamedLock(statement: string): boolean {
  for (const match of statement.matchAll(namedLock)) {
    if (!statement.slice(0, match.index).trimEnd().endsWith('.')) return true;
  }
  return false;
}

function sessionProblem(statement: string): string | undefined {
  if (transactionControl.test(statement) || autocommit.test(statement))
    return 'Each pool query can run on a different connection, so this statement does not share a transaction with the queries around it.';
  if (tableLock.test(statement))
    return 'LOCK TABLES holds its locks on the connection this query borrowed, and the pool hands that connection to the next caller with the tables still locked.';
  if (/^select /i.test(statement) && hasUnqualifiedNamedLock(statement))
    return 'GET_LOCK takes a lock owned by the connection this query borrowed, so the pool hands the lock to the next caller and RELEASE_LOCK can run on another connection.';
}

function checkMysqlSession(call: CallExpression, context: RuleContext): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) return;
  const method = staticMemberName(access);
  if (method === undefined || !queryMethods.has(method)) return;
  const text = statementText(call.arguments[0]);
  if (text === undefined) return;
  const defaultStatement = singleStatement(text, true);
  // NO_BACKSLASH_ESCAPES may make a statement with an otherwise unterminated quote valid.
  // A known batch or executable comment must not fall back to another interpretation.
  const statement = defaultStatement === unterminatedQuote ? singleStatement(text, false) : defaultStatement;
  const problem = typeof statement === 'string' ? sessionProblem(statement) : undefined;
  if (!problem || !context.isPackageType(access.expression, mysqlPackages, poolTypes)) return;
  // The driver type does not establish session SQL mode. Keep uncertain batches quiet.
  if (text.includes('\\') && singleStatement(text, false) === statementBatch) return;
  context.report(
    ts.isPropertyAccessExpression(access) ? access.name : access.argumentExpression,
    'mysql-session-on-pool',
    `${problem} Check out one connection with \`pool.getConnection()\`, run every statement on it, and release it in finally.`,
  );
}

export { checkMysqlSession };
