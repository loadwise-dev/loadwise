import { ts } from '../../shared/analysis/compiler.js';
import { typeParts } from '../collections/collection-bindings.js';
import { resolveImportedBinding, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { identifiersByName, valueSymbol } from './phase5-ast.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression, Statement } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const guardOperators = new Set(['&&', '||', '===', '!==', '<', '>', '<=', '>=']);

function hasDeclaredAccessor(property: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  return !!checker
    .getSymbolAtLocation(property.name)
    ?.declarations?.some(
      (declaration) => ts.isGetAccessorDeclaration(declaration) || ts.isSetAccessorDeclaration(declaration),
    );
}

function createsNetSocket(expression: Expression, checker: CheckerAdapter): boolean {
  const allocation = unwrapExpression(expression);
  if (!ts.isCallExpression(allocation) && !ts.isNewExpression(allocation)) return false;
  const callee = unwrapExpression(allocation.expression);
  if (ts.isPropertyAccessExpression(callee) && callee.name.text === 'Socket') {
    const owner = resolveImportedBinding(unwrapExpression(callee.expression), checker);
    return owner?.module === 'net' && (owner.exported === '*' || owner.exported === 'default');
  }
  const binding = resolveImportedBinding(callee, checker);
  return binding?.module === 'net' && binding.exported === 'Socket';
}

function assignsFreshSocket(
  statement: Statement,
  receiver: PropertyAccessExpression,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isExpressionStatement(statement)) return false;
  const assignment = unwrapExpression(statement.expression);
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const target = unwrapExpression(assignment.left);
  if (!ts.isPropertyAccessExpression(target) || target.name.text !== receiver.name.text) return false;
  if (!ts.isIdentifier(target.expression) || !ts.isIdentifier(receiver.expression)) return false;
  const owner = valueSymbol(receiver.expression, checker);
  const declaration = owner?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return false;
  if (valueSymbol(target.expression, checker) !== owner || hasDeclaredAccessor(receiver, checker)) return false;
  const initializer = unwrapExpression(assignment.right);
  if (createsNetSocket(initializer, checker)) return true;
  if (!ts.isCallExpression(initializer) || !ts.isIdentifier(initializer.expression)) return false;
  const factorySymbol = valueSymbol(initializer.expression, checker);
  const factory = factorySymbol?.valueDeclaration;
  if (!factory || !ts.isFunctionDeclaration(factory) || factory.body?.statements.length !== 1) return false;
  const [result] = factory.body.statements;
  if (!ts.isReturnStatement(result) || !result.expression || !createsNetSocket(result.expression, checker))
    return false;
  const references = identifiersByName(factory.getSourceFile()).get(initializer.expression.text);
  return !references?.some(
    (reference) => ts.isAssignmentTarget(reference) && valueSymbol(reference, checker) === factorySymbol,
  );
}

function simpleGuard(condition: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(condition);
  if (ts.isIdentifier(value) || ts.isNumericLiteral(value) || value.kind === ts.SyntaxKind.ThisKeyword) return true;
  if (ts.isPropertyAccessExpression(value))
    return !hasDeclaredAccessor(value, checker) && simpleGuard(value.expression, checker);
  return (
    ts.isBinaryExpression(value) &&
    guardOperators.has(value.operatorToken.getText()) &&
    simpleGuard(value.left, checker) &&
    simpleGuard(value.right, checker)
  );
}

function updatesOtherCounter(
  statement: Statement,
  receiver: PropertyAccessExpression,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isExpressionStatement(statement)) return false;
  const update = statement.expression;
  if (!ts.isPostfixUnaryExpression(update)) return false;
  const counter = update.operand;
  return (
    ts.isPropertyAccessExpression(counter) &&
    counter.expression.kind === ts.SyntaxKind.ThisKeyword &&
    counter.name.text !== receiver.name.text &&
    !!checker.getSymbolAtLocation(counter.name)?.declarations?.length &&
    !hasDeclaredAccessor(counter, checker) &&
    typeParts(checker.getTypeAtLocation(counter)).every(
      (member) => (member.flags & (ts.TypeFlags.NumberLike | ts.TypeFlags.BigIntLike)) !== 0,
    )
  );
}

// Walk only the straight-line path in this iteration. A write in a sibling branch,
// an intervening call, or an allocation outside the innermost loop cannot establish freshness.
function isFreshLoopSocket(receiver: Expression, call: CallExpression, loop: Node, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(receiver) || !ts.isIdentifier(receiver.expression)) return false;
  if (!ts.isExpressionStatement(call.parent)) return false;
  let statement: Statement = call.parent;
  while (ts.isBlock(statement.parent) && statement.parent !== loop) {
    const block = statement.parent;
    for (let index = block.statements.indexOf(statement) - 1; index >= 0; index--) {
      const prior = block.statements[index];
      if (updatesOtherCounter(prior, receiver, checker)) continue;
      return assignsFreshSocket(prior, receiver, checker);
    }
    const guard = block.parent;
    if (!ts.isIfStatement(guard) || !simpleGuard(guard.expression, checker)) return false;
    statement = guard;
  }
  return false;
}

export { isFreshLoopSocket };
