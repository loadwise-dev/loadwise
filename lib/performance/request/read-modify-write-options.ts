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
import type {
  BinaryExpression,
  Expression,
  Identifier,
  IfStatement,
  Node,
  ObjectLiteralExpression,
  Statement,
} from 'typescript';
import type { CheckerAdapter, SymbolAdapter, TypeAdapter } from '../../shared/types.js';

const TRANSACTION_OPTIONS = ['transaction', 'lock', 'lockMode'];
// These TypeORM modes hold a lock that conflicts with a concurrent value update.
const PESSIMISTIC_LOCK_MODES = new Set([
  'pessimistic_read',
  'pessimistic_write',
  'pessimistic_partial_write',
  'pessimistic_write_or_fail',
  'for_no_key_update',
]);

type MatchesOptionBinding = (node: Expression, replacement?: boolean) => boolean;

function isPessimisticType(type: TypeAdapter): boolean {
  if (type.isUnion()) return type.types?.every(isPessimisticType) === true;
  return (
    (type.flags & ts.TypeFlags.StringLiteral) !== 0 &&
    typeof type.value === 'string' &&
    PESSIMISTIC_LOCK_MODES.has(type.value)
  );
}

function isPessimisticMode(mode: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!mode) return false;
  const value = ts.skipOuterExpressions(mode);
  return ts.isStringLiteralLike(value)
    ? PESSIMISTIC_LOCK_MODES.has(value.text)
    : isPessimisticType(checker.getTypeAtLocation(value));
}

function pessimisticLockType(type: TypeAdapter, checker: CheckerAdapter): boolean {
  if (type.isUnion()) return type.types?.every((member) => pessimisticLockType(member, checker)) === true;
  const mode = type.getProperty('mode');
  if (!mode || mode.flags & ts.SymbolFlags.Optional) return false;
  const declaration = mode.valueDeclaration ?? mode.declarations?.[0];
  return !!declaration && isPessimisticType(checker.getTypeAtLocation(declaration));
}

function mayBeNullish(type: TypeAdapter): boolean {
  if (type.flags & (ts.TypeFlags.Undefined | ts.TypeFlags.Null | ts.TypeFlags.Void)) return true;
  return type.isUnion() && type.types?.some(mayBeNullish) === true;
}

function pessimisticLock(option: Expression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(option);
  const lock = ts.isIdentifier(value) ? initializerOf(value, checker) : value;
  if (lock && ts.isObjectLiteralExpression(lock)) return isPessimisticMode(objectProperty(lock, 'mode'), checker);
  return pessimisticLockType(checker.getTypeAtLocation(value), checker);
}

