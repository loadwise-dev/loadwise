import { ts } from '../../shared/analysis/compiler.js';
import { writtenBindings } from '../collections/collection-bindings.js';
import { elementBinding, outerExpression } from '../collections/repeated.js';
import { resolvedSymbol } from '../schema/ts-helpers.js';
import { iteratedCollection } from './service-loop-collections.js';
import type { CallExpression, Expression, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { RepeatOwner } from '../types/repeat-owner.js';

// `a ?? []` and `a || []` walk `a`; the fallback only keeps the loop valid.
function withoutFallback(expression: Expression): Expression {
  const value = ts.skipOuterExpressions(expression);
  const isFallback =
    ts.isBinaryExpression(value) &&
    (value.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      value.operatorToken.kind === ts.SyntaxKind.BarBarToken);
  if (!isFallback) return value;
  const fallback = ts.skipOuterExpressions(value.right);
  return ts.isArrayLiteralExpression(fallback) && fallback.elements.length === 0 ? withoutFallback(value.left) : value;
}

function chainRoot(expression: Expression): Expression {
  let current = ts.skipOuterExpressions(expression);
  while (
    ts.isPropertyAccessExpression(current) ||
    ts.isElementAccessExpression(current) ||
    ts.isNonNullExpression(current)
  )
    current = ts.skipOuterExpressions(current.expression);
  return current;
}

// `this.dependency.stores`: the first property read from `this` is a constructor-injected
// dependency.
function isInjectedDependencyMember(collection: Expression, checker: CheckerAdapter, reducer: boolean): boolean {
  const input = withoutFallback(collection);
  let current = input;
  let field: PropertyAccessExpression | undefined;
  while (ts.isPropertyAccessExpression(current)) {
    field = current;
    current = ts.skipOuterExpressions(current.expression);
  }
  if (!field || current.kind !== ts.SyntaxKind.ThisKeyword) return false;
  const declaration = resolvedSymbol(field.name, checker)?.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration) || !ts.isConstructorDeclaration(declaration.parent)) return false;
  // A dependency can expose a different list of records on every read. Only exempt a
  // reducer walking the readonly collection passed directly to the constructor.
  return (
    !reducer ||
    (field === input && !!declaration.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ReadonlyKeyword))
  );
}

// A reducer's first parameter is the accumulator, which may come from a different source.
function reducerCallback(owner: RepeatOwner) {
  if (ts.isArrowFunction(owner) || ts.isFunctionExpression(owner)) {
    const call = outerExpression(owner).parent;
    if (ts.isCallExpression(call) && ts.isPropertyAccessExpression(call.expression)) {
      const method = call.expression.name.text;
      if (method === 'reduce' || method === 'reduceRight') return owner;
    }
  }
}

// Walking the handful of clients or stores a service was constructed with and calling each one is
// not a per-record loop: the number of iterations is fixed by how the application is wired, not by
// the data.
export function callsInjectedInstance(node: CallExpression, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  const collection = iteratedCollection(owner);
  const reducer = reducerCallback(owner);
  const element = reducer ? reducer.parameters[1]?.name : elementBinding(owner);
  const callee = node.expression;
  if (!collection || !element || !ts.isIdentifier(element) || !ts.isPropertyAccessExpression(callee)) return false;
  const receiver = reducer ? ts.skipOuterExpressions(callee.expression) : chainRoot(callee.expression);
  if (
    !ts.isIdentifier(receiver) ||
    receiver.text !== element.text ||
    !isInjectedDependencyMember(collection, checker, !!reducer)
  )
    return false;
  const binding = checker.getSymbolAtLocation(receiver);
  return binding?.valueDeclaration === element.parent && !writtenBindings(owner, checker).reassigned.has(binding);
}
