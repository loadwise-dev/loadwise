// Frontend performance rules covering React, Angular and Vue; the DOM and bundle-size rules live in
// frontend-dom-perf.cjs and the shared helpers in frontend-helpers.cjs:
// - react-missing-cleanup
// - react-index-as-key
// - react-fetch-in-effect-no-abort
// - react-inline-object-in-jsx-prop
// - angular-subscribe-without-cleanup
// - angular-default-change-detection
// - vue-watch-missing-cleanup
// - vue-v-for-missing-key
// frontend-render-perf.ts adds react-component-defined-in-component and angular-ngfor-missing-trackby,
// angular-template-calls.ts angular-template-method-call, and jsx-element-perf.ts
// frontend-render-blocking-script and react-unthrottled-input-fetch. lifecycle-cleanup.ts adds the Angular, Lit,
// Solid and Svelte cleanup rules.
// Every rule rests on where a name comes from (its import), never on the name alone.
import { ts } from '../../shared/analysis/compiler.js';
import {
  aliasTarget,
  effectCleanup,
  effectDisposes,
  handleTarget,
  releases,
  sameSnapshot,
  sameValue,
  type EffectCleanup,
} from './effect-cleanup.js';
import { isTimerGlobal } from './lifecycle-frameworks.js';
import { angularTeardown, subscriptionField } from './angular-teardown.js';
import { inZonelessAngularApp } from './angular-bootstrap.js';
import { isTestSource } from '../analysis/review-context.js';
import { initializerOf, propertyName } from '../schema/ts-helpers.js';
import { isUnshadowedGlobal, memberAccess, outermostExpression } from '../../shared/analysis/ast-semantics.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';
import {
  checkComponentInComponent,
  checkNgForTrackBy,
  componentExternalTemplate,
  isFunctionNode,
} from './frontend-render-perf.js';
import { checkTemplateMethodCalls } from './angular-template-calls.js';
import { checkForTrackIndex } from './angular-for-track.js';
import { checkJsxElement } from './jsx-element-perf.js';
import {
  cleanupBody,
  effectiveOptions,
  optionsHookBody,
  teardownBodies,
  teardownMayRelease,
  vueReleaseName,
  walkVueExecution,
} from './vue-options-hooks.js';
import { checkNavigationWithoutLink } from './seo/navigation-without-link.js';
import { returnedExpressions, unmanagedSubscription } from './rxjs-subscriptions.js';
import { SUBSCRIBE_MAY_COMPLETE_REASON, leakOfNode, type Leak } from './lifecycle-leaks.js';
import { checkAngularLifecycleCleanup, checkLitLifecycleCleanup, checkMountHookCleanup } from './lifecycle-cleanup.js';
import {
  checkAddEventListener,
  checkForEachLayoutThrashing,
  checkHeavyBarrelImport,
  checkLayoutThrashing,
  isLoop,
} from './frontend-dom-perf.js';
import {
  ANGULAR_MODULES,
  REACT_MODULES,
  VUE_MODULES,
  effectCallback,
  importedName,
  isArrayValue,
  isBrowserGlobal,
  isVueImport,
  walkAll,
  walkSkippingFunctions,
} from './frontend-helpers.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  ClassDeclaration,
  Decorator,
  Expression,
  JsxAttributeLike,
  JsxOpeningLikeElement,
  JsxTagNameExpression,
  Node,
  ObjectLiteralExpression,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const FETCH_STATIC_DEPS_REASON =
  'With an empty dependency array the request runs once per mount, so only an unmount before the response matters.';
const INDEX_KEY_REASON = 'Index keys are fine for lists that never reorder, insert, or delete items.';
const INLINE_OBJECT_REASON =
  'Matters only when the memoised child re-renders often enough for the extra renders to show.';
const ON_PUSH_REASON =
  'OnPush skips checks for @Input objects that are mutated in place, so confirm the inputs are immutable or signal-driven first; zoneless apps do not need it.';

// --- React
// ---------------------------------------------------------------------------------------------------

