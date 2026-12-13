// Request-origin checks for webhook claim keys when no explicit request parameter symbol is known.
import { ts } from '../../shared/analysis/compiler.js';
import { staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { propertyAccessCallee } from './read-modify-write-libraries.js';
import type { Identifier, Node, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';

// Request methods that hand back inbound data unchanged. A call to any other method can generate a
// new value per delivery, so a field of its result cannot dedupe a redelivery.
const REQUEST_DATA_ACCESSORS = new Set([
  'json',
  'text',
  'body',
  'query',
  'params',
  'headers',
  'arrayBuffer',
  'formData',
]);

// A parameter binding, including a destructured leaf such as `{ body }` in `({ body })`.
function parameterBinding(declaration: Node): boolean {
  if (ts.isParameter(declaration)) return true;
  if (ts.isBindingElement(declaration)) return parameterBinding(declaration.parent);
  if (ts.isObjectBindingPattern(declaration) || ts.isArrayBindingPattern(declaration))
    return parameterBinding(declaration.parent);
  return false;
}

function identifierDerivesFromRequest(
  expr: Identifier,
  field: string | undefined,
  checker: CheckerAdapter,
  visited: Set<SymbolAdapter>,
): boolean {
  const symbol = checker.getSymbolAtLocation(expr);
  if (!symbol || visited.has(symbol)) return false;
  const declaration = symbol.valueDeclaration ?? symbol.declarations?.[0];
  if (!declaration) return false;
  if (parameterBinding(declaration)) return true;
  if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return false;
  visited.add(symbol);
  return claimKeyDerivesFromRequest(declaration.initializer, field, checker, visited);
}

function objectLiteralDerivesFromRequest(
  expr: ObjectLiteralExpression,
  field: string | undefined,
  checker: CheckerAdapter,
  visited: Set<SymbolAdapter>,
): boolean {
  if (field === undefined) return false;
  for (const property of expr.properties) {
    if (ts.isSpreadAssignment(property)) {
      if (claimKeyDerivesFromRequest(property.expression, undefined, checker, visited)) return true;
      continue;
    }
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) continue;
    if (staticPropertyName(property.name) !== field) continue;
    const value = ts.isShorthandPropertyAssignment(property) ? property.name : property.initializer;
    return claimKeyDerivesFromRequest(value, undefined, checker, visited);
  }
  return false;
}

// Without a request symbol there is no exact request read to verify against, so a claim key only has
// to derive from the inbound handler parameters. An object allocated in the handler is generated per
// delivery, so a field of it cannot dedupe a redelivery: `{ id: randomUUID() }` and `makeEvent()` stay
// unguarded, while `body.eventId` and `await request.json()` are still accepted.
function claimKeyDerivesFromRequest(
  node: Node,
  field: string | undefined,
  checker: CheckerAdapter,
  visited = new Set<SymbolAdapter>(),
): boolean {
  const expr = ts.skipOuterExpressions(node);
  if (ts.isAwaitExpression(expr)) return claimKeyDerivesFromRequest(expr.expression, field, checker, visited);
  if (ts.isIdentifier(expr)) return identifierDerivesFromRequest(expr, field, checker, visited);
  if (ts.isObjectLiteralExpression(expr)) return objectLiteralDerivesFromRequest(expr, field, checker, visited);
  if (ts.isPropertyAccessExpression(expr) || ts.isElementAccessExpression(expr))
    return claimKeyDerivesFromRequest(expr.expression, undefined, checker, visited);
  if (ts.isCallExpression(expr)) {
    const callee = propertyAccessCallee(expr);
    return (
      !!callee &&
      REQUEST_DATA_ACCESSORS.has(callee.name.text) &&
      claimKeyDerivesFromRequest(callee.expression, undefined, checker, visited)
    );
  }
  if (
    ts.isBinaryExpression(expr) &&
    (expr.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      expr.operatorToken.kind === ts.SyntaxKind.BarBarToken)
  ) {
    // Each fallback operand is its own claim key.
    return (
      claimKeyDerivesFromRequest(expr.left, field, checker, new Set(visited)) &&
      claimKeyDerivesFromRequest(expr.right, field, checker, new Set(visited))
    );
  }
  return false;
}

export { claimKeyDerivesFromRequest, REQUEST_DATA_ACCESSORS };
