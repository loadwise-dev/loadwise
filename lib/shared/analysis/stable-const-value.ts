import { ts } from '../../performance/engine/compiler.js';
import { constInitializer, isUnshadowedGlobal, referencesOf, symbolOf, unwrapExpression } from './ast-semantics.js';
import type { Expression, Identifier } from 'typescript';
import type { CheckerAdapter } from '../types.js';

const maxAliasDepth = 6;

function isRead(reference: Identifier): boolean {
  const parent = reference.parent;
  return ts.isSpreadAssignment(parent) || ts.isSpreadElement(parent) || ts.isTypeOfExpression(parent);
}

function stableConstValue(
  argument: Expression,
  checker: CheckerAdapter,
  isKnownRead?: (reference: Identifier) => boolean,
): Expression | undefined {
  let value = unwrapExpression(argument);
  for (let depth = 0; depth < maxAliasDepth && ts.isIdentifier(value); depth++) {
    if (value.text === 'undefined' && isUnshadowedGlobal(value, 'undefined', checker)) break;
    const initializer = constInitializer(value, checker);
    const declaration = symbolOf(value, checker)?.valueDeclaration;
    // The binding is constant, but other references could change the object it holds.
    if (
      !initializer ||
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !ts.isIdentifier(declaration.name) ||
      referencesOf(declaration.name, value.getSourceFile(), checker).some(
        (reference) => reference !== value && !isRead(reference) && !isKnownRead?.(reference),
      )
    )
      return;
    value = initializer;
  }
  return value;
}

export { stableConstValue };
