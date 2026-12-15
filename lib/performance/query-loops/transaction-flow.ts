import { isUnshadowedGlobal, referencesOf } from '../../shared/analysis/ast-semantics.js';
import { isStandardArrayCall } from '../collections/repeated.js';
import { ts } from '../../shared/analysis/compiler.js';
import { stripSqlCommentsAndLiterals } from '../request/sql-select-star.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  FunctionLikeDeclaration,
  Identifier,
  Node,
  SignatureDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// A function a transaction callback can be: an inline arrow, an inline function expression, or a named
// local function. Callers that only inspect the body can rely on this narrower shape.
type TransactionCallback = ArrowFunction | FunctionDeclaration | FunctionExpression;

// Aggregates that wait for every promise they are given.
const JOINING_AGGREGATES = new Set(['all', 'allSettled']);
const PROMISE_CHAIN_METHODS = new Set(['then', 'catch', 'finally']);
const WRITE_STATEMENT = /^(?:insert|update|delete|merge|replace)\b/i;
const WRITE_KEYWORDS = new Set(['insert', 'update', 'delete', 'merge', 'replace']);
const MYSQL_SQL_NOISE =
  /--(?=\s)[^\r\n]*|#[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:\\[\s\S]|''|[^'\\])*'|"(?:""|\\[\s\S]|[^"\\])*"|`(?:``|[^`])*`/g;
// Parentheses and CTE bodies are decoded recursively, so machine-generated SQL could nest deep enough
// to exhaust the JavaScript stack. Stop descending far past any real statement and leave the rest of a
// pathological one unclassified rather than report a write the checker could not prove.
const MAX_SQL_NESTING = 64;

function maskSql(sql: string, mysql = false): string {
  // Raw SQL may use MySQL identifiers even when the TypeORM driver is unknown.
  if (!mysql) return stripSqlCommentsAndLiterals(sql, false, false, true);
  return sql.replaceAll(MYSQL_SQL_NOISE, (token) => {
    if (token.startsWith('"')) return '""';
    if (token.startsWith('`')) return '``';
    if (token.startsWith("'")) return "''";
    return ' ';
  });
}

function skipWhitespace(sql: string, pos: number, end: number): number {
  while (pos < end && /\s/.test(sql[pos])) pos++;
  return pos;
}

function readWord(sql: string, pos: number, end: number): { word: string; next: number } | undefined {
  let cursor = pos;
  while (cursor < end && /[A-Za-z0-9_$]/.test(sql[cursor])) cursor++;
  if (cursor === pos) return undefined;
  return { word: sql.slice(pos, cursor).toLowerCase(), next: cursor };
}

function readCteName(sql: string, pos: number, end: number): number {
  if (pos + 1 < end && ((sql[pos] === '"' && sql[pos + 1] === '"') || (sql[pos] === '`' && sql[pos + 1] === '`'))) {
    return pos + 2;
  }
  const ident = readWord(sql, pos, end);
  return ident ? ident.next : -1;
}

function findMatchingParen(sql: string, openIndex: number, end: number): number {
  let depth = 0;
  for (let i = openIndex; i < end; i++) {
    if (sql[i] === '(') depth++;
    else if (sql[i] === ')') {
      depth--;
      if (depth === 0) return i;
    }
  }
  return -1;
}

function skipToNextStatement(sql: string, pos: number, end: number): number {
  let depth = 0;
  for (let i = pos; i < end; i++) {
    if (sql[i] === '(') depth++;
    else if (sql[i] === ')' && depth > 0) depth--;
    else if (sql[i] === ';' && depth === 0) return i + 1;
  }
  return end;
}

// The first token of the next statement: whitespace, statement delimiters and MySQL `#` line comments.
// A `#` cannot start a statement in the non-MySQL dialects either, so skipping one here cannot hide
// dialect-specific operator syntax.
function skipStatementPrefix(sql: string, pos: number, end: number): number {
  for (;;) {
    while (pos < end && (/\s/.test(sql[pos]) || sql[pos] === ';')) pos++;
    if (pos >= end || sql[pos] !== '#') return pos;
    const lineEnd = sql.slice(pos, end).search(/[\r\n]/);
    pos = lineEnd === -1 ? end : pos + lineEnd;
  }
}

