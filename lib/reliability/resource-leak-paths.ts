import { ts } from '../performance/engine/compiler.js';
import { hasPromiseType } from '../performance/async/awaits.js';
import { isGlobalMethodCall } from '../performance/request/phase5-ast.js';
import { enclosingFunction, hasBitMask } from '../shared/analysis/ast-helpers.js';
import { staticFalsy, staticNullish, staticTruthy } from '../shared/analysis/ast-semantics.js';
import { primitiveValue } from './async-executor-values.js';
import { walkNodes } from './walk.js';
import type { Expression, Identifier, Node, Statement, VariableStatement } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

interface FinallyCoverage {
  releasedBranches: Set<Node>;
  releaseCalls: ReadonlySet<Node>;
  references: readonly Identifier[];
  checker: CheckerAdapter;
}

// A function that uses the resource may run any time later, so it owns the resource from then on.
function insideNestedFunction(node: Node, container: Node): boolean {
  for (let current = node.parent; current && current !== container; current = current.parent)
    if (ts.isFunctionLike(current)) return true;
  return false;
}

function isCaughtThrow(node: Node, container: Node): boolean {
  for (let child = node, parent = node.parent; parent && parent !== container; child = parent, parent = parent.parent) {
    if (ts.isTryStatement(parent) && parent.tryBlock === child && parent.catchClause) return true;
  }
  return false;
}

function releasedBeforeExit(exit: Node, cleanup: readonly Node[], container: Node): boolean {
  for (let child = exit; child !== container && child.parent; child = child.parent) {
    if (!ts.isBlock(child.parent)) continue;
    if (cleanup.some((release) => release.parent === child.parent && release.end <= child.getStart())) return true;
  }
  return false;
}

// An exit in the other branch of an if that holds the acquisition runs only when no checkout happened.
function inSiblingBranch(exit: Node, statement: VariableStatement): boolean {
  for (let child = exit, parent = exit.parent; parent; child = parent, parent = parent.parent) {
    if (!ts.isIfStatement(parent)) continue;
    const { thenStatement, elseStatement } = parent;
    const exitBranch = child === thenStatement || child === elseStatement ? child : undefined;
    if (!exitBranch) continue;
    const other = exitBranch === thenStatement ? elseStatement : thenStatement;
    if (other && statement.pos >= other.pos && statement.end <= other.end) return true;
  }
  return false;
}

function exitsBeforeRelease(
  statement: VariableStatement,
  release: Node,
  container: Node,
  alternateCleanups: readonly Node[],
): boolean {
  const start = statement.end;
  const end = release.getStart();
  let exits = false;
  walkNodes(container, (node: Node) => {
    if (exits || node.pos < start || node.end > end) return;
    const abrupt = ts.isReturnStatement(node) || (ts.isThrowStatement(node) && !isCaughtThrow(node, container));
    if (
      abrupt &&
      !insideNestedFunction(node, container) &&
      !inSiblingBranch(node, statement) &&
      !releasedBeforeExit(node, alternateCleanups, container)
    )
      exits = true;
  });
  return exits;
}

function cleanupScope(release: Identifier, container: Node): Node {
  let protection: Node = release;
  for (
    let child: Node = release, parent = child.parent;
    parent && parent !== container;
    child = parent, parent = parent.parent
  ) {
    if (ts.isTryStatement(parent) && parent.finallyBlock === child) protection = parent;
  }
  return protection;
}

function checksOwnedCheckout(expression: Expression, references: readonly Identifier[]): boolean {
  const condition = ts.skipOuterExpressions(expression);
  return ts.isIdentifier(condition) && references.includes(condition);
}

function shortCircuitSkipsRelease(
  parent: Node,
  child: Node,
  checker: CheckerAdapter,
  references: readonly Identifier[],
): boolean {
  if (!ts.isBinaryExpression(parent) || child !== parent.right) return false;
  const { left, operatorToken } = parent;
  switch (operatorToken.kind) {
    case ts.SyntaxKind.AmpersandAmpersandToken:
      return !staticTruthy(left, checker) && !checksOwnedCheckout(left, references);
    case ts.SyntaxKind.BarBarToken:
      return !staticFalsy(left, checker);
    case ts.SyntaxKind.QuestionQuestionToken:
      return !staticNullish(left, checker);
    default:
      return false;
  }
}

