// Framework-specific cleanup that node-event-listener-leak accepts: a React Native subscription released
// with `.remove()`, and a target a Svelte or Solid hook creates and never lets escape.
import { ts } from '../../shared/analysis/compiler.js';
import { frameworkMountHook, svelteEffectRune } from '../frontend/lifecycle-frameworks.js';
import { containsMatchingNode, valueSymbol } from './phase5-ast.js';
import type { CallExpression, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';
import { hasBitMask } from '../../shared/analysis/ast-helpers.js';
import { resolveImportedBinding } from '../../shared/analysis/ast-semantics.js';

const LIFECYCLE_HOOKS = new Set(['useEffect', 'useLayoutEffect', 'onMounted', 'onBeforeMount']);

// React and Vue hooks by name; Svelte and Solid mount hooks through their import, and Svelte's `$effect` rune.
export function enclosingHookCallback(node: Node, checker: CheckerAdapter): Node | undefined {
  let current: Node | undefined = node.parent;
  while (current) {
    if (
      (ts.isArrowFunction(current) || ts.isFunctionExpression(current)) &&
      current.parent &&
      ts.isCallExpression(current.parent)
    ) {
      const hookCallee = ts.skipOuterExpressions(current.parent.expression);
      if (
        ts.isPropertyAccessExpression(hookCallee) &&
        (hookCallee.name.text === 'useEffect' || hookCallee.name.text === 'useLayoutEffect') &&
        resolveImportedBinding(hookCallee, checker)?.module === 'react'
      )
        return current;
      if (ts.isIdentifier(hookCallee) && LIFECYCLE_HOOKS.has(hookCallee.text)) {
        return current;
      }
      if (frameworkMountHook(current.parent, checker) || svelteEffectRune(current.parent, checker)) return current;
    }
    current = current.parent;
  }
  return undefined;
}

function mountedRef(registration: CallExpression, checker: CheckerAdapter): SymbolAdapter | undefined {
  const callee = registration.expression;
  if (!ts.isPropertyAccessExpression(callee) || !ts.isIdentifier(callee.expression)) return;
  const alias = valueSymbol(callee.expression, checker)?.valueDeclaration;
  if (!alias || !ts.isVariableDeclaration(alias) || !alias.initializer || !(alias.parent.flags & ts.NodeFlags.Const))
    return;
  if (alias.parent.parent.parent !== registration.parent.parent || alias.end > registration.pos) return;
  const target = alias.initializer;
  if (!ts.isPropertyAccessExpression(target) || target.name.text !== 'value' || !ts.isIdentifier(target.expression))
    return;
  const ref = valueSymbol(target.expression, checker);
  const declaration = ref?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return;
  if (!declaration.initializer || !ts.isCallExpression(declaration.initializer)) return;
  const factory = resolveImportedBinding(declaration.initializer.expression, checker);
  if (factory?.module === 'vue' && factory.exported === 'ref') return ref;
}

// A ref can be cleared or rebound before unmount, so a match is only contextual evidence.
export function removesVueRefListener(registration: CallExpression, hook: Node, checker: CheckerAdapter): boolean {
  if (!ts.isArrowFunction(hook) || hook.modifiers?.length || registration.parent.parent !== hook.body) return false;
  const mount = hook.parent;
  if (!ts.isCallExpression(mount) || !ts.isExpressionStatement(mount.parent)) return false;
  const scope = mount.parent.parent;
  if (!ts.isSourceFile(scope) && !ts.isBlock(scope)) return false;
  const origin = resolveImportedBinding(mount.expression, checker);
  if (origin?.module !== 'vue' || origin.exported !== 'onMounted') return false;
  const ref = mountedRef(registration, checker);
  const [event, handler] = registration.arguments;
  if (!ref || registration.arguments.length !== 2 || !ts.isStringLiteralLike(event) || !ts.isIdentifier(handler))
    return false;
  const listener = valueSymbol(handler, checker);
  if (!listener) return false;
  return scope.statements.some((statement) => {
    if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) return false;
    const unmount = statement.expression;
    const imported = resolveImportedBinding(unmount.expression, checker);
    if (imported?.module !== 'vue' || imported.exported !== 'onUnmounted') return false;
    const [callback] = unmount.arguments;
    if (!callback || !ts.isArrowFunction(callback) || !ts.isBlock(callback.body)) return false;
    return callback.body.statements.some((line) => {
      if (!ts.isExpressionStatement(line) || !ts.isCallExpression(line.expression)) return false;
      const removal = line.expression;
      const method = removal.expression;
      if (!ts.isPropertyAccessExpression(method) || method.name.text !== 'removeEventListener') return false;
      const receiver = method.expression;
      if (
        !ts.isPropertyAccessExpression(receiver) ||
        receiver.name.text !== 'value' ||
        !ts.isIdentifier(receiver.expression)
      )
        return false;
      const [name, fn] = removal.arguments;
      return (
        removal.arguments.length === 2 &&
        valueSymbol(receiver.expression, checker) === ref &&
        ts.isStringLiteralLike(name) &&
        name.text === event.text &&
        ts.isIdentifier(fn) &&
        valueSymbol(fn, checker) === listener
      );
    });
  });
}

