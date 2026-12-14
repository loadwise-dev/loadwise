// SQL text analysis for sql-select-star-in-query: finds a top-level `SELECT *` outside comments and literals.
// The rule's query-builder forms live in sql-select-star-builders.ts and are re-exported here.
export { checkBuilderSelectStar } from './sql-select-star-builders.js';
const DOLLAR_QUOTE_TAG_RE = /^\$(?:[A-Za-z_]\w*)?\$/;
const IDENTIFIER_RE = /^[A-Za-z_\u0080-\uffff][\w$\u0080-\uffff]*/;

// Index just past the quoted run that starts at `start` and ends at an unescaped `quote`.
function endOfQuoted(sql: string, start: number, quote: string, backslashEscapes = false): number {
  let index = start + 1;
  while (index < sql.length) {
    if (backslashEscapes && sql[index] === '\\') {
      index += 2;
      continue;
    }
    if (sql[index] === quote) {
      if (sql[index + 1] !== quote) return index + 1;
      index++;
    }
    index++;
  }
  return sql.length;
}

// PostgreSQL E'...' strings (not preceded by an identifier character) honour backslash escapes.
function isEscapeStringPrefix(sql: string, quoteIndex: number): boolean {
  return /[eE]/.test(sql[quoteIndex - 1] ?? '') && !/[\w$\u0080-￿]/.test(sql[quoteIndex - 2] ?? '');
}

function endOfBlockComment(sql: string, start: number): number {
  let depth = 0;
  let index = start;
  while (index < sql.length) {
    if (sql.startsWith('/*', index)) {
      depth++;
      index += 2;
    } else if (sql.startsWith('*/', index)) {
      depth--;
      index += 2;
      if (depth === 0) return index;
    } else index++;
  }
  return sql.length;
}

// MySQL treats adjacent minus operators as SQL unless the second dash precedes whitespace or a control character.
function startsLineComment(text: string, mysql: boolean): boolean {
  if (mysql && text.startsWith('#')) return true;
  if (!text.startsWith('--')) return false;
  if (!mysql || text.length === 2) return true;
  const next = text.charCodeAt(2);
  return next <= 0x20 || next === 0x7f;
}

// Comments become a space; string literals, dollar-quoted bodies and quoted identifiers become empty
// quotes so their commas, stars and keywords are never read as SQL.
const SAFE_SQL_IDENT_RE = /^[\w$]+$/;
const SQL_CLAUSE_KEYWORD_RE =
  /^(?:select|with|from|where|limit|fetch|first|next|count|sum|avg|min|max|group|by|having|order|distinct|on|or|and|in|as|not|materialized|recursive)$/i;

export function stripSqlCommentsAndLiterals(
  sql: string,
  mysql = false,
  preserveIdentifiers = false,
  backtickIdentifiers = mysql,
): string {
  let output = '';
  let index = 0;
  while (index < sql.length) {
    const rest = sql.slice(index);
    if (rest.startsWith('/*')) {
      index = endOfBlockComment(sql, index);
      output += ' ';
    } else if (startsLineComment(rest, mysql)) {
      const lineEnd = rest.search(/[\r\n]/);
      index = lineEnd === -1 ? sql.length : index + lineEnd;
      output += ' ';
    } else if (backtickIdentifiers && rest[0] === '`') {
      const end = endOfQuoted(sql, index, rest[0]);
      const inner = sql.slice(index + 1, end - 1);
      output +=
        preserveIdentifiers && SAFE_SQL_IDENT_RE.test(inner) && !SQL_CLAUSE_KEYWORD_RE.test(inner)
          ? `"${inner}"`
          : '""';
      index = end;
    } else if (rest[0] === "'" || rest[0] === '"') {
      const end = endOfQuoted(sql, index, rest[0], mysql || (rest[0] === "'" && isEscapeStringPrefix(sql, index)));
      const inner = sql.slice(index + 1, end - 1);
      const keepIdent =
        preserveIdentifiers &&
        !mysql &&
        rest[0] === '"' &&
        SAFE_SQL_IDENT_RE.test(inner) &&
        !SQL_CLAUSE_KEYWORD_RE.test(inner);
      output += keepIdent ? `"${inner}"` : rest[0] + rest[0];
      index = end;
    } else {
      const ident = IDENTIFIER_RE.exec(rest)?.[0];
      if (ident) {
        output += ident;
        index += ident.length;
        continue;
      }
      const dollarTag = DOLLAR_QUOTE_TAG_RE.exec(rest)?.[0];
      if (dollarTag) {
        const closeIndex = sql.indexOf(dollarTag, index + dollarTag.length);
        index = closeIndex === -1 ? sql.length : closeIndex + dollarTag.length;
        output += "''";
      } else {
        output += rest[0];
        index++;
      }
    }
  }
  return output;
}

