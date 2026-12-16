import { ts } from '../../shared/analysis/compiler.js';
import { effectiveProperty, resolveImportedBinding, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { smallLiteralLimit } from '../collections/collection-bindings.js';
import { standardInterface } from '../collections/repeated.js';
import { constSource, containsMatchingNode, identifiersByName, valueSymbol } from './phase5-ast.js';
import type { Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

function fixedPushCount(reference: Identifier, scope: Node, checker: CheckerAdapter): number | undefined {
  const member = reference.parent;
  if (!ts.isPropertyAccessExpression(member) || member.expression !== reference || member.name.text !== 'push') return;
  const call = member.parent;
  if (!ts.isCallExpression(call) || call.expression !== member || !ts.isExpressionStatement(call.parent)) return;
  // A direct statement in a block, conditional or try statement runs at most once per entry into the declaring block.
  for (let owner = call.parent.parent; owner !== scope; owner = owner.parent) {
    if (!ts.isBlock(owner) && !ts.isIfStatement(owner) && !ts.isTryStatement(owner)) return;
  }
  if (call.arguments.some(ts.isSpreadElement) || standardInterface(call, checker) !== 'Array') return;
  return call.arguments.length;
}

function fixedInitializerSize(source: Expression, checker: CheckerAdapter): number | undefined {
  if (ts.isArrayLiteralExpression(source))
    return source.elements.some(ts.isSpreadElement) ? undefined : source.elements.length;
  if (!ts.isCallExpression(source)) return;
  const factory = unwrapExpression(source.expression);
  if (!ts.isArrowFunction(factory) || !ts.isBlock(factory.body) || factory.modifiers?.length) return;
  const last = factory.body.statements.at(-1);
  if (!last || !ts.isReturnStatement(last) || !last.expression || !ts.isIdentifier(last.expression)) return;
  const result = last.expression;
  const declaration = valueSymbol(result, checker)?.valueDeclaration;
  if (!declaration || ts.findAncestor(declaration, ts.isFunctionLike) !== factory) return;
  // Earlier exits may only return an empty list. Never trust a result that can
  // escape into a helper or grow in a loop.
  if (
    containsMatchingNode(
      factory.body,
      (node) =>
        ts.isReturnStatement(node) &&
        node !== last &&
        (!node.expression || !ts.isArrayLiteralExpression(node.expression) || node.expression.elements.length > 0),
    )
  )
    return;
  const initial = constSource(result, checker);
  if (initial && ts.isArrayLiteralExpression(initial)) return fixedListSize(result, initial, checker);
}

function fixedListSize(identifier: Identifier, source: Expression, checker: CheckerAdapter): number | undefined {
  let count = fixedInitializerSize(source, checker);
  if (count === undefined) return;
  const binding = valueSymbol(identifier, checker);
  const declaration = binding?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const scope = declaration.parent.parent.parent;
  if (!ts.isBlock(scope)) return;
  // Count every append site, even in exclusive branches, for a conservative upper bound.
  for (const reference of identifiersByName(scope).get(identifier.text) ?? []) {
    if (reference === declaration.name || reference === identifier || valueSymbol(reference, checker) !== binding)
      continue;
    const appended = fixedPushCount(reference, scope, checker);
    if (appended === undefined) return;
    count += appended;
    if (count > smallLiteralLimit) return;
  }
  return count <= smallLiteralLimit ? count : undefined;
}

export function isSmallLiteralWithFixedPushes(identifier: Identifier, checker: CheckerAdapter): boolean {
  const source = constSource(identifier, checker);
  return !!source && fixedListSize(identifier, source, checker) !== undefined;
}

function queuedTask(reference: Identifier, checker: CheckerAdapter): Identifier | undefined {
  const member = reference.parent;
  if (!ts.isPropertyAccessExpression(member) || member.expression !== reference || member.name.text !== 'push') return;
  const push = member.parent;
  if (
    !ts.isCallExpression(push) ||
    push.expression !== member ||
    push.arguments.length !== 1 ||
    !ts.isExpressionStatement(push.parent)
  )
    return;
  const [task] = push.arguments;
  if (
    !ts.isCallExpression(task) ||
    !ts.isPropertyAccessExpression(task.expression) ||
    task.expression.name.text !== 'addTask' ||
    !ts.isIdentifier(task.expression.expression)
  )
    return;
  const [callback] = task.arguments;
  if (task.arguments.length !== 1 || !ts.isArrowFunction(callback) || callback.parameters.length) return;
  const queue = task.expression.expression;
  const initial = constSource(queue, checker);
  if (
    !initial ||
    !ts.isNewExpression(initial) ||
    !ts.isIdentifier(initial.expression) ||
    !initial.expression.text.endsWith('Queue')
  )
    return;
  const options = initial.arguments?.[0];
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  const limit = effectiveProperty(options, 'concurrency');
  if (!limit || limit === 'unknown' || !ts.isPropertyAssignment(limit) || !ts.isNumericLiteral(limit.initializer))
    return;
  const concurrency = Number(limit.initializer.text);
  if (Number.isSafeInteger(concurrency) && concurrency > 0) return queue;
}

// Only an existing, shared queue bounds the running tasks. Enqueuing a callback
// per item can still grow the waiting list and allocate a promise for each item.
export function queuedBatchReason(list: Identifier, checker: CheckerAdapter): string | undefined {
  const initial = constSource(list, checker);
  if (!initial || !ts.isArrayLiteralExpression(initial) || initial.elements.length) return;
  const binding = valueSymbol(list, checker);
  const declaration = binding?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration)) return;
  const scope = declaration.parent.parent.parent;
  if (!ts.isBlock(scope)) return;
  let shared: Identifier | undefined;
  for (const reference of identifiersByName(scope).get(list.text) ?? []) {
    if (reference === declaration.name || reference === list || valueSymbol(reference, checker) !== binding) continue;
    const queue = queuedTask(reference, checker);
    const owner = queue && valueSymbol(queue, checker)?.valueDeclaration;
    if (!owner || owner.end > declaration.pos || (shared && owner !== valueSymbol(shared, checker)?.valueDeclaration))
      return;
    shared = queue;
  }
  if (!shared) return;
  const scheduler = valueSymbol(shared, checker);
  for (const reference of identifiersByName(scope).get(shared.text) ?? []) {
    if (valueSymbol(reference, checker) !== scheduler) continue;
    const access = reference.parent;
    if (
      (ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) &&
      ts.isAssignmentTarget(access)
    )
      return;
  }
  return 'The queue has a configured concurrency limit. Verify that it honors the limit and that the pending batch fits in memory.';
}

