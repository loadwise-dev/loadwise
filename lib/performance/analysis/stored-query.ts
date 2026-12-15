// Track local lazy query handles only through immutable bindings in the same block.
import { ts } from '../../shared/analysis/compiler.js';
import { outerParentheses } from './call-syntax.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Identifier,
  Node,
  Statement,
  VariableDeclaration,
  VariableStatement,
} from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';

type CallbackKind = 'unrelated' | 'returns' | 'consumes' | 'escapes';
type CallbackFunction = ArrowFunction | FunctionDeclaration | FunctionExpression;
type StepOutcome = 'read' | 'escaped' | 'continue';

interface TrackingContext {
  checker: CheckerAdapter;
  aliases: Set<SymbolAdapter>;
  callbacks: Map<SymbolAdapter, 'returns' | 'consumes'>;
  // The names of the tracked symbols, so other identifiers skip the checker.
  names: Set<string>;
  consumes: (reference: Node) => boolean;
}

function addAlias(ctx: TrackingContext, alias: SymbolAdapter): void {
  ctx.aliases.add(alias);
  ctx.names.add(alias.name);
}

function constDeclarationInfo(declaration: VariableDeclaration) {
  if (!declaration.initializer || !ts.isIdentifier(declaration.name)) return;
  return { name: declaration.name, value: ts.skipOuterExpressions(declaration.initializer) };
}

function isConstStatement(node: Node): node is VariableStatement {
  return ts.isVariableStatement(node) && Boolean(node.declarationList.flags & ts.NodeFlags.Const);
}

function invokedFunctionCall(node: Node): CallExpression | undefined {
  const fn = outerParentheses(node);
  return ts.isCallExpression(fn.parent) && fn.parent.expression === fn ? fn.parent : undefined;
}

const RENDERING_STEPS = new Set(['compile', 'toSQL', 'toQuery', 'toString']);

function isGeneratorFunction(node: Node): boolean {
  return (
    (ts.isFunctionExpression(node) || ts.isFunctionDeclaration(node) || ts.isMethodDeclaration(node)) &&
    node.asteriskToken !== undefined
  );
}

// The statement an identifier runs inside, so a read under `if`, `try` or a loop is judged by its own
// statement instead of the enclosing block statement.
function enclosingStatement(node: Node): Statement | undefined {
  return ts.findAncestor(node, (ancestor) => ts.isStatement(ancestor));
}

function isEagerChain(reference: Node, boundary: Node): boolean {
  let child: Node = reference;
  for (let node = reference.parent; node !== boundary; child = node, node = node.parent) {
    if (!node) return false;
    if (ts.isFunctionLike(node)) {
      if (!invokedFunctionCall(node) || isGeneratorFunction(node)) return false;
      continue;
    }
    if (ts.isConditionalExpression(node)) return false;
    if (ts.isBinaryExpression(node)) {
      const operator = node.operatorToken.kind;
      if (
        operator === ts.SyntaxKind.AmpersandAmpersandToken ||
        operator === ts.SyntaxKind.BarBarToken ||
        operator === ts.SyntaxKind.QuestionQuestionToken ||
        operator === ts.SyntaxKind.QuestionQuestionEqualsToken ||
        operator === ts.SyntaxKind.BarBarEqualsToken ||
        operator === ts.SyntaxKind.AmpersandAmpersandEqualsToken
      ) {
        return false;
      }
    }
  }
  return !ts.isForOfStatement(boundary) || (boundary.awaitModifier !== undefined && child === boundary.expression);
}

// Statements whose expression is evaluated as written, so a handle reached through one runs there.
function isEagerForm(statement: Statement): boolean {
  return (
    ts.isExpressionStatement(statement) ||
    ts.isVariableStatement(statement) ||
    ts.isReturnStatement(statement) ||
    (ts.isForOfStatement(statement) && statement.awaitModifier !== undefined)
  );
}

function eagerReference(reference: Node, boundary: Statement): boolean {
  const inner = enclosingStatement(reference);
  if (!inner || !isEagerForm(inner)) return false;
  return isEagerChain(reference, boundary);
}

