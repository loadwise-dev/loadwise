// webhook-missing-idempotency-check: the early return that makes an atomic event claim a guard.
import { ts } from '../../shared/analysis/compiler.js';
import type { Expression, Node } from 'typescript';

// The rows an atomic claim returns: `const claimed = ...returning()` holds them all, while
// `const [claimed] = ...returning()` holds only the first, which is undefined when nothing was claimed.
interface ClaimBinding {
  name: string;
  firstRow: boolean;
}

function isClaimName(node: Expression, claim: ClaimBinding): boolean {
  return ts.isIdentifier(node) && node.text === claim.name;
}

// `claimed.length === 0`, `claimed.length == 0` or `claimed.length < 1`.
function comparesLengthToEmpty(condition: Expression, isClaimLength: (node: Expression) => boolean): boolean {
  if (!ts.isBinaryExpression(condition) || !isClaimLength(condition.left)) return false;
  const operator = condition.operatorToken.kind;
  const limit = ts.skipOuterExpressions(condition.right);
  if (!ts.isNumericLiteral(limit)) return false;
  if (operator === ts.SyntaxKind.LessThanToken) return limit.text === '1';
  return (
    (operator === ts.SyntaxKind.EqualsEqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsToken) &&
    limit.text === '0'
  );
}

// True for `if (!claimed.length) return`, `if (claimed.length === 0) throw ...` and `if (!claimed[0]) return`,
// or `if (!claimed) return` when only the first row is bound.
function returnsWhenClaimEmpty(statement: Node, claim: ClaimBinding): boolean {
  if (!ts.isIfStatement(statement) || statement.elseStatement) return false;
  const exits = (branch: Node): boolean =>
    ts.isReturnStatement(branch) ||
    ts.isThrowStatement(branch) ||
    (ts.isBlock(branch) && branch.statements.length > 0 && exits(branch.statements[branch.statements.length - 1]));
  if (!exits(statement.thenStatement)) return false;
  const condition = ts.skipOuterExpressions(statement.expression);
  const isClaimLength = (node: Expression): boolean => {
    const inner = ts.skipOuterExpressions(node);
    return (
      !claim.firstRow &&
      ts.isPropertyAccessExpression(inner) &&
      inner.name.text === 'length' &&
      isClaimName(inner.expression, claim)
    );
  };
  if (ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken) {
    const operand = ts.skipOuterExpressions(condition.operand);
    if (claim.firstRow) return isClaimName(operand, claim);
    return isClaimLength(operand) || (ts.isElementAccessExpression(operand) && isClaimName(operand.expression, claim));
  }
  return comparesLengthToEmpty(condition, isClaimLength);
}

export { returnsWhenClaimEmpty };
export type { ClaimBinding };