function isEventMap(registration: CallExpression, checker: CheckerAdapter): boolean {
  if (registration.arguments.length !== 1) return false;
  const [map] = registration.arguments;
  if (ts.isObjectLiteralExpression(map)) return true;
  if (!ts.isIdentifier(map)) return false;
  const declaration = valueSymbol(map, checker)?.valueDeclaration;
  return Boolean(
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    declaration.parent.flags & ts.NodeFlags.Const &&
    declaration.initializer &&
    ts.isObjectLiteralExpression(declaration.initializer),
  );
}

// Some event buses return an unsubscribe function from on(). Node emitters
// normally return themselves, so a method name alone is insufficient evidence.
export function usesHookDisposer(registration: CallExpression, hook: Node, checker: CheckerAdapter): boolean {
  if (!ts.isArrowFunction(hook) && !ts.isFunctionExpression(hook)) return false;
  if (
    !ts.isCallExpression(hook.parent) ||
    hook.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)
  )
    return false;
  const callee = hook.parent.expression;
  const reactEffect = ts.isIdentifier(callee) && ['useEffect', 'useLayoutEffect'].includes(callee.text);
  if (!reactEffect && frameworkMountHook(hook.parent, checker)?.framework !== 'svelte') return false;
  const body = hook.body;
  const last = ts.isBlock(body) ? body.statements.at(-1) : undefined;
  const returned = ts.isBlock(body) ? (last && ts.isReturnStatement(last) ? last.expression : undefined) : body;
  if (!returned) return false;
  const result = checker.getTypeAtLocation(registration);
  const callable = result.getCallSignatures().length > 0;
  if (!callable && !hasBitMask(result.flags, ts.TypeFlags.Any, ts.TypeFlags.Any)) return false;
  if (returned === registration) return callable || (!reactEffect && isEventMap(registration, checker));
  const declaration = registration.parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  if (
    !hasBitMask(declaration.parent.flags, ts.NodeFlags.Const, ts.NodeFlags.Const) ||
    declaration.parent.parent.parent !== body
  )
    return false;
  const binding = valueSymbol(declaration.name, checker);
  if (!binding) return false;
  if (containsMatchingNode(body, (node) => ts.isReturnStatement(node) && node !== last && node.pos >= declaration.end))
    return false;
  if (ts.isIdentifier(returned)) return callable && valueSymbol(returned, checker) === binding;
  return callsDisposer(returned, binding, checker);
}

function callsDisposer(returned: Node, binding: SymbolAdapter, checker: CheckerAdapter): boolean {
  if (!ts.isArrowFunction(returned) && !ts.isFunctionExpression(returned)) return false;
  const invokes = (node: Node) =>
    ts.isCallExpression(node) &&
    !node.arguments.length &&
    ts.isIdentifier(node.expression) &&
    valueSymbol(node.expression, checker) === binding;
  if (!ts.isBlock(returned.body)) return invokes(returned.body);
  for (const statement of returned.body.statements) {
    if (!ts.isExpressionStatement(statement)) return false;
    if (invokes(statement.expression)) return true;
  }
  return false;
}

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
