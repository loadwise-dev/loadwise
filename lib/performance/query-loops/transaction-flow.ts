import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { referencesOf } from '../../security/auth-crypto/shared.js';
import { isStandardArrayCall } from '../collections/repeated.js';
import { ts } from '../engine/compiler.js';
import { stripSqlCommentsAndLiterals } from '../request/sql-select-star.js';
import type { CallExpression, Expression, FunctionLikeDeclaration, Identifier, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// Aggregates that wait for every promise they are given.
const JOINING_AGGREGATES = new Set(['all', 'allSettled']);
const PROMISE_CHAIN_METHODS = new Set(['then', 'catch', 'finally']);
const WRITE_PREFIX = /^\s*(?:insert\b|update\b|delete\b|merge\b|replace\b|with\b|\/\*|--|#|;)/i;
const WRITE_STATEMENT = /^(?:insert|update|delete|merge|replace)\b/i;
// A data-modifying statement after a `WITH` list; quoted text is blanked out before matching.
const SQL_IDENT = String.raw`[\w."\`]+`;
const CTE_UPDATE_TARGET = String.raw`(?:only\s+)?${SQL_IDENT}(?:\s*\*)?(?:\s+(?:as\s+)?${SQL_IDENT})?`;
const CTE_UPDATE_JOIN = String.raw`(?:\s*,\s*${SQL_IDENT}(?:\s+(?:as\s+)?${SQL_IDENT})?|\s+(?:(?:inner|left|right|cross|full|natural|straight_)?\s*(?:outer\s+)?join|straight_join)\s+${SQL_IDENT}(?:\s+(?:as\s+)?${SQL_IDENT})?(?:\s+(?:on|using)\b[^;]*?)?)`;
const CTE_WRITE = new RegExp(
  String.raw`\b(?:insert\s+into|delete\s+from|merge\s+into|replace\s+into|update\s+${CTE_UPDATE_TARGET}(?:${CTE_UPDATE_JOIN}+)?\s+set)\b`,
  'i',
);
const MYSQL_SQL_NOISE =
  /--(?=\s)[^\r\n]*|#[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:\\[\s\S]|''|[^'\\])*'|"(?:""|\\[\s\S]|[^"\\])*"|`(?:``|[^`])*`/g;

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

/**
 * Whether SQL text writes: an INSERT, UPDATE, DELETE, MERGE or MySQL REPLACE statement after any
 * leading comments, or a `WITH` query whose statement or CTE modifies data.
 */
function isWriteSql(sql: string, mysql = false): boolean {
  if (!WRITE_PREFIX.test(sql)) return false;
  if (WRITE_STATEMENT.test(sql.trimStart())) return true;
  const statement = maskSql(sql, mysql)
    .trimStart()
    .replace(/^(?:;\s*)+/, '');
  if (WRITE_STATEMENT.test(statement)) return true;
  return /^with\b/i.test(statement) && CTE_WRITE.test(statement);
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
  return callback && (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) ? callback : undefined;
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
): Node | undefined {
  const current = outermostWrapper(node);
  const declaration = current.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== current) return;
  if (!ts.isIdentifier(declaration.name) || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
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
      const joined = joinedAggregateConsumer(child, checker, isReturnedFromTransaction);
      if (joined) return joined;
    }
    return ts.forEachChild(child, visit);
  })(scope);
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
): Node | undefined {
  const aggregate = joiningAggregate(node, checker);
  return aggregate && awaitedWorkConsumer(promiseChainResult(aggregate), checker, isReturnedFromTransaction);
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
): Node | undefined {
  if (isAwaited(node)) return outermostWrapper(node).parent;
  if (isReturned(node) && isReturnedFromTransaction(node)) return node;
  return (
    joinedAggregateConsumer(node, checker, isReturnedFromTransaction) ??
    awaitedThroughLocal(node, checker, isReturnedFromTransaction)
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
function namedFunction(argument: Expression, checker: CheckerAdapter): FunctionLikeDeclaration | undefined {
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

function isInUnusedLocalFunction(call: CallExpression, checker: CheckerAdapter): boolean {
  const owner = ts.findAncestor(call.parent, ts.isFunctionLike);
  if (!owner) return false;
  const known = unusedLocalFunctions.get(owner);
  if (known !== undefined) return known;

  const name = functionName(owner);
  const scope = name && ts.findAncestor(outermostWrapper(owner).parent, ts.isBlock);
  // Module-level functions may be invoked by consumers. A local function can only be reached through
  // a reference to its binding, and a self-reference does not supply that initial entry.
  const unused = !!(
    name &&
    scope &&
    checker.getSymbolAtLocation(name) &&
    referencesOf(name, scope, checker).every((reference) => reference.pos >= owner.pos && reference.end <= owner.end)
  );
  unusedLocalFunctions.set(owner, unused);
  return unused;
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

function staticSqlText(expression: Expression | undefined): string | undefined {
  if (!expression) return;
  const value = ts.skipOuterExpressions(expression);
  if (ts.isStringLiteralLike(value)) return value.text;
  if (ts.isTemplateExpression(value)) {
    return value.head.text + value.templateSpans.map((span) => `$1${span.literal.text}`).join('');
  }
}

export {
  awaitedWorkConsumer,
  callsPassingFunction,
  isAmbient,
  isAwaited,
  isReturned,
  isReturnedFunction,
  isWriteSql,
  maskSql,
  namedFunction,
  outermostWrapper,
  propertyKey,
  staticSqlText,
};
