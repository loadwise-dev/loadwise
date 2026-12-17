import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  identifiersByName,
  memberAccess,
  outermostExpression,
  referencesOf,
  symbolOf,
} from '../../shared/analysis/ast-semantics.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';
import { walkSkippingFunctions } from './frontend-helpers.js';
import { isTimerGlobal } from './lifecycle-frameworks.js';
import type { CaseOrDefaultClause, Expression, Identifier, Node, ReturnStatement, Statement } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// A const object can still change. Only follow one when the listener calls are its only uses.
export function listenerOptions(argument: Expression | undefined, checker: CheckerAdapter): Expression | undefined {
  const value = argument && ts.skipOuterExpressions(argument);
  if (!value || !ts.isIdentifier(value)) return value;
  const initializer = constInitializer(value, checker);
  if (!initializer || initializer.getSourceFile() !== value.getSourceFile()) return value;
  const isolated = referencesOf(value, value.getSourceFile(), checker).every((reference) => {
    if (ts.isVariableDeclaration(reference.parent) && reference.parent.name === reference) return true;
    const options = outermostExpression(reference);
    const call = options.parent;
    return (
      ts.isCallExpression(call) &&
      call.arguments[2] === options &&
      ts.isPropertyAccessExpression(call.expression) &&
      ['addEventListener', 'removeEventListener'].includes(call.expression.name.text)
    );
  });
  return isolated ? initializer : value;
}

// Unknown options can run getters or change between registration and removal.
export function listenerCapture(options?: Expression): boolean | undefined {
  const value = options && ts.skipOuterExpressions(options);
  if (!value || value.kind === ts.SyntaxKind.FalseKeyword) return false;
  if (value.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (!ts.isObjectLiteralExpression(value)) return;
  let capture = false;
  for (const property of value.properties) {
    if (ts.isShorthandPropertyAssignment(property) && property.name.text !== 'capture') continue;
    if (!ts.isPropertyAssignment(property) || ts.isComputedPropertyName(property.name)) return;
    if (property.name.text !== 'capture') continue;
    const flag = ts.skipOuterExpressions(property.initializer);
    if (flag.kind === ts.SyntaxKind.TrueKeyword) capture = true;
    else if (flag.kind === ts.SyntaxKind.FalseKeyword) capture = false;
    else return;
  }
  return capture;
}

// A lifecycle method receives the component as this. An arrow assigned directly
// to the hook property captures its surrounding scope, unlike an arrow inside the method.
function arrowOptionOwner(node: Node): Node | undefined {
  for (let current = node.parent; current; current = current.parent) {
    if (!ts.isFunctionLike(current)) continue;
    if (!ts.isArrowFunction(current)) return;
    const owner = outermostExpression(current).parent;
    if (ts.isPropertyAssignment(owner)) return owner.parent;
  }
}

export function sameValue(
  leftExpression: Expression | undefined,
  rightExpression: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!leftExpression || !rightExpression) return false;
  const left = ts.skipOuterExpressions(leftExpression);
  const right = ts.skipOuterExpressions(rightExpression);
  if (left.kind === ts.SyntaxKind.ThisKeyword)
    return right.kind === ts.SyntaxKind.ThisKeyword && arrowOptionOwner(left) === arrowOptionOwner(right);
  if (ts.isStringLiteralLike(left) && ts.isStringLiteralLike(right)) return left.text === right.text;
  if (ts.isIdentifier(left) && ts.isIdentifier(right)) {
    const symbol = checker.getSymbolAtLocation(left);
    return !!symbol && symbol === checker.getSymbolAtLocation(right);
  }
  const leftMember = memberAccess(left);
  const rightMember = memberAccess(right);
  if (leftMember && rightMember)
    return leftMember.name === rightMember.name && sameValue(leftMember.receiver, rightMember.receiver, checker);
  return (
    ts.isElementAccessExpression(left) &&
    ts.isElementAccessExpression(right) &&
    sameValue(left.expression, right.expression, checker) &&
    sameValue(left.argumentExpression, right.argumentExpression, checker)
  );
}

