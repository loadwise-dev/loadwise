import { ts } from '../shared/analysis/compiler.js';
import { hasPromiseType } from '../performance/async/awaits.js';
import { isGlobalMethodCall } from '../performance/request/phase5-ast.js';
import { enclosingFunction, hasBitMask } from '../shared/analysis/ast-helpers.js';
import { isUnshadowedGlobal, staticFalsy, staticNullish, staticTruthy } from '../shared/analysis/ast-semantics.js';
import { primitiveValue } from './async-executor-values.js';
import { walkNodes } from './walk.js';
import type {
  Block,
  CallExpression,
  Expression,
  Identifier,
  IfStatement,
  Node,
  Statement,
  VariableStatement,
} from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../shared/types.js';

interface ReleaseCoverage {
  acquisitionEnd: number;
  releasedBranches: Set<Node>;
  releaseCalls: ReadonlySet<Node>;
  catchReleaseCalls: ReadonlySet<Node>;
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

function jumpsPastRelease(node: Node, container: Node): boolean {
  if (!ts.isBreakStatement(node) && !ts.isContinueStatement(node)) return false;
  for (let owner = node.parent; owner; owner = owner.parent) {
    if (owner === container) return true;
    if (
      node.label
        ? ts.isLabeledStatement(owner) && owner.label.text === node.label.text
        : ts.isIterationStatement(owner, false) || (ts.isBreakStatement(node) && ts.isSwitchStatement(owner))
    )
      return false;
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
    const abrupt =
      jumpsPastRelease(node, container) ||
      ts.isReturnStatement(node) ||
      (ts.isThrowStatement(node) && !isCaughtThrow(node, container));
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

function plainNumericLiteral(expression: Expression): boolean {
  const value = ts.skipOuterExpressions(expression);
  return (
    ts.isPrefixUnaryExpression(value) &&
    (value.operator === ts.SyntaxKind.PlusToken || value.operator === ts.SyntaxKind.MinusToken) &&
    ts.isNumericLiteral(ts.skipOuterExpressions(value.operand))
  );
}

function mayBePromise(type: TypeAdapter, checker: CheckerAdapter): boolean {
  return type.isUnion()
    ? (type.types ?? []).some((member) => mayBePromise(member, checker))
    : hasPromiseType(type, checker);
}

function expressionAwaitsPotentialRejection(expression: Expression | undefined, checker: CheckerAdapter): boolean {
  const awaited = expression && ts.skipOuterExpressions(expression);
  if (!awaited || !ts.isAwaitExpression(awaited)) return false;
  const operation = ts.skipOuterExpressions(awaited.expression);
  if (
    ts.isCallExpression(operation) &&
    isGlobalMethodCall(operation, 'Promise', 'resolve', checker) &&
    (operation.arguments.length === 0 ||
      (operation.arguments.length === 1 &&
        (primitiveValue(operation.arguments[0], checker) || plainNumericLiteral(operation.arguments[0]))))
  )
    return false;
  return mayBePromise(checker.getTypeAtLocation(operation), checker);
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
  if (!ts.isIterationStatement(parent, false) || child !== parent.statement) return false;
  if (ts.isForOfStatement(parent)) {
    const iterable = ts.skipOuterExpressions(parent.expression);
    if (ts.isStringLiteralLike(iterable)) return !iterable.text.length;
    return !ts.isArrayLiteralExpression(iterable) || iterable.elements.every(ts.isSpreadElement);
  }
  if (ts.isForInStatement(parent)) {
    const object = ts.skipOuterExpressions(parent.expression);
    return (
      !ts.isObjectLiteralExpression(object) ||
      !object.properties.some(({ name }) => name && !ts.isComputedPropertyName(name) && name.text !== '__proto__')
    );
  }
  if (ts.isWhileStatement(parent)) return !staticTruthy(parent.expression, checker);
  return ts.isForStatement(parent) && !!parent.condition && !staticTruthy(parent.condition, checker);
}

type CleanupResult = 'continues' | 'released' | 'interrupted';

function ownedGuardValue(expression: Expression, coverage: ReleaseCoverage): boolean | undefined {
  const condition = ts.skipOuterExpressions(expression);
  if (checksOwnedCheckout(condition, coverage.references)) return true;
  if (
    ts.isPrefixUnaryExpression(condition) &&
    condition.operator === ts.SyntaxKind.ExclamationToken &&
    checksOwnedCheckout(condition.operand, coverage.references)
  )
    return false;
  if (staticTruthy(condition, coverage.checker)) return true;
  if (staticFalsy(condition, coverage.checker)) return false;
}

function branchCleanupOutcome(
  statement: IfStatement,
  coverage: ReleaseCoverage,
  catchesRejection: boolean,
): CleanupResult {
  const { expression, thenStatement, elseStatement } = statement;
  if (!catchesRejection && expressionAwaitsPotentialRejection(expression, coverage.checker)) return 'interrupted';
  const guard = ownedGuardValue(expression, coverage);
  const alternate = () => (elseStatement ? cleanupOutcome(elseStatement, coverage, catchesRejection) : 'continues');
  if (guard === false) return alternate();
  const whenTrue = cleanupOutcome(thenStatement, coverage, catchesRejection);
  if (guard === true || whenTrue === 'interrupted') return whenTrue;
  const whenFalse = alternate();
  if (whenFalse === 'interrupted') return whenFalse;
  return whenTrue === 'released' && whenFalse === 'released' ? 'released' : 'continues';
}

function cleanupOutcome(statement: Statement, coverage: ReleaseCoverage, catchesRejection: boolean): CleanupResult {
  if (statement.end <= coverage.acquisitionEnd) return 'continues';
  if (singleRelease(statement, coverage.releaseCalls, coverage.checker)) return 'released';
  if (ts.isReturnStatement(statement)) return 'interrupted';
  if (ts.isThrowStatement(statement)) return catchesRejection ? 'released' : 'interrupted';
  if (!catchesRejection && awaitsPotentialRejection(statement, coverage.checker)) return 'interrupted';
  if (ts.isBlock(statement)) return precedingCleanup(statement.statements, coverage, catchesRejection);
  if (ts.isIfStatement(statement)) return branchCleanupOutcome(statement, coverage, catchesRejection);
  // An empty nested finally does not change the exit from its try body.
  if (ts.isTryStatement(statement) && !statement.catchClause && statement.finallyBlock?.statements.length === 0)
    return precedingCleanup(statement.tryBlock.statements, coverage, catchesRejection);
  return 'continues';
}

function precedingCleanup(
  statements: readonly Statement[],
  coverage: ReleaseCoverage,
  catchesRejection: boolean,
  stopAt?: Node,
): CleanupResult {
  for (const statement of statements) {
    if (statement === stopAt) break;
    const outcome = cleanupOutcome(statement, coverage, catchesRejection);
    if (outcome !== 'continues') return outcome;
  }
  return 'continues';
}

function siblingCatchReleases(block: Block, coverage: ReleaseCoverage): boolean {
  const owner = block.parent;
  if (!ts.isTryStatement(owner) || owner.tryBlock !== block || !owner.catchClause) return false;
  return singleRelease(owner.catchClause.block, coverage.catchReleaseCalls, coverage.checker);
}

function parameterGuard(expression: Expression, checker: CheckerAdapter) {
  const condition = ts.skipOuterExpressions(expression);
  const negated = ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken;
  const subject = negated ? ts.skipOuterExpressions(condition.operand) : condition;
  const declaration = ts.isIdentifier(subject) && checker.getSymbolAtLocation(subject)?.valueDeclaration;
  if (declaration && ts.isParameter(declaration)) return { declaration, negated };
}

function isRequiredReleaseCall(call: Node, checker: CheckerAdapter): call is CallExpression {
  if (!ts.isCallExpression(call) || ts.isOptionalChain(call)) return false;
  if (call.arguments.length === 0) return true;
  if (call.arguments.length !== 1) return false;
  const flag = ts.skipOuterExpressions(call.arguments[0]);
  return (
    flag.kind === ts.SyntaxKind.TrueKeyword ||
    flag.kind === ts.SyntaxKind.FalseKeyword ||
    isUnshadowedGlobal(flag, 'undefined', checker)
  );
}

function singleRelease(statement: Statement, releaseCalls: ReadonlySet<Node>, checker: CheckerAdapter): boolean {
  const direct = ts.isBlock(statement)
    ? statement.statements.length === 1
      ? statement.statements[0]
      : undefined
    : statement;
  if (
    !direct ||
    !releaseCalls.has(direct) ||
    (!ts.isExpressionStatement(direct) && !ts.isReturnStatement(direct)) ||
    !direct.expression
  )
    return false;
  const expression = ts.skipOuterExpressions(direct.expression);
  return isRequiredReleaseCall(
    ts.isAwaitExpression(expression) ? ts.skipOuterExpressions(expression.expression) : expression,
    checker,
  );
}

function completesPreviousGuard(statement: IfStatement, coverage: ReleaseCoverage): boolean {
  if (statement.elseStatement || !ts.isBlock(statement.parent)) return false;
  const { statements } = statement.parent;
  const previous = statements[statements.indexOf(statement) - 1];
  if (!previous || previous.end <= coverage.acquisitionEnd || !ts.isIfStatement(previous) || previous.elseStatement)
    return false;
  if (
    !singleRelease(previous.thenStatement, coverage.releaseCalls, coverage.checker) ||
    !singleRelease(statement.thenStatement, coverage.releaseCalls, coverage.checker)
  )
    return false;
  const earlier = parameterGuard(previous.expression, coverage.checker);
  const current = parameterGuard(statement.expression, coverage.checker);
  // On the path that skips the first release, nothing executes between these two reads.
  return !!earlier && !!current && earlier.declaration === current.declaration && earlier.negated !== current.negated;
}

function switchSkipsRelease(parent: Node, releasedBranches: Set<Node>): boolean {
  if (!ts.isCaseOrDefaultClause(parent)) return false;
  releasedBranches.add(parent);
  const clauses = parent.parent.clauses;
  return !clauses.some(ts.isDefaultClause) || !clauses.every((clause) => releasedBranches.has(clause));
}

function releaseBranches(parent: Node) {
  if (ts.isIfStatement(parent)) return [parent.expression, parent.thenStatement, parent.elseStatement] as const;
  if (ts.isConditionalExpression(parent)) return [parent.condition, parent.whenTrue, parent.whenFalse] as const;
  return undefined;
}

// On a normal path or in a finally block, a release in one branch still needs a release in the other.
function protectedReleaseScope(release: Identifier, container: Node, coverage: ReleaseCoverage): Node | undefined {
  const { releasedBranches, references, checker } = coverage;
  const protection = cleanupScope(release, container);
  const inFinally = protection !== release;
  const boundary = inFinally ? protection : container;
  for (let child: Node = release; child !== boundary; child = child.parent) {
    const parent = child.parent;
    if (
      inFinally &&
      ts.isBlock(parent) &&
      precedingCleanup(parent.statements, coverage, siblingCatchReleases(parent, coverage), child) === 'interrupted'
    )
      return;
    if (switchSkipsRelease(parent, releasedBranches)) return;
    if (shortCircuitSkipsRelease(parent, child, checker, references) || loopSkipsBody(parent, child, checker)) return;
    const branches = releaseBranches(parent);
    if (!branches || child === branches[0]) continue;
    const [conditionExpression, whenTrue, whenFalse] = branches;
    const inTruthyBranch = child === whenTrue;
    const condition = ts.skipOuterExpressions(conditionExpression);
    // Testing the connection itself covers a nullable checkout whenever it exists.
    if (inTruthyBranch && checksOwnedCheckout(condition, references)) continue;
    if (inTruthyBranch ? staticTruthy(condition, checker) : staticFalsy(condition, checker)) continue;
    if (inTruthyBranch && ts.isIfStatement(parent) && completesPreviousGuard(parent, coverage)) continue;
    const alternate = inTruthyBranch ? whenFalse : whenTrue;
    releasedBranches.add(child);
    if (!alternate || !releasedBranches.has(alternate)) return;
  }
  return protection;
}

function resourceScope(statement: VariableStatement): Node {
  if (!hasBitMask(statement.declarationList.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.None))
    return statement.parent;
  const owner = enclosingFunction(statement);
  if (owner && ts.isFunctionLike(owner) && 'body' in owner && owner.body && ts.isBlock(owner.body)) return owner.body;
  return statement.getSourceFile();
}

export { exitsBeforeRelease, insideNestedFunction, isRequiredReleaseCall, resourceScope, protectedReleaseScope };
