// Whether a guarded value, or a path inside it, is written again between its guard and its use.
import { ts } from '../../shared/analysis/compiler.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { staticAccessPath } from '../pg-identifier-guards.js';
import type { Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';

// `before` limits the check to writes that already happened at that source position, so a later reassignment does
// not change what an earlier use denotes.
function isReassigned(
  scope: Node,
  symbol: SymbolAdapter,
  checker: CheckerAdapter,
  properties = false,
  before?: number,
): boolean {
  function isSubject(node: Expression) {
    let value = unwrapExpression(node);
    while (properties && (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))) {
      value = unwrapExpression(value.expression);
    }
    return ts.isIdentifier(value) && checker.getSymbolAtLocation(value) === symbol;
  }
  return !!(function visit(node: Node): boolean | undefined {
    if (before !== undefined && node.pos >= before) return;
    if (ts.isIdentifier(node) && node.text === symbol.name && ts.isAssignmentTarget(node)) {
      const assigned = ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node);
      if (assigned === symbol) return true;
    }
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
      isSubject(node.left)
    )
      return true;
    if (
      (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken) &&
      isSubject(node.operand)
    )
      return true;
    return ts.forEachChild(node, visit);
  })(scope);
}

function isPathPrefix(prefix: readonly string[], full: readonly string[]): boolean {
  return prefix.length <= full.length && prefix.every((segment, index) => segment === full[index]);
}

function accessPathPrefix(
  node: Expression,
): { root: Identifier; path: readonly string[]; hasDynamic: boolean } | undefined {
  const staticPath = staticAccessPath(node);
  if (staticPath) return { ...staticPath, hasDynamic: false };
  let current = unwrapExpression(node);
  const path: string[] = [];
  let hasDynamic = false;
  while (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)) {
    if (ts.isPropertyAccessExpression(current)) {
      path.unshift(current.name.text);
    } else {
      const key = ts.skipOuterExpressions(current.argumentExpression);
      if (ts.isStringLiteralLike(key)) path.unshift(key.text);
      else {
        path.length = 0;
        hasDynamic = true;
      }
    }
    current = unwrapExpression(current.expression);
  }
  return ts.isIdentifier(current) ? { root: current, path, hasDynamic } : undefined;
}

function objectLiteralCopiesKey(source: Expression, key: string): boolean {
  const value = unwrapExpression(source);
  if (!ts.isObjectLiteralExpression(value)) return true;
  return value.properties.some((property) => {
    if (ts.isSpreadAssignment(property)) return true;
    const name = property.name;
    if (!name || (!ts.isIdentifier(name) && !ts.isStringLiteralLike(name))) return true;
    return name.text === key;
  });
}

function isObjectAssignTarget(
  node: Node,
  remainingForTarget: (expr: Expression) => readonly string[] | undefined,
): boolean {
  if (!ts.isCallExpression(node) || node.arguments.length < 2) return false;
  const callee = unwrapExpression(node.expression);
  if (
    !ts.isPropertyAccessExpression(callee) ||
    callee.name.text !== 'assign' ||
    !ts.isIdentifier(callee.expression) ||
    callee.expression.text !== 'Object'
  )
    return false;
  const remaining = remainingForTarget(node.arguments[0]);
  if (!remaining) return false;
  if (!remaining.length) return true;
  const targetKey = remaining[0];
  return node.arguments.slice(1).some((arg) => objectLiteralCopiesKey(arg, targetKey));
}

// A direct assignment in the declaring function before an inline callback is created
// precedes its local guard. A sibling function can run later regardless of source order.
function precedesCallback(node: Node, scope: Node, callback: Node | undefined): boolean {
  if (!callback || node.end > callback.pos || !(ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)))
    return false;
  const statement = node.parent;
  return ts.isExpressionStatement(statement) && ts.isBlock(statement.parent) && statement.parent.parent === scope;
}

function isPathRewritten(
  scope: Node,
  symbol: SymbolAdapter,
  path: readonly string[],
  checker: CheckerAdapter,
  { range, callback }: { range?: { start: number; end: number }; callback?: Node },
): boolean {
  if (!path.length && !range) return isReassigned(scope, symbol, checker);
  const aliases = new Map<SymbolAdapter, readonly string[]>();
  (function collectAliases(node: Node): void {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
      const rhs = staticAccessPath(unwrapExpression(node.initializer));
      if (
        rhs &&
        rhs.path.length < path.length &&
        checker.getSymbolAtLocation(rhs.root) === symbol &&
        isPathPrefix(rhs.path, path)
      ) {
        const aliasSymbol = checker.getSymbolAtLocation(node.name);
        if (aliasSymbol) aliases.set(aliasSymbol, path.slice(rhs.path.length));
      }
    }
    ts.forEachChild(node, collectAliases);
  })(scope);

  const remainingForTarget = (expr: Expression): readonly string[] | undefined => {
    const access = accessPathPrefix(unwrapExpression(expr));
    if (!access) return;
    const rootSymbol = checker.getSymbolAtLocation(access.root);
    if (!rootSymbol) return;
    const targetPath = rootSymbol === symbol ? path : aliases.get(rootSymbol);
    if (!targetPath) return;
    if (rootSymbol !== symbol && access.path.length === 0 && !access.hasDynamic) return;
    if (access.hasDynamic) {
      return access.path.length < targetPath.length && isPathPrefix(access.path, targetPath) ? [] : undefined;
    }
    return isPathPrefix(access.path, targetPath) ? targetPath.slice(access.path.length) : undefined;
  };

  const matchesGuardedPrefix = (expr: Expression): boolean =>
    remainingForTarget(expr) !== undefined && !precedesCallback(expr.parent, scope, callback);

  return !!(function visit(node: Node): boolean | undefined {
    if (range && (node.end <= range.start || node.pos >= range.end)) return;
    if (range && (node.pos < range.start || node.end > range.end)) return ts.forEachChild(node, visit);
    if (
      range &&
      (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
      ts.isAssignmentTarget(node) &&
      matchesGuardedPrefix(node)
    )
      return true;
    if (ts.isIdentifier(node) && ts.isAssignmentTarget(node)) {
      const assigned = ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node);
      if (assigned === symbol) return true;
    }
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
      matchesGuardedPrefix(node.left)
    )
      return true;
    if (
      (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken) &&
      matchesGuardedPrefix(node.operand)
    )
      return true;
    if (path.length && isObjectAssignTarget(node, remainingForTarget)) return true;
    return ts.forEachChild(node, visit);
  })(scope);
}

export { isPathRewritten, isReassigned };