// Follow named aliases only. Two separate function literals or bind calls create distinct callbacks.
export function aliasTarget(expression: Expression | undefined, checker: CheckerAdapter): Expression | undefined {
  let current = expression && ts.skipOuterExpressions(expression);
  const seen = new Set<Expression>();
  while (current && ts.isIdentifier(current) && !seen.has(current)) {
    seen.add(current);
    const value = constInitializer(current, checker);
    if (!value || !ts.isIdentifier(value)) break;
    current = value;
  }
  return current;
}

function separateCases(read: Node, clause: CaseOrDefaultClause): boolean {
  const clauses = clause.parent.clauses;
  const other = clauses.find((candidate) => candidate.pos <= read.pos && read.end <= candidate.end);
  if (!other || other === clause) return false;
  const earlier = other.pos < clause.pos ? other : clause;
  return earlier.statements.some(
    (statement) => ts.isBreakStatement(statement) || ts.isThrowStatement(statement) || ts.isReturnStatement(statement),
  );
}

function inOppositeBranch(read: Node, write: Node): boolean {
  for (let branch = write; branch.parent && !ts.isFunctionLike(branch.parent); branch = branch.parent) {
    const parent = branch.parent;
    if (ts.isCaseOrDefaultClause(parent) && separateCases(read, parent)) return true;
    if (!ts.isIfStatement(parent) || !parent.elseStatement) continue;
    const other =
      branch === parent.thenStatement
        ? parent.elseStatement
        : branch === parent.elseStatement
          ? parent.thenStatement
          : undefined;
    if (other && read.pos >= other.pos && read.end <= other.end) return true;
  }
  return false;
}

// Aliases read the original binding at their initializer. A later reassignment does
// not invalidate two snapshots that both precede it.
export function sameSnapshot(
  left: Expression | undefined,
  right: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  const first = aliasTarget(left, checker);
  const second = aliasTarget(right, checker);
  if (!first || !second || !sameValue(first, second, checker)) return false;
  if (!ts.isIdentifier(first) || !ts.isIdentifier(second) || first === second) return true;
  const start = Math.min(first.pos, second.pos);
  const end = Math.max(first.pos, second.pos);
  return !identifiersByName(first.getSourceFile())
    .get(first.text)
    ?.some(
      (reference) =>
        reference.pos > start &&
        // A saved alias in this callback predates the write itself. Separate hooks can be declared in either order.
        (reference.pos < end || (reference === first && enclosingFunction(first) === enclosingFunction(second))) &&
        ts.isAssignmentTarget(reference) &&
        symbolOf(reference, checker) === symbolOf(first, checker) &&
        !inOppositeBranch(first, reference),
    );
}