function cleanupInvalidatesFetch(cleanup: EffectCleanup, call: CallExpression, checker: CheckerAdapter): boolean {
  // The stale-response flag belongs to this request only if its promise chain reads that flag, or, when the
  // response is awaited, the rest of the awaiting function does.
  let chain: Node = call;
  while (
    ts.isPropertyAccessExpression(chain.parent) &&
    chain.parent.expression === chain &&
    ts.isCallExpression(chain.parent.parent)
  )
    chain = chain.parent.parent;
  const awaitedBy = outermostExpression(chain).parent;
  const awaitingFunction = ts.isAwaitExpression(awaitedBy) ? enclosingFunction(awaitedBy) : undefined;
  const continuation = awaitingFunction ?? chain;
  const continuationStart = awaitingFunction ? awaitedBy.end : chain.pos;
  return effectDisposes(cleanup, call, checker, (expression) => {
    if (
      !ts.isBinaryExpression(expression) ||
      expression.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
      !ts.isIdentifier(expression.left) ||
      ![ts.SyntaxKind.FalseKeyword, ts.SyntaxKind.TrueKeyword].includes(expression.right.kind)
    )
      return false;
    const symbol = checker.getSymbolAtLocation(expression.left);
    if (!symbol) return false;
    let read = false;
    walkAll(continuation, (node) => {
      if (node.pos >= continuationStart && ts.isIdentifier(node) && checker.getSymbolAtLocation(node) === symbol)
        read = true;
    });
    return read;
  });
}

// An options variable is read through its const initializer; one whose object cannot be seen, such as a
// parameter, may carry a signal.
function passesSignal(fetchCall: CallExpression, checker: CheckerAdapter): boolean {
  const argument = fetchCall.arguments[1] && ts.skipOuterExpressions(fetchCall.arguments[1]);
  if (argument && ts.isIdentifier(argument) && !isUnshadowedGlobal(argument, 'undefined', checker)) {
    const options = initializerOf(argument, checker);
    return !options || !ts.isObjectLiteralExpression(options) || hasSignalProperty(options);
  }
  return Boolean(argument && ts.isObjectLiteralExpression(argument) && hasSignalProperty(argument));
}

function hasSignalProperty(options: ObjectLiteralExpression): boolean {
  return options.properties.some((p) => propertyName(p) === 'signal');
}

function hasNonEmptyDependencies(effectCall: CallExpression): boolean {
  const dependencies = effectCall.arguments[1] && ts.skipOuterExpressions(effectCall.arguments[1]);
  if (!dependencies) return true;
  return !ts.isArrayLiteralExpression(dependencies) || dependencies.elements.length > 0;
}

function isFireAndForgetMutation(fetchCall: CallExpression): boolean {
  const options = fetchCall.arguments[1] && ts.skipOuterExpressions(fetchCall.arguments[1]);
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  const isMutation = options.properties.some(
    (p) =>
      ts.isPropertyAssignment(p) &&
      propertyName(p) === 'method' &&
      ts.isStringLiteralLike(p.initializer) &&
      /^(?:POST|PUT|PATCH|DELETE)$/i.test(p.initializer.text),
  );
  if (!isMutation) return false;
  const parent = fetchCall.parent;
  if (ts.isVoidExpression(parent) || ts.isExpressionStatement(parent)) return true;
  if (
    ts.isPropertyAccessExpression(parent) &&
    parent.name.text === 'catch' &&
    ts.isCallExpression(parent.parent) &&
    ts.isExpressionStatement(parent.parent.parent)
  ) {
    return true;
  }
  return false;
}

function checkReactEffect(call: CallExpression, context: PerformanceRuleContext) {
  const effect = effectCallback(call, context.checker);
  if (!effect) return;
  const cleanup = effectCleanup(effect.body);
  walkSkippingFunctions(effect.body, (node) => {
    const leak = leakOfNode(node, context.checker);
    if (
      !leak ||
      effectDisposes(cleanup, node, context.checker, (release) =>
        releases(node, leak.release, release, context.checker),
      )
    )
      return;
    context.report(
      node,
      'react-missing-cleanup',
      `\`${effect.hook}\` allocates \`${leak.label}\` without matching teardown. Return a cleanup callback that disposes this resource.`,
      leak.reason,
    );
  });
  walkAll(effect.body, (node) => {
    if (
      !ts.isCallExpression(node) ||
      !ts.isIdentifier(node.expression) ||
      node.expression.text !== 'fetch' ||
      !isBrowserGlobal(node.expression, context.checker) ||
      passesSignal(node, context.checker) ||
      cleanupInvalidatesFetch(cleanup, node, context.checker)
    )
      return;
    reportFetch(node, call, effect.hook, context);
  });
}