// Where scanning a WITH clause's CTE definitions continues: after one definition's body, or at the
// start of the main statement when the text is not a CTE definition. A CTE body that writes, or a
// parenthesised group that never closes, decides the clause without scanning further.
type CteScan =
  | { readonly kind: 'body'; readonly next: number }
  | { readonly kind: 'main'; readonly next: number }
  | { readonly kind: 'write' }
  | { readonly kind: 'malformed' };

// The position where the CTE list starts, past the optional `RECURSIVE`.
function skipRecursiveKeyword(sql: string, start: number, end: number): number {
  const pos = skipWhitespace(sql, start, end);
  const word = readWord(sql, pos, end);
  return word?.word === 'recursive' ? skipWhitespace(sql, word.next, end) : pos;
}

// The position after the parenthesised group that starts at `open`, or -1 when it never closes.
function afterParenGroup(sql: string, open: number, end: number): number {
  const close = findMatchingParen(sql, open, end);
  return close === -1 ? -1 : skipWhitespace(sql, close + 1, end);
}

// The position after the optional `[NOT] MATERIALIZED` between a CTE's `AS` and its body.
function afterCteModifiers(sql: string, start: number, end: number): number {
  const word = readWord(sql, start, end);
  if (word?.word === 'materialized') return skipWhitespace(sql, word.next, end);
  if (word?.word !== 'not') return start;
  const afterNot = skipWhitespace(sql, word.next, end);
  const materialized = readWord(sql, afterNot, end);
  return materialized?.word === 'materialized' ? skipWhitespace(sql, materialized.next, end) : start;
}

// One CTE definition: `name [(columns)] AS [NOT MATERIALIZED] (body)`.
function scanCte(sql: string, start: number, end: number, depth: number): CteScan {
  const afterName = readCteName(sql, start, end);
  if (afterName === -1) return { kind: 'main', next: start };
  const nameEnd = skipWhitespace(sql, afterName, end);
  const afterColumns = nameEnd < end && sql[nameEnd] === '(' ? afterParenGroup(sql, nameEnd, end) : nameEnd;
  if (afterColumns === -1) return { kind: 'malformed' };
  const asToken = readWord(sql, afterColumns, end);
  if (asToken?.word !== 'as') return { kind: 'main', next: afterColumns };
  const body = afterCteModifiers(sql, skipWhitespace(sql, asToken.next, end), end);
  if (body >= end || sql[body] !== '(') return { kind: 'main', next: body };
  const closeBody = findMatchingParen(sql, body, end);
  if (closeBody === -1) return { kind: 'malformed' };
  if (hasWriteStatement(sql, body + 1, closeBody, depth + 1)) return { kind: 'write' };
  return { kind: 'body', next: closeBody + 1 };
}

/**
 * Where the main statement of a WITH query starts, or the clause's own answer: `true` when a CTE
 * body writes, `false` when a parenthesised group never closes.
 */
function scanWithClause(sql: string, start: number, end: number, depth: number): number | boolean {
  let pos = skipRecursiveKeyword(sql, start, end);
  while (pos < end) {
    const cte = scanCte(sql, pos, end, depth);
    if (cte.kind === 'write') return true;
    if (cte.kind === 'malformed') return false;
    if (cte.kind === 'main') return cte.next;
    pos = skipWhitespace(sql, cte.next, end);
    if (pos >= end || sql[pos] !== ',') return pos;
    pos = skipWhitespace(sql, pos + 1, end);
  }
  return skipWhitespace(sql, pos, end);
}

// The statement after the final CTE: an explicit parenthesised body or a writing keyword.
function writesStatement(sql: string, start: number, end: number, depth: number): boolean {
  const pos = skipWhitespace(sql, start, end);
  if (pos < end && sql[pos] === '(') {
    const closeMain = findMatchingParen(sql, pos, end);
    return closeMain !== -1 && hasWriteStatement(sql, pos + 1, closeMain, depth + 1);
  }
  const keyword = readWord(sql, pos, end);
  return !!keyword && WRITE_KEYWORDS.has(keyword.word);
}

