import { ts } from '../../shared/analysis/compiler.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { constSource, enclosingLoop, isGlobalMethodCall, MAX_SOURCE_DEPTH, valueSymbol } from './phase5-ast.js';
import type {
  CallExpression,
  Expression,
  ForOfStatement,
  MethodDeclaration,
  Node,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

// Follow the entries of a caller-supplied collection, including a scalar normalized to a singleton list.
function fromBatchInput(
  value: Expression,
  method: MethodDeclaration,
  checker: CheckerAdapter,
  key?: VariableDeclaration,
  depth = 0,
): boolean {
  const expression = unwrapExpression(value);
  if (ts.isIdentifier(expression)) {
    const declaration = valueSymbol(expression, checker)?.valueDeclaration;
    if (declaration && ts.isParameter(declaration)) return !key && declaration.parent === method;
    const source = depth < MAX_SOURCE_DEPTH && constSource(expression, checker);
    return !!source && fromBatchInput(source, method, checker, key, depth + 1);
  }
  if (ts.isElementAccessExpression(expression) || ts.isPropertyAccessExpression(expression)) {
    const indexedByKey =
      ts.isElementAccessExpression(expression) &&
      ts.isIdentifier(expression.argumentExpression) &&
      valueSymbol(expression.argumentExpression, checker)?.valueDeclaration === key;
    return fromBatchInput(expression.expression, method, checker, indexedByKey ? undefined : key, depth);
  }
  if (ts.isConditionalExpression(expression)) {
    return (
      fromBatchInput(expression.whenTrue, method, checker, key, depth) &&
      fromBatchInput(expression.whenFalse, method, checker, key, depth)
    );
  }
  return (
    ts.isArrayLiteralExpression(expression) &&
    expression.elements.length === 1 &&
    fromBatchInput(expression.elements[0], method, checker, key, depth)
  );
}

function iterationEntry(loop: ForOfStatement) {
  if (ts.isVariableDeclarationList(loop.initializer) && hasBitFlag(loop.initializer.flags, ts.NodeFlags.Const))
    return loop.initializer.declarations[0];
}

function returnsRemoval(method: MethodDeclaration, checker: CheckerAdapter): boolean {
  const last = method.body?.statements.at(-1);
  if (!last || !ts.isReturnStatement(last)) return false;
  const disposer = unwrapExpression(last.expression);
  if (!disposer || !ts.isArrowFunction(disposer) || disposer.parameters.length) return false;
  const body = disposer.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  const removal = unwrapExpression(statement && ts.isExpressionStatement(statement) ? statement.expression : body);
  if (!ts.isCallExpression(removal)) return false;
  const callee = unwrapExpression(removal.expression);
  if (
    !ts.isPropertyAccessExpression(callee) ||
    callee.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    callee.name.text !== 'removeListener'
  )
    return false;
  const [event, callback] = removal.arguments;
  const refersTo = (value: Expression | undefined, index: number) =>
    method.parameters[index] !== undefined &&
    value !== undefined &&
    ts.isIdentifier(value) &&
    valueSymbol(value, checker)?.valueDeclaration === method.parameters[index];
  if (!refersTo(event, 0) || !callback) return false;
  if (refersTo(callback, 1)) return true;
  return (
    ts.isBinaryExpression(callback) &&
    callback.operatorToken.kind === ts.SyntaxKind.BarBarToken &&
    refersTo(callback.left, 2) &&
    refersTo(callback.right, 1)
  );
}

// A bulk registration API deliberately retains each supplied callback. Verify the receiver's own
// singular API returns its removal callback before treating this loop as delegation.
export function isBulkListenerRegistration(call: CallExpression, loop: Node, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  if (
    !ts.isPropertyAccessExpression(callee) ||
    callee.name.text !== 'addListener' ||
    callee.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    !ts.isForOfStatement(loop)
  )
    return false;
  const method = ts.findAncestor(call, ts.isFunctionLike);
  if (
    !method ||
    !ts.isMethodDeclaration(method) ||
    !ts.isIdentifier(method.name) ||
    method.name.text !== 'addListeners' ||
    !ts.isClassLike(method.parent)
  )
    return false;
  const registration = checker.getSymbolAtLocation(callee.name)?.valueDeclaration;
  if (!registration || !ts.isMethodDeclaration(registration) || registration.parent !== method.parent) return false;
  const entry = iterationEntry(loop);
  if (!entry) return false;
  const outer = enclosingLoop(loop);
  if (outer && !ts.isForOfStatement(outer)) return false;
  const key = outer && iterationEntry(outer);
  if (outer) {
    // Object.keys produces a fresh list with one entry per key. A supplied list can repeat a
    // key and register every listener in that group more than once.
    const event = unwrapExpression(call.arguments[0]);
    const keySource = unwrapExpression(outer.expression);
    if (
      !key ||
      enclosingLoop(outer) ||
      !ts.isCallExpression(keySource) ||
      !isGlobalMethodCall(keySource, 'Object', 'keys', checker) ||
      !event ||
      !ts.isIdentifier(event) ||
      valueSymbol(event, checker)?.valueDeclaration !== key
    )
      return false;
  }
  const callback = unwrapExpression(call.arguments[1]);
  if (!callback) return false;
  const origin = ts.isPropertyAccessExpression(callback) ? callback.expression : callback;
  return (
    ts.isIdentifier(origin) &&
    valueSymbol(origin, checker)?.valueDeclaration === entry &&
    fromBatchInput(loop.expression, method, checker, key) &&
    returnsRemoval(registration, checker)
  );
}
