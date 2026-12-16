import { ts } from '../shared/analysis/compiler.js';
import { isLoopStatement } from '../shared/analysis/ast-helpers.js';
import { walkNodes } from './walk.js';
import type { BreakOrContinueStatement, Node } from 'typescript';

function walkSkippingFunctions(root: Node, visit: (node: Node) => void): void {
  walkNodes(
    root,
    (node) => {
      if (node === root || !ts.isFunctionLike(node)) visit(node);
    },
    (node) => node !== root && ts.isFunctionLike(node),
  );
}

// Whether `node` runs every time `root` does: no branch, loop body, `catch`, `case` or right side of `&&`, `||` or `??`
// lies between them.
function runsUnconditionally(node: Node, root: Node): boolean {
  for (let child = node, parent = node.parent; child !== root && parent; child = parent, parent = parent.parent) {
    if (ts.isIfStatement(parent) && child !== parent.expression) return false;
    if (ts.isConditionalExpression(parent) && child !== parent.condition) return false;
    // The receiver runs even when an optional chain skips its computed key or call arguments.
    if (ts.isOptionalChain(parent) && child !== parent.expression) return false;
    if (ts.isCaseClause(parent) || ts.isDefaultClause(parent) || ts.isCatchClause(parent)) return false;
    // A `do` body runs at least once, unless a `break` or `continue` cuts it short.
    if (isLoopStatement(parent) && child === parent.statement && !(ts.isDoStatement(parent) && !jumps(child)))
      return false;
    // The incrementor runs only after a pass of the body, so not at all when the loop runs zero times.
    if (ts.isForStatement(parent) && child === parent.incrementor) return false;
    if (ts.isBinaryExpression(parent) && child === parent.right && isShortCircuit(parent.operatorToken.kind))
      return false;
  }
  return true;
}

function jumps(statement: Node): boolean {
  let found = false;
  walkSkippingFunctions(statement, (node) => {
    if ((ts.isBreakStatement(node) || ts.isContinueStatement(node)) && jumpsOutside(node, statement)) found = true;
  });
  return found;
}

function jumpsOutside(node: BreakOrContinueStatement, scope: Node): boolean {
  for (let target = node.parent; target && target.pos >= scope.pos; target = target.parent) {
    if (node.label) {
      if (ts.isLabeledStatement(target) && target.label.text === node.label.text) return false;
    } else if (isLoopStatement(target) || (ts.isBreakStatement(node) && ts.isSwitchStatement(target))) {
      return false;
    }
    if (target === scope) break;
  }
  return true;
}

// Both branches must pause. The end of each branch's first pause also applies to reads within that branch.
function branchSuspensions(node: Node): Suspension[] {
  if (!ts.isIfStatement(node) || !node.elseStatement) return [];
  const branches = [node.thenStatement, node.elseStatement];
  const scopes = branches.map((branch) => (jumps(branch) ? undefined : firstSuspension(branch)));
  return scopes.every((scope): scope is Suspension[] => scope !== undefined && scope.length > 0) ? scopes.flat() : [];
}

// A catch can resume the callback without the pause if a preceding explicit throw reaches it.
function canSkipViaCatch(node: Node, position: number): boolean {
  for (
    let child = node, parent = node.parent;
    parent && !ts.isFunctionLike(parent);
    child = parent, parent = parent.parent
  ) {
    if (!ts.isTryStatement(parent) || parent.tryBlock !== child || !parent.catchClause) continue;
    let throwsBefore = false;
    walkSkippingFunctions(child, (candidate) => {
      if (candidate.end <= position && ts.isThrowStatement(candidate) && !isCaughtWithin(candidate, child))
        throwsBefore = true;
    });
    if (throwsBefore) return true;
  }
  return false;
}

interface Suspension {
  scope: Node;
  end: number;
}

function firstSuspension(body: Node): Suspension[] {
  const branchScopes: Suspension[] = [];
  let earliest: number | undefined;
  walkSkippingFunctions(body, (node) => {
    if (!runsUnconditionally(node, body)) return;
    let end: number | undefined;
    if (ts.isAwaitExpression(node)) end = node.end;
    else if (ts.isForOfStatement(node) && node.awaitModifier) end = node.expression.end;
    else {
      const branches = branchSuspensions(node);
      if (branches.length > 0) {
        branchScopes.push(...branches);
        end = node.end;
      }
    }
    if (end !== undefined && (earliest === undefined || end < earliest) && !canSkipViaCatch(node, end)) earliest = end;
  });
  if (earliest === undefined) return [];
  return [{ scope: body, end: earliest }, ...branchScopes];
}

function afterSuspension(node: Node, suspensions: readonly Suspension[]): boolean {
  return suspensions.some(({ scope, end }) => node.pos >= end && node.end <= scope.end);
}

// What a reactive read depends on: the getter, ref, rune or class field, plus the property of a Vue reactive object.
function isShortCircuit(kind: number): boolean {
  return (
    kind === ts.SyntaxKind.AmpersandAmpersandToken ||
    kind === ts.SyntaxKind.BarBarToken ||
    kind === ts.SyntaxKind.QuestionQuestionToken
  );
}

// A `throw` inside a `try` block whose `catch` handles it does not leave the effect.
function isCaughtWithin(exit: Node, root: Node): boolean {
  for (let child = exit, parent = exit.parent; parent && child !== root; child = parent, parent = parent.parent)
    if (ts.isTryStatement(parent) && parent.tryBlock === child && parent.catchClause) return true;
  return false;
}

export { afterSuspension, firstSuspension, isCaughtWithin, runsUnconditionally, walkSkippingFunctions };
export type { Suspension };
