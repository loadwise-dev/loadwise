// What a stable local still denotes at a given source position: a `const` or a `let` that is never written again,
// followed through its initializer up to the expression the binding was created from.
import { ts } from '../performance/engine/compiler.js';
import { isReassigned } from '../security/taint/guards.js';
import { isConstDeclaration } from '../shared/analysis/ast-helpers.js';
import type { Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

// A `const` or a `let` never written again still stands for the value it was initialized with. `before` limits the
// check to the writes that already happened at that source position.
function unwrapStableAlias(expression: Expression, checker: CheckerAdapter, before?: number): Expression {
  const sourceFile = expression.getSourceFile();
  const seen = new Set<Node>();
  let current = ts.skipOuterExpressions(expression);
  while (ts.isIdentifier(current)) {
    const symbol = checker.getSymbolAtLocation(current);
    const declaration = symbol?.valueDeclaration;
    if (!declaration || declaration.getSourceFile() !== sourceFile || seen.has(declaration)) break;
    seen.add(declaration);
    if (
      ts.isVariableDeclaration(declaration) &&
      declaration.initializer &&
      (isConstDeclaration(declaration) || (symbol && !isReassigned(sourceFile, symbol, checker, false, before)))
    ) {
      current = ts.skipOuterExpressions(declaration.initializer);
      continue;
    }
    break;
  }
  return current;
}

export { unwrapStableAlias };
