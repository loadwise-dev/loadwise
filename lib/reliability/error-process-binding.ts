import { ts } from '../performance/engine/compiler.js';
import {
  identifiersByName,
  isUnshadowedGlobal,
  outermostExpression,
  resolveImportedBinding,
  symbolOf,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';
import type { Identifier, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';

const nodeTypePath = /(?:^|\/)node_modules\/@types\/node\//;

// TypeScript may represent a sibling JavaScript assignment to process.env.FOO as an
// assignment declaration of the receiver, even though it does not introduce a process binding.
function isSyntheticReceiver(declaration: Node, caller: SourceFile): boolean {
  if (
    !ts.isIdentifier(declaration) ||
    declaration.text !== 'process' ||
    declaration.getSourceFile() === caller ||
    !(declaration.getSourceFile().flags & ts.NodeFlags.JavaScriptFile)
  )
    return false;
  let member: Node = declaration;
  while (ts.isPropertyAccessExpression(member.parent) || ts.isElementAccessExpression(member.parent)) {
    if (member.parent.expression !== member) break;
    member = member.parent;
  }
  return (
    member !== declaration &&
    ts.isBinaryExpression(member.parent) &&
    member.parent.left === member &&
    member.parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
  );
}

function reassignsProcess(file: SourceFile, symbol: SymbolAdapter | undefined, checker: CheckerAdapter): boolean {
  return (identifiersByName(file).get('process') ?? []).some((identifier) => {
    const member = identifier.parent;
    if (
      ts.isPropertyAccessExpression(member) &&
      member.name === identifier &&
      isUnshadowedGlobal(unwrapExpression(member.expression), 'globalThis', checker)
    )
      return ts.isAssignmentTarget(outermostExpression(member));
    return symbolOf(identifier, checker) === symbol && ts.isAssignmentTarget(outermostExpression(identifier));
  });
}

function isGlobalProcess(node: Identifier, checker: CheckerAdapter): boolean {
  if (node.text !== 'process') return false;
  const symbol = symbolOf(node, checker);
  const caller = node.getSourceFile();
  const sources = new Set([caller]);
  for (const declaration of symbol?.declarations ?? []) {
    const file = declaration.getSourceFile();
    if (file.isDeclarationFile && nodeTypePath.test(normalizeSlashes(file.fileName))) continue;
    if (!(symbol && symbol.flags & ts.SymbolFlags.Assignment) || !isSyntheticReceiver(declaration, caller))
      return false;
    sources.add(file);
  }
  return ![...sources].some((file) => reassignsProcess(file, symbol, checker));
}

// Accept the Node global or an import of the process module, rather than a local lookalike.
function isProcess(node: Node, checker: CheckerAdapter | undefined): boolean {
  if (!ts.isIdentifier(node)) return false;
  if (!checker) return node.text === 'process';
  if (isGlobalProcess(node, checker)) return true;
  const binding = resolveImportedBinding(node, checker);
  return (
    binding?.module === 'process' &&
    (binding.exported === '*' ||
      (binding.exported === 'default' && resolveImportedBinding(node, checker, { allowRequire: false }) !== undefined))
  );
}

export { isProcess };
