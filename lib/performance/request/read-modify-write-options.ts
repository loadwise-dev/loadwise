// Whether an options argument of a `check-then-update-race` read or write runs it on a transaction
// or holds a pessimistic lock, written inline or held in a variable.
import { ts } from '../engine/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  isEffectivelySet,
  isUnshadowedGlobal,
  staticFalsy,
  staticMemberName,
} from '../../shared/analysis/ast-semantics.js';
import { initializerOf, objectProperty } from '../schema/ts-helpers.js';
import type { Expression, Identifier, IfStatement, Node, ObjectLiteralExpression, Statement } from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';

const TRANSACTION_OPTIONS = ['transaction', 'lock', 'lockMode'];
// TypeORM's optimistic lock only compares the version while reading; the later write is unguarded.
const OPTIMISTIC_LOCK_MODE = 'optimistic';

function isOptimisticMode(mode: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!mode) return false;
  const value = ts.skipOuterExpressions(mode);
  if (ts.isStringLiteralLike(value)) return value.text === OPTIMISTIC_LOCK_MODE;
  const type = checker.getTypeAtLocation(value);
  return (type.flags & ts.TypeFlags.StringLiteral) !== 0 && type.value === OPTIMISTIC_LOCK_MODE;
}

function mayBeNullish(type: TypeAdapter): boolean {
  if (type.flags & (ts.TypeFlags.Undefined | ts.TypeFlags.Null | ts.TypeFlags.Void)) return true;
  return type.isUnion() && type.types?.some(mayBeNullish) === true;
}

function optimisticLock(option: Expression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(option);
  const lock = ts.isIdentifier(value) ? initializerOf(value, checker) : value;
  return isOptimisticMode(objectProperty(lock, 'mode'), checker);
}

function isActiveGuard(value: Expression, key: string, checker: CheckerAdapter): boolean {
  if (staticFalsy(value, checker) || mayBeNullish(checker.getTypeAtLocation(value))) return false;
  return key !== 'lock' || !optimisticLock(value, checker);
}

function optionIsSet(options: ObjectLiteralExpression, key: string, checker: CheckerAdapter): boolean {
  const property = effectiveProperty(options, key);
  if (!property || property === 'unknown') return false;
  if (ts.isPropertyAssignment(property)) return isActiveGuard(property.initializer, key, checker);
  if (!ts.isShorthandPropertyAssignment(property)) return isEffectivelySet(options, key, checker) === true;
  const declaration = checker.getShorthandAssignmentValueSymbol(property)?.valueDeclaration;
  const initializer =
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    declaration.parent.flags & ts.NodeFlags.Const &&
    declaration.initializer;
  return isActiveGuard(initializer || property.name, key, checker);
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
      if (!property || property.flags & ts.SymbolFlags.Optional) return false;
      const declaration = property.valueDeclaration ?? property.declarations?.[0];
      return !declaration || !mayBeNullish(checker.getTypeAtLocation(declaration));
    }),
  );
}

function variableDeclaration(value: Identifier, checker: CheckerAdapter) {
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  return declaration && ts.isVariableDeclaration(declaration) ? declaration : undefined;
}

function aliasedValue(expression: Expression, checker: CheckerAdapter): Expression {
  let value = ts.skipOuterExpressions(expression);
  const seen = new Set<Node>();
  while (ts.isIdentifier(value)) {
    const initializer = constInitializer(value, checker);
    if (!initializer || seen.has(initializer)) break;
    const target = ts.skipOuterExpressions(initializer);
    if (!ts.isIdentifier(target) && staticMemberName(target) === undefined) break;
    // An alias of a reassignable binding can retain an older object when the binding changes.
    if (ts.isIdentifier(target) && !constInitializer(target, checker)) break;
    seen.add(initializer);
    value = target;
  }
  return value;
}