// Where an acquisition keeps its handle: `const timer = ...`, `timer = ...` or `ref.current = ...`, through casts.
export function handleTarget(acquisition: Node): Expression | undefined {
  const owner = outermostExpression(acquisition).parent;
  if (ts.isVariableDeclaration(owner) && ts.isIdentifier(owner.name)) return owner.name;
  if (ts.isBinaryExpression(owner) && owner.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return ts.skipOuterExpressions(owner.left);
}

function flagSymbol(flag: Identifier, checker: CheckerAdapter) {
  return ts.isShorthandPropertyAssignment(flag.parent)
    ? checker.getShorthandAssignmentValueSymbol(flag.parent)
    : checker.getSymbolAtLocation(flag);
}

// `{ capture }` on both calls: the flag is unknown, but it is the same unchanged variable on both sides.
function sameCaptureVariable(
  acquisitionOptions: Expression | undefined,
  releaseOptions: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  const flags = [acquisitionOptions, releaseOptions].map((options) => {
    const value = options && ts.skipOuterExpressions(options);
    if (!value || !ts.isObjectLiteralExpression(value)) return;
    if (value.properties.some((property) => ts.isSpreadAssignment(property) || ts.isMethodDeclaration(property)))
      return;
    const property = value.properties.find(
      (candidate) =>
        (ts.isShorthandPropertyAssignment(candidate) && candidate.name.text === 'capture') ||
        (ts.isPropertyAssignment(candidate) &&
          !ts.isComputedPropertyName(candidate.name) &&
          candidate.name.text === 'capture'),
    );
    if (!property) return;
    const flag = ts.isShorthandPropertyAssignment(property)
      ? property.name
      : ts.isPropertyAssignment(property) &&
          !ts.isComputedPropertyName(property.name) &&
          property.name.text === 'capture'
        ? ts.skipOuterExpressions(property.initializer)
        : undefined;
    return flag && ts.isIdentifier(flag) ? flag : undefined;
  });
  const [first, second] = flags;
  if (!first || !second) return false;
  const symbol = flagSymbol(first, checker);
  if (!symbol || symbol !== flagSymbol(second, checker)) return false;
  return referencesOf(first, first.getSourceFile(), checker).every((reference) => !ts.isAssignmentTarget(reference));
}

export function releases(acquisition: Node, method: string, release: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(release)) return false;
  if (method === 'removeEventListener') {
    if (
      !ts.isCallExpression(acquisition) ||
      !ts.isPropertyAccessExpression(acquisition.expression) ||
      !ts.isPropertyAccessExpression(release.expression) ||
      release.expression.name.text !== method
    )
      return false;
    const acquisitionOptions = listenerOptions(acquisition.arguments[2], checker);
    const releaseOptions = listenerOptions(release.arguments[2], checker);
    const capture = listenerCapture(acquisitionOptions);
    const sameCapture =
      capture === undefined
        ? sameCaptureVariable(acquisitionOptions, releaseOptions, checker)
        : capture === listenerCapture(releaseOptions);
    return (
      sameCapture &&
      sameValue(acquisition.expression.expression, release.expression.expression, checker) &&
      sameValue(acquisition.arguments[0], release.arguments[0], checker) &&
      sameSnapshot(acquisition.arguments[1], release.arguments[1], checker)
    );
  }
  const handle = handleTarget(acquisition);
  if (!handle) return false;
  if (method === 'clearInterval')
    return (
      ((ts.isIdentifier(release.expression) && release.expression.text === method) ||
        (ts.isPropertyAccessExpression(release.expression) && release.expression.name.text === method)) &&
      isTimerGlobal(release.expression, checker) &&
      sameValue(handle, release.arguments[0], checker)
    );
  return (
    ts.isPropertyAccessExpression(release.expression) &&
    release.expression.name.text === method &&
    sameValue(handle, release.expression.expression, checker)
  );
}

export interface EffectCleanup {
  body: Node;
  alwaysReturns: boolean;
  returns: ReturnStatement[];
}

export function mayExit(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  return (
    ts.isReturnStatement(node) ||
    ts.isThrowStatement(node) ||
    (ts.forEachChild(node, (child) => mayExit(child) || undefined) ?? false)
  );
}

function alwaysReturns(node: Node): boolean {
  if (ts.isReturnStatement(node)) return true;
  if (ts.isIfStatement(node))
    return !!node.elseStatement && alwaysReturns(node.thenStatement) && alwaysReturns(node.elseStatement);
  return ts.isBlock(node) && node.statements.some(alwaysReturns);
}

