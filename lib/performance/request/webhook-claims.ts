// webhook-missing-idempotency-check: the early return that makes an atomic event claim a guard.
import { ts } from '../engine/compiler.js';
import type { Expression, Node } from 'typescript';

// True for `if (!claimed.length) return`, `if (claimed.length === 0) return` and `if (!claimed[0]) return`.
function returnsWhenClaimEmpty(statement: Node, claimed: string): boolean {
  if (!ts.isIfStatement(statement) || statement.elseStatement) return false;
  const exits = (branch: Node): boolean =>
    ts.isReturnStatement(branch) ||
    (ts.isBlock(branch) && branch.statements.length > 0 && exits(branch.statements[branch.statements.length - 1]));
  if (!exits(statement.thenStatement)) return false;
  const condition = ts.skipOuterExpressions(statement.expression);
  const isClaimLength = (node: Expression): boolean => {
    const inner = ts.skipOuterExpressions(node);
    return (
      ts.isPropertyAccessExpression(inner) &&
      inner.name.text === 'length' &&
      ts.isIdentifier(inner.expression) &&
      inner.expression.text === claimed
    );
  };
  if (ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken) {
    const operand = ts.skipOuterExpressions(condition.operand);
    return (
      isClaimLength(operand) ||
      (ts.isElementAccessExpression(operand) &&
        ts.isIdentifier(operand.expression) &&
        operand.expression.text === claimed)
    );
  }
  return (
    ts.isBinaryExpression(condition) &&
    condition.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    isClaimLength(condition.left) &&
    ts.isNumericLiteral(condition.right) &&
    condition.right.text === '0'
  );
}

export { returnsWhenClaimEmpty };