function reportFetch(
  fetchCall: CallExpression,
  call: CallExpression,
  hook: string,
  context: PerformanceRuleContext,
): void {
  const reason = isFireAndForgetMutation(fetchCall)
    ? 'Fire-and-forget mutating request whose response is unused.'
    : hasNonEmptyDependencies(call)
      ? undefined
      : FETCH_STATIC_DEPS_REASON;
  context.report(
    fetchCall,
    'react-fetch-in-effect-no-abort',
    `\`fetch()\` inside \`${hook}\` has no \`AbortController\` cleanup, so fast navigation or dependency changes can trigger race conditions and stale state updates. Pass \`signal: controller.signal\` and call \`controller.abort()\` in the cleanup function.`,
    reason,
  );
}

function mapCallback(call: CallExpression) {
  const callback = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  return callback && (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) ? callback : undefined;
}

// A list written out in the source never changes order, so index keys or missing keys cost nothing
// there.
function isStaticList(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const receiver = callee.expression;
  const target = ts.skipOuterExpressions(receiver);
  if (ts.isArrayLiteralExpression(target)) return true;
  const initializer = ts.isIdentifier(target) ? initializerOf(target, checker) : undefined;
  return initializer !== undefined && ts.isArrayLiteralExpression(ts.skipOuterExpressions(initializer));
}

function jsxAttributesOf(element: Expression): readonly JsxAttributeLike[] {
  if (ts.isJsxSelfClosingElement(element)) return element.attributes.properties;
  return ts.isJsxElement(element) ? element.openingElement.attributes.properties : [];
}

function indexKeyAttribute(
  element: Expression,
  indexName: string,
  checker: CheckerAdapter,
): JsxAttributeLike | undefined {
  return jsxAttributesOf(element).find((attribute) => {
    if (!ts.isJsxAttribute(attribute) || !ts.isIdentifier(attribute.name) || attribute.name.text !== 'key')
      return false;
    const value = attribute.initializer;
    const expression =
      value && ts.isJsxExpression(value) && value.expression && ts.skipOuterExpressions(value.expression);
    return Boolean(expression && isIndexDerived(expression, indexName, checker));
  });
}

// `i`, `` `row-${i}` ``, `'row-' + i`, `String(i)` or `i.toString()`: a key that changes with the position alone.
function isIndexDerived(expression: Expression, indexName: string, checker: CheckerAdapter): boolean {
  const target = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(target)) return target.text === indexName;
  if (ts.isTemplateExpression(target))
    return target.templateSpans.every((span) => isIndexDerived(span.expression, indexName, checker));
  if (ts.isBinaryExpression(target) && target.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const parts = [target.left, target.right].map((part) => ts.skipOuterExpressions(part));
    const literal = parts.find((part) => ts.isStringLiteralLike(part));
    const other = parts.find((part) => part !== literal);
    return literal !== undefined && other !== undefined && isIndexDerived(other, indexName, checker);
  }
  if (!ts.isCallExpression(target)) return false;
  const callee = ts.skipOuterExpressions(target.expression);
  if (isUnshadowedGlobal(callee, 'String', checker) && target.arguments.length === 1)
    return isIndexDerived(target.arguments[0], indexName, checker);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'toString' &&
    target.arguments.length === 0 &&
    isIndexDerived(callee.expression, indexName, checker)
  );
}

function checkReactIndexKey(call: CallExpression, context: PerformanceRuleContext) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'map') return;
  const callback = mapCallback(call);
  const indexParameter = callback?.parameters[1]?.name;
  if (!indexParameter || !ts.isIdentifier(indexParameter)) return;
  const attributes: JsxAttributeLike[] = [];
  for (const item of returnedExpressions(callback)) {
    const attribute = indexKeyAttribute(item, indexParameter.text, context.checker);
    if (attribute) attributes.push(attribute);
  }
  if (!attributes.length) return;
  if (!isArrayValue(callee.expression, context.checker) || isStaticList(call, context.checker)) return;
  for (const attribute of attributes) {
    context.report(
      attribute,
      'react-index-as-key',
      `Using the array index \`${indexParameter.text}\` as a React JSX \`key\` breaks reconciliation and component state when items are inserted, deleted, or reordered. Use a stable unique identifier from the item instead.`,
      INDEX_KEY_REASON,
    );
  }
}

// A fresh object only defeats React.memo when the child is memoised, so the tag must resolve to a
// memo() call. A custom comparator may ignore the prop, so memo() with one does not count;
// `undefined` in its place keeps the default shallow comparison.
function isMemoComponent(tagName: JsxTagNameExpression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(tagName)) return false;
  const initializer = initializerOf(tagName, checker);
  if (initializer === undefined || !ts.isCallExpression(initializer)) return false;
  const comparator = initializer.arguments[1] && ts.skipOuterExpressions(initializer.arguments[1]);
  return (
    (!comparator || isUnshadowedGlobal(comparator, 'undefined', checker)) &&
    importedName(initializer.expression, checker, REACT_MODULES) === 'memo'
  );
}

