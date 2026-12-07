// Component cleanup rules for Angular, Lit, Solid and Svelte: a setup hook starts a timer, socket,
// observer, subscription or global listener, and nothing in the program can release it.
// - angular-missing-cleanup
// - lit-missing-cleanup
// - solid-missing-cleanup
// - svelte-missing-cleanup
// A handle kept in a variable or field counts as released as soon as anything other than one of its own
// non-releasing methods reads it, so a cleanup in another hook, a helper or a returned function keeps the
// finding away.
import { ts } from '../engine/compiler.js';
import { propertyName, declaredInPackage } from '../schema/ts-helpers.js';
import { thisField } from './angular-teardown.js';
import { valueSymbol } from '../request/phase5-ast.js';
import { outermostWrapper } from '../../reliability/resource-leaks.js';
import { walkAll, walkSkippingFunctions } from './frontend-helpers.js';
import { leakOfNode, type Leak } from './lifecycle-leaks.js';
import {
  LIT_SETUP_METHODS,
  frameworkMountHook,
  isLitElementClass,
  svelteEffectRune,
  type MountFramework,
} from './lifecycle-frameworks.js';
import type { CallExpression, ClassDeclaration, Node } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';

type CleanupFramework = MountFramework | 'angular' | 'lit';

const CLEANUP_RULES: Readonly<Record<CleanupFramework, { ruleId: string; owner: string; advice: string }>> = {
  angular: {
    ruleId: 'angular-missing-cleanup',
    owner: 'component is destroyed',
    advice: 'Release it in `ngOnDestroy` or in an `inject(DestroyRef).onDestroy()` callback.',
  },
  lit: {
    ruleId: 'lit-missing-cleanup',
    owner: 'element leaves the page',
    advice: 'Release it in `disconnectedCallback`.',
  },
  solid: {
    ruleId: 'solid-missing-cleanup',
    owner: 'component or effect is disposed',
    advice: 'Release it in an `onCleanup` callback.',
  },
  svelte: {
    ruleId: 'svelte-missing-cleanup',
    owner: 'component is destroyed',
    advice: 'Return a cleanup function that releases it, or release it in `onDestroy`.',
  },
};

// Angular runs these once per component or directive instance, and ngOnChanges on every input change.
const ANGULAR_SETUP_METHODS = new Set(['ngOnInit', 'ngOnChanges', 'ngAfterViewInit', 'ngAfterContentInit']);
// `renderer.listen('window', ...)` outlives the component; a listener on its own element goes with it.
const GLOBAL_LISTEN_TARGETS = new Set(['window', 'document', 'body']);

type Handle = { kind: 'discarded' } | { kind: 'binding'; symbol: SymbolAdapter } | { kind: 'field'; name: string };

// Where the acquisition keeps its handle; undefined when it flows somewhere the rule cannot follow.
function handleOf(acquisition: Node, checker: CheckerAdapter): Handle | undefined {
  const node = outermostWrapper(acquisition);
  const parent = node.parent;
  if (ts.isExpressionStatement(parent)) return { kind: 'discarded' };
  if (ts.isVoidExpression(parent) && ts.isExpressionStatement(parent.parent)) return { kind: 'discarded' };
  const target =
    ts.isVariableDeclaration(parent) && parent.initializer === node
      ? parent.name
      : ts.isBinaryExpression(parent) &&
          parent.right === node &&
          parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
        ? ts.skipOuterExpressions(parent.left)
        : undefined;
  if (!target) return;
  if (ts.isIdentifier(target)) {
    const symbol = checker.getSymbolAtLocation(target);
    return symbol ? { kind: 'binding', symbol } : undefined;
  }
  const field = ts.isPropertyAccessExpression(target) ? thisField(target) : undefined;
  return field ? { kind: 'field', name: field } : undefined;
}

function isAssignmentTarget(reference: Node): boolean {
  const parent = outermostWrapper(reference).parent;
  return (
    ts.isBinaryExpression(parent) &&
    parent.left === outermostWrapper(reference) &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
  );
}

// `socket.send()` or `observer.observe(el)` uses the handle without releasing it; any other read may.
function mayReleaseThrough(reference: Node, release: string): boolean {
  if (isAssignmentTarget(reference)) return false;
  const parent = reference.parent;
  return !(ts.isPropertyAccessExpression(parent) && parent.expression === reference && parent.name.text !== release);
}

function handleMayBeReleased(handle: Handle, leak: Leak, scope: Node, checker: CheckerAdapter): boolean {
  if (handle.kind === 'discarded') return false;
  let released = false;
  walkAll(scope, (node) => {
    if (released) return;
    const isReference =
      handle.kind === 'binding'
        ? ts.isIdentifier(node) &&
          !(ts.isVariableDeclaration(node.parent) && node.parent.name === node) &&
          valueSymbol(node, checker) === handle.symbol
        : ts.isPropertyAccessExpression(node) && thisField(node) === handle.name;
    if (isReference && mayReleaseThrough(node, leak.release)) released = true;
  });
  return released;
}

