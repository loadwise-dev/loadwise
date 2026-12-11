import { ts } from '../performance/engine/compiler.js';
import {
  identifiersByName,
  isUnshadowedGlobal,
  outermostExpression,
  resolveImportedBinding,
  staticMemberName,
  symbolOf,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';
import type { Expression, Identifier, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';

const nodeTypePath = /(?:^|\/)node_modules\/@types\/node\//;
const writesByFile = new WeakMap<SourceFile, readonly Expression[]>();

function isBuiltinProcessImport(node: Node, checker: CheckerAdapter): boolean {
  const binding = resolveImportedBinding(node, checker);
  return (
    binding?.module === 'process' &&
    (binding.exported === '*' ||
      (binding.exported === 'default' && resolveImportedBinding(node, checker, { allowRequire: false }) !== undefined))
  );
}

function isAmbientNodeProcess(declaration: Node, checker: CheckerAdapter): boolean {
  const source = declaration.getSourceFile();
  if (!source.isDeclarationFile) return false;
  if (nodeTypePath.test(normalizeSlashes(source.fileName))) return true;
  if (!ts.isVariableDeclaration(declaration) || !declaration.type || !ts.isTypeReferenceNode(declaration.type))
    return false;
  const name = declaration.type.typeName;
  if (
    !ts.isQualifiedName(name) ||
    !ts.isIdentifier(name.left) ||
    name.left.text !== 'NodeJS' ||
    name.right.text !== 'Process'
  )
    return false;
  const type = checker.getTypeAtLocation(declaration.type);
  return ['exit', 'exitCode', 'env', 'versions'].every((member) => type.getProperty(member) !== undefined);
}

// TypeScript may represent a sibling JavaScript assignment to process.env.FOO as an
// assignment declaration of the receiver, even though it does not introduce a process binding.
function isSyntheticReceiver(declaration: Node, name: string, excludedFile?: SourceFile): boolean {
  if (
    !ts.isIdentifier(declaration) ||
    declaration.text !== name ||
    declaration.getSourceFile() === excludedFile ||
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

function possibleWrites(file: SourceFile): readonly Expression[] {
  const known = writesByFile.get(file);
  if (known) return known;
  const writes: Expression[] = [];
  writesByFile.set(file, writes);
  if (!file.text.includes('process')) return writes;
  function visit(node: Node): void {
    const key = staticMemberName(node);
    if (
      (ts.isIdentifier(node) && node.text === 'process') ||
      ((ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
        (key === 'process' || key === 'exit'))
    ) {
      const target = outermostExpression(node);
      if (ts.isAssignmentTarget(target) || ts.isDeleteExpression(target.parent)) writes.push(node);
    }
    ts.forEachChild(node, visit);
  }
  visit(file);
  return writes;
}

function isGlobalAlias(node: Node, checker: CheckerAdapter): boolean {
  if (isUnshadowedGlobal(node, 'globalThis', checker) || isUnshadowedGlobal(node, 'global', checker)) return true;
  if (!ts.isIdentifier(node) || node.text !== 'global') return false;
  const symbol = symbolOf(node, checker);
  return (
    !!symbol &&
    !!(symbol.flags & ts.SymbolFlags.Assignment) &&
    !!symbol.declarations?.length &&
    symbol.declarations.every((declaration) => isSyntheticReceiver(declaration, 'global'))
  );
}

function globalProcessMember(node: Node, checker: CheckerAdapter): boolean {
  return (
    (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
    staticMemberName(node) === 'process' &&
    isGlobalAlias(unwrapExpression(node.expression), checker)
  );
}

function processReceiver(node: Node, symbol: SymbolAdapter | undefined, checker: CheckerAdapter): boolean {
  if (globalProcessMember(node, checker)) return true;
  if (!ts.isIdentifier(node)) return false;
  return (
    isBuiltinProcessImport(node, checker) ||
    (node.text === 'process' && (symbolOf(node, checker) === symbol || isUnshadowedGlobal(node, 'process', checker)))
  );
}

function unreferencedPrivateFunction(write: Node, checker: CheckerAdapter): boolean {
  const scope = ts.findAncestor(write, ts.isFunctionLike);
  if (
    !scope ||
    !ts.isFunctionDeclaration(scope) ||
    !scope.name ||
    ts
      .getModifiers(scope)
      ?.some(
        (modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword || modifier.kind === ts.SyntaxKind.DefaultKeyword,
      )
  )
    return false;
  // Ordinary script top-level declarations can be called from other input files.
  const source = scope.getSourceFile();
  if (scope.parent === source && !ts.isExternalModule(source) && !source.fileName.endsWith('.mjs')) return false;
  const symbol = symbolOf(scope.name, checker);
  return (
    !!symbol &&
    (identifiersByName(source).get(scope.name.text) ?? []).every(
      (reference) => reference === scope.name || symbolOf(reference, checker) !== symbol,
    )
  );
}

function afterDirectExit(write: Node, reference: Identifier): boolean {
  const receiver = outermostExpression(reference);
  const member = receiver.parent;
  if (!ts.isPropertyAccessExpression(member) && !ts.isElementAccessExpression(member)) return false;
  const call = member.parent;
  if (!ts.isCallExpression(call) || call.expression !== member || call.questionDotToken || member.questionDotToken)
    return false;
  const statement = outermostExpression(call).parent;
  if (!ts.isExpressionStatement(statement) || !ts.isBlock(statement.parent)) return false;
  for (let node = write; node.parent; node = node.parent) {
    if (ts.isFunctionLike(node) || ts.isClassLike(node)) return false;
    if (node.parent === statement.parent) return node.pos >= statement.end;
  }
  return false;
}

function changesProcess(
  target: Expression,
  reference: Identifier,
  member: 'exit' | 'exitCode',
  global: boolean,
  checker: CheckerAdapter,
): boolean {
  const symbol = symbolOf(reference, checker);
  if (
    global &&
    (globalProcessMember(target, checker) ||
      (ts.isIdentifier(target) && target.text === 'process' && symbolOf(target, checker) === symbol))
  ) {
    const assignment = outermostExpression(target).parent;
    return !(
      ts.isBinaryExpression(assignment) &&
      (assignment.operatorToken.kind === ts.SyntaxKind.QuestionQuestionEqualsToken ||
        assignment.operatorToken.kind === ts.SyntaxKind.BarBarEqualsToken) &&
      isBuiltinProcessImport(unwrapExpression(assignment.right), checker)
    );
  }
  return (
    member === 'exit' &&
    (ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target)) &&
    staticMemberName(target) === 'exit' &&
    processReceiver(unwrapExpression(target.expression), symbol, checker)
  );
}

function processSources(node: Identifier, checker: CheckerAdapter, global: boolean): Set<SourceFile> | undefined {
  const symbol = symbolOf(node, checker);
  const caller = node.getSourceFile();
  const sources = new Set([caller]);
  for (const declaration of global ? (symbol?.declarations ?? []) : []) {
    const file = declaration.getSourceFile();
    if (isAmbientNodeProcess(declaration, checker)) continue;
    if (!(symbol && symbol.flags & ts.SymbolFlags.Assignment) || !isSyntheticReceiver(declaration, 'process', caller))
      return;
    sources.add(file);
  }
  for (const statement of caller.statements) {
    if (
      !ts.isImportDeclaration(statement) ||
      statement.importClause ||
      !ts.isStringLiteralLike(statement.moduleSpecifier) ||
      !statement.moduleSpecifier.text.startsWith('.')
    )
      continue;
    const imported = checker.getSymbolAtLocation(statement.moduleSpecifier)?.declarations?.find(ts.isSourceFile);
    if (imported && !imported.isDeclarationFile) sources.add(imported);
  }
  return sources;
}

// Accept the Node global or an import of the process module, rather than a local lookalike.
function isProcess(node: Node, checker: CheckerAdapter | undefined, member: 'exit' | 'exitCode'): boolean {
  if (!ts.isIdentifier(node)) return false;
  if (!checker) return node.text === 'process';
  const global = !isBuiltinProcessImport(node, checker);
  if (global && node.text !== 'process') return false;
  const sources = processSources(node, checker, global);
  return (
    !!sources &&
    ![...sources].some((source) =>
      possibleWrites(source).some(
        (write) =>
          changesProcess(write, node, member, global, checker) &&
          !(member === 'exit' && afterDirectExit(write, node)) &&
          !unreferencedPrivateFunction(write, checker),
      ),
    )
  );
}

export { isProcess };