function isActiveGuard(value: Expression, key: string, checker: CheckerAdapter): boolean {
  if (staticFalsy(value, checker) || mayBeNullish(checker.getTypeAtLocation(value))) return false;
  return key !== 'lock' || pessimisticLock(value, checker);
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
      if (!declaration) return key !== 'lock';
      const optionType = checker.getTypeAtLocation(declaration);
      return key === 'lock' ? pessimisticLockType(optionType, checker) : !mayBeNullish(optionType);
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

function optionsLockAccess(node: Expression, isVariable: MatchesOptionBinding): boolean {
  return (
    (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
    staticMemberName(node) === 'lock' &&
    isVariable(node.expression)
  );
}

function replacedLock(
  statement: Statement,
  original: Expression,
  isVariable: MatchesOptionBinding,
  checker: CheckerAdapter,
): boolean {
  if (statement.end <= original.end || !ts.isExpressionStatement(statement)) return false;
  const write = ts.skipOuterExpressions(statement.expression);
  if (!ts.isBinaryExpression(write) || write.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  if (!optionsLockAccess(ts.skipOuterExpressions(write.left), isVariable)) return false;
  return aliasedValue(write.right, checker) !== original;
}

function targetsLockMode(target: Expression, isVariable: MatchesOptionBinding, checker: CheckerAdapter): boolean {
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
  isVariable: MatchesOptionBinding,
  checker: CheckerAdapter,
  assigned?: Expression,
): void {
  if (targetsLockMode(target, isVariable, checker)) {
    if (isPessimisticMode(assigned, checker)) active.add('lock');
    else active.delete('lock');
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
  isVariable: MatchesOptionBinding,
  checker: CheckerAdapter,
): void {
  if (!ts.isCallExpression(expression) || !ts.isPropertyAccessExpression(expression.expression)) return;
  const callee = expression.expression;
  if (callee.name.text !== 'assign' || !isUnshadowedGlobal(callee.expression, 'Object', checker)) return;
  const [target, ...sources] = expression.arguments;
  if (!target || !isVariable(target)) return;
  for (const source of sources) mergeOptionObject(active, source, checker);
}

function afterGuardAssignment(
  assignment: BinaryExpression,
  active: Set<string>,
  isVariable: MatchesOptionBinding,
  checker: CheckerAdapter,
): Set<string> {
  const operator = assignment.operatorToken.kind;
  if (operator === ts.SyntaxKind.BarBarEqualsToken || operator === ts.SyntaxKind.QuestionQuestionEqualsToken)
    return active;
  const plain = operator === ts.SyntaxKind.EqualsToken;
  if (isVariable(assignment.left, true)) {
    if (plain) return activeOptions(ts.skipOuterExpressions(assignment.right), checker);
    return new Set();
  }
  const assigned = plain || operator === ts.SyntaxKind.AmpersandAmpersandEqualsToken ? assignment.right : undefined;
  if (plain) {
    updateOption(active, assignment.left, isVariable, checker, assigned);
    return active;
  }
  // A conditional assignment can invalidate an existing guard, but cannot establish a new one.
  const revised = new Set(active);
  updateOption(revised, assignment.left, isVariable, checker, assigned);
  return new Set([...active].filter((key) => revised.has(key)));
}

function afterGuardExpression(
  expression: Expression,
  active: Set<string>,
  isVariable: MatchesOptionBinding,
  checker: CheckerAdapter,
): Set<string> {
  const value = ts.skipOuterExpressions(expression);
  if (
    ts.isBinaryExpression(value) &&
    value.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    value.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  ) {
    return afterGuardAssignment(value, active, isVariable, checker);
  }
  if (ts.isDeleteExpression(value)) {
    updateOption(active, ts.skipOuterExpressions(value.expression), isVariable, checker);
  } else {
    mergeAssignedOptions(active, value, isVariable, checker);
  }
  return active;
}

function afterGuardBranch(
  statement: IfStatement,
  active: Set<string>,
  isVariable: MatchesOptionBinding,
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

function afterPossibleGuardWrites(
  statement: Statement,
  active: Set<string>,
  isVariable: MatchesOptionBinding,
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
  isVariable: MatchesOptionBinding,
  checker: CheckerAdapter,
): Set<string> | undefined {
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return;
  if (ts.isIfStatement(statement)) return afterGuardBranch(statement, active, isVariable, checker);
  if (ts.isExpressionStatement(statement))
    return afterGuardExpression(statement.expression, active, isVariable, checker);
  if (ts.isIterationStatement(statement, false) || ts.isSwitchStatement(statement))
    return afterPossibleGuardWrites(statement, active, isVariable, checker);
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

function mutableAliasSource(alias: Identifier, checker: CheckerAdapter): Identifier | undefined {
  const source = constInitializer(alias, checker);
  if (!source || !ts.isIdentifier(source)) return;
  const declaration = variableDeclaration(source, checker);
  if (declaration?.initializer && !(declaration.parent.flags & ts.NodeFlags.Const)) return source;
}

function rebindsSource(
  statement: Statement,
  source: SymbolAdapter,
  alias: SymbolAdapter,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isExpressionStatement(statement)) return false;
  const assignment = ts.skipOuterExpressions(statement.expression);
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const left = ts.skipOuterExpressions(assignment.left);
  if (!ts.isIdentifier(left) || checker.getSymbolAtLocation(left) !== source) return false;
  const right = aliasedValue(assignment.right, checker);
  const replacement = ts.isIdentifier(right) ? checker.getSymbolAtLocation(right) : undefined;
  return replacement !== source && replacement !== alias;
}

function optionBindingMatcher(
  alias: Identifier,
  source: Identifier | undefined,
  history: readonly Statement[],
  checker: CheckerAdapter,
): MatchesOptionBinding {
  const aliasSymbol = checker.getSymbolAtLocation(alias);
  const sourceSymbol = source && checker.getSymbolAtLocation(source);
  const capturedAt = variableDeclaration(alias, checker)?.end ?? alias.end;
  const detachedAt =
    sourceSymbol && aliasSymbol
      ? history.find(
          (statement) => statement.pos >= capturedAt && rebindsSource(statement, sourceSymbol, aliasSymbol, checker),
        )?.pos
      : undefined;
  return (node, replacement) => {
    const target = aliasedValue(node, checker);
    const symbol = ts.isIdentifier(target) ? checker.getSymbolAtLocation(target) : undefined;
    if (!symbol) return false;
    if (symbol === aliasSymbol) return true;
    if (symbol !== sourceSymbol) return false;
    // Rebinding the mutable source after capture leaves the options object held by the alias in place.
    return (!replacement || node.pos < capturedAt) && (detachedAt === undefined || node.pos < detachedAt);
  };
}

// Follow direct reassignments and writes to the options up to the call. Later changes cannot protect
// the call; a property the type merely permits does not establish a live guard.
function hasActiveOptions(
  value: Identifier,
  alias: Identifier,
  source: Identifier | undefined,
  checker: CheckerAdapter,
): boolean {
  const declaration = variableDeclaration(source ?? alias, checker);
  const directInitializer = declaration?.initializer;
  const literal = initializerOf(value, checker);
  const initial =
    literal && ts.isObjectLiteralExpression(literal)
      ? literal
      : directInitializer
        ? ts.skipOuterExpressions(directInitializer)
        : value;
  let active = activeOptions(initial, checker);
  const history = guardHistory(value);
  const isVariable = optionBindingMatcher(alias, source, history, checker);
  for (const statement of history) {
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
  const alias = ts.isIdentifier(root) ? root : value;
  const source = mutableAliasSource(alias, checker);
  return hasActiveOptions(value, alias, source, checker);
}

export { hasTransactionOption, isPessimisticMode };