// `const unsubscribe = store.subscribe(...)`: Svelte stores hand back the unsubscriber as a function.
function frameworkLeakOf(node: Node, framework: CleanupFramework, checker: CheckerAdapter): Leak | undefined {
  if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return;
  const method = node.expression.name.text;
  if (framework === 'svelte' && method === 'subscribe' && declaredInPackage(node.expression, checker, ['svelte']))
    return { label: 'store.subscribe()', release: '' };
  if (framework !== 'angular' || method !== 'listen') return;
  const target = node.arguments[0] && ts.skipOuterExpressions(node.arguments[0]);
  if (!target || !ts.isStringLiteralLike(target) || !GLOBAL_LISTEN_TARGETS.has(target.text)) return;
  return declaredInPackage(node.expression, checker, ['@angular/core'])
    ? { label: `Renderer2.listen('${target.text}')`, release: '' }
    : undefined;
}

// Inline handlers are dom-listener-without-cleanup's; a named handler leaks only when the class never
// removes a listener for that event from that target.
function globalListenerLeaks(call: CallExpression, scope: Node): boolean {
  const handler = call.arguments[1] && ts.skipOuterExpressions(call.arguments[1]);
  const event = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  const options = call.arguments[2] && ts.skipOuterExpressions(call.arguments[2]);
  if (!handler || ts.isArrowFunction(handler) || ts.isFunctionExpression(handler)) return false;
  if (!event || !ts.isStringLiteralLike(event) || !ts.isPropertyAccessExpression(call.expression)) return false;
  // An options object can carry an AbortSignal or `once`.
  if (options && options.kind !== ts.SyntaxKind.TrueKeyword && options.kind !== ts.SyntaxKind.FalseKeyword)
    return false;
  const target = call.expression.expression.getText();
  let removed = false;
  walkAll(scope, (node) => {
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.name.text === 'removeEventListener' &&
      node.expression.expression.getText() === target
    )
      removed = true;
  });
  return !removed;
}

function leakOfSite(node: Node, framework: CleanupFramework, scope: Node, checker: CheckerAdapter): Leak | undefined {
  const leak = frameworkLeakOf(node, framework, checker) ?? leakOfNode(node, checker);
  if (!leak) return;
  // The Angular subscription rule owns RxJS subscriptions, and interval-not-cleared already reads Lit timers.
  if (framework === 'angular' && leak.release === 'unsubscribe') return;
  if (framework === 'lit' && leak.release === 'clearInterval') return;
  if (leak.release === 'removeEventListener') {
    const ownsListeners = framework === 'angular' || framework === 'lit';
    return ownsListeners && ts.isCallExpression(node) && globalListenerLeaks(node, scope) ? leak : undefined;
  }
  const handle = handleOf(node, checker);
  return handle && !handleMayBeReleased(handle, leak, scope, checker) ? leak : undefined;
}

function reportSetupLeaks(
  setup: Node,
  hook: string,
  framework: CleanupFramework,
  scope: Node,
  context: PerformanceRuleContext,
): void {
  const rule = CLEANUP_RULES[framework];
  walkSkippingFunctions(setup, (node) => {
    const leak = leakOfSite(node, framework, scope, context.checker);
    if (!leak) return;
    context.report(
      node,
      rule.ruleId,
      `\`${hook}\` starts \`${leak.label}\` and nothing releases it, so it keeps running after the ${rule.owner} and every new instance adds another. ${rule.advice}`,
      leak.reason,
    );
  });
}

// `onMount(() => ...)` from svelte or solid-js, Solid's effects and Svelte's `$effect` rune.
function checkMountHookCleanup(call: CallExpression, context: PerformanceRuleContext): void {
  const callback = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return;
  const mount = frameworkMountHook(call, context.checker);
  const rune = mount ? undefined : svelteEffectRune(call, context.checker);
  const framework = mount?.framework ?? (rune ? 'svelte' : undefined);
  const hook = mount?.hook ?? rune;
  if (!framework || !hook) return;
  reportSetupLeaks(callback, hook, framework, call.getSourceFile(), context);
}

function checkClassSetupMethods(
  classNode: ClassDeclaration,
  framework: 'angular' | 'lit',
  setupMethods: ReadonlySet<string>,
  context: PerformanceRuleContext,
): void {
  for (const member of classNode.members) {
    const isConstructor = ts.isConstructorDeclaration(member) && framework === 'angular';
    const hook = isConstructor ? 'constructor' : propertyName(member);
    const isSetup = isConstructor || (ts.isMethodDeclaration(member) && !!hook && setupMethods.has(hook));
    if (!isSetup || !hook || !('body' in member) || !member.body) continue;
    reportSetupLeaks(member.body, hook, framework, classNode, context);
  }
}

// Called for an Angular @Component or @Directive class: each instance runs its constructor and init hooks.
function checkAngularLifecycleCleanup(classNode: ClassDeclaration, context: PerformanceRuleContext): void {
  checkClassSetupMethods(classNode, 'angular', ANGULAR_SETUP_METHODS, context);
}

function checkLitLifecycleCleanup(classNode: ClassDeclaration, context: PerformanceRuleContext): void {
  if (isLitElementClass(classNode, context.checker))
    checkClassSetupMethods(classNode, 'lit', LIT_SETUP_METHODS, context);
}

export { checkAngularLifecycleCleanup, checkLitLifecycleCleanup, checkMountHookCleanup };
