// A path built from a request value that an earlier check found in a collection the request does not
// supply (`registered.files.includes(name)`, `ALLOWED.has(name)`), with an exit when it is absent.
// The collection's entries are not checked here, so the finding stays visible with a reason.
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import { isGuardedByCondition } from '../taint/guards.js';
import { strip, methodCall, referencedValues, sameReference } from './shared.js';
import type { Expression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const maxAliasDepth = 4;

const collectionGateReason =
  'The value is checked against a collection the request does not supply before this path is built. Confirm the collection holds only intended file names.';

function isCheckedInCollection(condition: Expression, truth: boolean, value: Expression, context: SecurityRuleContext) {
  // `collection.includes(value) === false` is the same check as `!collection.includes(value)`.
  if (ts.isBinaryExpression(condition)) {
    const operator = condition.operatorToken.kind;
    const left = strip(condition.left);
    const right = strip(condition.right);
    const isFalse = right.kind === ts.SyntaxKind.FalseKeyword;
    if (
      !isFalse ||
      (operator !== ts.SyntaxKind.EqualsEqualsEqualsToken && operator !== ts.SyntaxKind.ExclamationEqualsEqualsToken)
    )
      return false;
    return isCheckedInCollection(
      left,
      operator === ts.SyntaxKind.EqualsEqualsEqualsToken ? !truth : truth,
      value,
      context,
    );
  }
  const found = methodCall(condition, 'includes') ?? methodCall(condition, 'has');
  if (!truth || !found || !sameReference(found.call.arguments[0], value, context.checker)) return false;
  return !context.taint.trace(found.receiver, 'path');
}

// Every request value in the path, or the const it was copied from, passes such a check.
function isGatedValue(sink: Expression, value: Expression, context: SecurityRuleContext, depth: number): boolean {
  if (isGuardedByCondition(sink, (condition, truth) => isCheckedInCollection(strip(condition), truth, value, context)))
    return true;
  const identifier = strip(value);
  const initializer =
    depth < maxAliasDepth && ts.isIdentifier(identifier) && constInitializer(identifier, context.checker);
  return initializer ? isGatedExpression(sink, initializer, context, depth + 1) : false;
}

function isGatedExpression(sink: Expression, expression: Expression, context: SecurityRuleContext, depth: number) {
  const inputs = referencedValues(expression).filter((value) => context.taint.trace(value, 'path'));
  return inputs.length > 0 && inputs.every((value) => isGatedValue(sink, value, context, depth));
}

function isCollectionGated(sink: Expression, expression: Expression, context: SecurityRuleContext): boolean {
  return isGatedExpression(sink, expression, context, 0);
}

export { collectionGateReason, isCollectionGated };
