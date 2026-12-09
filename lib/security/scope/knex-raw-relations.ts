import type { MysqlToken } from '../../performance/types/mysql-statements.js';

export const sqlIdentifier = /^[a-z_]\w*$/i;

// `WITH ORDINALITY`, `WITH TIES`, `WITH ROLLUP` and `WITH CHECK OPTION` are not CTE lists.
const nonCteModifier = new Set(['ORDINALITY', 'TIES', 'ROLLUP', 'CHECK']);

function rawTableName(token: MysqlToken | undefined): string | undefined {
  if (!token) return;
  if (token.type === 'word' || token.type === 'ident') return token.value;
  if (token.type === 'string' && token.value.startsWith('"') && token.value.endsWith('"'))
    return token.value.slice(1, -1).replaceAll('""', '"');
}

// A bracket identifier names the exact text between its brackets, so only a token that spans the whole
// interior names it: `[invoice]` stays `invoice`, while `[ invoice ]` names a table with spaces.
function bracketedNameSpansInterior(tokens: readonly MysqlToken[], index: number): boolean {
  const open = tokens[index];
  const word = tokens[index + 1];
  const close = tokens[index + 2];
  if (!word || open?.value !== '[' || close?.value !== ']') return false;
  return open.end === word.start && word.end === close.start;
}

function rawIdentifier(tokens: readonly MysqlToken[], index: number) {
  const bracketed = tokens[index]?.type === 'punct' && tokens[index].value === '[';
  if (bracketed && !bracketedNameSpansInterior(tokens, index)) return;
  const token = tokens[index + (bracketed ? 1 : 0)];
  const name = rawTableName(token);
  if (name && sqlIdentifier.test(name))
    return { name, next: index + (bracketed ? 3 : 1), quoted: !bracketed && token?.type === 'string' };
}

