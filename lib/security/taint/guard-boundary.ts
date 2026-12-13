import { ts } from '../../shared/analysis/compiler.js';
import type { Node, SignatureDeclaration } from 'typescript';

// How far up from a use a guard of a stable binding can sit: the use's own function, or the function
// that declares the binding when only arrow functions and function expressions lie between them.
// Those are created where they appear, so after a guard that precedes them; a hoisted function
// declaration or a method can run before the guard.
export function guardBoundary(declaration: Node, fn: SignatureDeclaration): SignatureDeclaration {
  const declaring = ts.findAncestor(declaration, ts.isFunctionLike);
  let boundary = fn;
  while (boundary !== declaring && (ts.isArrowFunction(boundary) || ts.isFunctionExpression(boundary))) {
    const outer = ts.findAncestor(boundary.parent, ts.isFunctionLike);
    if (!outer) return fn;
    boundary = outer;
  }
  return boundary === declaring ? boundary : fn;
}