function checkInlineObjectProps(element: JsxOpeningLikeElement, context: PerformanceRuleContext) {
  const tagName = element.tagName;
  // JSX outside any function, such as a module-scope element, is created once, not on every render.
  if (!ts.findAncestor(element, ts.isFunctionLike)) return;
  if (!ts.isIdentifier(tagName) || !isMemoComponent(tagName, context.checker)) return;
  for (const attribute of element.attributes.properties) {
    const value = ts.isJsxAttribute(attribute) && attribute.initializer;
    const expression =
      value && ts.isJsxExpression(value) && value.expression && ts.skipOuterExpressions(value.expression);
    const literal = expression && inlineLiteralKind(expression);
    if (!literal) continue;
    context.report(
      attribute,
      'react-inline-object-in-jsx-prop',
      `Passing an inline ${literal.label} to \`<${tagName.text} ${attribute.name.getText()}={${literal.shape}}>\` creates a new reference on every render, defeating the \`memo()\` wrapper of the child. ${literal.advice}`,
      INLINE_OBJECT_REASON,
    );
  }
}

// Object and array literals and inline functions are all new references on every render.
function inlineLiteralKind(expression: Expression): { label: string; shape: string; advice: string } | undefined {
  if (ts.isObjectLiteralExpression(expression))
    return {
      label: 'object literal',
      shape: '{ ... }',
      advice: 'Hoist static objects to module scope or memoise with `useMemo`.',
    };
  if (ts.isArrayLiteralExpression(expression))
    return {
      label: 'array literal',
      shape: '[ ... ]',
      advice: 'Hoist static arrays to module scope or memoise with `useMemo`.',
    };
  if (ts.isArrowFunction(expression) || ts.isFunctionExpression(expression))
    return {
      label: 'function',
      shape: '() => ...',
      advice: 'Wrap the callback in `useCallback` or hoist it out of the component.',
    };
}

// --- Angular
// -------------------------------------------------------------------------------------------------

function isAngularComponentOrDirective(classNode: ClassDeclaration, checker: CheckerAdapter) {
  const decorators = ts.canHaveDecorators(classNode) ? (ts.getDecorators(classNode) ?? []) : [];
  return decorators.some((decorator: Decorator) => {
    if (!ts.isCallExpression(decorator.expression)) return false;
    const name = importedName(decorator.expression.expression, checker, ANGULAR_MODULES);
    return name === 'Component' || name === 'Directive';
  });
}

function componentMetadata(
  classNode: ClassDeclaration,
  checker: CheckerAdapter,
): { decorator: Decorator; metadata: ObjectLiteralExpression } | undefined {
  const decorators = ts.canHaveDecorators(classNode) ? (ts.getDecorators(classNode) ?? []) : [];
  for (const decorator of decorators) {
    const call = decorator.expression;
    if (!ts.isCallExpression(call) || importedName(call.expression, checker, ANGULAR_MODULES) !== 'Component') continue;
    const metadata = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
    if (metadata && ts.isObjectLiteralExpression(metadata)) return { decorator, metadata };
  }
}

function checkAngularChangeDetection(classNode: ClassDeclaration, context: PerformanceRuleContext) {
  const component = componentMetadata(classNode, context.checker);
  if (!component) return;
  if (component.metadata.properties.some((property) => propertyName(property) === 'changeDetection')) return;
  if (inZonelessAngularApp(classNode.getSourceFile(), context)) return;
  context.report(
    component.decorator,
    'angular-default-change-detection',
    'This Angular `@Component` uses the default change detection strategy, re-checking the entire component subtree on every browser event. Set `changeDetection: ChangeDetectionStrategy.OnPush` where inputs are immutable or driven by observables/signals.',
    ON_PUSH_REASON,
  );
}

