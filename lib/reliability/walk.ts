import { ts } from '../shared/analysis/compiler.js';
import type { Node, SourceFile } from 'typescript';

// Keep one traversal order only while the checks on this file run. A later pass may use a different tree.
const activeWalks = new WeakMap<SourceFile, readonly Node[]>();

function withSharedWalk<Result>(sourceFile: SourceFile, run: () => Result): Result {
  if (activeWalks.has(sourceFile)) return run();
  const nodes: Node[] = [];
  walkNodes(sourceFile, (node) => {
    nodes.push(node);
  });
  activeWalks.set(sourceFile, nodes);
  try {
    return run();
  } finally {
    activeWalks.delete(sourceFile);
  }
}

// Visits every node in source order with the selected compiler, so the native engine's trees walk the same way. An
// explicit stack keeps operator chains thousands deep off the call stack. A visitor that returns `true` stops the walk.
function walkNodes(root: Node, visit: (node: Node) => void | boolean, skipChildren?: (node: Node) => boolean): void {
  const order = !skipChildren && ts.isSourceFile(root) && activeWalks.get(root);
  if (order) {
    for (const node of order) if (visit(node) === true) return;
    return;
  }
  const pending = [root];
  for (let node = pending.pop(); node; node = pending.pop()) {
    if (visit(node) === true) return;
    if (skipChildren?.(node)) continue;
    const children: Node[] = [];
    ts.forEachChild(node, (child) => {
      children.push(child);
    });
    for (let index = children.length - 1; index >= 0; index--) pending.push(children[index]);
  }
}

export { walkNodes, withSharedWalk };
