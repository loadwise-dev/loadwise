import { outerExpression } from '../collections/repeated.js';
import { ts } from '../../shared/analysis/compiler.js';
import type { CheckerAdapter } from '../../shared/types.js';
import type { Block, CallExpression, Expression, Identifier, Node, Statement } from 'typescript';

function usesIdentifier(node: Node, uses: (identifier: Identifier) => boolean): boolean {
  if (ts.isFunctionLike(node) || ts.isTypeNode(node)) return false;
  if (ts.isIdentifier(node)) return uses(node);
  return ts.forEachChild(node, (child) => usesIdentifier(child, uses) || undefined) === true;
}

function rootIdentifier(expression: Expression): Identifier | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(value)) return value;
  return ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)
    ? rootIdentifier(value.expression)
    : undefined;
}

function isWriteTarget(node: Node): boolean {
  const parent = node.parent;
  if (ts.isBinaryExpression(parent)) {
    return (
      parent.left === node &&
      parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    );
  }
  if (ts.isPrefixUnaryExpression(parent) || ts.isPostfixUnaryExpression(parent)) {
    return parent.operator === ts.SyntaxKind.PlusPlusToken || parent.operator === ts.SyntaxKind.MinusMinusToken;
  }
  return ts.isDeleteExpression(parent);
}

/** A property write can replace what a later use reads, so the binding no longer carries the earlier result. */
function hasPropertyWrite(
  block: Block,
  symbol: NonNullable<ReturnType<CheckerAdapter['getSymbolAtLocation']>>,
  checker: CheckerAdapter,
): boolean {
  const visit = (node: Node): boolean => {
    if ((ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) && isWriteTarget(node)) {
      const root = rootIdentifier(node);
      if (root && checker.getSymbolAtLocation(root) === symbol) return true;
    }
    return ts.forEachChild(node, (child) => visit(child) || undefined) === true;
  };
  return visit(block);
}

function awaitedCall(expression: Expression | undefined): CallExpression | undefined {
  const value = expression && ts.skipOuterExpressions(expression);
  if (!value || !ts.isAwaitExpression(value)) return;
  const call = ts.skipOuterExpressions(value.expression);
  return ts.isCallExpression(call) ? call : undefined;
}

function usesEarlierResult(call: CallExpression, statement: Statement, block: Block, checker: CheckerAdapter): boolean {
  return call.arguments.some((argument) =>
    usesIdentifier(argument, (identifier) => {
      const binding = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
      if (!binding || !ts.isVariableDeclaration(binding) || !(binding.parent.flags & ts.NodeFlags.Const)) return false;
      const declaration = binding.parent.parent;
      if (declaration.parent !== block || declaration.end > statement.pos || !awaitedCall(binding.initializer))
        return false;
      const symbol = checker.getSymbolAtLocation(identifier);
      return !symbol || !hasPropertyWrite(block, symbol, checker);
    }),
  );
}

function usesReturnedRow(
  name: Identifier,
  block: Block,
  statements: readonly Statement[],
  checker: CheckerAdapter,
): boolean {
  const returned = checker.getSymbolAtLocation(name);
  if (!returned || hasPropertyWrite(block, returned, checker)) return false;
  return statements.some((statement) => {
    const consumer = ts.isExpressionStatement(statement)
      ? awaitedCall(statement.expression)
      : ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1
        ? awaitedCall(statement.declarationList.declarations[0].initializer)
        : undefined;
    return (
      !!consumer &&
      consumer.arguments.some((argument) =>
        usesIdentifier(argument, (identifier) => checker.getSymbolAtLocation(identifier) === returned),
      )
    );
  });
}

function awaitedWriteConstraint(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const expression = outerExpression(call);
  if (!ts.isAwaitExpression(expression.parent)) return;
  const parent = outerExpression(expression.parent).parent;
  const statement = ts.isVariableDeclaration(parent) ? parent.parent.parent : parent;
  if (!ts.isStatement(statement) || !ts.isBlock(statement.parent)) return;
  const block = statement.parent;
  if (usesEarlierResult(call, statement, block, checker)) {
    return 'This write uses the result of an earlier awaited operation for the same item. Preserve that dependency and each item’s failure handling when reviewing batching.';
  }
  if (!ts.isVariableDeclaration(parent) || !(parent.parent.flags & ts.NodeFlags.Const) || !ts.isIdentifier(parent.name))
    return;
  if (usesReturnedRow(parent.name, block, block.statements.slice(block.statements.indexOf(statement) + 1), checker)) {
    return 'A later awaited operation needs the returned row for that item. Preserve each item’s returned values and side-effect ordering when reviewing batching.';
  }
}

export { awaitedWriteConstraint };
