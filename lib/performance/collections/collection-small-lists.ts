import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import {
  maxBoundDepth,
  mayChangeBefore,
  nativeCollection,
  repeatableCollections,
  resolvedSymbol,
  unchangedConstant,
} from './collection-bindings.js';
import { enumeratedArgument } from './collection-bounds.js';
import type { Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const smallConstantLimit = 32;
// Property names that usually hold a whole query or API result rather than one record's children.
const resultListNames = new Set([
  'body',
  'data',
  'docs',
  'documents',
  'edges',
  'entries',
  'hits',
  'items',
  'list',
  'nodes',
  'records',
  'response',
  'results',
  'rows',
  'values',
]);

export function independentLookupInputs(
  receiver: Expression,
  input: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  const lookup = ts.skipOuterExpressions(receiver);
  const iteration = input && ts.skipOuterExpressions(input);
  if (!ts.isIdentifier(lookup) || !iteration || !ts.isIdentifier(iteration)) return false;
  const lookupBinding = checker.getSymbolAtLocation(lookup)?.valueDeclaration;
  const iterationBinding = checker.getSymbolAtLocation(iteration)?.valueDeclaration;
  return (
    lookupBinding !== undefined &&
    iterationBinding !== undefined &&
    lookupBinding !== iterationBinding &&
    ts.isParameter(lookupBinding) &&
    ts.isParameter(iterationBinding) &&
    lookupBinding.parent === iterationBinding.parent
  );
}

function emptyFallback(expression: Expression): Expression {
  const value = ts.skipOuterExpressions(expression);
  if (
    !ts.isBinaryExpression(value) ||
    ![ts.SyntaxKind.QuestionQuestionToken, ts.SyntaxKind.BarBarToken].includes(value.operatorToken.kind)
  )
    return value;
  const fallback = ts.skipOuterExpressions(value.right);
  return ts.isArrayLiteralExpression(fallback) && fallback.elements.length === 0
    ? ts.skipOuterExpressions(value.left)
    : value;
}

// `record.options.find(...)` or `const steps = run.state?.flow?.steps ?? []`: a list hanging off
// one non-list local value, not off `this` or a result container.
// Passing the table to Object.values counts as a use that unchangedConstant treats as a change, so
// check writes before that call instead.
function constObjectLiteralBefore(table: Expression, call: Node, checker: CheckerAdapter) {
  const identifier = ts.skipOuterExpressions(table);
  if (!ts.isIdentifier(identifier)) return;
  const symbol = resolvedSymbol(identifier, checker);
  const binding = symbol?.valueDeclaration;
  if (!binding || !ts.isVariableDeclaration(binding) || !binding.initializer) return;
  if (!hasBitFlag(binding.parent.flags, ts.NodeFlags.Const)) return;
  const scope = ts.findAncestor(binding, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (
    !scope ||
    mayChangeBefore(symbol, scope, scope.getSourceFile() === call.getSourceFile() ? call.pos : Infinity, checker)
  )
    return;
  const literal = ts.skipOuterExpressions(binding.initializer);
  return ts.isObjectLiteralExpression(literal) ? literal : undefined;
}

// A const array literal (local or module-level) or the keys and values of a const object
// literal, possibly through one const alias. unchangedConstant rejects bindings that are reassigned,
// mutated or handed to other code.
export function isSmallConstantCollection(receiver: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = ts.skipOuterExpressions(receiver);
  if (ts.isArrayLiteralExpression(value)) {
    return value.elements.length <= smallConstantLimit && !value.elements.some(ts.isSpreadElement);
  }
  if (ts.isIdentifier(value)) {
    const initializer = depth < maxBoundDepth && unchangedConstant(value, checker)?.binding.initializer;
    return !!initializer && isSmallConstantCollection(initializer, checker, depth + 1);
  }
  const table = ts.isCallExpression(value) && enumeratedArgument(value, checker);
  const callee = table && ts.isPropertyAccessExpression(value.expression) ? value.expression.name.text : undefined;
  if (!table || (callee !== 'values' && callee !== 'keys')) return false;
  const properties = constObjectLiteralBefore(table, value, checker);
  return (
    !!properties &&
    properties.properties.length <= smallConstantLimit &&
    !properties.properties.some(ts.isSpreadAssignment)
  );
}

export function isChildListOfOneRecord(receiver: Expression, checker: CheckerAdapter): boolean {
  let list = ts.skipOuterExpressions(receiver);
  if (ts.isIdentifier(list)) {
    const binding = resolvedSymbol(list, checker)?.valueDeclaration;
    if (
      !binding ||
      !ts.isVariableDeclaration(binding) ||
      !hasBitFlag(binding.parent.flags, ts.NodeFlags.Const) ||
      !binding.initializer
    )
      return false;
    list = emptyFallback(binding.initializer);
  }
  if (!ts.isPropertyAccessExpression(list) || resultListNames.has(list.name.text)) return false;
  let root = ts.skipOuterExpressions(list.expression);
  while (ts.isPropertyAccessExpression(root)) root = ts.skipOuterExpressions(root.expression);
  return ts.isIdentifier(root) && !nativeCollection(root, repeatableCollections, checker);
}

// `const picked = []; for (const row of list) if (...) picked.push(row.key)` (or `list.filter(...)`):
// the iterated values are a condition-selected subset of the very list being searched, so the lookup
// cost depends on how selective the condition is, which this scan cannot prove.
export function isSelectionFromLookupList(
  receiver: Expression,
  iteration: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!iteration || !ts.isIdentifier(iteration) || !ts.isIdentifier(receiver)) return false;
  const selection = resolvedSymbol(iteration, checker);
  const lookup = resolvedSymbol(receiver, checker);
  const declaration = selection?.valueDeclaration;
  if (!lookup || !declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return false;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  const sameList = (expression: Expression) => {
    const list = ts.skipOuterExpressions(expression);
    return ts.isIdentifier(list) && resolvedSymbol(list, checker) === lookup;
  };
  if (ts.isCallExpression(initializer) && ts.isPropertyAccessExpression(initializer.expression))
    return initializer.expression.name.text === 'filter' && sameList(initializer.expression.expression);
  if (!ts.isArrayLiteralExpression(initializer) || initializer.elements.length) return false;
  let pushes = 0;
  let otherUses = 0;
  const scope = ts.findAncestor(declaration, ts.isBlock);
  if (!scope) return false;
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && node !== declaration.name && resolvedSymbol(node, checker) === selection) {
      const access = node.parent;
      const call = access.parent;
      const guardedLoop = ts.findAncestor(node, (ancestor) => ts.isForOfStatement(ancestor));
      if (
        ts.isPropertyAccessExpression(access) &&
        access.expression === node &&
        access.name.text === 'push' &&
        ts.isCallExpression(call) &&
        guardedLoop &&
        ts.isForOfStatement(guardedLoop) &&
        sameList(guardedLoop.expression) &&
        ts.findAncestor(node, (ancestor) => ancestor === guardedLoop || ts.isIfStatement(ancestor)) !== guardedLoop
      )
        pushes++;
      else otherUses++;
    }
    ts.forEachChild(node, visit);
  })(scope);
  return pushes > 0 && otherUses === 1;
}

// Comparing previous and next filter state scales with the number of UI fields,
// even if the filtered data set itself is large.
export function comparesUiFilters(
  receiver: Expression,
  iteration: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isIdentifier(receiver) || !iteration || !ts.isIdentifier(iteration)) return false;
  if (!/^(?:prev|previous|old)$/.test(receiver.text) || !/^(?:next|current|new)$/.test(iteration.text)) return false;
  if (!independentLookupInputs(receiver, iteration, checker)) return false;
  const filterType = (identifier: Expression) => {
    const binding = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
    if (!binding || !ts.isParameter(binding) || !binding.type || !ts.isArrayTypeNode(binding.type)) return;
    const element = binding.type.elementType;
    if (ts.isTypeReferenceNode(element) && ts.isIdentifier(element.typeName)) return element.typeName.text;
  };
  const previousType = filterType(receiver);
  return (
    !!previousType &&
    previousType.endsWith('Filter') &&
    previousType === filterType(iteration) &&
    classifyExecutionContext(receiver.getSourceFile()).runtime === 'browser'
  );
}