function optionsLockAccess(node: Expression, isVariable: (node: Expression) => boolean): boolean {
  return (
    (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
    staticMemberName(node) === 'lock' &&
    isVariable(node.expression)
  );
}

function replacedLock(
  statement: Statement,
  original: Expression,
  isVariable: (node: Expression) => boolean,
  checker: CheckerAdapter,
): boolean {
  if (statement.end <= original.end || !ts.isExpressionStatement(statement)) return false;
  const write = ts.skipOuterExpressions(statement.expression);
  if (!ts.isBinaryExpression(write) || write.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  if (!optionsLockAccess(ts.skipOuterExpressions(write.left), isVariable)) return false;
  return aliasedValue(write.right, checker) !== original;
}

function targetsLockMode(
  target: Expression,
  isVariable: (node: Expression) => boolean,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return false;
  if (staticMemberName(target) !== 'mode') return false;
  const receiver = ts.skipOuterExpressions(target.expression);
  const lock = aliasedValue(receiver, checker);
  if (!optionsLockAccess(lock, isVariable)) return false;
  return (
    lock === receiver || !guardHistory(target).some((statement) => replacedLock(statement, lock, isVariable, checker))
  );
}

function updateOption(
  active: Set<string>,
  target: Expression,
  isVariable: (node: Expression) => boolean,
  checker: CheckerAdapter,
  assigned?: Expression,
): void {
  if (targetsLockMode(target, isVariable, checker)) {
    if (!assigned || isOptimisticMode(assigned, checker)) active.delete('lock');
    return;
  }
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return;
  if (!isVariable(target.expression)) return;
  const key = staticMemberName(target);
  if (key === undefined) return active.clear();
  if (!TRANSACTION_OPTIONS.includes(key)) return;
  if (assigned && isActiveGuard(assigned, key, checker)) active.add(key);
  else active.delete(key);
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

function afterGuardExpression(
  expression: Expression,
  active: Set<string>,
  isVariable: (node: Expression) => boolean,
  checker: CheckerAdapter,
): Set<string> {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    if (isVariable(value.left)) return activeOptions(ts.skipOuterExpressions(value.right), checker);
    updateOption(active, value.left, isVariable, checker, value.right);
  } else if (ts.isDeleteExpression(value)) {
    updateOption(active, ts.skipOuterExpressions(value.expression), isVariable, checker);
  } else {
    mergeAssignedOptions(active, value, isVariable, checker);
  }
  return active;
}

function afterGuardBranch(
  statement: IfStatement,
  active: Set<string>,
  isVariable: (node: Expression) => boolean,
  checker: CheckerAdapter,
): Set<string> | undefined {
  const alternate = statement.elseStatement;
  if (ts.skipOuterExpressions(statement.expression).kind === ts.SyntaxKind.TrueKeyword)
    return afterGuardStatement(statement.thenStatement, active, isVariable, checker);
  if (staticFalsy(statement.expression, checker))
    return alternate ? afterGuardStatement(alternate, active, isVariable, checker) : active;

  const whenTrue = afterGuardStatement(statement.thenStatement, new Set(active), isVariable, checker);
  const whenFalse = alternate ? afterGuardStatement(alternate, active, isVariable, checker) : active;
  if (!whenTrue) return whenFalse;
  if (!whenFalse) return whenTrue;
  return new Set([...whenTrue].filter((key) => whenFalse.has(key)));
}

function afterGuardLoop(
  statement: Statement,
  active: Set<string>,
  isVariable: (node: Expression) => boolean,
  checker: CheckerAdapter,
): Set<string> {
  if (ts.isWhileStatement(statement) && staticFalsy(statement.expression, checker)) return active;
  const guaranteed = new Set(active);
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isBinaryExpression(node) || ts.isDeleteExpression(node) || ts.isCallExpression(node)) {
      const updated = afterGuardExpression(node, new Set(active), isVariable, checker);
      for (const key of guaranteed) if (!updated.has(key)) guaranteed.delete(key);
    }
    if (guaranteed.size) ts.forEachChild(node, visit);
  };
  visit(statement);
  return guaranteed;
}

function afterGuardStatement(
  statement: Statement,
  active: Set<string>,
  isVariable: (node: Expression) => boolean,
  checker: CheckerAdapter,
): Set<string> | undefined {
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return;
  if (ts.isIfStatement(statement)) return afterGuardBranch(statement, active, isVariable, checker);
  if (ts.isExpressionStatement(statement))
    return afterGuardExpression(statement.expression, active, isVariable, checker);
  if (ts.isIterationStatement(statement, false)) return afterGuardLoop(statement, active, isVariable, checker);
  if (!ts.isBlock(statement)) return active;
  let next: Set<string> | undefined = active;
  for (const nested of statement.statements) {
    next = afterGuardStatement(nested, next, isVariable, checker);
    if (!next) return;
  }
  return next;
}

function guardHistory(target: Node): Statement[] {
  const groups: Statement[][] = [];
  for (let node = target; node.parent && !ts.isFunctionLike(node.parent); node = node.parent) {
    if (ts.isBlock(node.parent)) groups.push(node.parent.statements.filter((statement) => statement.end <= node.pos));
  }
  return groups.reverse().flat();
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
  const binding = aliasedValue(variable, checker);
  const symbol = ts.isIdentifier(binding) && checker.getSymbolAtLocation(binding);
  if (!symbol) return active.size > 0;
  const isVariable = (node: Expression) => {
    const target = aliasedValue(node, checker);
    return ts.isIdentifier(target) && checker.getSymbolAtLocation(target) === symbol;
  };
  for (const statement of guardHistory(variable)) {
    if (declaration && statement.end <= declaration.end) continue;
    const next = afterGuardStatement(statement, active, isVariable, checker);
    if (!next) return false;
    active = next;
  }
  return active.size > 0;
}

// Inline options, a local options object, or options supplied by the caller.
function hasTransactionOption(argument: Expression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(argument);
  if (ts.isObjectLiteralExpression(value)) return activeOptions(value, checker).size > 0;
  if (!ts.isIdentifier(value)) return false;
  const root = aliasedValue(value, checker);
  const declaration = ts.isIdentifier(root) ? variableDeclaration(root, checker) : undefined;
  const directInitializer = declaration?.initializer;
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