function isLocalConfigurationCall(reference: Identifier, statement: Statement): boolean {
  if (!ts.isExpressionStatement(statement)) return false;
  const start = outerParentheses(reference);
  let end = start;
  while (ts.isPropertyAccessExpression(end.parent) && end.parent.expression === end) {
    const access = end.parent;
    if (!ts.isCallExpression(access.parent) || access.parent.expression !== access) break;
    end = outerParentheses(access.parent);
  }
  return end !== start && end === ts.skipOuterExpressions(statement.expression);
}

function chainInfo(expr: Expression): { root: Identifier; rendering: boolean } | undefined {
  let current: Expression = ts.skipOuterExpressions(expr);
  let rendering = false;
  while (ts.isCallExpression(current)) {
    const callee = ts.skipOuterExpressions(current.expression);
    if (!ts.isPropertyAccessExpression(callee)) return;
    if (RENDERING_STEPS.has(callee.name.text)) rendering = true;
    current = ts.skipOuterExpressions(callee.expression);
  }
  return ts.isIdentifier(current) ? { root: current, rendering } : undefined;
}

function returnedExpression(fn: CallbackFunction): Expression | undefined {
  if (!fn.body || !ts.isBlock(fn.body)) return fn.body ? ts.skipOuterExpressions(fn.body) : undefined;
  if (fn.body.statements.length !== 1) return;
  const only = fn.body.statements[0];
  return ts.isReturnStatement(only) && only.expression ? ts.skipOuterExpressions(only.expression) : undefined;
}

function matchesAlias(identifier: Identifier, ctx: TrackingContext): boolean {
  if (!ctx.names.has(identifier.text)) return false;
  const target = ctx.checker.getSymbolAtLocation(identifier);
  return target !== undefined && ctx.aliases.has(target);
}

function classifyCallback(fn: CallbackFunction, ctx: TrackingContext): CallbackKind {
  if (!fn.body) return 'escapes';
  let hasAlias = false;
  const detectAlias = (node: Node): true | undefined => {
    if (ts.isIdentifier(node) && matchesAlias(node, ctx)) {
      hasAlias = true;
      return true;
    }
    return ts.forEachChild(node, detectAlias);
  };
  detectAlias(fn.body);
  if (!hasAlias) return 'unrelated';
  if (isGeneratorFunction(fn)) return 'escapes';

  const returned = returnedExpression(fn);
  if (returned && ts.isIdentifier(returned) && matchesAlias(returned, ctx)) {
    const hasOtherAlias = (node: Node): true | undefined =>
      node !== returned && ts.isIdentifier(node) && matchesAlias(node, ctx)
        ? true
        : ts.forEachChild(node, hasOtherAlias);
    if (!hasOtherAlias(fn.body)) return 'returns';
  }

  let consumed = false;
  if (!ts.isBlock(fn.body)) {
    const escapes = (node: Node): true | undefined => {
      if (ts.isIdentifier(node) && matchesAlias(node, ctx)) {
        if (!isEagerChain(node, fn) || !ctx.consumes(node)) return true;
        consumed = true;
      }
      return ts.forEachChild(node, escapes);
    };
    return !escapes(fn.body) && consumed ? 'consumes' : 'escapes';
  }

  let returns = false;
  for (const stmt of fn.body.statements) {
    let stmtConsumed = false;
    let stmtReturned = false;
    const escapes = (node: Node): true | undefined => {
      if (ts.isIdentifier(node) && matchesAlias(node, ctx)) {
        if (ts.isReturnStatement(stmt) && stmt.expression && ts.skipOuterExpressions(stmt.expression) === node) {
          stmtReturned = true;
          return undefined;
        }
        if (!eagerReference(node, stmt) || !ctx.consumes(node)) return true;
        stmtConsumed = true;
      }
      return ts.forEachChild(node, escapes);
    };
    if (escapes(stmt)) return 'escapes';
    if (stmtConsumed) consumed = true;
    if (stmtReturned) returns = true;
  }
  if (consumed) return 'consumes';
  return returns ? 'returns' : 'escapes';
}

function registerCallback(name: Identifier | undefined, fn: CallbackFunction, ctx: TrackingContext): void {
  const kind = classifyCallback(fn, ctx);
  // A capture that only runs when the callback is invoked stays deferred, so later direct reads of the
  // handle are still tracked.
  if (kind === 'escapes' || kind === 'unrelated' || !name) return;
  const symbol = ctx.checker.getSymbolAtLocation(name);
  if (!symbol) return;
  ctx.callbacks.set(symbol, kind);
  ctx.names.add(symbol.name);
}

