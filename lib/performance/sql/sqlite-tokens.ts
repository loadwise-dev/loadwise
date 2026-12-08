// Groups are trivia, quoted identifiers, strings, bare words and single punctuation.
export const sqliteTokens =
  /(--[^\r\n]*|\/\*[\s\S]*?\*\/|\s+)|("(?:[^"]|"")*"|`(?:[^`]|``)*`|\[[^\]]*\])|('(?:[^']|'')*')|([\p{L}\p{N}_$]+)|([\s\S])/gu;

const sqliteResultCommand = /^(?:SELECT|INSERT|UPDATE|DELETE|REPLACE|VALUES|PRAGMA)$/;
const compoundSelect = new Set(['UNION', 'INTERSECT', 'EXCEPT']);
const outerFilterEnd = new Set(['GROUP', 'HAVING', 'WINDOW', 'ORDER']);

// Parenthesized queries and literals cannot bound the row count of the outer SELECT.
function outerSqliteTokens(sql: string): string[] | undefined {
  const outer: string[] = [];
  let depth = 0;
  for (const match of sql.matchAll(sqliteTokens)) {
    const [text, trivia, quoted, literal, word, punctuation] = match;
    if (trivia) continue;
    if (punctuation === ')') {
      if (--depth < 0) return;
    } else if (punctuation === '(') {
      if (depth++ === 0) outer.push('()');
    } else if (depth === 0) {
      outer.push(quoted || literal ? 'literal' : (word?.toUpperCase() ?? text));
    }
  }
  return depth === 0 ? outer : undefined;
}

export function sqliteSelectMayReadMultipleRows(sql: string): boolean {
  const outer = outerSqliteTokens(sql);
  if (!outer || outer.find((word) => sqliteResultCommand.test(word)) !== 'SELECT' || outer.includes('LIMIT'))
    return false;
  if (outer.slice(0, -1).includes(';')) return false;
  const where = outer.indexOf('WHERE');
  if (where < 0 || outer.some((word) => compoundSelect.has(word))) return true;
  const filterEnd = outer.findIndex((word, index) => index > where && outerFilterEnd.has(word));
  const filter = outer.slice(where, filterEnd < 0 ? undefined : filterEnd);
  return filter.includes('OR') || !/\b(?:WHERE|AND) (?:[\w$]+ \. )?ID = /u.test(filter.join(' '));
}
