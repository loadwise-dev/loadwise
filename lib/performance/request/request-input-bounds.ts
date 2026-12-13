import { ts } from '../../shared/analysis/compiler.js';
import { resolvedSymbol } from '../schema/ts-helpers.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { Expression, Identifier, Node, Statement } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

function isUpperBoundOperator(kind: number): boolean {
  return kind === ts.SyntaxKind.GreaterThanToken || kind === ts.SyntaxKind.GreaterThanEqualsToken;
}
function isLowerBoundOperator(kind: number): boolean {
  return kind === ts.SyntaxKind.LessThanToken || kind === ts.SyntaxKind.LessThanEqualsToken;
}

function terminatesBranch(statement: Statement): boolean {
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  if (!ts.isBlock(statement) || !statement.statements.length) return false;
  const last = statement.statements.at(-1);
  return !!last && (ts.isReturnStatement(last) || ts.isThrowStatement(last));
}

function hasTrpcLengthGuard(collection: Identifier, handler: Node, context: PerformanceRuleContext): boolean {
  const binding = resolvedSymbol(collection, context.checker);
  const lengthOfCollection = (node: Expression) => {
    const value = unwrapExpression(node);
    return (
      ts.isPropertyAccessExpression(value) &&
      value.name.text === 'length' &&
      resolvedSymbol(value.expression, context.checker) === binding
    );
  };
  const finiteLiteral = (node: Expression) => {
    const value = unwrapExpression(node);
    return ts.isNumericLiteral(value) && Number.isFinite(Number(value.text));
  };
  for (let current: Node = collection; current !== handler && current.parent; current = current.parent) {
    const block = current.parent;
    if (ts.isFunctionLike(block)) break;
    if (!ts.isBlock(block)) continue;
    for (const prior of block.statements) {
      if (prior === current) break;
      if (!ts.isIfStatement(prior) || !terminatesBranch(prior.thenStatement)) continue;
      const condition = unwrapExpression(prior.expression);
      if (!ts.isBinaryExpression(condition)) continue;
      const kind = condition.operatorToken.kind;
      if (
        (isUpperBoundOperator(kind) && lengthOfCollection(condition.left) && finiteLiteral(condition.right)) ||
        (isLowerBoundOperator(kind) && finiteLiteral(condition.left) && lengthOfCollection(condition.right))
      )
        return true;
    }
  }
  return false;
}

export { hasTrpcLengthGuard, isLowerBoundOperator, isUpperBoundOperator, terminatesBranch };