// Work backwards so both arms of an if share the same continuation without enumerating paths.
function disposesOnEveryPath(
  statement: Statement,
  continuation: boolean,
  matches: (expression: Expression) => boolean,
  handleGuard: (condition: Expression) => HandleGuard | undefined,
): boolean {
  if (ts.isBlock(statement))
    return statement.statements.reduceRight(
      (next, child) => disposesOnEveryPath(child, next, matches, handleGuard),
      continuation,
    );
  if (ts.isIfStatement(statement)) {
    const thenDisposes = disposesOnEveryPath(statement.thenStatement, continuation, matches, handleGuard);
    // `if (timer) clearInterval(timer)` and `if (!timer) return`: a handle that was never assigned has
    // nothing to release.
    const guard = statement.elseStatement ? undefined : handleGuard(statement.expression);
    if (guard === 'absent') return continuation;
    if (guard === 'present') return thenDisposes || continuation;
    return (
      thenDisposes &&
      (statement.elseStatement
        ? disposesOnEveryPath(statement.elseStatement, continuation, matches, handleGuard)
        : continuation)
    );
  }
  if (ts.isReturnStatement(statement)) return !!statement.expression && matches(statement.expression);
  if (ts.isExpressionStatement(statement)) return continuation || matches(statement.expression);
  return continuation && !mayExit(statement);
}

function returnedDisposes(
  expression: Expression | undefined,
  matches: (release: Expression) => boolean,
  handleGuard: (condition: Expression) => HandleGuard | undefined,
): boolean {
  if (!expression) return false;
  const disposer = ts.skipOuterExpressions(expression);
  if (ts.isConditionalExpression(disposer))
    return (
      returnedDisposes(disposer.whenTrue, matches, handleGuard) &&
      returnedDisposes(disposer.whenFalse, matches, handleGuard)
    );
  if (!ts.isArrowFunction(disposer) && !ts.isFunctionExpression(disposer)) {
    // A helper can own the resource even if its implementation is outside this callback.
    return (
      (ts.isIdentifier(disposer) && disposer.text !== 'undefined') ||
      ts.isCallExpression(disposer) ||
      ts.isPropertyAccessExpression(disposer)
    );
  }
  if (disposer.asteriskToken) return false;
  return ts.isBlock(disposer.body)
    ? disposesOnEveryPath(disposer.body, false, matches, handleGuard)
    : matches(disposer.body);
}

type HandleGuard = 'present' | 'absent';

// `handle` or `handle !== undefined` hold something to release; `!handle` or `handle === null` do not.
function handleGuardOf(condition: Expression, handle: Expression, checker: CheckerAdapter): HandleGuard | undefined {
  const test = ts.skipOuterExpressions(condition);
  if (ts.isPrefixUnaryExpression(test) && test.operator === ts.SyntaxKind.ExclamationToken) {
    const inner = handleGuardOf(test.operand, handle, checker);
    return inner && (inner === 'present' ? 'absent' : 'present');
  }
  if (!ts.isBinaryExpression(test)) return sameValue(test, handle, checker) ? 'present' : undefined;
  const { kind } = test.operatorToken;
  const isNotEqual =
    kind === ts.SyntaxKind.ExclamationEqualsToken || kind === ts.SyntaxKind.ExclamationEqualsEqualsToken;
  const isEqual = kind === ts.SyntaxKind.EqualsEqualsToken || kind === ts.SyntaxKind.EqualsEqualsEqualsToken;
  const other = ts.skipOuterExpressions(test.right);
  const isAbsentValue =
    other.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(other) && other.text === 'undefined');
  if (!(isNotEqual || isEqual) || !isAbsentValue || !sameValue(test.left, handle, checker)) return;
  return isNotEqual ? 'present' : 'absent';
}

// `window.addEventListener(...)` as a statement or `const timer = setInterval(...)`.
function acquiringStatement(site: Node): Statement | undefined {
  const holder = outermostExpression(site).parent;
  const statement =
    ts.isVariableDeclaration(holder) && ts.isVariableDeclarationList(holder.parent)
      ? holder.parent.parent
      : ts.isBinaryExpression(holder)
        ? holder.parent
        : holder;
  return ts.isExpressionStatement(statement) || ts.isVariableStatement(statement) ? statement : undefined;
}

