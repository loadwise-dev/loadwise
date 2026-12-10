import { modulePathOf } from '../analysis/call-syntax.js';
import type { CallExpression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// The declaration a call resolves to, and the package its module path belongs to.
function declarationOf(call: CallExpression, checker: CheckerAdapter): Node | undefined {
  return checker.getResolvedSignature(call)?.declaration;
}

function isInPackages(declaration: Node | undefined, packages: readonly string[]): boolean {
  const modulePath = declaration && modulePathOf(declaration);
  return !!modulePath && packages.some((name) => modulePath.startsWith(name));
}

export { declarationOf, isInPackages };