function isWithWrite(sql: string, start: number, end: number, depth: number): boolean {
  if (depth > MAX_SQL_NESTING) return false;
  const main = scanWithClause(sql, start, end, depth);
  return typeof main === 'number' ? writesStatement(sql, main, end, depth) : main;
}

function hasWriteStatement(sql: string, start: number, end: number, depth: number): boolean {
  if (depth > MAX_SQL_NESTING) return false;
  let pos = start;
  while (pos < end) {
    pos = skipStatementPrefix(sql, pos, end);
    if (pos >= end) return false;
    if (sql[pos] === '(') {
      const closeParen = findMatchingParen(sql, pos, end);
      if (closeParen === -1) return false;
      if (hasWriteStatement(sql, pos + 1, closeParen, depth + 1)) return true;
      pos = skipToNextStatement(sql, closeParen + 1, end);
      continue;
    }
    const keyword = readWord(sql, pos, end);
    if (!keyword) {
      pos = skipToNextStatement(sql, pos, end);
      continue;
    }
    if (WRITE_KEYWORDS.has(keyword.word)) return true;
    if (keyword.word === 'with' && isWithWrite(sql, keyword.next, end, depth + 1)) return true;
    pos = skipToNextStatement(sql, keyword.next, end);
  }
  return false;
}

/**
 * Whether SQL text writes: any top-level statement is an INSERT, UPDATE, DELETE, MERGE or MySQL
 * REPLACE, or a `WITH` query whose statement or CTE modifies data. A read statement before a write
 * does not hide it; comments, literals and quoted identifiers are masked before classification.
 */
function isWriteSql(sql: string, mysql = false): boolean {
  if (WRITE_STATEMENT.test(sql.trimStart())) return true;
  const masked = maskSql(sql, mysql);
  return hasWriteStatement(masked, 0, masked.length, 0);
}

function isAmbient(name: Node, checker: CheckerAdapter): boolean {
  const declarations = checker.getSymbolAtLocation(name)?.declarations;
  return !!declarations?.length && declarations.every((declaration) => declaration.getSourceFile().isDeclarationFile);
}

function outermostWrapper(node: Node): Node {
  let current = node;
  while (current.parent && (ts.isParenthesizedExpression(current.parent) || ts.isAsExpression(current.parent))) {
    current = current.parent;
  }
  return current;
}

function isAwaited(node: Node): boolean {
  const current = outermostWrapper(node);
  return !!current.parent && ts.isAwaitExpression(current.parent);
}

function isBuiltInPromise(receiver: Expression, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(receiver)) return receiver.text === 'Promise' && isAmbient(receiver, checker);
  return (
    ts.isPropertyAccessExpression(receiver) &&
    receiver.name.text === 'Promise' &&
    isUnshadowedGlobal(ts.skipOuterExpressions(receiver.expression), 'globalThis', checker) &&
    isAmbient(receiver.name, checker)
  );
}

// Promise.all and Promise.allSettled on the built-in Promise.
function isJoiningAggregate(call: Node, checker: CheckerAdapter): call is CallExpression {
  if (!ts.isCallExpression(call)) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    JOINING_AGGREGATES.has(callee.name.text) &&
    isBuiltInPromise(ts.skipOuterExpressions(callee.expression), checker)
  );
}

// The inline callback that returns `node`, as its arrow body or from a return statement.
function returningCallback(node: Node): Node | undefined {
  const current = outermostWrapper(node);
  const parent = current.parent;
  if (ts.isArrowFunction(parent) && parent.body === current) return parent;
  if (!ts.isReturnStatement(parent)) return;
  const callback = ts.findAncestor(parent, (ancestor) => ts.isFunctionLike(ancestor));
  return callback && (ts.isArrowFunction(callback) || (ts.isFunctionExpression(callback) && !callback.asteriskToken))
    ? callback
    : undefined;
}

// The `items.map(callback)` call whose callback returns `node`.
function mappedCall(node: Node, checker: CheckerAdapter): CallExpression | undefined {
  const callback = returningCallback(node);
  if (!callback) return;
  const wrapped = outermostWrapper(callback);
  const map = wrapped.parent;
  if (!ts.isCallExpression(map) || map.arguments[0] !== wrapped) return;
  const callee = ts.skipOuterExpressions(map.expression);
  return ts.isPropertyAccessExpression(callee) && callee.name.text === 'map' && isStandardArrayCall(map, checker)
    ? map
    : undefined;
}