// PostgreSQL folds an unquoted identifier to lower case and matches a double-quoted one literally.
// Backtick (`MySQL`) and bracket (`SQL Server`) names follow those dialects' case-insensitive default.
function identifierKey(name: string, quoted: boolean): string {
  return quoted ? name : name.toLowerCase();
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

interface RawRelationName {
  readonly name: string;
  readonly quoted: boolean;
}

function rawRelationName(tokens: readonly MysqlToken[], index: number): RawRelationName | undefined {
  const first = rawIdentifier(tokens, index);
  if (!first) return;
  const qualified = tokens[first.next]?.value === '.';
  const second = qualified ? rawIdentifier(tokens, first.next + 1) : undefined;
  if (qualified && !second) return;
  if (tokens[second?.next ?? first.next]?.value === '(') return;
  // A schema-qualified name never names a CTE, so its case rules do not matter here.
  return second ? { name: first.name + '.' + second.name, quoted: false } : first;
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
  // An unqualified name bound by a visible CTE reads that CTE, not a physical table. Quoted and
  // unquoted spellings follow different case rules, so the binding keeps its quoted form.
  if (table && !state.ctes[depth]?.has(identifierKey(table.name, table.quoted))) state.tables.push(table.name);
}

// An `AS` label and a `qualifier.keyword` member are identifiers, never clause keywords.
function identifierPosition(tokens: readonly MysqlToken[], index: number): boolean {
  const previous = tokens[index - 1];
  if (previous?.type === 'punct' && previous.value === '.') return true;
  return previous?.type === 'word' && previous.upper === 'AS';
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
  if (token.type !== 'word' || identifierPosition(tokens, index)) return false;
  if (token.upper === 'FROM' && comparisonFrom(tokens, index)) return false;
  if (group !== undefined && group !== 'join' && token.upper === 'FROM') {
    groups.set(depth, 'from');
    return true;
  }
  // `WITH ... TABLE table_name` is a query statement whose only source is the named table.
  if (group === 'projection' && token.upper === 'TABLE') return true;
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
  if (state.groups.get(depth) === 'projection' && next?.type === 'punct' && next.value === '(') {
    // A redundantly parenthesized query keeps the query context of its wrapper.
    state.groups.set(nextDepth, 'projection');
  } else if (state.groups.has(depth) && next?.type === 'word') {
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

interface RawCteBinding {
  readonly name: string;
  // Token index from which the binding hides a same-named relation from the scanned query.
  readonly from: number;
}

// Index of the `)` that closes the parenthesis group opening at `start`, or undefined.
function parenGroupEnd(tokens: readonly MysqlToken[], start: number): number | undefined {
  let depth = 0;
  for (let index = start; index < tokens.length; index++) {
    const token = tokens[index];
    // A bracket identifier is opaque, so a `)` inside it cannot close the group.
    if (token.type === 'punct' && token.value === '[') {
      const end = bracketIdentifierEnd(tokens, index);
      if (end !== undefined) {
        index = end;
        continue;
      }
    }
    if (token.type !== 'punct') continue;
    if (token.value === '(') depth++;
    else if (token.value === ')' && depth > 0) {
      depth--;
      if (depth === 0) return index;
    }
  }
}

// A CTE declaration is `name [(columns)] AS body`, so the body opens after an optional column list
// and the `AS` modifiers.
function cteBodyStart(tokens: readonly MysqlToken[], afterName: number): number | undefined {
  let index = afterName;
  if (tokens[index]?.value === '(') index = (parenGroupEnd(tokens, index) ?? tokens.length) + 1;
  while (tokens[index]?.type === 'word') index++;
  if (tokens[index]?.value === '(') return index;
}

// A non-recursive body that names its own CTE is ambiguous: PostgreSQL and MySQL read the physical
// table, while SQLite and SQL Server recurse without the `RECURSIVE` keyword. Those dialects only
// accept that recursion as a top-level compound `UNION`, so a compound body counts as the CTE and a
// bare body keeps its physical-table detection. A `UNION` inside a nested subquery never qualifies.
function topLevelUnion(tokens: readonly MysqlToken[], start: number, close: number): boolean {
  let depth = 0;
  for (let index = start + 1; index < close; index++) {
    const token = tokens[index];
    // A bracket identifier is opaque, so its contents cannot change the nesting depth or add a `UNION`.
    if (token.type === 'punct' && token.value === '[') {
      const end = bracketIdentifierEnd(tokens, index);
      if (end !== undefined) {
        index = end;
        continue;
      }
    }
    if (token.type === 'punct' && token.value === '(') depth++;
    else if (token.type === 'punct' && token.value === ')') depth--;
    else if (depth === 0 && token.type === 'word' && token.upper === 'UNION') return true;
  }
  return false;
}

interface RawCteName {
  readonly name: string;
  // Token index that follows the declared name.
  readonly next: number;
}

// A body-less declaration is not a CTE list, so the scan stops at the token that follows the name.
function rawCteName(tokens: readonly MysqlToken[], index: number): RawCteName | undefined {
  const identifier = rawIdentifier(tokens, index);
  const after = identifier && tokens[identifier.next];
  // A CTE name is followed by its column list or `AS`; anything else is not a CTE list.
  if (identifier && after && (after.value === '(' || (after.type === 'word' && after.upper === 'AS')))
    return { name: identifierKey(identifier.name, identifier.quoted), next: identifier.next };
}

// Each modifier spelling can still name a CTE (`WITH ties AS ...`). A declaration is `name [(columns)]
// AS body`, while `WITH ORDINALITY AS alias(...)` and `WITH CHECK OPTION` do not open a query body.
function cteDeclaration(tokens: readonly MysqlToken[], index: number): boolean {
  const next = tokens[index + 1];
  if (next?.value === '(') return true;
  if (next?.type !== 'word' || next.upper !== 'AS') return false;
  const body = tokens[index + 2];
  return body?.value === '(' || (body?.type === 'word' && (body.upper === 'NOT' || body.upper === 'MATERIALIZED'));
}

// Names bound by `WITH [RECURSIVE] name [(columns)] AS body`. A non-recursive binding hides a
// physical table from the statement after the list and from later bodies, so an earlier body still
// reads the table it names; a compound body that names its own CTE hides it there too because SQLite
// and SQL Server read it recursively. `RECURSIVE` bindings are visible to every body, including
// their own.
function rawCteBindings(tokens: readonly MysqlToken[], start: number): RawCteBinding[] {
  const first = tokens[start + 1];
  if (first?.type === 'word' && nonCteModifier.has(first.upper) && !cteDeclaration(tokens, start + 1)) return [];
  const recursive = first?.type === 'word' && first.upper === 'RECURSIVE';
  const bindings: RawCteBinding[] = [];
  let index = recursive ? start + 2 : start + 1;
  while (index < tokens.length) {
    const declaration = rawCteName(tokens, index);
    const body = declaration && cteBodyStart(tokens, declaration.next);
    const close = body === undefined ? undefined : parenGroupEnd(tokens, body);
    if (!declaration || body === undefined || close === undefined) return [];
    const from = recursive ? start : topLevelUnion(tokens, body, close) ? body : close + 1;
    bindings.push({ name: declaration.name, from });
    index = close + 2;
    const comma = tokens[close + 1];
    if (comma?.type !== 'punct' || comma.value !== ',') break;
  }
  return bindings;
}

function rawJoinedTableNames(tokens: readonly MysqlToken[]): string[] {
  const state: RawRelationState = { groups: new Map(), tables: [], ctes: [new Set()] };
  const cursor: RawScanCursor = { depth: 0, brackets: 0 };
  const pending: (RawCteBinding & { readonly depth: number })[] = [];
  for (let index = 0; index < tokens.length; index++) {
    const skipped = bracketToken(tokens, index, cursor);
    if (skipped !== undefined) {
      index = skipped;
      continue;
    }
    if (cursor.brackets) continue;
    while (pending.length > 0 && pending[0].from <= index) {
      const binding = pending.shift();
      if (binding) state.ctes[binding.depth]?.add(binding.name);
    }
    if (parenToken(tokens, index, cursor, state)) continue;
    const token = tokens[index];
    if (token.type === 'word' && token.upper === 'WITH' && state.ctes[cursor.depth]) {
      // A nested list can finish before the binding of its wrapper, so keep the queue in token order.
      for (const binding of rawCteBindings(tokens, index)) pending.push({ ...binding, depth: cursor.depth });
      pending.sort((left, right) => left.from - right.from);
    }
    if (entersRawRelation(tokens, index, cursor.depth, state.groups))
      readRawRelations(tokens, index + 1, cursor.depth, state);
  }
  return state.tables;
}

export { rawJoinedTableNames };