// Only a registration with the same capture flag is released by the same `removeEventListener` call.
function isSiblingRegistration(statement: Statement, site: Node, checker: CheckerAdapter): boolean {
  if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) return false;
  const callee = statement.expression.expression;
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'addEventListener') return false;
  if (!ts.isCallExpression(site)) return false;
  const capture = listenerCapture(listenerOptions(site.arguments[2], checker));
  return (
    capture !== undefined && capture === listenerCapture(listenerOptions(statement.expression.arguments[2], checker))
  );
}

// A top-level effect branch can fall through when it did not acquire the resource.
function directBranchDisposer(body: Node, site: Node, checker: CheckerAdapter): Expression | undefined {
  const acquisition = acquiringStatement(site);
  if (!acquisition) return;
  const branch = acquisition.parent;
  if (!ts.isBlock(branch) || !ts.isIfStatement(branch.parent) || branch.parent.parent !== body) return;
  const following = branch.statements.slice(branch.statements.indexOf(acquisition) + 1);
  // An intervening operation can fail before React receives the cleanup. Registering another listener on
  // the same branch is the exception: both registrations belong to the one cleanup.
  const next = following.find(
    (statement) => !ts.isEmptyStatement(statement) && !isSiblingRegistration(statement, site, checker),
  );
  if (!next || !ts.isReturnStatement(next) || !next.expression) return;
  const disposer = ts.skipOuterExpressions(next.expression);
  return ts.isArrowFunction(disposer) || ts.isFunctionExpression(disposer) ? disposer : undefined;
}

export function effectCleanup(body: Node): EffectCleanup {
  const cleanup: EffectCleanup = { body, alwaysReturns: alwaysReturns(body), returns: [] };
  if (cleanup.alwaysReturns)
    walkSkippingFunctions(body, (node) => {
      if (ts.isReturnStatement(node)) cleanup.returns.push(node);
    });
  return cleanup;
}

export function effectDisposes(
  cleanup: EffectCleanup,
  site: Node,
  checker: CheckerAdapter,
  matches: (expression: Expression) => boolean,
): boolean {
  const callback = cleanup.body.parent;
  if (ts.isFunctionLike(callback) && ts.getCombinedModifierFlags(callback) & ts.ModifierFlags.Async) return false;
  const branchDisposer = cleanup.alwaysReturns ? undefined : directBranchDisposer(cleanup.body, site, checker);
  if (!cleanup.alwaysReturns && !branchDisposer) return false;
  const activeHelpers = new Set<Node>();
  const handle = handleTarget(site);
  const handleGuard = (condition: Expression) => (handle ? handleGuardOf(condition, handle, checker) : undefined);
  function matchesCleanup(expression: Expression): boolean {
    if (matches(expression)) return true;
    if (!ts.isCallExpression(expression) || expression.arguments.length || !ts.isIdentifier(expression.expression))
      return false;
    const declaration = checker.getSymbolAtLocation(expression.expression)?.valueDeclaration;
    if (!declaration || declaration.getSourceFile() !== site.getSourceFile()) return false;
    const helper =
      ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const && declaration.initializer
        ? ts.skipOuterExpressions(declaration.initializer)
        : declaration;
    if (
      (!ts.isArrowFunction(helper) && !ts.isFunctionExpression(helper) && !ts.isFunctionDeclaration(helper)) ||
      !helper.body ||
      helper.asteriskToken ||
      helper.parameters.length ||
      activeHelpers.has(helper)
    )
      return false;
    activeHelpers.add(helper);
    const result = ts.isBlock(helper.body)
      ? disposesOnEveryPath(helper.body, false, matchesCleanup, handleGuard)
      : matchesCleanup(helper.body);
    activeHelpers.delete(helper);
    return result;
  }
  if (branchDisposer) return returnedDisposes(branchDisposer, matchesCleanup, handleGuard);
  const exits = cleanup.returns.filter((exit) => exit.end > site.end);
  return exits.length > 0 && exits.every((exit) => returnedDisposes(exit.expression, matchesCleanup, handleGuard));
}
