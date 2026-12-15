// Component cleanup rules for Angular, Lit, Solid and Svelte: a setup hook starts a timer, socket,
// observer, subscription or global listener, and nothing in the program can release it.
// - angular-missing-cleanup
// - lit-missing-cleanup
// - solid-missing-cleanup
// - svelte-missing-cleanup
// A handle kept in a variable or field counts as released as soon as anything other than one of its own
// non-releasing methods reads it, so a cleanup in another hook, a helper or a returned function keeps the
// finding away.
import { ts } from '../../shared/analysis/compiler.js';
import { propertyName, declaredInPackage } from '../schema/ts-helpers.js';
import { thisField } from './angular-teardown.js';
import { valueSymbol } from '../request/phase5-ast.js';
import { resolveConstAlias } from '../request/node-event-listener-leak.js';
import { outermostWrapper } from '../../reliability/resource-leaks.js';
import { memberAccess } from '../../shared/analysis/ast-semantics.js';
import { walkAll, walkSkippingFunctions } from './frontend-helpers.js';
import { listenerCapture, listenerOptions, sameValue } from './effect-cleanup.js';
import { leakOfNode, type Leak } from './lifecycle-leaks.js';
import {
  LIT_SETUP_METHODS,
  frameworkMountHook,
  isLitElementClass,
  svelteEffectRune,
  type MountFramework,
} from './lifecycle-frameworks.js';
import type {
  CallExpression,
  ClassDeclaration,
  ClassElement,
  ClassLikeDeclaration,
  Expression,
  ExpressionWithTypeArguments,
  Node,
} from 'typescript';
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
const ANGULAR_TEARDOWN = 'ngOnDestroy';
const MAX_BASE_DEPTH = 5;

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

// `this.timer` or `this['timer']`.
function thisMember(node: Node): string | undefined {
  if (ts.isPropertyAccessExpression(node)) return thisField(node);
  if (
    ts.isElementAccessExpression(node) &&
    node.expression.kind === ts.SyntaxKind.ThisKeyword &&
    ts.isStringLiteralLike(node.argumentExpression)
  )
    return node.argumentExpression.text;
}

