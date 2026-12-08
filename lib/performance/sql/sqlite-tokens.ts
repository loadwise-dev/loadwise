// Groups are trivia, quoted identifiers, strings, bare words and single punctuation.
export const sqliteTokens =
  /(--[^\r\n]*|\/\*[\s\S]*?\*\/|\s+)|("(?:[^"]|"")*"|`(?:[^`]|``)*`|\[[^\]]*\])|('(?:[^']|'')*')|([\p{L}\p{N}_$]+)|([\s\S])/gu;

const sqliteResultCommand = /^(?:SELECT|INSERT|UPDATE|DELETE|REPLACE|VALUES|PRAGMA)$/;
const compoundSelect = new Set(['UNION', 'INTERSECT', 'EXCEPT']);
const outerFilterEnd = new Set(['GROUP', 'HAVING', 'WINDOW', 'ORDER']);

type SqliteGroup = Array<string | SqliteGroup>;

function* sqliteExpressionTokens(sql: string): Iterable<string> {
  let caseDepth = 0;
  for (const [text, trivia, quoted, literal, word] of sql.matchAll(sqliteTokens)) {
    if (trivia) continue;
    const token = quoted || literal ? 'literal' : (word?.toUpperCase() ?? text);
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
      else if (/^(?:[\w$]+ \. )?ID = /u.test(predicate.map((token) => (Array.isArray(token) ? '()' : token)).join(' ')))
        return true;
    }
  }
  return false;
}

export function sqliteSelectMayReadMultipleRows(sql: string): boolean {
  const groups = sqliteGroups(sql);
  if (!groups) return false;
  const outer = groups.map((token) => (Array.isArray(token) ? '()' : token));
  if (outer.find((word) => sqliteResultCommand.test(word)) !== 'SELECT' || outer.includes('LIMIT')) return false;
  if (outer.slice(0, -1).includes(';')) return false;
  const where = outer.indexOf('WHERE');
  if (where < 0 || outer.some((word) => compoundSelect.has(word))) return true;
  const filterEnd = outer.findIndex((word, index) => index > where && outerFilterEnd.has(word));
  return !requiresSqliteId(groups.slice(where + 1, filterEnd < 0 ? undefined : filterEnd));
}