export function configuredBatchReason(input: Expression, checker: CheckerAdapter): string | undefined {
  if (
    !ts.isCallExpression(input) ||
    !ts.isPropertyAccessExpression(input.expression) ||
    input.expression.name.text !== 'map'
  )
    return;
  const source = input.expression.expression;
  if (ts.isIdentifier(source)) {
    const symbol = checker.getSymbolAtLocation(source);
    if (!symbol || !(symbol.flags & ts.SymbolFlags.Alias)) return;
    const declaration = checker.getAliasedSymbol(symbol).valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
      return;
    const initial = declaration.initializer;
    if (
      identifiersByName(source.getSourceFile())
        .get(source.text)
        ?.some((use) => use !== source && !ts.isImportSpecifier(use.parent) && valueSymbol(use, checker) === symbol)
    )
      return;
    if (
      initial &&
      ts.isArrayLiteralExpression(initial) &&
      initial.elements.length <= smallLiteralLimit &&
      initial.elements.every(ts.isStringLiteralLike)
    )
      return 'This imported list starts with a small number of literal keys. Check whether callers can grow it before scheduling work.';
    return;
  }
  if (!ts.isPropertyAccessExpression(source) || source.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
  const field = checker.getSymbolAtLocation(source.name)?.valueDeclaration;
  if (!field || !ts.isParameter(field) || !ts.isConstructorDeclaration(field.parent)) return;
  for (const decorator of ts.getDecorators(field) ?? []) {
    const call = decorator.expression;
    if (!ts.isCallExpression(call)) continue;
    const binding = resolveImportedBinding(call.expression, checker);
    if (binding?.module === '@nestjs/common' && binding.exported === 'Inject')
      return 'The collection is injected at construction. Verify the configured provider count and whether the list can grow at runtime.';
  }
}
