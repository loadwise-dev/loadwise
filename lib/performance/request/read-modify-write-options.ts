// Whether an options argument of a `check-then-update-race` read or write runs it on a transaction,
// a session or a pessimistic lock, written inline or held in a variable.
import { ts } from '../engine/compiler.js';
import {
  effectiveProperty,
  isEffectivelySet,
  isUnshadowedGlobal,
  staticFalsy,
  staticMemberName,
} from '../../shared/analysis/ast-semantics.js';
import { initializerOf, objectProperty } from '../schema/ts-helpers.js';
import type { Expression, Identifier, Node, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const TRANSACTION_OPTIONS = ['session', 'transaction', 'lock', 'lockMode'];
// TypeORM's optimistic lock only compares the version while reading; the later write is unguarded.
const OPTIMISTIC_LOCK_MODE = 'optimistic';

function isOptimisticMode(mode: Expression | undefined): boolean {
  return !!mode && ts.isStringLiteralLike(mode) && mode.text === OPTIMISTIC_LOCK_MODE;
}

function optionIsSet(options: ObjectLiteralExpression, key: string, checker: CheckerAdapter): boolean {
  if (key === 'lock' && isOptimisticMode(objectProperty(objectProperty(options, key), 'mode'))) return false;
  return isEffectivelySet(options, key, checker) === true;
}

function activeOptions(value: Expression, checker: CheckerAdapter): Set<string> {
  if (ts.isObjectLiteralExpression(value)) {
    return new Set(TRANSACTION_OPTIONS.filter((key) => optionIsSet(value, key, checker)));
  }
  const type = checker.getTypeAtLocation(value);
  if (type.getSymbol()?.declarations?.some(ts.isClassDeclaration)) return new Set();
  return new Set(
    TRANSACTION_OPTIONS.filter((key) => {
      const property = type.getProperty(key);
      return !!property && !(property.flags & ts.SymbolFlags.Optional);
    }),
  );
}

function updateOption(
  active: Set<string>,
  target: Expression,
  isVariable: (node: Expression) => boolean,
  checker: CheckerAdapter,
  assigned?: Expression,
): void {
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return;
  if (!isVariable(target.expression)) return;
  const key = staticMemberName(target);
  if (key === undefined) return active.clear();
  if (!TRANSACTION_OPTIONS.includes(key)) return;
  if (
    !assigned ||
    staticFalsy(assigned, checker) ||
    (key === 'lock' && isOptimisticMode(objectProperty(assigned, 'mode')))
  ) {
    active.delete(key);
  } else {
    active.add(key);
  }
}

function mergeOptionObject(active: Set<string>, source: Expression, checker: CheckerAdapter): void {
  const value = ts.skipOuterExpressions(source);
  if (!ts.isObjectLiteralExpression(value)) return active.clear();
  for (const key of TRANSACTION_OPTIONS) {
    if (!effectiveProperty(value, key)) continue;
    if (optionIsSet(value, key, checker)) active.add(key);
    else active.delete(key);
  }
}

function mergeAssignedOptions(
  active: Set<string>,
  expression: Expression,
  isVariable: (node: Expression) => boolean,
  checker: CheckerAdapter,
): void {
  if (!ts.isCallExpression(expression) || !ts.isPropertyAccessExpression(expression.expression)) return;
  const callee = expression.expression;
  if (callee.name.text !== 'assign' || !isUnshadowedGlobal(callee.expression, 'Object', checker)) return;
  const [target, ...sources] = expression.arguments;
  if (!target || !isVariable(target)) return;
  for (const source of sources) mergeOptionObject(active, source, checker);
}

// Follow direct reassignments and writes to the options up to the call. Later changes cannot protect
// the call; a property the type merely permits does not establish a live guard.
function hasActiveOptions(
  variable: Identifier,
  declaration: Node | undefined,
  initial: Expression,
  checker: CheckerAdapter,
): boolean {
  let active = activeOptions(initial, checker);
  const block = ts.findAncestor(variable, ts.isBlock);
  const symbol = checker.getSymbolAtLocation(variable);
  if (!block || !symbol) return active.size > 0;
  const isVariable = (node: Expression) => {
    const target = ts.skipOuterExpressions(node);
    return ts.isIdentifier(target) && checker.getSymbolAtLocation(target) === symbol;
  };
  for (const statement of block.statements) {
    if (statement.end > variable.pos) break;
    if ((declaration && statement.end <= declaration.end) || !ts.isExpressionStatement(statement)) continue;
    const expression = ts.skipOuterExpressions(statement.expression);
    if (ts.isBinaryExpression(expression) && expression.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      if (isVariable(expression.left)) active = activeOptions(ts.skipOuterExpressions(expression.right), checker);
      else updateOption(active, expression.left, isVariable, checker, expression.right);
    } else if (ts.isDeleteExpression(expression)) {
      updateOption(active, ts.skipOuterExpressions(expression.expression), isVariable, checker);
    } else {
      mergeAssignedOptions(active, expression, isVariable, checker);
    }
  }
  return active.size > 0;
}

// Inline options, a local options object, or options supplied by the caller.
function hasTransactionOption(argument: Expression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(argument);
  if (ts.isObjectLiteralExpression(value)) return activeOptions(value, checker).size > 0;
  if (!ts.isIdentifier(value)) return false;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  const directInitializer = declaration && ts.isVariableDeclaration(declaration) && declaration.initializer;
  const literal = initializerOf(value, checker);
  const initial =
    literal && ts.isObjectLiteralExpression(literal)
      ? literal
      : directInitializer
        ? ts.skipOuterExpressions(directInitializer)
        : value;
  return hasActiveOptions(value, declaration, initial, checker);
}

export { hasTransactionOption, isOptimisticMode };