function consumesReference(node: Identifier, stmt: Statement, consumes: (reference: Node) => boolean): boolean {
  if (consumes(node)) return true;
  for (let current = node.parent; current !== stmt; current = current.parent) {
    if (!ts.isArrowFunction(current) && !ts.isFunctionExpression(current)) continue;
    const iife = invokedFunctionCall(current);
    if (!iife) return false;
    if (returnedExpression(current) === node && consumes(iife)) return true;
  }
  return false;
}

function checkIdentifierUse(node: Identifier, stmt: Statement, ctx: TrackingContext): StepOutcome {
  if (!ctx.names.has(node.text)) return 'continue';
  const inner = enclosingStatement(node) ?? stmt;
  const target = ctx.checker.getSymbolAtLocation(node);
  if (target && ctx.aliases.has(target)) {
    if (eagerReference(node, stmt) && consumesReference(node, stmt, ctx.consumes)) return 'read';
    // A standalone chain is configuration unless it consumes: `handle.toArray()` executes, while
    // `handle.where(...)` only reshapes the pending query.
    return isLocalConfigurationCall(node, inner) ? 'continue' : 'escaped';
  }
  const kind = target ? ctx.callbacks.get(target) : undefined;
  if (!kind) return 'continue';
  const fnCall = invokedFunctionCall(node);
  if (!fnCall || !eagerReference(node, stmt)) return 'escaped';
  return kind === 'consumes' || ctx.consumes(fnCall) ? 'read' : 'escaped';
}

function processNode(root: Node, stmt: Statement, ctx: TrackingContext): StepOutcome {
  let read = false;
  const escapes = (node: Node): true | undefined => {
    if (ts.isIdentifier(node)) {
      const outcome = checkIdentifierUse(node, stmt, ctx);
      if (outcome === 'escaped') return true;
      if (outcome === 'read') read = true;
    }
    return ts.forEachChild(node, escapes);
  };
  if (escapes(root)) return 'escaped';
  return read ? 'read' : 'continue';
}

function tryDerivedAlias(name: Identifier, value: CallExpression, ctx: TrackingContext): StepOutcome | undefined {
  const chain = chainInfo(value);
  if (!chain || !matchesAlias(chain.root, ctx) || ctx.consumes(chain.root)) return;
  const checkArgs = (node: Node): true | undefined =>
    node !== chain.root && ts.isIdentifier(node) && matchesAlias(node, ctx) ? true : ts.forEachChild(node, checkArgs);
  if (checkArgs(value)) return 'escaped';
  if (chain.rendering) return 'continue';
  const alias = ctx.checker.getSymbolAtLocation(name);
  if (!alias) return 'escaped';
  addAlias(ctx, alias);
  return 'continue';
}

// A call to a callback that returns the handle hands the handle on, so `const later = reopen()` keeps
// tracking until `later` is read or escapes.
function tryCallbackAlias(name: Identifier, value: CallExpression, ctx: TrackingContext): StepOutcome | undefined {
  const callee = outerParentheses(value.expression);
  if (!ts.isIdentifier(callee)) return;
  const symbol = ctx.checker.getSymbolAtLocation(callee);
  if (!symbol || ctx.callbacks.get(symbol) !== 'returns') return;
  const checkArgs = (node: Node): true | undefined =>
    node !== callee && ts.isIdentifier(node) && matchesAlias(node, ctx) ? true : ts.forEachChild(node, checkArgs);
  if (checkArgs(value)) return 'escaped';
  const alias = ctx.checker.getSymbolAtLocation(name);
  if (!alias) return 'escaped';
  addAlias(ctx, alias);
  return 'continue';
}

