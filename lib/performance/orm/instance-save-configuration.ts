import { ts } from '../../shared/analysis/compiler.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

function configurationArgumentHasOwner(
  argument: Expression,
  checker: CheckerAdapter,
  isOwner: (value: Expression) => boolean,
): boolean {
  const value = unwrapExpression(argument);
  if (!value) return false;
  if (isOwner(value)) return true;
  return (
    ts.isObjectLiteralExpression(value) &&
    value.properties.some((property) => {
      const member = configurationPropertyValue(property, checker);
      return member !== undefined && isOwner(member);
    })
  );
}

function configurationPropertyValue(
  owner: ReturnType<typeof effectiveProperty>,
  checker: CheckerAdapter,
): Expression | undefined {
  const assigned =
    owner && owner !== 'unknown' && ts.isPropertyAssignment(owner) ? unwrapExpression(owner.initializer) : undefined;
  const shorthand =
    owner && owner !== 'unknown' && ts.isShorthandPropertyAssignment(owner)
      ? checker.getShorthandAssignmentValueSymbol(owner)?.valueDeclaration
      : undefined;
  return (
    assigned ??
    (shorthand &&
    ts.isVariableDeclaration(shorthand) &&
    ts.isVariableDeclarationList(shorthand.parent) &&
    hasBitFlag(shorthand.parent.flags, ts.NodeFlags.Const)
      ? unwrapExpression(shorthand.initializer)
      : undefined)
  );
}

export { configurationArgumentHasOwner, configurationPropertyValue };
