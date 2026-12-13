import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag, isGlobalIdentifier } from '../../shared/analysis/ast-helpers.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { isUrlConstructor } from '../taint/url-parts.js';
import { strip, scopeOf } from './shared.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
  ElementAccessExpression,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const originFields = new Set(['protocol', 'host', 'hostname', 'port']);

function unwrappedUrlIdentifier(expression: Expression, context: SecurityRuleContext): Identifier | undefined {
  let current = strip(expression);
  if (
    ts.isCallExpression(current) &&
    ts.isPropertyAccessExpression(current.expression) &&
    current.expression.name.text === 'toString' &&
    current.arguments.length === 0
  ) {
    current = strip(current.expression.expression);
  } else if (ts.isPropertyAccessExpression(current) && current.name.text === 'href') {
    current = strip(current.expression);
  } else if (ts.isCallExpression(current) && current.arguments.length === 1) {
    const callee = strip(current.expression);
    if (ts.isIdentifier(callee) && callee.text === 'String' && isGlobalIdentifier(callee, context.checker)) {
      current = strip(current.arguments[0]);
    }
  }
  return ts.isIdentifier(current) ? current : undefined;
}

// `url.host` or `url['host']` (any member access) on the tracked `URL` binding itself.
function isMemberOf(
  node: Node,
  symbol: ReturnType<SecurityRuleContext['checker']['getSymbolAtLocation']>,
  context: SecurityRuleContext,
): node is PropertyAccessExpression | ElementAccessExpression {
  if (!ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return false;
  const receiver = strip(node.expression);
  return ts.isIdentifier(receiver) && context.checker.getSymbolAtLocation(receiver) === symbol;
}

function hasTaintedOriginWrite(
  scope: Node,
  symbol: ReturnType<SecurityRuleContext['checker']['getSymbolAtLocation']>,
  context: SecurityRuleContext,
): boolean {
  let tainted = false;
  (function visit(node: Node): void {
    if (tainted) return;
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    ) {
      const left = strip(node.left);
      if (isMemberOf(left, symbol, context)) {
        const field = staticMemberName(left);
        // `url[key] = â€¦` may name any origin field, so an unknown key keeps the finding.
        if (field === undefined && ts.isElementAccessExpression(left)) {
          tainted = true;
          return;
        }
        if (
          field !== undefined &&
          (originFields.has(field) || field === 'href') &&
          (node.operatorToken.kind !== ts.SyntaxKind.EqualsToken || context.taint.trace(node.right, 'url'))
        ) {
          tainted = true;
          return;
        }
      }
    }
    ts.forEachChild(node, visit);
  })(scope);
  return tainted;
}

export function hasFixedRewrittenOrigin(
  call: CallExpression,
  expression: Expression,
  context: SecurityRuleContext,
): boolean {
  const target = unwrappedUrlIdentifier(expression, context);
  if (!target) return false;
  const symbol = context.checker.getSymbolAtLocation(target);
  const declaration = symbol?.valueDeclaration;
  if (
    !symbol ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  )
    return false;
  const initializer = declaration.initializer && strip(declaration.initializer);
  if (
    !initializer ||
    !ts.isNewExpression(initializer) ||
    !isUrlConstructor(strip(initializer.expression), context.checker)
  )
    return false;
  const block = declaration.parent.parent.parent;
  if (!ts.isBlock(block) || call.pos < declaration.end || call.end > block.end) return false;
  if (hasTaintedOriginWrite(scopeOf(declaration), symbol, context)) return false;
  const written = new Set<string>();
  for (const statement of block.statements) {
    if (statement.pos <= declaration.end) continue;
    if (statement.pos >= call.pos) break;
    if (!ts.isExpressionStatement(statement)) continue;
    const expr = strip(statement.expression);
    if (!ts.isBinaryExpression(expr) || expr.operatorToken.kind !== ts.SyntaxKind.EqualsToken) continue;
    const left = strip(expr.left);
    const field = isMemberOf(left, symbol, context) ? staticMemberName(left) : undefined;
    if (field !== undefined && originFields.has(field) && !context.taint.trace(expr.right, 'url')) {
      written.add(field);
    }
  }
  return written.has('protocol') && (written.has('host') || (written.has('hostname') && written.has('port')));
}
