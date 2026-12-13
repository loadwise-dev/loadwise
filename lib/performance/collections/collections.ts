import { ts } from '../../shared/analysis/compiler.js';
import { checkFilterExistence } from '../orm/filter-existence.js';
import { syncCallback } from './collection-bindings.js';
import { isMemberCall } from '../../shared/analysis/ast-helpers.js';
import { checkCollectionAssignment } from './collection-copy.js';
import { checkFind, checkMembership, checkRebuiltLookup } from './collection-lookups.js';
import { checkReducer } from './collection-reduce.js';
import { checkArrayDrain } from './array-drains.js';
import type { CallExpression, SyntaxKind } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

// The bound `indexOf()` is compared with when the comparison only asks whether the value is present. The kinds are
// read per call because the native engine swaps `ts` after modules load and numbers its SyntaxKind values differently.
function membershipBound(operator: SyntaxKind): string | undefined {
  switch (operator) {
    case ts.SyntaxKind.EqualsEqualsEqualsToken:
    case ts.SyntaxKind.ExclamationEqualsEqualsToken:
    case ts.SyntaxKind.EqualsEqualsToken:
    case ts.SyntaxKind.ExclamationEqualsToken:
    case ts.SyntaxKind.GreaterThanToken:
      return '-1';
    case ts.SyntaxKind.GreaterThanEqualsToken:
    case ts.SyntaxKind.LessThanToken:
      return '0';
  }
}

// `values.indexOf(value) !== -1` and its variants only ask whether the value is present, so a Set
// answers them; a position that is read or stored has no Set equivalent.
function isMembershipTest(call: CallExpression): boolean {
  const comparison = call.parent;
  if (!ts.isBinaryExpression(comparison) || comparison.left !== call) return false;
  const bound = membershipBound(comparison.operatorToken.kind);
  return bound !== undefined && comparison.right.getText() === bound;
}

function checkCollectionCall(call: CallExpression, context: PerformanceRuleContext): void {
  if (!isMemberCall(call) || ts.isOptionalChain(call)) return;
  switch (call.expression.name.text) {
    case 'filter':
      return checkFilterExistence(call, context, syncCallback(call.arguments[0]));
    case 'has':
    case 'get':
      return checkRebuiltLookup(call, context);
    case 'find':
    case 'findIndex':
      return checkFind(call, context);
    case 'includes':
      return checkMembership(call, context);
    case 'indexOf':
      if (isMembershipTest(call)) return checkMembership(call, context);
      return;
    case 'reduce':
    case 'reduceRight':
      return checkReducer(call, context);
    case 'shift':
      return checkArrayDrain(call, context);
  }
}

export { checkCollectionCall, checkCollectionAssignment };
