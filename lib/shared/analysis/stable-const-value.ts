import { ts } from '../../performance/engine/compiler.js';
import { constInitializer, isUnshadowedGlobal, referencesOf, symbolOf, unwrapExpression } from './ast-semantics.js';
import type { Expression, Identifier } from 'typescript';
import type { CheckerAdapter } from '../types.js';
import { hasBitFlag } from './ast-helpers.js';

const maxAliasDepth = 6;

function isRead(reference: Identifier): boolean {
  const parent = reference.parent;
  return ts.isSpreadAssignment(parent) || ts.isSpreadElement(parent) || ts.isTypeOfExpression(parent);
}

function isImmutableLiteral(expression: Expression, checker: CheckerAdapter): boolean {
  return (
    ts.isStringLiteralLike(expression) ||
    ts.isNumericLiteral(expression) ||
    expression.kind === ts.SyntaxKind.NullKeyword ||
    expression.kind === ts.SyntaxKind.TrueKeyword ||
    expression.kind === ts.SyntaxKind.FalseKeyword ||
    (ts.isIdentifier(expression) && isUnshadowedGlobal(expression, 'undefined', checker))
  );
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
    // The binding is constant, but other references or cross-file imports could change the object it holds.
    if (
      !initializer ||
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !ts.isIdentifier(declaration.name) ||
      declaration.getSourceFile() !== value.getSourceFile() ||
      (hasBitFlag(ts.getCombinedModifierFlags(declaration), ts.ModifierFlags.Export) &&
        !isImmutableLiteral(initializer, checker)) ||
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
