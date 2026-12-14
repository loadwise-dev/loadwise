// Small syntax helpers shared by the reliability rules that read source files.
import { ts } from '../shared/analysis/compiler.js';
import { testPathKind, testPathKindInProject } from '../shared/analysis/execution-context.js';
import { generatedSource } from '../maintainability/quality/duplicates.js';
import { hasBitFlag, withoutParentheses } from '../shared/analysis/ast-helpers.js';
import type { ElementAccessExpression, Expression, Node, PropertyAccessExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';

// How many `const` aliases are followed before giving up.
const MAX_ALIAS_DEPTH = 3;

type AccessExpression = PropertyAccessExpression | ElementAccessExpression;

// Static assets and bundled third-party code are copied as they are, not maintained here.
const vendoredFolder = /(?:^|\/)(?:vendors?|vendored|third[-_]party|assets|compiled)\//i;

// Vendored and generated sources are not the project's own code to fix.
function isVendoredOrGenerated(sourceFile: SourceFile, file: string): boolean {
  return vendoredFolder.test(normalizeSlashes(file)) || generatedSource(sourceFile, file);
}

// Test, vendored and generated sources are not the project's own code to fix.
function isIgnoredSource(sourceFile: SourceFile, file: string): boolean {
  return (
    Boolean(testPathKind(file) ?? testPathKindInProject(sourceFile.fileName)) || isVendoredOrGenerated(sourceFile, file)
  );
}

function findingAt(sourceFile: SourceFile, file: string, node: Node, ruleId: string, message: string): Finding {
  const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
  return { file, line: position.line + 1, column: position.character + 1, ruleId, message };
}

function isAccess(node: Node): node is AccessExpression {
  return ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node);
}

function within(node: Node, container: Node): boolean {
  return node.pos >= container.pos && node.end <= container.end && node.getSourceFile() === container.getSourceFile();
}

// A truth test or comparison observes a resource without giving it to another owner.
function inspectsOnly(node: Node): boolean {
  const parent = node.parent;
  if (ts.isIfStatement(parent)) return parent.expression === node;
  if (ts.isConditionalExpression(parent)) return parent.condition === node;
  if (ts.isPrefixUnaryExpression(parent)) return parent.operator === ts.SyntaxKind.ExclamationToken;
  if (ts.isTypeOfExpression(parent)) return true;
  return ts.isBinaryExpression(parent) && isEqualityOperator(parent.operatorToken.kind);
}

function isAssignmentOperator(kind: number): boolean {
  return kind >= ts.SyntaxKind.FirstAssignment && kind <= ts.SyntaxKind.LastAssignment;
}

function isEqualityOperator(kind: number): boolean {
  return (
    kind === ts.SyntaxKind.EqualsEqualsEqualsToken ||
    kind === ts.SyntaxKind.EqualsEqualsToken ||
    kind === ts.SyntaxKind.ExclamationEqualsEqualsToken ||
    kind === ts.SyntaxKind.ExclamationEqualsToken
  );
}

function isNegatedEquality(kind: number): boolean {
  return kind === ts.SyntaxKind.ExclamationEqualsEqualsToken || kind === ts.SyntaxKind.ExclamationEqualsToken;
}

export type { AccessExpression };
function constInitializerOf(declaration: Node | undefined): Expression | undefined {
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  // The native compiler has no getCombinedNodeFlags; a const declaration's list carries the flag.
  const declarationList = declaration.parent;
  if (!ts.isIdentifier(declaration.name) || !hasBitFlag(declarationList.flags, ts.NodeFlags.Const)) return;
  return declaration.initializer;
}

function constInitializer(node: Node, checker: CheckerAdapter): Expression | undefined {
  return constInitializerOf(checker.getSymbolAtLocation(node)?.valueDeclaration);
}

export {
  MAX_ALIAS_DEPTH,
  constInitializer,
  constInitializerOf,
  findingAt,
  inspectsOnly,
  isAccess,
  isAssignmentOperator,
  isEqualityOperator,
  isIgnoredSource,
  isNegatedEquality,
  isVendoredOrGenerated,
  vendoredFolder,
  within,
  withoutParentheses,
};
