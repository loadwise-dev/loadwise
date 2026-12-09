// Generic identifier-reference lookup shared by every rule domain: which other identifiers in a scope
// resolve to the same binding. It does not depend on any one rule's library knowledge.
import { ts } from '../../performance/engine/compiler.js';
import type { Identifier, Node } from 'typescript';
import type { CheckerAdapter } from '../types.js';

// Every other identifier under `scope` that resolves to the same symbol as `identifier`.
function referencesOf(identifier: Identifier, scope: Node, checker: CheckerAdapter): Identifier[] {
  const symbol = checker.getSymbolAtLocation(identifier);
  const references: Identifier[] = [];
  (function visit(node: Node): void {
    if (
      ts.isIdentifier(node) &&
      node !== identifier &&
      node.text === identifier.text &&
      (ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node)) === symbol
    )
      references.push(node);
    ts.forEachChild(node, visit);
  })(scope);
  return references;
}

export { referencesOf };
