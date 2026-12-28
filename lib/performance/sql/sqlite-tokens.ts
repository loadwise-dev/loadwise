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

export function isSqliteSelect(sql: string): boolean {
  const first = sqliteGroups(sql);
  if (first?.[0] !== 'WITH') return first?.[0] === 'SELECT';
  return first.find((token) => typeof token === 'string' && sqliteResultCommand.test(token)) === 'SELECT';
}
