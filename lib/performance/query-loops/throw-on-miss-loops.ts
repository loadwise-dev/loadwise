import { ts } from '../../shared/analysis/compiler.js';
import { mentions } from './sequential-loops.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { RepeatOwner } from '../types/repeat-owner.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';

// Reading a lookup is `has`/`get`; the guard is a miss on one of them.
const lookupMethods = new Set(['has', 'get']);
const lookupConstructors = new Set(['Map', 'Set']);
// Reads that return many rows; a single-row read (`findOne`) builds a lookup of one entry.
const batchedReadMethods = new Set(['find', 'findBy', 'findMany', 'findAll', 'findByIds', 'findAndCount', 'getMany']);

function isAwaited(initializer: Expression | undefined): boolean {
  return !!initializer && ts.isAwaitExpression(ts.skipOuterExpressions(initializer));
}

function isBatchedRead(initializer: Expression | undefined): boolean {
  if (!initializer) return false;
  const awaited = ts.skipOuterExpressions(initializer);
  if (!ts.isAwaitExpression(awaited)) return false;
  const call = ts.skipOuterExpressions(awaited.expression);
  return (
    ts.isCallExpression(call) &&
    ts.isPropertyAccessExpression(call.expression) &&
    batchedReadMethods.has(call.expression.name.text)
  );
}

// Names of the variables declared in `scope` from an awaited call (or only a batched read): the read's result.
function awaitedNames(scope: Node, onlyBatched = false): Set<string> {
  const names = new Set<string>();
  const isRead = onlyBatched ? isBatchedRead : isAwaited;
  (function visit(node: Node): void {
    if (ts.isFunctionLike(node) && node !== scope) return;
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && isRead(node.initializer))
      names.add(node.name.text);
    ts.forEachChild(node, visit);
  })(scope);
  return names;
}

// `new Map(items.map(...))`: a lookup built from the result of an awaited read in the same function.
function isLookupFromBatchedRead(lookup: Expression, owner: Node): boolean {
  const scope = enclosingFunction(owner);
  if (!ts.isIdentifier(lookup) || !scope) return false;
  let built = false;
  (function visit(node: Node): void {
    if (built || (ts.isFunctionLike(node) && node !== scope)) return;
    if (
      ts.isVariableDeclaration(node) &&
      ts.isIdentifier(node.name) &&
      node.name.text === lookup.text &&
      node.initializer &&
      ts.isNewExpression(node.initializer) &&
      ts.isIdentifier(node.initializer.expression) &&
      lookupConstructors.has(node.initializer.expression.text)
    )
      built = mentions(node.initializer, awaitedNames(scope, true));
    ts.forEachChild(node, visit);
  })(scope);
  return built;
}

function missedLookup(condition: Expression): Expression | undefined {
  const negated = ts.skipOuterExpressions(condition);
  if (!ts.isPrefixUnaryExpression(negated) || negated.operator !== ts.SyntaxKind.ExclamationToken) return;
  const lookup = ts.skipOuterExpressions(negated.operand);
  if (!ts.isCallExpression(lookup) || !ts.isPropertyAccessExpression(lookup.expression)) return;
  return lookupMethods.has(lookup.expression.name.text) ? lookup.expression.expression : undefined;
}

// The call sits in the branch of `if (!byId.has(id))` taken for ids the batched read did not return.
function isGuardedByMiss(call: CallExpression, owner: RepeatOwner): boolean {
  for (let node: Node = call; node.parent && node !== owner; node = node.parent) {
    const parent: Node = node.parent;
    if (ts.isFunctionLike(parent)) return false;
    // A catch lets the loop continue past the throw, so every missing id still queries.
    if (ts.isTryStatement(parent) && parent.tryBlock === node && parent.catchClause) return false;
    if (!ts.isIfStatement(parent) || parent.thenStatement !== node) continue;
    const lookup = missedLookup(parent.expression);
    if (lookup && isLookupFromBatchedRead(lookup, owner)) return true;
  }
  return false;
}

// `item === null` / `item === undefined` on the awaited result itself, not a property or another identifier.
function isMissingValueComparison(left: Expression, right: Expression, names: ReadonlySet<string>): boolean {
  const result = ts.skipOuterExpressions(left);
  const missing = ts.skipOuterExpressions(right);
  const isMissingValue =
    missing.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(missing) && missing.text === 'undefined');
  return isMissingValue && ts.isIdentifier(result) && names.has(result.text);
}

function isMissCheck(condition: Expression, names: ReadonlySet<string>): boolean {
  const test = ts.skipOuterExpressions(condition);
  if (ts.isPrefixUnaryExpression(test)) {
    // `!item` only: `!(item === null)` throws for a found row and returns normally on a miss.
    const operand = ts.skipOuterExpressions(test.operand);
    return test.operator === ts.SyntaxKind.ExclamationToken && ts.isIdentifier(operand) && names.has(operand.text);
  }
  return (
    ts.isBinaryExpression(test) &&
    test.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    isMissingValueComparison(test.left, test.right, names)
  );
}

// A throw statement, or a call to a helper whose resolved return type is `never` (it can only throw).
function isThrowingStatement(statement: Node, checker: CheckerAdapter): boolean {
  if (ts.isThrowStatement(statement)) return true;
  if (!ts.isExpressionStatement(statement)) return false;
  const call = ts.skipOuterExpressions(statement.expression);
  if (!ts.isCallExpression(call)) return false;
  // The type of a call to a `never` function is `never`; the adapter-safe form of reading its signature.
  return (checker.getTypeAtLocation(call).flags & ts.TypeFlags.Never) !== 0;
}

function throwsDirectly(statement: Node, checker: CheckerAdapter): boolean {
  if (isThrowingStatement(statement, checker)) return true;
  return (
    ts.isBlock(statement) && statement.statements.length === 1 && isThrowingStatement(statement.statements[0], checker)
  );
}

// `const item = await repo.findOne(...); if (!item) throw new NotFoundException();`
function throwsWhenReadMisses(declaration: FunctionWithBody, checker: CheckerAdapter): boolean {
  const names = awaitedNames(declaration);
  // Only top-level statements: a throw inside another branch may be skipped for a missing row.
  // Other awaited calls may come first: the loop still ends at the first miss, so one iteration pays.
  const body = declaration.body;
  if (!body || !ts.isBlock(body)) return false;
  return body.statements.some(
    (statement) =>
      ts.isIfStatement(statement) &&
      !statement.elseStatement &&
      throwsDirectly(statement.thenStatement, checker) &&
      isMissCheck(statement.expression, names),
  );
}

/**
 * A validation loop after a batched read: only ids missing from the result reach the call, and the
 * callee throws on that miss, so the first iteration that reaches it ends the loop.
 */
function isThrowOnMissValidation(
  call: CallExpression,
  owner: RepeatOwner,
  callee: FunctionWithBody,
  checker: CheckerAdapter,
): boolean {
  // Iteration callbacks (`Promise.all(ids.map(async ...))`) start every item before a rejection stops anything.
  if (ts.isFunctionLike(owner)) return false;
  return isGuardedByMiss(call, owner) && throwsWhenReadMisses(callee, checker);
}

export { isThrowOnMissValidation };
