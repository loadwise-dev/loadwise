// Framework-specific cleanup that node-event-listener-leak accepts: a React Native subscription released
// with `.remove()`, and a target a Svelte or Solid hook creates and never lets escape.
import { ts } from '../../shared/analysis/compiler.js';
import { frameworkMountHook, svelteEffectRune } from '../frontend/lifecycle-frameworks.js';
import { containsMatchingNode, valueSymbol } from './phase5-ast.js';
import type { CallExpression, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitMask } from '../../shared/analysis/ast-helpers.js';

// React Native and Expo emitters return a subscription, so `const subscription =
// AppState.addEventListener(...)` is released by `subscription.remove()`.
function removesStoredSubscription(registration: CallExpression, scope: Node, checker: CheckerAdapter): boolean {
  const declaration = registration.parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const subscription = valueSymbol(declaration.name, checker);
  return containsMatchingNode(
    scope,
    (node) => {
      if (!ts.isCallExpression(node) || node.arguments.length) return false;
      const callee = ts.skipOuterExpressions(node.expression);
      if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'remove') return false;
      const receiver = ts.skipOuterExpressions(callee.expression);
      return ts.isIdentifier(receiver) && valueSymbol(receiver, checker) === subscription;
    },
    false,
  );
}

// `const target = new EventTarget()` in a Svelte or Solid hook, used only through its own methods, becomes
// unreachable with its listeners when the hook returns, so nothing accumulates across mounts.
function isNonEscapingLocalTarget(callee: PropertyAccessExpression, hook: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(hook.parent)) return false;
  if (!frameworkMountHook(hook.parent, checker) && !svelteEffectRune(hook.parent, checker)) return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (!ts.isIdentifier(receiver)) return false;
  const target = valueSymbol(receiver, checker);
  const declaration = target?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !declaration.initializer ||
    !ts.isNewExpression(ts.skipOuterExpressions(declaration.initializer)) ||
    !hasBitMask(declaration.parent.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.Const) ||
    ts.findAncestor(declaration, ts.isFunctionLike) !== hook
  )
    return false;
  return !containsMatchingNode(
    hook,
    (node) => {
      if (!ts.isIdentifier(node) || node === declaration.name || valueSymbol(node, checker) !== target) return false;
      const access = node.parent;
      if (!ts.isPropertyAccessExpression(access) || access.expression !== node) return true;
      return !ts.isCallExpression(access.parent) || access.parent.expression !== access;
    },
    false,
  );
}

export { isNonEscapingLocalTarget, removesStoredSubscription };
