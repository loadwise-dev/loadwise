import { ts } from '../shared/analysis/compiler.js';
import { unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { changesWorkingDirectory, executedOwner, memberOf, namedFunction } from './parse-failure-paths.js';
import { isAccess } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type { CallExpression, FunctionLikeDeclaration, Node } from 'typescript';
import type { Scan } from './types/parse-failure.js';

export function directoryChangeSites(scan: Scan): Node[] {
  if (!/chdir|\\/.test(scan.sourceFile.text)) return [];
  const changes = new Set<Node>();
  walkNodes(scan.sourceFile, (node) => {
    if (changesWorkingDirectory(node, scan.checker) && !completedModuleSetup(node)) changes.add(node);
  });
  if (![...changes].some((site) => executedOwner(site))) return [...changes];
  const callers = new Map<Node, CallExpression[]>();
  walkNodes(scan.sourceFile, (node) => {
    if (!ts.isCallExpression(node)) return;
    const callee = unwrapExpression(node.expression);
    const symbolNode = ts.isIdentifier(callee)
      ? callee
      : isAccess(callee)
        ? ts.isPropertyAccessExpression(callee)
          ? callee.name
          : callee
        : undefined;
    if (!symbolNode) return;
    for (const declaration of scan.checker.getSymbolAtLocation(symbolNode)?.declarations ?? []) {
      if (declaration.getSourceFile() !== scan.sourceFile) continue;
      const existing = callers.get(declaration);
      if (existing) existing.push(node);
      else callers.set(declaration, [node]);
    }
  });
  const visited = new Set<FunctionLikeDeclaration>();
  for (const site of changes) {
    const owner = executedOwner(site);
    if (!owner || visited.has(owner)) continue;
    visited.add(owner);
    const declaration = namedFunction(owner)?.declaration ?? memberOf(owner)?.member;
    if (declaration) for (const call of callers.get(declaration) ?? []) changes.add(call);
  }
  return [...changes];
}

function statementIn(block: Node, node: Node): Node | undefined {
  return ts.findAncestor(node, (ancestor) => ancestor.parent === block && ts.isStatement(ancestor));
}

function completedModuleSetup(change: Node): boolean {
  if (!ts.isCallExpression(change) || change.arguments.length !== 1 || !ts.isStringLiteralLike(change.arguments[0]))
    return false;
  const statement = change.parent;
  if (!ts.isExpressionStatement(statement) || !ts.isSourceFile(statement.parent)) return false;
  // Hoisted function declarations have no execution here. Any other preceding statement may have started work.
  for (const earlier of statement.parent.statements) {
    if (earlier === statement) return true;
    if (
      !ts.isImportDeclaration(earlier) &&
      !ts.isFunctionDeclaration(earlier) &&
      !ts.isTypeAliasDeclaration(earlier) &&
      !ts.isInterfaceDeclaration(earlier)
    )
      return false;
  }
  return false;
}

// Prove that an operation has finished in an earlier sibling statement of this execution scope.
function precedes(first: Node, second: Node, otherOperation: Node): boolean {
  const block = ts.findAncestor(
    first,
    (node) => (ts.isBlock(node) || ts.isSourceFile(node)) && node.pos <= second.pos && node.end >= second.end,
  );
  if (!block) return false;
  // A change after the write can precede the next write when the read lives outside the loop, and vice versa.
  const repeats = ts.findAncestor(block, (parent) => {
    if (ts.isFunctionLike(parent)) return 'quit';
    return (
      ts.isIterationStatement(parent, false) &&
      (otherOperation.pos < parent.pos ||
        otherOperation.end > parent.end ||
        otherOperation.getSourceFile() !== parent.getSourceFile())
    );
  });
  if (repeats) return false;
  const firstStep = statementIn(block, first);
  const secondStep = statementIn(block, second);
  return !!firstStep && !!secondStep && firstStep.end <= secondStep.pos;
}

export function stableDirectoryBetween(read: Node, write: Node, changes: readonly Node[], readCall?: Node): boolean {
  if (!changes.length) return true;
  const readOwner = executedOwner(read);
  const writeOwner = executedOwner(write);
  return !changes.some((change) => {
    const owner = executedOwner(change);
    // The reader's body is checked at the read itself. Its projected call can include work done before that read.
    if (change === readCall) return false;
    if (owner === readOwner && precedes(change, read, write)) return false;
    if (owner === writeOwner && precedes(write, change, readCall ?? read)) return false;
    if (readCall && owner === writeOwner && precedes(change, readCall, write)) return false;
    return owner === readOwner || owner === writeOwner || owner === undefined;
  });
}
