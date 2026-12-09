// SQL text analysis for sql-select-star-in-query: finds a top-level `SELECT *` outside comments and literals.
// The rule's query-builder forms live in sql-select-star-builders.ts and are re-exported here.
export { checkBuilderSelectStar } from './sql-select-star-builders.js';
const DOLLAR_QUOTE_TAG_RE = /^\$(?:[A-Za-z_]\w*)?\$/;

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

// Comments become a space; string literals, dollar-quoted bodies and quoted identifiers become empty
// quotes so their commas, stars and keywords are never read as SQL.
function stripSqlCommentsAndLiterals(sql: string): string {
  let output = '';
  let index = 0;
  while (index < sql.length) {
    const rest = sql.slice(index);
    const dollarTag = DOLLAR_QUOTE_TAG_RE.exec(rest)?.[0];
    if (rest.startsWith('/*')) {
      index = endOfBlockComment(sql, index);
      output += ' ';
    } else if (rest.startsWith('--')) {
      const lineEnd = rest.search(/[\r\n]/);
      index = lineEnd === -1 ? sql.length : index + lineEnd;
      output += ' ';
    } else if (rest[0] === "'" || rest[0] === '"') {
      index = endOfQuoted(sql, index, rest[0], rest[0] === "'" && isEscapeStringPrefix(sql, index));
      output += rest[0] + rest[0];
    } else if (dollarTag) {
      const closeIndex = sql.indexOf(dollarTag, index + dollarTag.length);
      index = closeIndex === -1 ? sql.length : closeIndex + dollarTag.length;
      output += "''";
    } else {
      output += rest[0];
      index++;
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
    const asMatch = /\bas\s*\(/i.exec(sql.slice(cursor));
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

export function topLevelSelectStar(rawSql: string): { isSelectStar: boolean; fromClause: string } | undefined {
  const sql = stripSqlCommentsAndLiterals(rawSql).trimStart();
  const cursor = /^with\b/i.test(sql) ? endOfWithClause(sql) : 0;
  if (cursor === undefined) return undefined;
  const rest = sql.slice(cursor).trimStart();
  const selectMatch = /^select\s+(?:(?:distinct|all)\s+)?/i.exec(rest);
  if (!selectMatch) return undefined;
  const fromIndex = indexOfTopLevelFrom(rest, selectMatch[0].length);
  if (fromIndex === -1) return undefined;
  const fromClause = rest.slice(fromIndex + 4).trimStart();
  if (/^(?:\(|information_schema\b|pg_)/i.test(fromClause)) return undefined;
  const projectionItems = splitTopLevelCommas(rest.slice(selectMatch[0].length, fromIndex));
  const hasStar = projectionItems.some((item) => /^(?:[\w$]+\.)?\*$/.test(item.trim()));
  return hasStar ? { isSelectStar: true, fromClause } : undefined;
}
