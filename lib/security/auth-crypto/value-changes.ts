// Whether a cipher IV or option held in a variable can change before the call that uses it, shared
// by the Node `crypto` and the library cipher checks.
import { ts } from '../../shared/analysis/compiler.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';
import { isWebCryptoObject, libraryFunction, resolveConstant, referencesOf, variableDeclarationOf } from './shared.js';
import type { Expression, Node } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

// Whether `reference` can run before `call`: it comes earlier, sits inside the call, shares a loop
// with it, or lives in another function, which may run at any time.
function mayRunBefore(reference: Node, call: Node) {
  if (reference.getStart() < call.end) return true;
  const callFunction = enclosingFunction(call);
  if (enclosingFunction(reference) !== callFunction) return true;
  for (let node = call.parent; node && node !== callFunction; node = node.parent)
    if (ts.isIterationStatement(node, false) && reference.pos >= node.pos && reference.end <= node.end) return true;
  return false;
}

// The reference hands the value on, so the value may change through that other name: a call
// argument, a member read or write, a copy to another variable, property or array, or a new value
// assigned to the variable itself.
function passesValueOn(use: Node) {
  const parent = use.parent;
  return (
    (ts.isCallExpression(parent) && parent.arguments.some((argument) => argument === use)) ||
    ((ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) && parent.expression === use) ||
    (ts.isVariableDeclaration(parent) && parent.initializer === use) ||
    (ts.isBinaryExpression(parent) && parent.right === use) ||
    (ts.isPropertyAssignment(parent) && parent.initializer === use) ||
    ts.isShorthandPropertyAssignment(parent) ||
    ts.isArrayLiteralExpression(parent) ||
    ts.isAssignmentTarget(use)
  );
}

type ReadOnlyUse = (reference: Node) => boolean;
const noReadOnlyUse = () => false;
const possibleWrites = new WeakMap<Node, { checker: CheckerAdapter; readOnly: ReadOnlyUse; writes: Node[] }>();

// `const iv = new Uint8Array(12); crypto.getRandomValues(iv)`: a value handed on before `call` may
// change before use. `ownUse` is the reference being checked, and uses `isReadOnlyUse` accepts only
// read the value; neither counts.
function mayChangeBeforeUse(
  expression: Expression,
  context: SecurityRuleContext,
  ownUse: Node,
  call: Node,
  isReadOnlyUse: ReadOnlyUse = noReadOnlyUse,
) {
  const identifier = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(identifier)) return false;
  const declaration = variableDeclarationOf(identifier, context.checker);
  if (!declaration || !ts.isIdentifier(declaration.name)) return false;
  let cached = possibleWrites.get(declaration);
  if (!cached || cached.checker !== context.checker || cached.readOnly !== isReadOnlyUse) {
    const writes = referencesOf(declaration.name, context.sourceFile, context.checker).filter((reference) => {
      if (isReadOnlyUse(reference)) return false;
      let use: Node = reference;
      while (ts.isOuterExpression(use.parent)) use = use.parent;
      return passesValueOn(use);
    });
    cached = { checker: context.checker, readOnly: isReadOnlyUse, writes };
    possibleWrites.set(declaration, cached);
  }
  return cached.writes.some((reference) => reference !== ownUse && mayRunBefore(reference, call));
}

// `Buffer.alloc(12, randomBytes(12))` uses random bytes, unlike a computed configuration value.
function hasRandomFill(value: Expression, context: SecurityRuleContext) {
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  if (value.expression.name.text !== 'alloc' || value.arguments.length < 2) return false;
  const fill = resolveConstant(value.arguments[1], context.checker);
  if (!ts.isCallExpression(fill)) return false;
  if (libraryFunction(fill, context, ['crypto']) === 'randomBytes') return true;
  const callee = ts.skipOuterExpressions(fill.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'getRandomValues' &&
    isWebCryptoObject(ts.skipOuterExpressions(callee.expression), context.checker)
  );
}

export { mayChangeBeforeUse, hasRandomFill };