function handleMayBeReleased(handle: Handle, leak: Leak, scopes: readonly Node[], checker: CheckerAdapter): boolean {
  if (handle.kind === 'discarded') return false;
  let released = false;
  for (const scope of scopes)
    walkAll(scope, (node) => {
      if (released) return;
      const isReference =
        handle.kind === 'binding'
          ? ts.isIdentifier(node) &&
            !(ts.isVariableDeclaration(node.parent) && node.parent.name === node) &&
            valueSymbol(node, checker) === handle.symbol
          : thisMember(node) === handle.name;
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
function globalListenerLeaks(call: CallExpression, scopes: readonly Node[], checker: CheckerAdapter): boolean {
  const handler = call.arguments[1] && ts.skipOuterExpressions(call.arguments[1]);
  const event = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!handler || ts.isArrowFunction(handler) || ts.isFunctionExpression(handler)) return false;
  if (!event || !ts.isStringLiteralLike(event) || !ts.isPropertyAccessExpression(call.expression)) return false;
  const options = listenerOptions(call.arguments[2], checker);
  const capture = listenerCapture(options);
  if (
    capture === undefined &&
    (!options ||
      !ts.isObjectLiteralExpression(options) ||
      !options.properties.some(
        (property) => ts.isShorthandPropertyAssignment(property) && property.name.text === 'capture',
      ))
  )
    return false;
  // A signal or once-only registration can release itself.
  if (
    options &&
    ts.isObjectLiteralExpression(options) &&
    options.properties.some((property) => {
      if (ts.isShorthandPropertyAssignment(property))
        return property.name.text === 'once' || property.name.text === 'signal';
      if (!ts.isPropertyAssignment(property) || ts.isComputedPropertyName(property.name)) return true;
      return (
        property.name.text === 'signal' ||
        (property.name.text === 'once' &&
          ts.skipOuterExpressions(property.initializer).kind !== ts.SyntaxKind.FalseKeyword)
      );
    })
  )
    return false;
  // `const target = window; target.removeEventListener(...)` removes from the same target.
  const target = resolveConstAlias(call.expression.expression, checker).getText();
  let removed = false;
  for (const scope of scopes)
    walkAll(scope, (node) => {
      if (
        ts.isCallExpression(node) &&
        ts.isPropertyAccessExpression(node.expression) &&
        node.expression.name.text === 'removeEventListener' &&
        resolveConstAlias(node.expression.expression, checker).getText() === target &&
        mayRemoveListener(node, event.text, handler, capture, checker)
      )
        removed = true;
    });
  return !removed;
}

// A computed event name or handler expression could still name this listener.
function mayRemoveListener(
  removal: CallExpression,
  event: string,
  handler: Expression,
  capture: boolean | undefined,
  checker: CheckerAdapter,
) {
  const removedEvent = removal.arguments[0] && ts.skipOuterExpressions(removal.arguments[0]);
  const removedHandler = removal.arguments[1] && ts.skipOuterExpressions(removal.arguments[1]);
  if (removedEvent && ts.isStringLiteralLike(removedEvent) && removedEvent.text !== event) return false;
  if (!removedHandler) return !!removedEvent && ts.isSpreadElement(removedEvent);
  const removedCapture = listenerCapture(listenerOptions(removal.arguments[2], checker));
  if (capture !== undefined && removedCapture !== undefined && removedCapture !== capture) return false;
  if (!isNamedReference(handler) || !isNamedReference(removedHandler)) return true;
  return sameValue(handler, removedHandler, checker);
}

// `onScroll`, `this.onScroll` or `this.handlers.scroll`: a reference whose identity can be compared.
function isNamedReference(expression: Expression): boolean {
  if (ts.isIdentifier(expression)) return true;
  const member = memberAccess(expression);
  return (
    member !== undefined &&
    (member.receiver.kind === ts.SyntaxKind.ThisKeyword || isNamedReference(ts.skipOuterExpressions(member.receiver)))
  );
}

// The code that can release what a hook starts. `unknownBase` marks a class whose inherited teardown the rule
// cannot read, so a handle kept on `this` or a listener may be released there.
interface ReleaseScope {
  scopes: readonly Node[];
  unknownBase: boolean;
}

function leakOfSite(
  node: Node,
  framework: CleanupFramework,
  release: ReleaseScope,
  checker: CheckerAdapter,
): Leak | undefined {
  const leak = frameworkLeakOf(node, framework, checker) ?? leakOfNode(node, checker);
  if (!leak) return;
  // The Angular subscription rule owns RxJS subscriptions, and interval-not-cleared already reads Lit timers.
  if (framework === 'angular' && leak.release === 'unsubscribe') return;
  if (framework === 'lit' && leak.release === 'clearInterval') return;
  if (leak.release === 'removeEventListener') {
    const ownsListeners = framework === 'angular' || framework === 'lit';
    if (!ownsListeners || release.unknownBase || !ts.isCallExpression(node)) return;
    return globalListenerLeaks(node, release.scopes, checker) ? leak : undefined;
  }
  const handle = handleOf(node, checker);
  if (!handle || (handle.kind === 'field' && release.unknownBase)) return;
  return handleMayBeReleased(handle, leak, release.scopes, checker) ? undefined : leak;
}

function reportSetupLeaks(
  setup: Node,
  hook: string,
  framework: CleanupFramework,
  release: ReleaseScope,
  context: PerformanceRuleContext,
): void {
  const rule = CLEANUP_RULES[framework];
  walkSkippingFunctions(setup, (node) => {
    const leak = leakOfSite(node, framework, release, context.checker);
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
  reportSetupLeaks(callback, hook, framework, { scopes: [call.getSourceFile()], unknownBase: false }, context);
}

function callsSuperMethod(method: Node, name: string): boolean {
  let calls = false;
  walkAll(method, (node) => {
    calls ||=
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.expression.kind === ts.SyntaxKind.SuperKeyword &&
      node.expression.name.text === name;
  });
  return calls;
}

// Angular runs an inherited ngOnDestroy unless the class overrides it without calling super.ngOnDestroy(),
// so the base classes whose teardown runs can release what the class starts.
function angularReleaseScope(classNode: ClassDeclaration, checker: CheckerAdapter): ReleaseScope {
  const scopes: Node[] = [classNode];
  let current: ClassLikeDeclaration = classNode;
  for (let depth = 0; depth < MAX_BASE_DEPTH; depth++) {
    const base: ExpressionWithTypeArguments | undefined = current.heritageClauses?.find(
      (clause) => clause.token === ts.SyntaxKind.ExtendsKeyword,
    )?.types[0];
    if (!base) return { scopes, unknownBase: false };
    const teardown: ClassElement | undefined = current.members.find(
      (member) => ts.isMethodDeclaration(member) && propertyName(member) === ANGULAR_TEARDOWN,
    );
    if (teardown && !callsSuperMethod(teardown, ANGULAR_TEARDOWN)) return { scopes, unknownBase: false };
    const declaration: Node | undefined = checker
      .getTypeAtLocation(base.expression)
      .getSymbol()
      ?.declarations?.find((candidate) => ts.isClassLike(candidate));
    if (!declaration || !ts.isClassLike(declaration) || declaration.getSourceFile().isDeclarationFile) break;
    scopes.push(declaration);
    current = declaration;
  }
  return { scopes, unknownBase: true };
}

function checkClassSetupMethods(
  classNode: ClassDeclaration,
  framework: 'angular' | 'lit',
  setupMethods: ReadonlySet<string>,
  release: ReleaseScope,
  context: PerformanceRuleContext,
): void {
  for (const member of classNode.members) {
    const isConstructor = ts.isConstructorDeclaration(member) && framework === 'angular';
    const hook = isConstructor ? 'constructor' : propertyName(member);
    const isSetup = isConstructor || (ts.isMethodDeclaration(member) && !!hook && setupMethods.has(hook));
    if (!isSetup || !hook || !('body' in member) || !member.body) continue;
    reportSetupLeaks(member.body, hook, framework, release, context);
  }
}

// Called for an Angular @Component or @Directive class: each instance runs its constructor and init hooks.
function checkAngularLifecycleCleanup(classNode: ClassDeclaration, context: PerformanceRuleContext): void {
  const release = angularReleaseScope(classNode, context.checker);
  checkClassSetupMethods(classNode, 'angular', ANGULAR_SETUP_METHODS, release, context);
}

function checkLitLifecycleCleanup(classNode: ClassDeclaration, context: PerformanceRuleContext): void {
  if (isLitElementClass(classNode, context.checker))
    checkClassSetupMethods(classNode, 'lit', LIT_SETUP_METHODS, { scopes: [classNode], unknownBase: false }, context);
}

export { checkAngularLifecycleCleanup, checkLitLifecycleCleanup, checkMountHookCleanup };
