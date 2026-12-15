interface SqliteToken {
  text: string;
  offset: number;
  trivia?: string;
  identifier?: string;
  literal?: string;
  word?: string;
  punctuation?: string;
}

export function* sqliteTokens(sql: string): Iterable<SqliteToken> {
  const tokens =
    /(--[^\r\n]*|\/\*[\s\S]*?(?:\*\/|$)|\s+)|("(?:[^"]|"")*"|`(?:[^`]|``)*`)|('(?:[^']|'')*')|([\p{L}\p{N}_$]+)|([\s\S])/gu;
  // An unmatched '[' is punctuation. Do not search the remaining SQL again at each unmatched opener.
  const lastBracket = sql.lastIndexOf(']');
  let match: RegExpExecArray | null;
  while ((match = tokens.exec(sql))) {
    const [text, trivia, identifier, literal, word, punctuation] = match;
    const offset = match.index;
    if (punctuation === '[' && offset < lastBracket) {
      tokens.lastIndex = sql.indexOf(']', offset + 1) + 1;
      const quoted = sql.slice(offset, tokens.lastIndex);
      yield { text: quoted, offset, identifier: quoted };
    } else yield { text, offset, trivia, identifier, literal, word, punctuation };
  }
}

const sqliteResultCommand = /^(?:SELECT|INSERT|UPDATE|DELETE|REPLACE|VALUES|PRAGMA|EXPLAIN)$/;
const compoundSelect = new Set(['UNION', 'INTERSECT', 'EXCEPT']);
const scalarAggregates = new Set([
  'COUNT',
  'SUM',
  'AVG',
  'MIN',
  'MAX',
  'TOTAL',
  'GROUP_CONCAT',
  'JSON_GROUP_ARRAY',
  'JSON_GROUP_OBJECT',
]);
const decimalLiteral = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:E[+-]?\d+)?$/u;
const nonnegativeHex = /^\+?0X(?:[0-9A-F]{1,15}|[0-7][0-9A-F]{15})$/u;

type SqliteGroup = Array<string | SqliteGroup>;

function* sqliteExpressionTokens(sql: string): Iterable<string> {
  let caseDepth = 0;
  for (const { text, trivia, identifier, literal, word } of sqliteTokens(sql)) {
    if (trivia) continue;
    const token = identifier ? 'quoted-identifier' : (literal ?? word?.toUpperCase() ?? text);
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

function sqliteLiteralText(terms: SqliteGroup): string {
  if (terms.length === 1 && Array.isArray(terms[0])) return sqliteLiteralText(terms[0]);
  if (terms.length === 2 && (terms[0] === '+' || terms[0] === '-') && Array.isArray(terms[1])) {
    const inner = sqliteLiteralText(terms[1]);
    return inner ? `${terms[0]}${inner}` : '';
  }
  return terms.some(Array.isArray) ? '' : terms.join('');
}

function isNonnegativeNumericLimit(value: string): boolean {
  if (value === 'TRUE' || value === 'FALSE') return true;
  if (value.startsWith("'") && value.endsWith("'")) {
    const inner = value.slice(1, -1).replaceAll("''", "'").trim();
    const decimal = Number(inner);
    return decimalLiteral.test(inner) && Number.isInteger(decimal) && decimal >= 0;
  }
  const decimal = Number(value);
  return nonnegativeHex.test(value) || (decimalLiteral.test(value) && Number.isInteger(decimal) && decimal >= 0);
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
  return isNonnegativeNumericLimit(value);
}

function isAggregateCall(name: string, args: SqliteGroup): boolean {
  if (!scalarAggregates.has(name)) return false;
  // SQLite's two-or-more-argument min()/max() are scalar functions, not aggregates.
  if (name === 'MIN' || name === 'MAX') return args.length > 0 && !args.includes(',');
  return true;
}

function hasScalarAggregate(group: SqliteGroup): boolean {
  if (group.includes('SELECT') || group.includes('VALUES')) return false;
  for (let index = 0; index < group.length; index++) {
    const token = group[index];
    if (Array.isArray(token)) {
      if (hasScalarAggregate(token)) return true;
      continue;
    }
    const args = group[index + 1];
    if (Array.isArray(args) && isAggregateCall(token, args)) {
      let after = index + 2;
      if (group[after] === 'FILTER' && Array.isArray(group[after + 1])) after += 2;
      if (group[after] !== 'OVER') return true;
    }
  }
  return false;
}

function isSingleRowSelect(groups: SqliteGroup, outer: string[]): boolean {
  if (outer.some((word) => compoundSelect.has(word))) return false;
  const selectIndex = outer.indexOf('SELECT');
  if (selectIndex < 0) return false;
  const start =
    outer[selectIndex + 1] === 'DISTINCT' || outer[selectIndex + 1] === 'ALL' ? selectIndex + 2 : selectIndex + 1;
  const fromIndex = outer.indexOf('FROM', start);
  const selectList = groups.slice(start, fromIndex < 0 ? undefined : fromIndex);
  if (selectList.length === 0) return false;
  if (fromIndex < 0) return true;
  if (outer.includes('GROUP')) return false;
  const items: SqliteGroup[] = [[]];
  for (const token of selectList) {
    if (token === ',') items.push([]);
    else items[items.length - 1].push(token);
  }
  return items.some((item) => item.length > 0 && hasScalarAggregate(item));
}

export function isSqliteSelect(sql: string): boolean {
  const first = sqliteGroups(sql);
  if (first?.[0] !== 'WITH') return first?.[0] === 'SELECT';
  return first.find((token) => typeof token === 'string' && sqliteResultCommand.test(token)) === 'SELECT';
}

export function sqliteSelectMayReadMultipleRows(sql: string): boolean {
  const tokens = sqliteGroups(sql);
  if (!tokens) return false;
  const groups = tokens.at(-1) === ';' ? tokens.slice(0, -1) : tokens;
  const outer = groups.map((token) => (Array.isArray(token) ? '()' : token));
  if (outer.find((word) => sqliteResultCommand.test(word)) !== 'SELECT' || hasNonnegativeSqliteLimit(groups))
    return false;
  if (outer.includes(';') || isSingleRowSelect(groups, outer)) return false;
  return true;
}
