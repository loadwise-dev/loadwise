import { ts } from '../../shared/analysis/compiler.js';
import { isFunctionLikeDeclaration } from '../request/request-handlers.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';
import type { Node } from 'typescript';

function functionBody(node: Node): Node {
  const owner = enclosingFunction(node);
  return (owner && isFunctionLikeDeclaration(owner) ? owner.body : undefined) ?? node.getSourceFile();
}

function forEachInScope(scope: Node, visit: (node: Node) => void): void {
  (function walk(node: Node): void {
    visit(node);
    ts.forEachChild(node, walk);
  })(scope);
}

export { forEachInScope, functionBody };
