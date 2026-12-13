import { ts } from '../../shared/analysis/compiler.js';
import { findRepeatOwner } from '../collections/repeated.js';
import { isBatchCollection } from '../query-loops/query-loops.js';
import { typeormImportOf } from './orm-owners.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { RepeatOwner } from '../types/repeat-owner.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const MAX_FILTER_DEPTH = 3;

// `In(chunk)` anywhere in a read's options or a write's criteria, including beside a spread or
// inside a relation filter, handles one chunk of the loop's list per iteration: `count({ where: {
// id: In(chunk) } })`.
function passesInBatch(call: CallExpression, checker: CheckerAdapter) {
  const loop = findRepeatOwner(call, checker);
  return !!loop && call.arguments.some((argument: Expression) => hasInBatch(argument, loop, checker, 0));
}

function hasInBatch(expression: Expression, loop: RepeatOwner, checker: CheckerAdapter, depth: number): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isCallExpression(value) && ts.isIdentifier(value.expression) && value.arguments.length === 1)
    return typeormImportOf(value.expression, checker) === 'In' && isBatchCollection(value.arguments[0], loop, checker);
  // `const options = { where: { id: In(chunk) } }` built just before the call.
  if (ts.isIdentifier(value))
    return hasInBatchInConst(checker.getSymbolAtLocation(value)?.valueDeclaration, loop, checker, depth);
  // An array of WHERE objects is a disjunction, where any arm without the batch could match every
  // row, so only an array whose arms all carry the batch counts.
  if (depth < MAX_FILTER_DEPTH && ts.isArrayLiteralExpression(value))
    return (
      value.elements.length > 0 &&
      value.elements.every((arm) => !ts.isSpreadElement(arm) && hasInBatch(arm, loop, checker, depth + 1))
    );
  if (depth >= MAX_FILTER_DEPTH || !ts.isObjectLiteralExpression(value)) return false;
  return value.properties.some((property) => {
    if (ts.isPropertyAssignment(property)) return hasInBatch(property.initializer, loop, checker, depth + 1);
    // `{ where }` naming a const built just before the call.
    return (
      ts.isShorthandPropertyAssignment(property) &&
      hasInBatchInConst(checker.getShorthandAssignmentValueSymbol(property)?.valueDeclaration, loop, checker, depth + 1)
    );
  });
}

function hasInBatchInConst(
  declaration: Node | undefined,
  loop: RepeatOwner,
  checker: CheckerAdapter,
  depth: number,
): boolean {
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  )
    return false;
  const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  return (
    !!initializer &&
    (ts.isObjectLiteralExpression(initializer) || ts.isArrayLiteralExpression(initializer)) &&
    hasInBatch(initializer, loop, checker, depth)
  );
}

export { passesInBatch };
