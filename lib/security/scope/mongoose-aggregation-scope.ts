import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import { outermostExpression, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { methodName, resolvedDeclaration } from './object-filter.js';
import type { CallExpression, Expression, Identifier, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const primitivePipelineReaders = new Set(['includes', 'indexOf', 'lastIndexOf']);
const referencePipelineReaders = new Set(['at', 'slice']);
const comparisonOperators = syntaxKindSet(() => [
  ts.SyntaxKind.EqualsEqualsToken,
  ts.SyntaxKind.EqualsEqualsEqualsToken,
  ts.SyntaxKind.ExclamationEqualsToken,
  ts.SyntaxKind.ExclamationEqualsEqualsToken,
]);

function overwritesLength(value: Expression): boolean {
  const use = value.parent;
  if (ts.isDeleteExpression(use) || ts.isPostfixUnaryExpression(use)) return true;
  if (ts.isPrefixUnaryExpression(use))
    return use.operator === ts.SyntaxKind.PlusPlusToken || use.operator === ts.SyntaxKind.MinusMinusToken;
  return (
    ts.isBinaryExpression(use) &&
    use.left === value &&
    use.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    use.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  );
}

function pipelineMemberExposure(access: Expression): boolean {
  if (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) return false;
  const value = outermostExpression(access);
  const use = value.parent;
  if (staticMemberName(access) === 'length') return overwritesLength(value);
  if (ts.isCallExpression(use) && use.expression === value) {
    const name = methodName(use);
    if (!name) return true;
    if (primitivePipelineReaders.has(name)) return false;
    if (!referencePipelineReaders.has(name)) return true;
    // The returned stage or shallow copy can still expose the stage objects.
    return arrayResultExposed(outermostExpression(use));
  }
  return arrayResultExposed(value);
}

function arrayResultExposed(value: Expression): boolean {
  const use = value.parent;
  if (ts.isPropertyAccessExpression(use) || ts.isElementAccessExpression(use)) {
    return use.expression !== value || pipelineMemberExposure(use);
  }
  if (ts.isBinaryExpression(use) && comparisonOperators.has(use.operatorToken.kind)) return false;
  return !ts.isExpressionStatement(use);
}

function localPipelineExposed(declaration: VariableDeclaration, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(declaration.name) || !ts.isVariableDeclarationList(declaration.parent)) return true;
  const statement = declaration.parent.parent;
  if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) || !ts.isVariableStatement(statement)) return true;
  const block = statement.parent;
  if (!ts.isBlock(block) && !ts.isSourceFile(block)) return true;
  const visit = (node: Node): true | undefined => {
    if (ts.isIdentifier(node) && resolvedDeclaration(node, checker) === declaration)
      return arrayResultExposed(outermostExpression(node)) || undefined;
    return ts.forEachChild(node, visit);
  };
  const siblings = declaration.parent.declarations;
  return (
    siblings.slice(siblings.indexOf(declaration) + 1).some(visit) ||
    block.statements.slice(block.statements.indexOf(statement) + 1).some(visit)
  );
}

function pipelineExposed(call: CallExpression, checker: CheckerAdapter): boolean {
  const value = outermostExpression(call);
  const parent = value.parent;
  if (ts.isVariableDeclaration(parent) && parent.initializer === value) return localPipelineExposed(parent, checker);
  return arrayResultExposed(value);
}

function pipelineOn(reference: Identifier): CallExpression | undefined {
  const receiver = outermostExpression(reference);
  const access = receiver.parent;
  if (
    (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) ||
    access.expression !== receiver
  )
    return;
  const call = access.parent;
  if (ts.isCallExpression(call) && call.expression === access && methodName(call) === 'pipeline') return call;
}

function storedPipelineUse(statement: Node, declaration: VariableDeclaration, checker: CheckerAdapter) {
  let call: CallExpression | undefined;
  let references = 0;
  function visit(node: Node) {
    if (ts.isIdentifier(node) && resolvedDeclaration(node, checker) === declaration) {
      references++;
      call = pipelineOn(node);
    }
    ts.forEachChild(node, visit);
  }
  visit(statement);
  return references === 1 ? call : undefined;
}

export { pipelineExposed, storedPipelineUse };
