import type { Block, Node, Statement } from 'typescript';
import { ts } from '../performance/engine/compiler.js';
import { isUnshadowedGlobal } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import { walkNodes } from './walk.js';

// A status result constructed after a catch can itself fail. Permit only reads and data
// construction. The contextual finding still asks about properties supplied at runtime.
function performsWork(root: Node, checker: CheckerAdapter): boolean {
  let unsafe = false;
  walkNodes(root, (node) => {
    unsafe =
      ts.isCallExpression(node) ||
      ts.isAwaitExpression(node) ||
      ts.isDeleteExpression(node) ||
      ((ts.isIdentifier(node) || ts.isPropertyAccessExpression(node)) && ts.isAssignmentTarget(node)) ||
      ts.isTaggedTemplateExpression(node) ||
      ts.isElementAccessExpression(node) ||
      ts.isSpreadAssignment(node) ||
      ts.isSpreadElement(node) ||
      ts.isFunctionLike(node) ||
      ts.isClassLike(node) ||
      (ts.isPropertyAccessExpression(node) &&
        !!checker.getSymbolAtLocation(node.name)?.declarations?.some(ts.isGetAccessorDeclaration)) ||
      (ts.isNewExpression(node) &&
        (!isUnshadowedGlobal(node.expression, 'Error', checker) || (node.arguments?.length ?? 0) > 1));
    return unsafe;
  });
  return unsafe;
}

function returnsStatus(statement: Statement, checker: CheckerAdapter): boolean {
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