// The aggregate a promise is handed to: an element of its array, or the result of a `map` over it.
function joiningAggregate(node: Node, checker: CheckerAdapter): CallExpression | undefined {
  const current = outermostWrapper(node);
  const joined = ts.isArrayLiteralExpression(current.parent) ? current.parent : mappedCall(node, checker);
  if (!joined) return;
  const spread = outermostWrapper(joined).parent;
  const container = ts.isSpreadElement(spread) && ts.isArrayLiteralExpression(spread.parent) ? spread.parent : joined;
  const aggregate = outermostWrapper(container).parent;
  if (!isJoiningAggregate(aggregate, checker)) return;
  return aggregate.arguments[0] === outermostWrapper(container) ? aggregate : undefined;
}

// The node that consumes `const pending = write()` by awaiting, returning, or joining it.
function awaitedThroughLocal(
  node: Node,
  checker: CheckerAdapter,
  isReturnedFromTransaction: (node: Node) => boolean,
  visited: Set<Node>,
): Node | undefined {
  const current = outermostWrapper(node);
  // One consumer search per binding: a shared promise tree such as `Promise.all([p, p])` chains is
  // searched once per node instead of once per reference, which otherwise grows exponentially.
  if (visited.has(current)) return;
  const declaration = current.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== current) return;
  if (!ts.isIdentifier(declaration.name) || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  visited.add(current);
  const symbol = checker.getSymbolAtLocation(declaration.name);
  const scope = ts.findAncestor(declaration, (ancestor) => ts.isFunctionLike(ancestor) || ts.isSourceFile(ancestor));
  if (!symbol || !scope) return;
  const name = declaration.name.text;
  return (function visit(child: Node): Node | undefined {
    if (child !== scope && ts.isFunctionLike(child)) return;
    if (
      ts.isIdentifier(child) &&
      child.text === name &&
      child !== declaration.name &&
      checker.getSymbolAtLocation(child) === symbol
    ) {
      if (isAwaited(child)) return outermostWrapper(child).parent;
      if (isReturned(child) && isReturnedFromTransaction(child)) return child;
      const chained = promiseChainConsumer(child, checker, isReturnedFromTransaction, visited);
      if (chained) return chained;
      const joined = joinedAggregateConsumer(child, checker, isReturnedFromTransaction, visited);
      if (joined) return joined;
    }
    return ts.forEachChild(child, visit);
  })(scope);
}

// The caller of a promise-chain step on the local: `await pending.catch(...)` waits through the
// chain's own result, which is the promise the caller holds.
function promiseChainConsumer(
  identifier: Node,
  checker: CheckerAdapter,
  isReturnedFromTransaction: (node: Node) => boolean,
  visited: Set<Node>,
): Node | undefined {
  const receiver = outermostWrapper(identifier);
  const access = receiver.parent;
  if (
    !ts.isPropertyAccessExpression(access) ||
    receiver !== access.expression ||
    !PROMISE_CHAIN_METHODS.has(access.name.text)
  )
    return;
  const callee = outermostWrapper(access);
  const invocation = callee.parent;
  if (!ts.isCallExpression(invocation) || callee !== invocation.expression) return;
  return awaitedWorkConsumer(promiseChainResult(invocation), checker, isReturnedFromTransaction, visited);
}

// Promise chaining keeps the aggregate's outcome in the promise that the caller waits for.
function promiseChainResult(aggregate: CallExpression): CallExpression {
  let result = aggregate;
  for (;;) {
    const receiver = outermostWrapper(result);
    const access = receiver.parent;
    if (
      !ts.isPropertyAccessExpression(access) ||
      receiver !== access.expression ||
      !PROMISE_CHAIN_METHODS.has(access.name.text)
    )
      return result;
    const callee = outermostWrapper(access);
    const invocation = callee.parent;
    if (!ts.isCallExpression(invocation) || callee !== invocation.expression) return result;
    result = invocation;
  }
}

