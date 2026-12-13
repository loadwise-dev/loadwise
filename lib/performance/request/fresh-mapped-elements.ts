import { ts } from '../../shared/analysis/compiler.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { enclosingLoop, identifiersByName, isGlobalMethodCall, valueSymbol } from './phase5-ast.js';
import type { CallExpression, Expression, ForOfStatement, Identifier, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const ITERATION_VIEWS = new Set(['entries', 'values']);

function isConstDeclaration(declaration: Node | undefined): declaration is VariableDeclaration {
  return (
    declaration !== undefined &&
    ts.isVariableDeclaration(declaration) &&
    (declaration.parent.flags & ts.NodeFlags.BlockScoped) === ts.NodeFlags.Const
  );
}

// `for (const element of list)` or `for (const [index, element] of list.entries())`.
function loopOfElement(declaration: Node | undefined): { loop: ForOfStatement; viaEntries: boolean } | undefined {
  if (!declaration) return;
  if (ts.isBindingElement(declaration)) {
    const pattern = declaration.parent;
    const variable = pattern.parent;
    if (!ts.isArrayBindingPattern(pattern) || pattern.elements[1] !== declaration || !isConstDeclaration(variable))
      return;
    const loop = variable.parent.parent;
    return ts.isForOfStatement(loop) && loop.initializer === variable.parent ? { loop, viaEntries: true } : undefined;
  }
  if (!isConstDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const loop = declaration.parent.parent;
  return ts.isForOfStatement(loop) && loop.initializer === declaration.parent ? { loop, viaEntries: false } : undefined;
}

// `unwrapExpression` keeps `list ?? []`, so strip an empty-array fallback here.
function withoutEmptyFallback(expression: Expression): Expression {
  const unwrapped = unwrapExpression(expression);
  if (!ts.isBinaryExpression(unwrapped) || unwrapped.operatorToken.kind !== ts.SyntaxKind.QuestionQuestionToken)
    return unwrapped;
  const fallback = unwrapExpression(unwrapped.right);
  return ts.isArrayLiteralExpression(fallback) && fallback.elements.length === 0
    ? unwrapExpression(unwrapped.left)
    : unwrapped;
}

// The list may be read as `list`, `list ?? []` or `list.entries()` / `list.values()`.
function iteratedList(loop: ForOfStatement, viaEntries: boolean): Identifier | undefined {
  let source = withoutEmptyFallback(loop.expression);
  if (
    ts.isCallExpression(source) &&
    source.arguments.length === 0 &&
    ts.isPropertyAccessExpression(source.expression)
  ) {
    const view = source.expression.name.text;
    if (!ITERATION_VIEWS.has(view) || (view === 'entries') !== viaEntries) return;
    source = unwrapExpression(source.expression.expression);
  } else if (viaEntries) return;
  return ts.isIdentifier(source) ? source : undefined;
}

function returnedDeclaration(callback: Node, checker: CheckerAdapter): VariableDeclaration | undefined {
  if (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) return;
  const body = callback.body;
  if (!ts.isBlock(body)) return;
  const returns: Expression[] = [];
  let hasNestedReturn = false;
  function visit(node: Node): void {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) {
      if (node.parent === body && node.expression) returns.push(node.expression);
      else hasNestedReturn = true;
      return;
    }
    ts.forEachChild(node, visit);
  }
  body.statements.forEach(visit);
  const [result] = returns;
  const returned = result && unwrapExpression(result);
  if (hasNestedReturn || returns.length !== 1 || !returned || !ts.isIdentifier(returned)) return;
  const declaration = valueSymbol(returned, checker)?.valueDeclaration;
  return isConstDeclaration(declaration) && declaration.parent.parent.parent === body ? declaration : undefined;
}

function createsElement(declaration: VariableDeclaration, checker: CheckerAdapter): boolean {
  const allocation = unwrapExpression(declaration.initializer);
  return (
    allocation !== undefined &&
    ts.isCallExpression(allocation) &&
    isGlobalMethodCall(allocation, 'document', 'createElement', checker)
  );
}

// The list is only ever iterated, so no element from elsewhere can be added to it.
function isOnlyIterated(list: Identifier, declaration: VariableDeclaration, checker: CheckerAdapter): boolean {
  const scope = ts.findAncestor(declaration, ts.isBlock);
  if (!scope) return false;
  const symbol = valueSymbol(list, checker);
  return (identifiersByName(scope).get(list.text) ?? []).every((reference) => {
    if (reference === declaration.name || valueSymbol(reference, checker) !== symbol) return true;
    let use: Node = reference;
    let parent = use.parent;
    if (
      ts.isBinaryExpression(parent) &&
      parent.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken &&
      parent.left === use
    ) {
      use = parent;
      parent = parent.parent;
    } else if (
      ts.isPropertyAccessExpression(parent) &&
      parent.expression === use &&
      ts.isCallExpression(parent.parent)
    ) {
      if (!ITERATION_VIEWS.has(parent.name.text)) return false;
      use = parent.parent;
      parent = use.parent;
    }
    return ts.isForOfStatement(parent) && parent.expression === use;
  });
}

// Each render maps its data to freshly created elements and gives each one a single listener. The
// elements never outlive the render that created them unless the caller keeps the returned wrapper.
function isFreshMappedElement(receiver: Identifier, call: CallExpression, checker: CheckerAdapter): boolean {
  const element = loopOfElement(valueSymbol(receiver, checker)?.valueDeclaration);
  if (!element || enclosingLoop(call) !== element.loop || enclosingLoop(element.loop)) return false;
  const list = iteratedList(element.loop, element.viaEntries);
  const declaration = list && valueSymbol(list, checker)?.valueDeclaration;
  if (!list || !isConstDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  if (ts.findAncestor(declaration, ts.isFunctionLike) !== ts.findAncestor(element.loop, ts.isFunctionLike))
    return false;
  const mapping = unwrapExpression(declaration.initializer);
  if (!mapping || !ts.isCallExpression(mapping) || mapping.arguments.length !== 1) return false;
  const method = unwrapExpression(mapping.expression);
  if (!ts.isPropertyAccessExpression(method) || method.name.text !== 'map') return false;
  if (!checker.isArrayType(checker.getTypeAtLocation(method.expression))) return false;
  const created = returnedDeclaration(mapping.arguments[0], checker);
  return created !== undefined && createsElement(created, checker) && isOnlyIterated(list, declaration, checker);
}

export { isFreshMappedElement };
