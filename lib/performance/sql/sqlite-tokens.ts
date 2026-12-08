// Groups are trivia, quoted identifiers, strings, bare words and single punctuation.
export const sqliteTokens =
  /(--[^\r\n]*|\/\*[\s\S]*?\*\/|\s+)|("(?:[^"]|"")*"|`(?:[^`]|``)*`|\[[^\]]*\])|('(?:[^']|'')*')|([\p{L}\p{N}_$]+)|([\s\S])/gu;

const sqliteResultCommand = /^(?:SELECT|INSERT|UPDATE|DELETE|REPLACE|VALUES|PRAGMA|EXPLAIN)$/;
const compoundSelect = new Set(['UNION', 'INTERSECT', 'EXCEPT']);
const outerFilterEnd = new Set(['GROUP', 'HAVING', 'WINDOW', 'ORDER', 'LIMIT']);
const sqliteId = /^(?:[\w$]+ \. )?ID$/u;
const decimalLiteral = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:E[+-]?\d+)?$/u;
const hexLiteral = /^[+-]?0X[0-9A-F]{1,16}$/u;
const nonnegativeHex = /^\+?0X(?:[0-9A-F]{1,15}|[0-7][0-9A-F]{15})$/u;
const parameterOrLiteral = /^(?:literal|NULL|\?\d*|[:@$]\w+)$/u;

type SqliteGroup = Array<string | SqliteGroup>;

function* sqliteExpressionTokens(sql: string): Iterable<string> {
  let caseDepth = 0;
  for (const [text, trivia, quoted, literal, word] of sql.matchAll(sqliteTokens)) {
    if (trivia) continue;
    const token = quoted ? 'quoted-identifier' : literal ? 'literal' : (word?.toUpperCase() ?? text);
    if (token === 'CASE') {
      if (caseDepth++ === 0) yield 'case-expression';
    } else if (caseDepth === 0) {
      yield token;
    } else if (token === 'END') {
      caseDepth--;
    }
  }
}

function sqliteGroups(sql: string): SqliteGroup | undefined {
  const root: SqliteGroup = [];
  const parents = [root];
  for (const token of sqliteExpressionTokens(sql)) {
    const group = parents[parents.length - 1];
    if (token === '(') {
      const child: SqliteGroup = [];
      group.push(child);
      parents.push(child);
    } else if (token === ')') {
      if (parents.length === 1) return;
      parents.pop();
    } else {
      group.push(token);
    }
  }
  return parents.length === 1 ? root : undefined;
}

function* sqliteConjuncts(group: SqliteGroup): Iterable<SqliteGroup> {
  let start = 0;
  let between = false;
  for (const [index, token] of group.entries()) {
    if (token === 'BETWEEN') between = true;
    if (token !== 'AND') continue;
    if (!between) {
      yield group.slice(start, index);
      start = index + 1;
    }
    between = false;
  }
  yield group.slice(start);
}

function sqliteLiteralText(terms: SqliteGroup): string {
  while (terms.length === 1 && Array.isArray(terms[0])) terms = terms[0];
  return terms.some(Array.isArray) ? '' : terms.join('');
}

function fixesSqliteId(predicate: SqliteGroup): boolean {
  const equals = predicate.indexOf('=');
  if (equals < 1 || !sqliteId.test(predicate.slice(0, equals).join(' '))) return false;
  const operand = sqliteLiteralText(predicate.slice(equals + (predicate[equals + 1] === '=' ? 2 : 1)));
  return parameterOrLiteral.test(operand) || decimalLiteral.test(operand) || hexLiteral.test(operand);
}

function requiresSqliteId(filter: SqliteGroup): boolean {
  const pending = [filter];
  for (const group of pending) {
    // A nested query has its own filters, and an OR permits matching without a particular conjunct.
    const first = group[0];
    if (group.includes('OR') || first === 'WITH' || (typeof first === 'string' && sqliteResultCommand.test(first)))
      continue;
    for (const predicate of sqliteConjuncts(group)) {
      const [first] = predicate;
      if (Array.isArray(first) && predicate.length === 1) pending.push(first);
      else if (fixesSqliteId(predicate)) return true;
    }
  }
  return false;
}

function hasNonnegativeSqliteLimit(groups: SqliteGroup): boolean {
  const index = groups.lastIndexOf('LIMIT');
  if (index < 0) return false;
  const terms = groups.slice(index + 1);
  // SQLite's two-argument LIMIT puts the row count after the comma.
  const comma = terms.indexOf(',');
  const offset = terms.indexOf('OFFSET');
  const value = sqliteLiteralText(
    comma !== -1 ? terms.slice(comma + 1) : terms.slice(0, offset === -1 ? undefined : offset),
  );
  const decimal = Number(value);
  return nonnegativeHex.test(value) || (decimalLiteral.test(value) && Number.isInteger(decimal) && decimal >= 0);
}

export function sqliteSelectMayReadMultipleRows(sql: string): boolean {
  const tokens = sqliteGroups(sql);
  if (!tokens) return false;
  const groups = tokens.at(-1) === ';' ? tokens.slice(0, -1) : tokens;
  const outer = groups.map((token) => (Array.isArray(token) ? '()' : token));
  if (outer.find((word) => sqliteResultCommand.test(word)) !== 'SELECT' || hasNonnegativeSqliteLimit(groups))
    return false;
  if (outer.includes(';')) return false;
  const where = outer.indexOf('WHERE');
  if (where < 0 || outer.some((word) => compoundSelect.has(word))) return true;
  const filterEnd = outer.findIndex((word, index) => index > where && outerFilterEnd.has(word));
  return !requiresSqliteId(groups.slice(where + 1, filterEnd < 0 ? undefined : filterEnd));
}
