import type { Node } from 'typescript';
import type { WalkStep } from '../types/walk.js';
import { childBuffer, bufferChildren, clearChildBuffer } from '../quality/child-buffer.js';

// Visits every node in source order. An explicit stack keeps operator chains thousands deep off the
// call stack.
function walkNodes(root: Node, visit: (node: Node) => void): void {
  const pending = [root];
  try {
    for (let node = pending.pop(); node; node = pending.pop()) {
      visit(node);
      for (let index = bufferChildren(node) - 1; index >= 0; index--) pending.push(childBuffer[index]);
    }
  } finally {
    clearChildBuffer();
  }
}

// Like walkNodes, for searches that prune subtrees or end at the first match. Returns whether a
// visit ended the walk.
function searchNodes(root: Node, visit: (node: Node) => WalkStep): boolean {
  const pending = [root];
  try {
    for (let node = pending.pop(); node; node = pending.pop()) {
      const step = visit(node);
      if (step === 'stop') return true;
      if (step === 'skip-children') continue;
      for (let index = bufferChildren(node) - 1; index >= 0; index--) pending.push(childBuffer[index]);
    }
    return false;
  } finally {
    clearChildBuffer();
  }
}

export { walkNodes, searchNodes };
