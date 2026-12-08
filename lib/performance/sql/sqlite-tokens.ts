// Groups are trivia, quoted identifiers, strings, bare words and single punctuation.
export const sqliteTokens =
  /(--[^\r\n]*|\/\*[\s\S]*?\*\/|\s+)|("(?:[^"]|"")*"|`(?:[^`]|``)*`|\[[^\]]*\])|('(?:[^']|'')*')|([\p{L}\p{N}_$]+)|([\s\S])/gu;

const sqliteResultCommand = /^(?:SELECT|INSERT|UPDATE|DELETE|REPLACE|VALUES|PRAGMA|EXPLAIN)$/;
const compoundSelect = new Set(['UNION', 'INTERSECT', 'EXCEPT']);
const outerFilterEnd = new Set(['GROUP', 'HAVING', 'WINDOW', 'ORDER']);
const simpleIdEquality = /^(?:[\w$]+ \. )?ID = (?:literal|NULL|\?(?: \d+)?|[:@] \w+|\$\w+|(?:[+-] )?\d+)$/u;
const nonnegativeLimit = /^\+?\d+$/u;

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
      else if (simpleIdEquality.test(predicate.map((token) => (typeof token === 'string' ? token : '()')).join(' ')))
        return true;
    }
  }
  return false;
}

function hasNonnegativeSqliteLimit(outer: readonly string[]): boolean {
  const index = outer.lastIndexOf('LIMIT');
  if (index < 0) return false;
  const terms = outer.slice(index + 1);
  // SQLite's two-argument LIMIT puts the row count after the comma.
  const comma = terms.indexOf(',');
  if (comma !== -1) return nonnegativeLimit.test(terms.slice(comma + 1).join(''));
  const offset = terms.indexOf('OFFSET');
  return nonnegativeLimit.test(terms.slice(0, offset === -1 ? undefined : offset).join(''));
}

export function sqliteSelectMayReadMultipleRows(sql: string): boolean {
  const tokens = sqliteGroups(sql);
  if (!tokens) return false;
  const groups = tokens.at(-1) === ';' ? tokens.slice(0, -1) : tokens;
  const outer = groups.map((token) => (Array.isArray(token) ? '()' : token));
  if (outer.find((word) => sqliteResultCommand.test(word)) !== 'SELECT' || hasNonnegativeSqliteLimit(outer))
    return false;
  if (outer.includes(';')) return false;
  const where = outer.indexOf('WHERE');
  if (where < 0 || outer.some((word) => compoundSelect.has(word))) return true;
  const filterEnd = outer.findIndex((word, index) => index > where && outerFilterEnd.has(word));
  return !requiresSqliteId(groups.slice(where + 1, filterEnd < 0 ? undefined : filterEnd));
}