function skipBalancedParens(sql: string, openIndex: number): number {
  let depth = 0;
  for (let index = openIndex; index < sql.length; index++) {
    if (sql[index] === '(') depth++;
    else if (sql[index] === ')') {
      depth--;
      if (depth === 0) return index + 1;
    }
  }
  return sql.length;
}

// Index just past the CTE list of a leading WITH clause, or undefined when a CTE has no body.
function endOfWithClause(sql: string): number | undefined {
  let cursor = /^with\s+recursive\b/i.test(sql) ? sql.search(/\brecursive\b/i) + 'recursive'.length : 'with'.length;
  for (;;) {
    const asMatch = /\bas(?:\s+(?:not\s+)?materialized)?\s*\(/i.exec(sql.slice(cursor));
    if (!asMatch) return undefined;
    cursor = skipBalancedParens(sql, cursor + asMatch.index + asMatch[0].length - 1);
    while (cursor < sql.length && /\s/.test(sql[cursor])) cursor++;
    if (sql[cursor] !== ',') return cursor;
    cursor++;
  }
}

function indexOfTopLevelFrom(sql: string, start: number): number {
  let depth = 0;
  for (let index = start; index < sql.length; index++) {
    const ch = sql[index];
    if (ch === '(') depth++;
    else if (ch === ')') depth = Math.max(0, depth - 1);
    else if (depth === 0 && /^from\b/i.test(sql.slice(index)) && /\s/.test(sql[index - 1] ?? ' ')) return index;
  }
  return -1;
}

function splitTopLevelCommas(text: string): string[] {
  const items: string[] = [''];
  let depth = 0;
  for (const ch of text) {
    if (ch === '(') depth++;
    else if (ch === ')') depth = Math.max(0, depth - 1);
    if (ch === ',' && depth === 0) items.push('');
    else items[items.length - 1] += ch;
  }
  return items;
}

// A direct INSERT with a column list and one VALUES tuple. The list is intentionally literal.
export function topLevelInsertValues(rawSql: string): { columns: string[]; values: string[] } | undefined {
  const prefix = /^\s*insert\s+into\s+[\w$".]+\s*\(([\w$",\s]+)\)\s+values\s*(?=\()/i.exec(rawSql);
  if (!prefix) return;
  const rest = stripSqlCommentsAndLiterals(rawSql.slice(prefix[0].length));
  const close = skipBalancedParens(rest, 0);
  if (rest[close - 1] !== ')' || rest.slice(close).trimStart().startsWith(',')) return;
  const columns = prefix[1].split(',').map((column) => column.trim().replaceAll(/^"|"$/g, '').toLowerCase());
  const values = splitTopLevelCommas(rest.slice(1, close - 1)).map((value) => value.trim());
  return columns.length === values.length ? { columns, values } : undefined;
}

function selectProjectionStart(sql: string): number | undefined {
  const distinctOn = /^select\s+distinct\s+on\s*\(/i.exec(sql);
  if (distinctOn) return skipBalancedParens(sql, distinctOn[0].length - 1);
  const select = /^select\s+(?:(?:distinct|all)\s+)?/i.exec(sql);
  if (!select) return;
  const top = /^top\s*(?:\d+|\(\s*(?:\d+|@\w+)\s*\))\s+(?:percent\s+)?(?:with\s+ties\s+)?/i.exec(
    sql.slice(select[0].length),
  );
  return select[0].length + (top?.[0].length ?? 0);
}

export function topLevelSelectStar(rawSql: string): { isSelectStar: boolean; fromClause: string } | undefined {
  const sql = stripSqlCommentsAndLiterals(rawSql, false, false, true).trimStart();
  const cursor = /^with\b/i.test(sql) ? endOfWithClause(sql) : 0;
  if (cursor === undefined) return undefined;
  const rest = sql.slice(cursor).trimStart();
  const projectionStart = selectProjectionStart(rest);
  if (projectionStart === undefined) return;
  const fromIndex = indexOfTopLevelFrom(rest, projectionStart);
  if (fromIndex === -1) return undefined;
  const fromClause = rest.slice(fromIndex + 4).trimStart();
  if (/^(?:\(|information_schema\b|pg_)/i.test(fromClause)) return undefined;
  const projectionItems = splitTopLevelCommas(rest.slice(projectionStart, fromIndex));
  const hasStar = projectionItems.some((item) => /^(?:(?:[\w$]+|""|\[[^\]]+\])\s*\.\s*)?\*$/.test(item.trim()));
  return hasStar ? { isSelectStar: true, fromClause } : undefined;
}
