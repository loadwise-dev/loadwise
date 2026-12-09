import type { MysqlToken } from '../../performance/types/mysql-statements.js';

export const sqlIdentifier = /^[a-z_]\w*$/i;

// `WITH ORDINALITY`, `WITH TIES`, `WITH ROLLUP` and `WITH CHECK OPTION` are not CTE lists.
const nonCteModifier = new Set(['ORDINALITY', 'TIES', 'ROLLUP', 'CHECK']);
// A CTE list ends at the statement it introduces.
const cteStatement = new Set(['SELECT', 'INSERT', 'UPDATE', 'DELETE', 'MERGE', 'TABLE', 'VALUES']);

function rawTableName(token: MysqlToken | undefined): string | undefined {
  if (!token) return;
  if (token.type === 'word' || token.type === 'ident') return token.value;
  if (token.type === 'string' && token.value.startsWith('"') && token.value.endsWith('"'))
    return token.value.slice(1, -1).replaceAll('""', '"');
}

function rawIdentifier(tokens: readonly MysqlToken[], index: number) {
  const bracketed = tokens[index]?.type === 'punct' && tokens[index].value === '[';
  if (bracketed && tokens[index + 2]?.value !== ']') return;
  const name = rawTableName(tokens[index + (bracketed ? 1 : 0)]);
  if (name && sqlIdentifier.test(name)) return { name, next: index + (bracketed ? 3 : 1) };
}

type RelationGroup = 'projection' | 'from' | 'join' | 'values';

interface RawRelationState {
  readonly groups: Map<number, RelationGroup>;
  readonly tables: string[];
  // CTE names visible inside each open group, inherited by the subqueries it contains.
  readonly ctes: Set<string>[];
}

interface RawScanCursor {
  depth: number;
  brackets: number;
}

function rawRelationName(tokens: readonly MysqlToken[], index: number): string | undefined {
  const first = rawIdentifier(tokens, index);
  if (!first) return;
  const qualified = tokens[first.next]?.value === '.';
  const second = qualified ? rawIdentifier(tokens, first.next + 1) : undefined;
  if (qualified && !second) return;
  if (tokens[second?.next ?? first.next]?.value === '(') return;
  return second ? first.name + '.' + second.name : first.name;
}

// `IS [NOT] DISTINCT FROM` compares values; its `FROM` never introduces a relation.
function comparisonFrom(tokens: readonly MysqlToken[], index: number): boolean {
  const previous = tokens[index - 1];
  if (previous?.type !== 'word' || previous.upper !== 'DISTINCT') return false;
  const before = tokens[index - 2];
  return before?.type === 'word' && (before.upper === 'IS' || before.upper === 'NOT');
}

function readRawRelations(tokens: readonly MysqlToken[], start: number, depth: number, state: RawRelationState): void {
  let target = start;
  let groupDepth = depth;
  while (target < tokens.length) {
    const token = tokens[target];
    if (token.type === 'word' && ['LATERAL', 'ONLY'].includes(token.upper)) {
      target++;
      continue;
    }
    if (token.type !== 'punct' || token.value !== '(') break;
    groupDepth++;
    target++;
    if (tokens[target]?.type === 'word') {
      if (tokens[target].upper === 'SELECT' || tokens[target].upper === 'WITH') {
        state.groups.set(groupDepth, 'projection');
        return;
      }
      if (tokens[target].upper === 'TABLE') {
        state.groups.set(groupDepth, 'projection');
        target++;
        continue;
      }
      // `VALUES` rows hold expressions, so a row separator never introduces a relation.
      if (tokens[target].upper === 'VALUES') {
        state.groups.set(groupDepth, 'values');
        return;
      }
    }
    state.groups.set(groupDepth, 'join');
  }
  const table = rawRelationName(tokens, target);
  // An unqualified name bound by a visible CTE reads that CTE, not a physical table. Unquoted SQL
  // identifiers fold case, so the binding is matched case-insensitively.
  if (table && !state.ctes[depth]?.has(table.toLowerCase())) state.tables.push(table);
}

function entersRawRelation(
  tokens: readonly MysqlToken[],
  index: number,
  depth: number,
  groups: Map<number, RelationGroup>,
): boolean {
  const token = tokens[index];
  const group = groups.get(depth);
  if (depth !== 0 && !group) return false;
  if (token.type === 'punct') return token.value === ',' && group !== 'projection' && group !== 'values';
  if (token.type !== 'word') return false;
  if (token.upper === 'FROM' && comparisonFrom(tokens, index)) return false;
  if (group !== undefined && group !== 'join' && token.upper === 'FROM') {
    groups.set(depth, 'from');
    return true;
  }
  if (
    group === 'from' &&
    /^(?:WHERE|GROUP|HAVING|WINDOW|ORDER|LIMIT|OFFSET|FETCH|UNION|INTERSECT|EXCEPT|FOR)$/.test(token.upper)
  )
    groups.set(depth, 'projection');
  if (token.upper === 'APPLY') {
    const modifier = tokens[index - 1];
    return modifier?.type === 'word' && (modifier.upper === 'CROSS' || modifier.upper === 'OUTER');
  }
  return token.upper === 'JOIN' || token.upper === 'STRAIGHT_JOIN';
}

function escapedClosingBracket(token: MysqlToken, next: MysqlToken | undefined): boolean {
  return next?.type === 'punct' && next.value === ']' && next.start === token.end;
}

