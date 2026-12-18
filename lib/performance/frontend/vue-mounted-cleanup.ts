// Vue `onMounted` and options-API `mounted` cleanup: reports resources started on mount that no unmount hook releases.
import { ts } from '../../shared/analysis/compiler.js';
import { aliasTarget, handleTarget, releases, sameSnapshot, sameValue } from './effect-cleanup.js';
import { isTimerGlobal } from './lifecycle-frameworks.js';
import { memberAccess, outermostExpression } from '../../shared/analysis/ast-semantics.js';
import {
  cleanupBody,
  effectiveOptions,
  optionsHookBody,
  teardownBodies,
  teardownMayRelease,
  vueReleaseName,
  walkVueExecution,
} from './vue-options-hooks.js';
import { leakOfNode, type Leak } from './lifecycle-leaks.js';
import { VUE_MODULES, importedName, isVueImport } from './frontend-helpers.js';
import type { ArrayLiteralExpression, CallExpression, Node } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

function enclosingScope(node: Node) {
  let current = node.parent;
  while (current && !ts.isFunctionLike(current) && !ts.isSourceFile(current)) current = current.parent;
  return current;
}

function scopeUnmountBodies(scope: Node, checker: CheckerAdapter): (Node | 'unknown')[] {
  const bodies: (Node | 'unknown')[] = [];
  walkVueExecution(scope, checker, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const name = importedName(node.expression, checker, VUE_MODULES);
    if (name !== 'onUnmounted' && name !== 'onBeforeUnmount' && name !== 'onScopeDispose') return;
    const cleanup = node.arguments[0] && ts.skipOuterExpressions(node.arguments[0]);
    if (cleanup) bodies.push(cleanupBody(cleanup, checker));
  });
  return bodies;
}

// Only straight-line assignments prove that a later acquisition overwrites an earlier one.
function assignmentBlock(node: Node) {
  const owner = outermostExpression(node).parent;
  if (
    ts.isVariableDeclaration(owner) &&
    ts.isVariableDeclarationList(owner.parent) &&
    ts.isVariableStatement(owner.parent.parent) &&
    ts.isBlock(owner.parent.parent.parent)
  )
    return owner.parent.parent.parent;
  if (ts.isBinaryExpression(owner) && ts.isExpressionStatement(owner.parent) && ts.isBlock(owner.parent.parent))
    return owner.parent.parent;
}

function matchesArraySlot(owner: ArrayLiteralExpression, acquisition: Node, name: string): boolean {
  let index = 0;
  let dynamic = false;
  for (const element of owner.elements) {
    if (element === acquisition) return dynamic ? Number(name) >= index : name === String(index);
    if (ts.isSpreadElement(element)) {
      const spread = ts.skipOuterExpressions(element.expression);
      // A dynamic spread leaves the slot uncertain. Avoid reporting a possible match.
      if (!ts.isArrayLiteralExpression(spread) || spread.elements.some(ts.isSpreadElement)) dynamic = true;
      else index += spread.elements.length;
    } else index++;
  }
  return false;
}

function matchingVueRelease(node: Node, release: string, call: CallExpression, checker: CheckerAdapter): boolean {
  if (release === 'removeEventListener') return releases(node, release, call, checker);
  const timer = release === 'clearInterval';
  const callee = ts.skipOuterExpressions(call.expression);
  if (timer && (!isTimerGlobal(callee, checker) || !call.arguments.length)) return false;
  const receiver = aliasTarget(timer ? call.arguments[0] : memberAccess(callee)?.receiver, checker);
  if (!receiver) return false;
  const acquisition = outermostExpression(node);
  const owner = acquisition.parent;
  if (ts.isArrayLiteralExpression(owner)) {
    const slot = memberAccess(receiver);
    if (!slot || !sameValue(handleTarget(owner), slot.receiver, checker)) return false;
    return matchesArraySlot(owner, acquisition, slot.name);
  }
  return sameSnapshot(handleTarget(node), receiver, checker);
}

function unmatchedVueLeak(callback: Node, checker: CheckerAdapter, getTeardowns: () => (Node | 'unknown')[]) {
  // Invoked helpers can be declared after their call sites, so compare traversal order.
  const acquired: { node: Node; leak: Leak; firstCall: number }[] = [];
  const calls: CallExpression[] = [];
  walkVueExecution(callback, checker, (node: Node) => {
    const leak = leakOfNode(node, checker);
    if (leak) acquired.push({ node, leak, firstCall: calls.length });
    if (ts.isCallExpression(node)) calls.push(node);
  });
  if (!acquired.length) return;
  const teardowns = getTeardowns();
  return acquired.find(({ node, leak, firstCall }, index) => {
    const block = leak.release !== 'removeEventListener' && assignmentBlock(node);
    const overwritten =
      block &&
      acquired.find(
        (next, nextIndex) =>
          nextIndex > index &&
          next.leak.release === leak.release &&
          assignmentBlock(next.node) === block &&
          sameValue(handleTarget(node), handleTarget(next.node), checker),
      );
    const matches = (call: CallExpression) => matchingVueRelease(node, leak.release, call, checker);
    const target = handleTarget(node);
    // Distinct writes to a local can still be released through a saved alias.
    const canCompareSnapshots = overwritten && overwritten.node !== node && target && ts.isIdentifier(target);
    if (
      calls.some(
        (call, callIndex) =>
          callIndex >= firstCall &&
          (!overwritten || callIndex < overwritten.firstCall || canCompareSnapshots) &&
          vueReleaseName(call, checker) === leak.release &&
          matches(call),
      )
    )
      return false;
    return !!overwritten || !teardowns.some((body) => teardownMayRelease(body, checker, leak.release, matches));
  });
}

function checkVueMounted(call: CallExpression, context: PerformanceRuleContext) {
  const callback = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!callback || !ts.isFunctionLike(callback)) return;
  if (!isVueImport(call.expression, context.checker, 'onMounted')) return;
  const unmatched = unmatchedVueLeak(callback, context.checker, () =>
    scopeUnmountBodies(enclosingScope(call), context.checker),
  );
  if (!unmatched) return;
  const { leak } = unmatched;
  context.report(
    call,
    'vue-watch-missing-cleanup',
    `\`onMounted\` registers \`${leak.label}\` without an apparent unmount cleanup, leaking resources when the Vue component unmounts. Release it with \`onUnmounted\` or \`onScopeDispose\`.`,
    leak.reason,
  );
}

// Options API: `defineComponent({ mounted() { ... } })` with no unmount hook that could release what it started.
function checkVueOptionsMounted(call: CallExpression, context: PerformanceRuleContext) {
  const options = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  if (!isVueImport(call.expression, context.checker, 'defineComponent')) return;
  const effective = effectiveOptions(options, context.checker);
  const mounted = effective?.get('mounted');
  const body = mounted && optionsHookBody(mounted);
  // Only a `mounted` written in this call is reported, never one a spread brings in.
  if (!effective || !mounted || !body || mounted.parent !== options) return;
  const unmatched = unmatchedVueLeak(body, context.checker, () => teardownBodies(effective, context.checker));
  if (!unmatched) return;
  const { leak } = unmatched;
  context.report(
    mounted,
    'vue-watch-missing-cleanup',
    `\`mounted\` registers \`${leak.label}\` without a \`beforeUnmount\` or \`unmounted\` hook that releases it, leaking resources when the Vue component unmounts. Release it in \`beforeUnmount\`.`,
    leak.reason,
  );
}

export { checkVueMounted, checkVueOptionsMounted };
