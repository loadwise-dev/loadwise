import type { Block, Node, PropertyAccessExpression, Statement } from 'typescript';
import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import { walkNodes } from './walk.js';

// Object conversion can execute valueOf, toString or Symbol.toPrimitive outside the catch.
function safeConversion(node: Node, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(node);
  const members = type.isUnion() ? (type.types ?? []) : [type];
  const safe =
    ts.TypeFlags.NumberLike |
    ts.TypeFlags.StringLike |
    ts.TypeFlags.BooleanLike |
    ts.TypeFlags.Null |
    ts.TypeFlags.Undefined;
  return members.every((member) => !!(member.flags & safe));
}

function unsafeConversion(node: Node, checker: CheckerAdapter): boolean {
  if (ts.isTemplateSpan(node)) return !safeConversion(node.expression, checker);
  if (ts.isPrefixUnaryExpression(node))
    return node.operator !== ts.SyntaxKind.ExclamationToken && !safeConversion(node.operand, checker);
  if (!ts.isBinaryExpression(node)) return false;
  switch (node.operatorToken.kind) {
    case ts.SyntaxKind.EqualsEqualsEqualsToken:
    case ts.SyntaxKind.ExclamationEqualsEqualsToken:
    case ts.SyntaxKind.AmpersandAmpersandToken:
    case ts.SyntaxKind.BarBarToken:
    case ts.SyntaxKind.QuestionQuestionToken:
      return false;
    default:
      return !safeConversion(node.left, checker) || !safeConversion(node.right, checker);
  }
}

function nullable(node: Node, checker: CheckerAdapter): boolean {
  const receiver = checker.getTypeAtLocation(node);
  const members = receiver.isUnion() ? (receiver.types ?? []) : [receiver];
  return members.some((member) => !!(member.flags & (ts.TypeFlags.Null | ts.TypeFlags.Undefined)));
}

function unsafeRead(access: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  if (checker.getSymbolAtLocation(access.name)?.declarations?.some(ts.isGetAccessorDeclaration)) return true;
  if (access.questionDotToken) return false;
  // A non-null assertion changes the type but does not guard the runtime read.
  const receiver = ts.skipOuterExpressions(access.expression);
  if (!nullable(receiver, checker)) return false;
  if (!ts.isOptionalChain(access) || !ts.isPropertyAccessExpression(receiver)) return true;
  // In state?.detail.value the chain contributes undefined even when detail is required.
  const field = checker.getSymbolAtLocation(receiver.name);
  return (
    field?.declarations?.some((declaration) => nullable(declaration, checker)) ??
    (!!field?.valueDeclaration && nullable(field.valueDeclaration, checker))
  );
}

// A status result constructed after a catch can itself fail. Permit only reads and data
// construction. The contextual finding still asks about properties supplied at runtime.
function performsWork(root: Node, checker: CheckerAdapter): boolean {
  let unsafe = false;
  walkNodes(root, (node) => {
    unsafe =
      ts.isCallExpression(node) ||
      ts.isAwaitExpression(node) ||
      ts.isDeleteExpression(node) ||
      unsafeConversion(node, checker) ||
      ((ts.isIdentifier(node) || ts.isPropertyAccessExpression(node)) && ts.isAssignmentTarget(node)) ||
      ts.isTaggedTemplateExpression(node) ||
      ts.isElementAccessExpression(node) ||
      ts.isSpreadAssignment(node) ||
      ts.isSpreadElement(node) ||
      ts.isFunctionLike(node) ||
      ts.isClassLike(node) ||
      (ts.isPropertyAccessExpression(node) && unsafeRead(node, checker)) ||
      (ts.isNewExpression(node) &&
        (!isUnshadowedGlobal(node.expression, 'Error', checker) ||
          (node.arguments?.length ?? 0) > 1 ||
          (!!node.arguments?.[0] && !safeConversion(node.arguments[0], checker))));
    return unsafe;
  });
  return unsafe;
}

export function returnsStatus(statement: Statement, checker: CheckerAdapter): boolean {
  if (ts.isBlock(statement)) return statement.statements.every((child) => returnsStatus(child, checker));
  if (ts.isIfStatement(statement)) {
    return (
      !performsWork(statement.expression, checker) &&
      returnsStatus(statement.thenStatement, checker) &&
      (!statement.elseStatement || returnsStatus(statement.elseStatement, checker))
    );
  }
  if (!ts.isReturnStatement(statement)) return false;
  const value = statement.expression && ts.skipOuterExpressions(statement.expression);
  if (!value || isUnshadowedGlobal(value, 'undefined', checker)) return true;
  return (
    ts.isObjectLiteralExpression(value) &&
    value.properties.every(
      (property) =>
        (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
        (ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name)) &&
        property.name.text !== 'then' &&
        property.name.text !== '__proto__',
    ) &&
    !performsWork(value, checker)
  );
}

// A guarded read can fill a local before the helper turns the result into a status object.
export function guardedRead(body: Block, checker: CheckerAdapter) {
  const index = body.statements.findIndex(ts.isTryStatement);
  if (index < 0) return;
  const before = body.statements.slice(0, index);
  if (
    !before.every(
      (statement) =>
        ts.isVariableStatement(statement) &&
        statement.declarationList.declarations.every(({ name, initializer }) => ts.isIdentifier(name) && !initializer),
    ) ||
    !body.statements.slice(index + 1).every((statement) => returnsStatus(statement, checker))
  )
    return;
  return body.statements[index];
}