function expressionAwaitsPotentialRejection(expression: Expression | undefined, checker: CheckerAdapter): boolean {
  const awaited = expression && ts.skipOuterExpressions(expression);
  if (!awaited || !ts.isAwaitExpression(awaited)) return false;
  const operation = ts.skipOuterExpressions(awaited.expression);
  if (
    ts.isCallExpression(operation) &&
    isGlobalMethodCall(operation, 'Promise', 'resolve', checker) &&
    (operation.arguments.length === 0 ||
      (operation.arguments.length === 1 && primitiveValue(operation.arguments[0], checker)))
  )
    return false;
  return hasPromiseType(checker.getTypeAtLocation(operation), checker);
}

function awaitsPotentialRejection(statement: Statement, checker: CheckerAdapter): boolean {
  if (ts.isExpressionStatement(statement)) return expressionAwaitsPotentialRejection(statement.expression, checker);
  return (
    ts.isVariableStatement(statement) &&
    statement.declarationList.declarations.some(({ initializer }) =>
      expressionAwaitsPotentialRejection(initializer, checker),
    )
  );
}

function loopSkipsBody(parent: Node, child: Node, checker: CheckerAdapter): boolean {
  if (ts.isForOfStatement(parent) && child === parent.statement && !parent.awaitModifier) {
    const iterable = ts.skipOuterExpressions(parent.expression);
    return ts.isArrayLiteralExpression(iterable) && iterable.elements.length === 0;
  }
  if (ts.isWhileStatement(parent) && child === parent.statement) return staticFalsy(parent.expression, checker);
  return (
    ts.isForStatement(parent) &&
    child === parent.statement &&
    !!parent.condition &&
    staticFalsy(parent.condition, checker)
  );
}

// Check ordinary preceding statements. Nested try handlers have their own cleanup boundary.
function cleanupCanBeInterrupted(
  statements: readonly Statement[],
  releases: ReadonlySet<Node>,
  checker: CheckerAdapter,
  stopAt?: Node,
): boolean {
  for (const statement of statements) {
    if (statement === stopAt || releases.has(statement)) return false;
    if (
      ts.isReturnStatement(statement) ||
      ts.isThrowStatement(statement) ||
      awaitsPotentialRejection(statement, checker)
    )
      return true;
    if (ts.isBlock(statement) && cleanupCanBeInterrupted(statement.statements, releases, checker)) return true;
    if (ts.isIfStatement(statement)) {
      const { expression, thenStatement, elseStatement } = statement;
      if (!staticFalsy(expression, checker) && cleanupCanBeInterrupted([thenStatement], releases, checker)) return true;
      if (
        elseStatement &&
        !staticTruthy(expression, checker) &&
        cleanupCanBeInterrupted([elseStatement], releases, checker)
      )
        return true;
    }
  }
  return false;
}

// A finally block runs, but a release in one branch still needs a release in the other.
function protectedFinallyScope(
  release: Identifier,
  container: Node,
  { releasedBranches, releaseCalls, references, checker }: FinallyCoverage,
): Node | undefined {
  const boundary = cleanupScope(release, container);
  for (let child: Node = release; child !== boundary; child = child.parent) {
    const parent = child.parent;
    if (ts.isBlock(parent) && cleanupCanBeInterrupted(parent.statements, releaseCalls, checker, child)) return;
    if (shortCircuitSkipsRelease(parent, child, checker, references) || loopSkipsBody(parent, child, checker)) return;
    const branches = ts.isIfStatement(parent)
      ? ([parent.expression, parent.thenStatement, parent.elseStatement] as const)
      : ts.isConditionalExpression(parent)
        ? ([parent.condition, parent.whenTrue, parent.whenFalse] as const)
        : undefined;
    if (!branches || child === branches[0]) continue;
    const [conditionExpression, whenTrue, whenFalse] = branches;
    const inTruthyBranch = child === whenTrue;
    const condition = ts.skipOuterExpressions(conditionExpression);
    // Testing the connection itself covers a nullable checkout whenever it exists.
    if (inTruthyBranch && checksOwnedCheckout(condition, references)) continue;
    if (inTruthyBranch ? staticTruthy(condition, checker) : staticFalsy(condition, checker)) continue;
    const alternate = inTruthyBranch ? whenFalse : whenTrue;
    releasedBranches.add(child);
    if (!alternate || !releasedBranches.has(alternate)) return;
  }
  return boundary;
}

function ownedPoolScope(statement: VariableStatement): Node {
  if (!hasBitMask(statement.declarationList.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.None))
    return statement.parent;
  const owner = enclosingFunction(statement);
  if (owner && ts.isFunctionLike(owner) && 'body' in owner && owner.body && ts.isBlock(owner.body)) return owner.body;
  return statement.getSourceFile();
}

export { exitsBeforeRelease, insideNestedFunction, ownedPoolScope, protectedFinallyScope };
