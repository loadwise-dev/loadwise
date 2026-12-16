import * as ts from 'typescript';
import type { SiteFixBuilder } from '../../shared/types.js';

// Even a call that doesn't mention the name can invoke a hoisted function
// which reads the binding before its initializer has finished.
function inertInitializer(value: ts.Expression | undefined): boolean {
  if (!value) return false;
  return (
    ts.isNumericLiteral(value) ||
    ts.isStringLiteralLike(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

function conflicts(scope: ts.Node, name: ts.Identifier, declaration: ts.VariableDeclaration): boolean {
  function visit(node: ts.Node): boolean {
    if (ts.isIdentifier(node)) {
      if (node.text === 'eval') return true;
      if (node !== name && node.text === name.text) {
        if (node.pos < declaration.end) return true;
        if ('name' in node.parent && node.parent.name === node) return true;
      }
    }
    return ts.forEachChild(node, visit) ?? false;
  }
  return visit(scope);
}

const localVar: SiteFixBuilder = ({ finding, node, sourceFile }) => {
  if (!sourceFile || !/\.(?:[cm]?ts|tsx)$/i.test(sourceFile.fileName) || finding.contextualReason) return;
  if (!node || !ts.isVariableDeclarationList(node) || node.declarations.length !== 1) return;
  const keyword = node.getFirstToken(sourceFile);
  if (keyword?.kind !== ts.SyntaxKind.VarKeyword) return;
  const offset = keyword.getStart(sourceFile);
  const location = sourceFile.getLineAndCharacterOfPosition(offset);
  if (location.line + 1 !== finding.line || location.character + 1 !== finding.column) return;
  const statement = node.parent;
  if (!ts.isVariableStatement(statement) || statement.modifiers?.length) return;
  const block = statement.parent;
  if (!ts.isBlock(block) || !ts.isFunctionLike(block.parent) || block.statements[0] !== statement) return;
  const [declaration] = node.declarations;
  const name = declaration.name;
  if (!ts.isIdentifier(name) || !inertInitializer(declaration.initializer) || ['arguments', 'let'].includes(name.text))
    return;
  if (conflicts(block.parent, name, declaration)) return;
  return {
    edits: [{ start: offset, end: keyword.end, text: 'let' }],
    note: 'The first local declaration can keep its assignments with a block-scoped let.',
  };
};

export default { 'var-declaration': localVar };