function checkAngularClass(classNode: ClassDeclaration, context: PerformanceRuleContext) {
  if (!ts.canHaveDecorators(classNode) || !ts.getDecorators(classNode)?.length) return;
  checkAngularChangeDetection(classNode, context);
  const component = componentMetadata(classNode, context.checker);
  if (component) {
    const template = componentExternalTemplate(component.metadata);
    checkNgForTrackBy(component.metadata, template, context);
    checkForTrackIndex(component.metadata, template, context);
    checkTemplateMethodCalls(classNode, component.metadata, template, context);
  }
  if (!isAngularComponentOrDirective(classNode, context.checker)) return;
  checkAngularLifecycleCleanup(classNode, context);
  const teardown = angularTeardown(classNode, context.checker);
  walkAll(classNode, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const field = subscriptionField(node, teardown);
    if (field && teardown.subscriptions.has(field)) return;
    const kind = unmanagedSubscription(node, context.checker, teardown);
    if (!kind) return;
    context.report(
      node,
      'angular-subscribe-without-cleanup',
      'This RxJS `.subscribe()` inside an Angular component/directive can outlive the component. Prefer the `async` pipe, `toSignal()`, or place `takeUntilDestroyed()` after operators that create inner subscriptions.',
      kind === 'unknown' ? SUBSCRIBE_MAY_COMPLETE_REASON : undefined,
    );
  });
}

// --- Vue
// -----------------------------------------------------------------------------------------------------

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

function hasKeyProperty(propsArgument: Expression): boolean {
  const props = ts.skipOuterExpressions(propsArgument);
  if (!ts.isObjectLiteralExpression(props)) return false;
  return props.properties.some((property) => ts.isSpreadAssignment(property) || propertyName(property) === 'key');
}

// A props argument that is a variable could hold a key, so only a missing or literal props object
// counts.
function lacksKnownKey(hCall: CallExpression, checker: CheckerAdapter) {
  const propsArgument = hCall.arguments[1];
  if (!propsArgument) return true;
  const props = ts.skipOuterExpressions(propsArgument);
  const isReference = ts.isIdentifier(props) || ts.isCallExpression(props) || ts.isPropertyAccessExpression(props);
  if (isReference) return isChildrenArgument(props, checker);
  return !hasKeyProperty(propsArgument);
}

// `h('li', row)` passes text or an array as the second argument, which Vue reads as children rather
// than props.
function isChildrenArgument(expression: Expression, checker: CheckerAdapter) {
  const type = checker.getNonNullableType(checker.getTypeAtLocation(expression));
  return Boolean(type.flags & (ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike)) || checker.isArrayType?.(type);
}

function checkVueListKey(call: CallExpression, context: PerformanceRuleContext) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'map') return;
  const callback = mapCallback(call);
  if (!callback) return;
  const calls = returnedExpressions(callback).filter((node) => ts.isCallExpression(node));
  if (!calls.length) return;
  if (!isArrayValue(callee.expression, context.checker) || isStaticList(call, context.checker)) return;
  for (const item of calls) {
    if (!isVueImport(item.expression, context.checker, 'h')) continue;
    if (!lacksKnownKey(item, context.checker)) continue;
    context.report(
      item,
      'vue-v-for-missing-key',
      'Vue `h()` render list item is missing a stable `key` prop, forcing inefficient DOM patching when list items change. Pass `{ key: item.id }` in the props object.',
    );
  }
}

function checkCall(call: CallExpression, context: PerformanceRuleContext) {
  checkReactEffect(call, context);
  checkReactIndexKey(call, context);
  checkVueMounted(call, context);
  checkVueOptionsMounted(call, context);
  checkVueListKey(call, context);
  checkMountHookCleanup(call, context);
  checkAddEventListener(call, context);
  checkForEachLayoutThrashing(call, context);
}

function checkFrontendNode(node: Node, context: PerformanceRuleContext) {
  if (ts.isImportDeclaration(node)) checkHeavyBarrelImport(node, context);
  else if (ts.isCallExpression(node)) checkCall(node, context);
  else if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
    checkInlineObjectProps(node, context);
    checkJsxElement(node, context);
    checkNavigationWithoutLink(node, context);
  } else if (ts.isClassDeclaration(node)) {
    checkAngularClass(node, context);
    checkLitLifecycleCleanup(node, context);
  } else if (isFunctionNode(node)) checkComponentInComponent(node, context);
  else if (isLoop(node)) checkLayoutThrashing(node, context);
}

// Called once per source file; every rule needs `context.checker` and `context.report`.
function checkFrontendFile(sourceFile: SourceFile, context: PerformanceRuleContext) {
  if (isTestSource(sourceFile.fileName)) return;
  walkAll(sourceFile, (node: Node) => checkFrontendNode(node, context));
}

export { checkFrontendFile, checkFrontendNode };
