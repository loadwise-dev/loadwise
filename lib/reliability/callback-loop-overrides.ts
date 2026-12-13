import { ts } from '../shared/analysis/compiler.js';
import { unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { BinaryExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';

// An argument write across loop passes only hides the builtin when its earlier callback has no effects.
function argumentOverridePersists(
  statement: Node,
  writes: BinaryExpression[],
  initial: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isExpressionStatement(statement) || !ts.isBlock(statement.parent)) return false;
  const call = unwrapExpression(statement.expression);
  if (!ts.isCallExpression(call)) return false;
  const body = statement.parent;
  const loop = body.parent;
  if (!ts.isForStatement(loop) || loop.statement !== body) return false;
  // An array literal evaluated inside this loop is new each pass, including one reached through own data fields.
  if (initial && ts.isArrayLiteralExpression(initial) && body.pos <= initial.pos && initial.end <= body.end)
    return false;
  if (body.statements.length !== 1) return false;
  const initializer = loop.initializer;
  if (!initializer || !ts.isVariableDeclarationList(initializer) || initializer.declarations.length !== 1) return false;
  const [{ name, initializer: start }] = initializer.declarations;
  if (!ts.isIdentifier(name) || !start || !ts.isNumericLiteral(start)) return false;
  const counter = checker.getSymbolAtLocation(name);
  if (!counter) return false;
  const limit = comparisonNumber(loop.condition, ts.SyntaxKind.LessThanToken, counter, checker);
  const increment = loop.incrementor;
  if (limit === undefined || !increment || !ts.isPostfixUnaryExpression(increment)) return false;
  if (increment.operator !== ts.SyntaxKind.PlusPlusToken || checker.getSymbolAtLocation(increment.operand) !== counter)
    return false;
  if (call.arguments.length !== 2) return false;
  const callback = unwrapExpression(call.arguments[0]);
  const write = unwrapExpression(call.arguments[1]);
  if (!ts.isArrowFunction(callback) || callback.parameters.length || !ts.isBlock(callback.body)) return false;
  if (!ts.isBinaryExpression(write) || !writes.includes(write)) return false;
  const override = unwrapExpression(write.right);
  if (!ts.isArrowFunction(override) || override.parameters.length || !ts.isBlock(override.body)) return false;
  if (override.body.statements.length !== 0 || callback.body.statements.length !== 1) return false;
  const [guard] = callback.body.statements;
  if (!ts.isIfStatement(guard) || guard.elseStatement) return false;
  const first = Number(start.text);
  const guardedPass = comparisonNumber(guard.expression, ts.SyntaxKind.EqualsEqualsEqualsToken, counter, checker);
  return first < limit && guardedPass !== undefined && guardedPass !== first;
}

function comparisonNumber(
  expression: Expression | undefined,
  operator: number,
  symbol: SymbolAdapter,
  checker: CheckerAdapter,
): number | undefined {
  const value = unwrapExpression(expression);
  if (!value || !ts.isBinaryExpression(value) || value.operatorToken.kind !== operator) return;
  const left = unwrapExpression(value.left);
  const right = unwrapExpression(value.right);
  if (ts.isIdentifier(left) && ts.isNumericLiteral(right) && checker.getSymbolAtLocation(left) === symbol)
    return Number(right.text);
}

export { argumentOverridePersists };
