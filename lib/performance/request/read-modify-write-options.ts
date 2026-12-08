// Whether an options argument of a `check-then-update-race` read or write runs it on a transaction,
// a session or a pessimistic lock, written inline or held in a variable.
import { ts } from '../engine/compiler.js';
import { isEffectivelySet, staticFalsy } from '../../shared/analysis/ast-semantics.js';
import { initializerOf, objectProperty } from '../schema/ts-helpers.js';
import type { Expression, Identifier, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const TRANSACTION_OPTIONS = ['session', 'transaction', 'lock', 'lockMode'];
// TypeORM's optimistic lock only compares the version while reading; the later write is unguarded.
const OPTIMISTIC_LOCK_MODE = 'optimistic';

function isOptimisticMode(mode: Expression | undefined): boolean {
  return !!mode && ts.isStringLiteralLike(mode) && mode.text === OPTIMISTIC_LOCK_MODE;
}

function literalHasTransactionOption(options: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  return TRANSACTION_OPTIONS.some((key) => {
    if (key === 'lock' && isOptimisticMode(objectProperty(objectProperty(options, 'lock'), 'mode'))) return false;
    return isEffectivelySet(options, key, checker) !== false;
  });
}

// A direct write earlier in this block can add an option the original literal did not show.
function hasEarlierTransactionAssignment(variable: Identifier, checker: CheckerAdapter): boolean {
  const block = ts.findAncestor(variable, ts.isBlock);
  const symbol = checker.getSymbolAtLocation(variable);
  if (!block || !symbol) return false;
  const isVariable = (node: Expression) => {
    const target = ts.skipOuterExpressions(node);
    return ts.isIdentifier(target) && checker.getSymbolAtLocation(target) === symbol;
  };
  for (const statement of block.statements) {
    if (statement.end > variable.pos) break;
    if (!ts.isExpressionStatement(statement)) continue;
    const expression = ts.skipOuterExpressions(statement.expression);
    if (ts.isBinaryExpression(expression) && expression.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      const target = expression.left;
      if (
        (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) ||
        !isVariable(target.expression)
      )
        continue;
      const key = ts.isPropertyAccessExpression(target)
        ? target.name.text
        : ts.isStringLiteralLike(target.argumentExpression)
          ? target.argumentExpression.text
          : undefined;
      if (!key || !TRANSACTION_OPTIONS.includes(key) || staticFalsy(expression.right, checker)) continue;
      if (key !== 'lock' || !isOptimisticMode(objectProperty(expression.right, 'mode'))) return true;
    }
    if (
      ts.isCallExpression(expression) &&
      expression.expression.getText() === 'Object.assign' &&
      expression.arguments[0] &&
      isVariable(expression.arguments[0]) &&
      expression.arguments.slice(1).some((argument) => {
        const value = ts.skipOuterExpressions(argument);
        return ts.isObjectLiteralExpression(value) && literalHasTransactionOption(value, checker);
      })
    )
      return true;
  }
  return false;
}

// A variable whose value is not one unchanged literal (a parameter, a `let`, a literal changed
// later): its type tells whether it may carry a transaction option. An entity class with a
// `transaction` column is not an options object.
function typeMayCarryTransaction(variable: Identifier, checker: CheckerAdapter): boolean {
  const type = checker.getNonNullableType(checker.getTypeAtLocation(variable));
  if (type.getSymbol()?.declarations?.some(ts.isClassDeclaration)) return false;
  return TRANSACTION_OPTIONS.some((key) => !!type.getProperty(key));
}

// `{ session }`, `{ transaction: t }` or a pessimistic `lock`/`lockMode`, inline or held in a variable.
function hasTransactionOption(argument: Expression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(argument);
  if (ts.isObjectLiteralExpression(value)) return literalHasTransactionOption(value, checker);
  if (!ts.isIdentifier(value)) return false;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  const directInitializer = declaration && ts.isVariableDeclaration(declaration) && declaration.initializer;
  const literal =
    initializerOf(value, checker) ?? (directInitializer ? ts.skipOuterExpressions(directInitializer) : undefined);
  if (literal && ts.isObjectLiteralExpression(literal)) {
    return literalHasTransactionOption(literal, checker) || hasEarlierTransactionAssignment(value, checker);
  }
  return typeMayCarryTransaction(value, checker);
}

export { hasTransactionOption, isOptimisticMode };