function joinedAggregateConsumer(
  node: Node,
  checker: CheckerAdapter,
  isReturnedFromTransaction: (node: Node) => boolean,
  visited: Set<Node>,
): Node | undefined {
  const aggregate = joiningAggregate(node, checker);
  return aggregate && awaitedWorkConsumer(promiseChainResult(aggregate), checker, isReturnedFromTransaction, visited);
}

/**
 * The await or returned expression where a transaction waits for a promise: directly awaited,
 * returned by the transaction callback, joined into an awaited aggregate, or stored in a const
 * that is awaited later.
 */
function awaitedWorkConsumer(
  node: Node,
  checker: CheckerAdapter,
  isReturnedFromTransaction: (node: Node) => boolean,
  visited: Set<Node> = new Set(),
): Node | undefined {
  if (isAwaited(node)) return outermostWrapper(node).parent;
  if (isReturned(node) && isReturnedFromTransaction(node)) return node;
  return (
    joinedAggregateConsumer(node, checker, isReturnedFromTransaction, visited) ??
    awaitedThroughLocal(node, checker, isReturnedFromTransaction, visited)
  );
}

function isReturned(node: Node): boolean {
  const current = outermostWrapper(node);
  const parent = current.parent;
  return ts.isReturnStatement(parent) || (ts.isArrowFunction(parent) && parent.body === current);
}

// A function the enclosing function returns, directly or through a local it returns, runs after it.
function isReturnedFunction(fn: Node, checker: CheckerAdapter): boolean {
  if (isReturned(fn)) return true;
  const name = functionName(fn);
  const scope = name && ts.findAncestor(outermostWrapper(fn).parent, (ancestor) => ts.isFunctionLike(ancestor));
  const symbol = name && checker.getSymbolAtLocation(name);
  if (!name || !scope || !symbol) return false;
  return !!(function visit(child: Node): true | undefined {
    if (child !== scope && ts.isFunctionLike(child)) return;
    if (
      ts.isIdentifier(child) &&
      child.text === name.text &&
      child !== name &&
      isReturned(child) &&
      checker.getSymbolAtLocation(child) === symbol
    )
      return true;
    return ts.forEachChild(child, visit);
  })(scope);
}

/** A property name as written: `key`, `'key'` or `['key']`; undefined when computed from a value. */
function propertyKey(name: Node): string | undefined {
  if (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) return name.text;
  if (ts.isComputedPropertyName(name) && ts.isStringLiteralLike(name.expression)) return name.expression.text;
}

// The name a function is declared under: `function work() {}` or `const work = async () => {}`.
function functionName(fn: Node): Identifier | undefined {
  if (ts.isFunctionDeclaration(fn)) return fn.name;
  const holder = outermostWrapper(fn).parent;
  if (!ts.isVariableDeclaration(holder) || holder.initializer !== outermostWrapper(fn)) return;
  if (!(holder.parent.flags & ts.NodeFlags.Const)) return;
  return ts.isIdentifier(holder.name) ? holder.name : undefined;
}

/** The local function a callback argument names: `db.transaction(work)` with `work` declared above. */
function namedFunction(argument: Expression, checker: CheckerAdapter): TransactionCallback | undefined {
  const name = ts.skipOuterExpressions(argument);
  if (!ts.isIdentifier(name)) return;
  for (const declaration of checker.getSymbolAtLocation(name)?.declarations ?? []) {
    if (declaration.getSourceFile().isDeclarationFile) return;
    const fn = ts.isVariableDeclaration(declaration)
      ? declaration.initializer && ts.skipOuterExpressions(declaration.initializer)
      : declaration;
    if (
      fn &&
      (ts.isFunctionDeclaration(fn) || ts.isArrowFunction(fn) || ts.isFunctionExpression(fn)) &&
      fn.body &&
      functionName(fn)
    )
      return fn;
  }
}

const unusedLocalFunctions = new WeakMap<Node, boolean>();

// The local binding of a function for reachability: `function work() {}`, or a variable initializer.
// Unlike `functionName` this accepts mutable bindings, since any reassignment is an outside reference.
function localBindingName(fn: SignatureDeclaration): Identifier | undefined {
  if (ts.isFunctionDeclaration(fn)) return fn.name;
  const holder = outermostWrapper(fn).parent;
  return ts.isVariableDeclaration(holder) && holder.initializer === outermostWrapper(fn) && ts.isIdentifier(holder.name)
    ? holder.name
    : undefined;
}

