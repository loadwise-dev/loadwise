import { ts } from '../shared/analysis/compiler.js';
import { resolveRequiredModule, staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import type { Expression, Node } from 'typescript';

function hasVmMemberReplacement(call: Node, receiver: Expression, member: string, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(receiver)) return false;
  const receiverSymbol = checker.getSymbolAtLocation(receiver);
  let declaration = receiverSymbol?.declarations?.[0];
  // An immutable alias holds the same object as its source. The receiver already resolved to a
  // module through these aliases, so the chain ends.
  while (declaration && ts.isVariableDeclaration(declaration) && declaration.initializer) {
    const source = unwrapExpression(declaration.initializer);
    if (!ts.isIdentifier(source)) break;
    declaration = checker.getSymbolAtLocation(source)?.declarations?.[0];
  }
  if (!declaration) return false;
  // A namespace import exposes named exports. A default import or require exposes the mutable object.
  const mutableModule =
    ts.isImportClause(declaration) ||
    ts.isImportEqualsDeclaration(declaration) ||
    (ts.isVariableDeclaration(declaration) &&
      declaration.initializer &&
      resolveRequiredModule(unwrapExpression(declaration.initializer), checker));
  if (!mutableModule) return false;

  // Adjacent statements in the same block cannot hide a deferred invocation or intervening write.
  const statement = ts.findAncestor(call, ts.isStatement);
  if (!statement || (!ts.isExpressionStatement(statement) && !ts.isReturnStatement(statement))) return false;
  if (unwrapExpression(statement.expression) !== call) return false;
  const block = statement.parent;
  if (!ts.isBlock(block) && !ts.isSourceFile(block)) return false;
  const previous = block.statements[block.statements.indexOf(statement) - 1];
  if (!previous || !ts.isExpressionStatement(previous)) return false;
  const assignment = unwrapExpression(previous.expression);
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const target = unwrapExpression(assignment.left);
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return false;
  const owner = unwrapExpression(target.expression);
  if (!ts.isIdentifier(owner) || staticMemberName(target) !== member) return false;
  if (checker.getSymbolAtLocation(owner) !== receiverSymbol) return false;
  const replacement = unwrapExpression(assignment.right);
  return ts.isArrowFunction(replacement) || ts.isFunctionExpression(replacement);
}

export { hasVmMemberReplacement };