function processConstDeclarator(declarator: VariableDeclaration, stmt: Statement, ctx: TrackingContext): StepOutcome {
  const binding = constDeclarationInfo(declarator);
  if (!binding) return processNode(declarator, stmt, ctx);

  if (ts.isIdentifier(binding.value) && matchesAlias(binding.value, ctx)) {
    const alias = ctx.checker.getSymbolAtLocation(binding.name);
    if (!alias) return 'escaped';
    addAlias(ctx, alias);
    return 'continue';
  }

  if (ts.isCallExpression(binding.value)) {
    const derived = tryDerivedAlias(binding.name, binding.value, ctx);
    if (derived) return derived;
    const fromCallback = tryCallbackAlias(binding.name, binding.value, ctx);
    if (fromCallback) return fromCallback;
  }

  if (ts.isArrowFunction(binding.value) || ts.isFunctionExpression(binding.value)) {
    const kind = classifyCallback(binding.value, ctx);
    if (kind !== 'unrelated') {
      registerCallback(binding.name, binding.value, ctx);
      return 'continue';
    }
  }

  return processNode(declarator, stmt, ctx);
}

function processConstList(
  declarations: readonly VariableDeclaration[],
  stmt: Statement,
  ctx: TrackingContext,
): StepOutcome {
  for (const declarator of declarations) {
    const outcome = processConstDeclarator(declarator, stmt, ctx);
    if (outcome !== 'continue') return outcome;
  }
  return 'continue';
}

function forAwaitCursor(reference: Node): boolean {
  const outer = outerParentheses(reference);
  return (
    ts.isForOfStatement(outer.parent) && outer.parent.awaitModifier !== undefined && outer.parent.expression === outer
  );
}

function isTerminalStatement(stmt: Statement): boolean {
  return (
    ts.isReturnStatement(stmt) || ts.isThrowStatement(stmt) || ts.isBreakStatement(stmt) || ts.isContinueStatement(stmt)
  );
}

function storedQueryRuns(
  call: CallExpression,
  checker: CheckerAdapter,
  consumes: (reference: Node) => boolean,
): boolean {
  const outer = outerParentheses(call);
  const declaration = outer.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== outer) return false;
  const declarationList = declaration.parent;
  if (!ts.isVariableDeclarationList(declarationList) || !(declarationList.flags & ts.NodeFlags.Const)) return false;
  const statement = declarationList.parent;
  const info = constDeclarationInfo(declaration);
  if (!info || info.value !== call || !ts.isVariableStatement(statement) || !ts.isBlock(statement.parent)) {
    return false;
  }
  const symbol = checker.getSymbolAtLocation(info.name);
  if (!symbol) return false;

  const ctx: TrackingContext = { checker, aliases: new Set(), callbacks: new Map(), names: new Set(), consumes };
  addAlias(ctx, symbol);
  const sameStmtIndex = declarationList.declarations.indexOf(declaration);
  const siblingOutcome = processConstList(declarationList.declarations.slice(sameStmtIndex + 1), statement, ctx);
  if (siblingOutcome !== 'continue') return siblingOutcome === 'read';

  const statements = statement.parent.statements;
  // Function declarations hoist, so a helper declared below its call still counts as a callback.
  for (const node of statements) {
    if (ts.isFunctionDeclaration(node)) registerCallback(node.name, node, ctx);
  }
  for (const next of statements.slice(statements.indexOf(statement) + 1)) {
    if (ts.isFunctionDeclaration(next)) continue;
    const outcome = isConstStatement(next)
      ? processConstList(next.declarationList.declarations, next, ctx)
      : processNode(next, next, ctx);
    if (outcome !== 'continue') return outcome === 'read';
    if (isTerminalStatement(next)) return false;
  }
  return false;
}

function cursorChain(node: Node, methods: ReadonlySet<string>) {
  let end = node;
  while (ts.isPropertyAccessExpression(end.parent) && end.parent.expression === end) {
    const access = end.parent;
    if (!ts.isCallExpression(access.parent) || access.parent.expression !== access) break;
    end = access.parent;
    if (methods.has(access.name.text)) return { end, read: true };
  }
  return { end, read: false };
}

function storedMongoCursorRuns(call: CallExpression, checker: CheckerAdapter, methods: ReadonlySet<string>): boolean {
  return (
    forAwaitCursor(call) ||
    storedQueryRuns(call, checker, (reference) => cursorChain(reference, methods).read || forAwaitCursor(reference))
  );
}

function mongoCursorRuns(call: CallExpression, checker: CheckerAdapter, methods: ReadonlySet<string>): boolean {
  const chain = cursorChain(call, methods);
  return chain.read || (ts.isCallExpression(chain.end) && storedMongoCursorRuns(chain.end, checker, methods));
}

export { mongoCursorRuns, storedMongoCursorRuns, storedQueryRuns };