// Module-level functions may be invoked by consumers. A local function can only be reached through a
// reference to its binding, a self-reference does not supply that initial entry, and a reference from
// an unused local function is not reachable either: `dead` mentioning `inner` does not make it used.
const unusedLocalInProgress = new WeakSet<Node>();

function referenceInUnusedFunction(reference: Node, checker: CheckerAdapter): boolean {
  const owner = ts.findAncestor(reference.parent, (ancestor) => ts.isFunctionLike(ancestor));
  return !!owner && isUnusedLocalFunction(owner, checker);
}

function isUnusedLocalFunction(fn: SignatureDeclaration, checker: CheckerAdapter): boolean {
  const known = unusedLocalFunctions.get(fn);
  if (known !== undefined) return known;
  // Mutually referencing local functions: assume the cycle is reachable rather than recurse forever.
  if (unusedLocalInProgress.has(fn)) return false;
  unusedLocalInProgress.add(fn);
  try {
    const name = localBindingName(fn);
    const scope = name && ts.findAncestor(outermostWrapper(fn).parent, ts.isBlock);
    const unused = !!(
      name &&
      scope &&
      checker.getSymbolAtLocation(name) &&
      referencesOf(name, scope, checker).every(
        (reference) =>
          (reference.pos >= fn.pos && reference.end <= fn.end) || referenceInUnusedFunction(reference, checker),
      )
    );
    unusedLocalFunctions.set(fn, unused);
    return unused;
  } finally {
    unusedLocalInProgress.delete(fn);
  }
}

function isInUnusedLocalFunction(call: CallExpression, checker: CheckerAdapter): boolean {
  const owner = ts.findAncestor(call.parent, (ancestor) => ts.isFunctionLike(ancestor));
  return !!owner && isUnusedLocalFunction(owner, checker);
}

const passingCalls = new WeakMap<Node, CallExpression[]>();

/** The calls in a named function's scope that pass it as an argument by name. */
function callsPassingFunction(fn: FunctionLikeDeclaration, checker: CheckerAdapter): CallExpression[] {
  const known = passingCalls.get(fn);
  if (known) return known;
  const calls: CallExpression[] = [];
  const name = functionName(fn);
  const scope =
    name &&
    ts.findAncestor(outermostWrapper(fn).parent, (ancestor) => ts.isBlock(ancestor) || ts.isSourceFile(ancestor));
  if (name && scope)
    (function visit(node: Node): void {
      if (
        ts.isCallExpression(node) &&
        node.arguments.some(
          (argument) =>
            ts.isIdentifier(argument) && argument.text === name.text && namedFunction(argument, checker) === fn,
        ) &&
        !isInUnusedLocalFunction(node, checker)
      )
        calls.push(node);
      ts.forEachChild(node, visit);
    })(scope);
  passingCalls.set(fn, calls);
  return calls;
}

// A template span's contribution to the SQL text: a literal interpolation is joined as its own text, so
// a quoted comment marker such as ${'--'} masks the rest of the statement the way the database reads it.
// An unresolved value stays a parameter placeholder: the checker cannot know what text it supplies.
function spanSqlText(expression: Expression): string {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isStringLiteralLike(value)) return value.text;
  return (ts.isTemplateExpression(value) ? staticSqlText(value) : undefined) ?? '$1';
}

function staticSqlText(expression: Expression | undefined): string | undefined {
  if (!expression) return;
  const value = ts.skipOuterExpressions(expression);
  if (ts.isStringLiteralLike(value)) return value.text;
  if (ts.isTemplateExpression(value)) {
    return (
      value.head.text +
      value.templateSpans.map((span) => `${spanSqlText(span.expression)}${span.literal.text}`).join('')
    );
  }
}

export {
  awaitedWorkConsumer,
  callsPassingFunction,
  isAmbient,
  isAwaited,
  isReturned,
  isReturnedFunction,
  isUnusedLocalFunction,
  isWriteSql,
  localBindingName,
  maskSql,
  namedFunction,
  outermostWrapper,
  propertyKey,
  staticSqlText,
};
export type { TransactionCallback };