function isBracketIdentifierStart(tokens: readonly MysqlToken[], index: number): boolean {
  const token = tokens[index];
  if (token?.type !== 'punct' || token.value !== '[') return false;
  const previous = tokens[index - 1];
  if (!previous) return true;
  if (previous.end < token.start) return true;
  return previous.type === 'punct' && previous.value !== ')' && previous.value !== ']';
}

function bracketIdentifierEnd(tokens: readonly MysqlToken[], start: number): number | undefined {
  if (!isBracketIdentifierStart(tokens, start)) return;
  for (let index = start + 1; index < tokens.length; index++) {
    const token = tokens[index];
    if (token.type !== 'punct' || token.value !== ']') continue;
    if (!escapedClosingBracket(token, tokens[index + 1])) return index;
    index++;
  }
}

// Bracket identifiers are opaque names, so their contents never form relations.
function bracketToken(tokens: readonly MysqlToken[], index: number, cursor: RawScanCursor): number | undefined {
  if (cursor.brackets === 0) {
    const end = bracketIdentifierEnd(tokens, index);
    if (end !== undefined) return end;
  }
  const token = tokens[index];
  if (token.type !== 'punct') return;
  if (token.value === '[') {
    cursor.brackets++;
    return index;
  }
  if (token.value !== ']' || cursor.brackets === 0) return;
  if (cursor.brackets === 1 && escapedClosingBracket(token, tokens[index + 1])) return index + 1;
  cursor.brackets--;
  return index;
}

function enterRawParenGroup(
  tokens: readonly MysqlToken[],
  index: number,
  depth: number,
  state: RawRelationState,
): number {
  const nextDepth = depth + 1;
  const next = tokens[index + 1];
  if (state.groups.has(depth) && next?.type === 'word') {
    if (next.upper === 'SELECT' || next.upper === 'WITH') {
      state.groups.set(nextDepth, 'projection');
    } else if (next.upper === 'TABLE' && !state.groups.has(nextDepth)) {
      state.groups.set(nextDepth, 'projection');
      readRawRelations(tokens, index + 2, nextDepth, state);
    }
  }
  return nextDepth;
}

// `(` and `)` open and close a query scope, carrying inherited CTE names inward.
function parenToken(
  tokens: readonly MysqlToken[],
  index: number,
  cursor: RawScanCursor,
  state: RawRelationState,
): boolean {
  const token = tokens[index];
  if (token.type !== 'punct') return false;
  if (token.value === '(') {
    state.ctes.push(new Set(state.ctes[cursor.depth]));
    cursor.depth = enterRawParenGroup(tokens, index, cursor.depth, state);
    return true;
  }
  if (token.value !== ')') return false;
  state.groups.delete(cursor.depth);
  if (state.ctes.length > 1) state.ctes.pop();
  cursor.depth--;
  return true;
}

// Names bound by `WITH [RECURSIVE] name [(columns)] AS body`, visible to the statement that follows
// the list and to every body after the binding.
function rawCteNames(tokens: readonly MysqlToken[], start: number): string[] {
  const first = tokens[start + 1];
  if (!first || first.type !== 'word' || nonCteModifier.has(first.upper)) return [];
  let index = first.upper === 'RECURSIVE' ? start + 2 : start + 1;
  const names: string[] = [];
  let depth = 0;
  let expectName = true;
  while (index < tokens.length) {
    const token = tokens[index];
    if (token.type === 'punct' && (token.value === '(' || token.value === ')')) {
      if (token.value === ')' && depth === 0) break;
      depth += token.value === '(' ? 1 : -1;
      index++;
      continue;
    }
    if (depth > 0) {
      index++;
      continue;
    }
    if (token.type === 'punct' && token.value === ',') {
      expectName = true;
      index++;
      continue;
    }
    if (!expectName) {
      if (token.type === 'word' && cteStatement.has(token.upper)) break;
      index++;
      continue;
    }
    const name = rawIdentifier(tokens, index);
    const after = name && tokens[name.next];
    // A CTE name is followed by its column list or `AS`; anything else is not a CTE list.
    if (!name || !(after?.value === '(' || (after?.type === 'word' && after.upper === 'AS'))) return [];
    names.push(name.name.toLowerCase());
    expectName = false;
    index = name.next;
  }
  return names;
}

function rawJoinedTableNames(tokens: readonly MysqlToken[]): string[] {
  const state: RawRelationState = { groups: new Map(), tables: [], ctes: [new Set()] };
  const cursor: RawScanCursor = { depth: 0, brackets: 0 };
  for (let index = 0; index < tokens.length; index++) {
    const skipped = bracketToken(tokens, index, cursor);
    if (skipped !== undefined) {
      index = skipped;
      continue;
    }
    if (cursor.brackets) continue;
    if (parenToken(tokens, index, cursor, state)) continue;
    const token = tokens[index];
    if (token.type === 'word' && token.upper === 'WITH' && state.ctes[cursor.depth])
      for (const name of rawCteNames(tokens, index)) state.ctes[cursor.depth].add(name);
    if (entersRawRelation(tokens, index, cursor.depth, state.groups))
      readRawRelations(tokens, index + 1, cursor.depth, state);
  }
  return state.tables;
}

export { rawJoinedTableNames };
