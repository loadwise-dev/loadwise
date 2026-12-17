// The interval rule of the resource-leak checker: a `setInterval` whose handle is dropped or never cleared.
import { resourceScope } from './resource-leak-paths.js';
import { syntaxKindSet, ts } from '../shared/analysis/compiler.js';
import { calleeName } from '../performance/analysis/call-syntax.js';
import { walkNodes } from './walk.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import {
  declaringStatement,
  importedReference,
  importsModule,
  noMethods,
  outermostWrapper,
  referenceKind,
  referencesTo,
  sameMembers,
} from './resource-leak-acquisitions.js';
import { findingAt } from './source-helpers.js';
import { enclosingFunction, isGlobalIdentifier } from '../shared/analysis/ast-helpers.js';
import { frameworkMountHook, svelteEffectRune } from '../performance/frontend/lifecycle-frameworks.js';
import { ANGULAR_MODULES, importedName } from '../performance/frontend/frontend-helpers.js';

// The React and Vue cleanup rules read every timer in these files; Angular, Svelte and Solid files are
// read here, outside the lifecycle hooks their own cleanup rules cover.
const frontendFramework = /^(?:react|preact|vue|@vue\/.+)$/;
const angularInstanceDecorators = new Set(['Component', 'Directive']);
// A service provided at the root or platform lives as long as the app, so its timer is meant to.
const appLifetimeProviders = new Set(['root', 'platform']);
const frontendLifecycleCallbacks = new Set([
  'useEffect',
  'useLayoutEffect',
  'useInsertionEffect',
  'onMounted',
  'onBeforeMount',
  'onUpdated',
  'onActivated',
  'watch',
  'watchEffect',
  'watchPostEffect',
]);
const frontendLifecycleMethods = new Set([
  'setup',
  'mounted',
  'created',
  'beforeMount',
  'componentDidMount',
  'componentDidUpdate',
  'ngOnInit',
  'ngOnChanges',
  'ngAfterViewInit',
  'ngAfterContentInit',
]);
const startupFunctionNames = new Set(['main', 'bootstrap']);
// A background timer started here is the singleton timer of the service, not one per call.
const singletonInitializerNames = new Set([
  'onModuleInit',
  'onApplicationBootstrap',
  'init',
  'initialize',
  'start',
  'setup',
  'register',
  'listen',
]);
// A callback of these runs once when the program starts, like top-level code.
const startupCallbackOwners = new Set(['listen', 'once', 'then', 'whenReady', 'ready']);
const reactHookName = /^use[A-Z]/;

function functionNameOf(functionNode: Node): string | undefined {
  if (
    (ts.isMethodDeclaration(functionNode) ||
      ts.isFunctionDeclaration(functionNode) ||
      ts.isFunctionExpression(functionNode)) &&
    functionNode.name &&
    ts.isIdentifier(functionNode.name)
  )
    return functionNode.name.text;
  if (!ts.isArrowFunction(functionNode) && !ts.isFunctionExpression(functionNode)) return;
  const owner = functionNode.parent;
  if ((ts.isPropertyAssignment(owner) || ts.isVariableDeclaration(owner)) && ts.isIdentifier(owner.name))
    return owner.name.text;
}

// A callback handed directly to a call, as opposed to one stored under a name.
function callbackOwner(functionNode: Node): CallExpression | undefined {
  const call = functionNode.parent;
  return ts.isCallExpression(call) && call.arguments.some((argument) => argument === functionNode) ? call : undefined;
}

// Angular decorators by their @angular/core export name, so `Injectable as Service` and `ng.Injectable` count.
function classDecorators(classNode: Node, checker: CheckerAdapter): { name: string; call: CallExpression }[] {
  if (!ts.isClassLike(classNode) || !ts.canHaveDecorators(classNode)) return [];
  return (ts.getDecorators(classNode) ?? []).flatMap((decorator) => {
    const call = decorator.expression;
    const name = ts.isCallExpression(call) ? importedName(call.expression, checker, ANGULAR_MODULES) : undefined;
    return name && ts.isCallExpression(call) ? [{ name, call }] : [];
  });
}

// The constructor of an Angular component or directive runs once per instance, like its init hooks.
function isAngularInstanceConstructor(functionNode: Node, checker: CheckerAdapter): boolean {
  return (
    ts.isConstructorDeclaration(functionNode) &&
    classDecorators(functionNode.parent, checker).some((decorator) => angularInstanceDecorators.has(decorator.name))
  );
}

function insideAppLifetimeService(node: Node, checker: CheckerAdapter): boolean {
  const classNode = ts.findAncestor(node, ts.isClassLike);
  return classDecorators(classNode ?? node, checker).some(({ name, call }) => {
    const options = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
    if (name !== 'Injectable' || !options || !ts.isObjectLiteralExpression(options)) return false;
    return options.properties.some(
      (property) =>
        ts.isPropertyAssignment(property) &&
        ts.isIdentifier(property.name) &&
        property.name.text === 'providedIn' &&
        ts.isStringLiteralLike(property.initializer) &&
        appLifetimeProviders.has(property.initializer.text),
    );
  });
}

// React, Vue, Angular, Svelte and Solid lifecycles are covered by the frontend cleanup rules.
function insideFrontendLifecycle(node: Node, checker: CheckerAdapter): boolean {
  for (let current = node.parent; current; current = current.parent) {
    if (!ts.isFunctionLike(current)) continue;
    const name = functionNameOf(current);
    if (name !== undefined && (frontendLifecycleMethods.has(name) || reactHookName.test(name))) return true;
    if (isAngularInstanceConstructor(current, checker)) return true;
    const owner = callbackOwner(current);
    const ownerName = owner && calleeName(owner);
    if (ownerName !== undefined && frontendLifecycleCallbacks.has(ownerName)) return true;
    if (owner && (frameworkMountHook(owner, checker) || svelteEffectRune(owner, checker))) return true;
  }
  return false;
}

// `main()`, an immediately invoked function or a `listen(...)` callback runs once at startup, where a
// timer that lives as long as the process is intended.
function isStartupFunction(functionNode: Node): boolean {
  const name = functionNameOf(functionNode);
  if (name !== undefined && startupFunctionNames.has(name)) return true;
  const call =
    ts.isFunctionExpression(functionNode) || ts.isArrowFunction(functionNode)
      ? outermostWrapper(functionNode).parent
      : undefined;
  if (call && ts.isCallExpression(call) && ts.skipOuterExpressions(call.expression) === functionNode) return true;
  const owner = callbackOwner(functionNode);
  const ownerName = owner && calleeName(owner);
  return ownerName !== undefined && startupCallbackOwners.has(ownerName);
}

// A constructor or lifecycle hook runs once per instance of a singleton service, so a timer it
// starts without keeping the handle is the service's background timer.
function isSingletonInitializer(functionNode: Node): boolean {
  if (ts.isConstructorDeclaration(functionNode)) return true;
  const name = functionNameOf(functionNode);
  return name !== undefined && singletonInitializerNames.has(name);
}

// Names that reach `clearInterval`, or that get `.unref()`: an unref'd timer does not keep the process
// alive, so it is a deliberate background timer.
interface HandledNames {
  cleared: Set<string>;
  unreferenced: Set<string>;
  cleanupOwners: Map<Node, Set<Node>>;
}

// `this` belongs to the nearest non-arrow function, so an arrow function inside an object literal keeps
// the enclosing class as the owner while an ordinary object method makes the object the owner.
function isStaticMember(node: Node): boolean {
  if (ts.isClassStaticBlockDeclaration(node)) return true;
  return ts.canHaveModifiers(node) && (ts.getModifiers(node) ?? []).some((m) => m.kind === ts.SyntaxKind.StaticKeyword);
}

function thisOwner(handle: Node): { owner: Node | undefined; isStatic: boolean } {
  let bindsThis = false;
  let isStatic = false;
  for (let current = handle.parent; current; current = current.parent) {
    if (ts.isClassLike(current)) return { owner: current, isStatic };
    if (ts.isObjectLiteralExpression(current) && bindsThis) return { owner: current, isStatic: false };
    if (ts.isFunctionLike(current) && !ts.isArrowFunction(current)) bindsThis = true;
    if (isStaticMember(current)) isStatic = true;
  }
  return { owner: undefined, isStatic: false };
}

// `this` in a method of `const poller = { ... }` is the same object as the named receiver `poller.member`.
function namedObjectDeclaration(literal: Node): Node | undefined {
  let wrapper = literal;
  while (
    ts.isParenthesizedExpression(wrapper.parent) ||
    ts.isAsExpression(wrapper.parent) ||
    ts.isSatisfiesExpression(wrapper.parent)
  ) {
    wrapper = wrapper.parent;
  }
  const parent = wrapper.parent;
  return ts.isVariableDeclaration(parent) && parent.initializer === wrapper && ts.isIdentifier(parent.name)
    ? parent
    : undefined;
}

// An inherited member resolves to its declaring class, so a derived assignment matches a base cleanup;
// a static `this` matches the explicit `Class.member` form.
function thisHandleKey(handle: PropertyAccessExpression, checker: CheckerAdapter): string {
  const { owner, isStatic } = thisOwner(handle);
  if (isStatic && owner) return `prop:${owner.pos}:${handle.name.text}`;
  const namedObject = owner && ts.isObjectLiteralExpression(owner) ? namedObjectDeclaration(owner) : undefined;
  if (namedObject) return `prop:${namedObject.pos}:${handle.name.text}`;
  const declaration = checker.getSymbolAtLocation(handle)?.valueDeclaration;
  const declaringClass = declaration && ts.isClassLike(declaration.parent) ? declaration.parent : owner;
  return `this:${declaringClass ? declaringClass.pos : 'file'}:${handle.name.text}`;
}

function handleKey(expression: Expression, checker: CheckerAdapter): string | undefined {
  const handle = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(handle)) {
    const symbol = checker.getSymbolAtLocation(handle);
    const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
    return declaration ? `id:${declaration.pos}:${handle.text}` : `id:unbound:${handle.text}`;
  }
  if (!ts.isPropertyAccessExpression(handle)) return undefined;
  const receiver = ts.skipOuterExpressions(handle.expression);
  if (receiver.kind === ts.SyntaxKind.ThisKeyword || receiver.kind === ts.SyntaxKind.SuperKeyword) {
    return thisHandleKey(handle, checker);
  }
  if (ts.isIdentifier(receiver)) {
    const symbol = checker.getSymbolAtLocation(receiver);
    const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
    return `prop:${declaration ? declaration.pos : receiver.text}:${handle.name.text}`;
  }
  const symbol = checker.getSymbolAtLocation(handle);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  return `prop:${declaration ? declaration.pos : handle.expression.getText()}:${handle.name.text}`;
}

function propertyCleanup(handle: Node, checker: CheckerAdapter) {
  if (!ts.isPropertyAccessExpression(handle) || !ts.isIdentifier(handle.expression)) return;
  const owner = ts.findAncestor(handle, ts.isClassLike);
  const property = checker.getSymbolAtLocation(handle.name)?.declarations?.[0];
  if (owner && property && ts.isPropertySignature(property)) return { owner, property };
}

function collectHandledNames(sourceFile: SourceFile, checker: CheckerAdapter): HandledNames {
  const handled: HandledNames = { cleared: new Set(), unreferenced: new Set(), cleanupOwners: new Map() };
  walkNodes(sourceFile, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const callee = ts.skipOuterExpressions(node.expression);
    const calledName = calleeName(node);
    if (calledName === 'clearInterval' || calledName === 'clearTimeout') {
      const key = node.arguments[0] && handleKey(node.arguments[0], checker);
      if (key !== undefined) handled.cleared.add(key);
      const handle = node.arguments[0];
      const cleanup = handle && propertyCleanup(handle, checker);
      if (cleanup) {
        const owners = handled.cleanupOwners.get(cleanup.property) ?? new Set<Node>();
        owners.add(cleanup.owner);
        handled.cleanupOwners.set(cleanup.property, owners);
      }
    } else if (calledName === 'unref' && ts.isPropertyAccessExpression(callee)) {
      const key = handleKey(callee.expression, checker);
      if (key !== undefined) handled.unreferenced.add(key);
    }
  });
  return handled;
}

const timerGlobals = new Set(['window', 'globalThis', 'global', 'self']);

function isIntervalCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  const name = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  if (!ts.isIdentifier(name) || name.text !== 'setInterval') return false;
  const origin = importedReference(callee, checker);
  if (origin) return origin.moduleName === 'timers' && sameMembers(origin.members, ['setInterval']);
  if (ts.isPropertyAccessExpression(callee)) {
    const receiver = ts.skipOuterExpressions(callee.expression);
    return ts.isIdentifier(receiver) && timerGlobals.has(receiver.text) && isGlobalIdentifier(receiver, checker);
  }
  // A local function that happens to be named setInterval is not the timer.
  return isGlobalIdentifier(name, checker);
}

function isDiscarded(node: Node): boolean {
  const parent = node.parent;
  if (ts.isExpressionStatement(parent)) return true;
  return ts.isVoidExpression(parent) && ts.isExpressionStatement(parent.parent);
}

function intervalLeaks(call: CallExpression, checker: CheckerAdapter, handled: HandledNames): boolean {
  const node = outermostWrapper(call);
  const parent = node.parent;
  if (isDiscarded(node)) return true;
  if (ts.isVariableDeclaration(parent) && parent.initializer === node && ts.isIdentifier(parent.name)) {
    const statement = declaringStatement(parent);
    if (!statement) return false;
    // Anything beyond reading a property of the handle, clearing or returning it, ends the search.
    const scope = resourceScope(statement);
    return referencesTo(parent, scope, checker).every(
      (reference) => referenceKind(reference, scope, noMethods, new Set(['unref'])) === 'use',
    );
  }
  if (
    !ts.isBinaryExpression(parent) ||
    parent.right !== node ||
    parent.operatorToken.kind !== ts.SyntaxKind.EqualsToken
  )
    return false;
  const key = handleKey(parent.left, checker);
  return key !== undefined && !handled.cleared.has(key) && !handled.unreferenced.has(key);
}

// A constructor may defer a private startup task to a one-shot timer.
function privateStartupTimer(owner: Node, checker: CheckerAdapter): boolean {
  const call = callbackOwner(owner);
  if (
    !call ||
    !ts.isIdentifier(call.expression) ||
    call.expression.text !== 'setTimeout' ||
    !isGlobalIdentifier(call.expression, checker)
  )
    return false;
  const method = enclosingFunction(call);
  if (!method || !ts.isMethodDeclaration(method) || !ts.isPrivateIdentifier(method.name)) return false;
  const service = method.parent;
  if (
    !ts.isClassDeclaration(service) ||
    !service.name ||
    !ts.isSourceFile(service.parent) ||
    service.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  )
    return false;
  let constructorCalls = 0;
  let instances = 0;
  let otherUse = false;
  walkNodes(service.parent, (node) => {
    if (ts.isPrivateIdentifier(node) && node !== method.name && node.text === method.name.getText()) {
      const access = node.parent;
      if (
        ts.isPropertyAccessExpression(access) &&
        ts.isCallExpression(access.parent) &&
        enclosingFunction(access.parent)?.kind === ts.SyntaxKind.Constructor
      )
        constructorCalls++;
      else otherUse = true;
    }
    if (!ts.isIdentifier(node) || node === service.name || node.text !== service.name?.text) return;
    const creation = node.parent;
    if (
      ts.isNewExpression(creation) &&
      ts.isVariableDeclaration(creation.parent) &&
      ts.isSourceFile(creation.parent.parent.parent.parent)
    )
      instances++;
    else otherUse = true;
  });
  return !otherUse && constructorCalls === 1 && instances === 1;
}

const logicalOperators = syntaxKindSet(() => [
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.QuestionQuestionToken,
]);

// Code that runs on only some ticks: a branch, a loop body, a `catch`, or the right side of `&&`, `||` and `??`.
function isConditionalPath(node: Node): boolean {
  return (
    ts.isIfStatement(node) ||
    ts.isConditionalExpression(node) ||
    ts.isIterationStatement(node, false) ||
    ts.isCaseOrDefaultClause(node) ||
    ts.isCatchClause(node) ||
    (ts.isBinaryExpression(node) && logicalOperators.has(node.operatorToken.kind))
  );
}

// A timer whose callback ends the process on every tick stops itself: it only ticks until the exit it performs. An exit
// on a branch that may not be taken proves nothing.
function callbackExitsProcess(call: CallExpression, checker: CheckerAdapter): boolean {
  const callback = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!callback) return false;
  let body: Node | undefined = callback;
  if (ts.isIdentifier(callback)) {
    const declaration = checker.getSymbolAtLocation(callback)?.valueDeclaration;
    body =
      declaration && ts.isVariableDeclaration(declaration)
        ? declaration.initializer
        : declaration && ts.isFunctionDeclaration(declaration)
          ? declaration
          : undefined;
  }
  if (!body || !ts.isFunctionLike(body)) return false;
  let exits = false;
  walkNodes(body, (node: Node) => {
    // An exit inside a function the callback merely defines does not run when the timer ticks.
    if (!ts.isCallExpression(node) || enclosingFunction(node) !== body) return;
    if (ts.findAncestor(node.parent, (ancestor) => (ancestor === body ? 'quit' : isConditionalPath(ancestor)))) return;
    const callee = ts.skipOuterExpressions(node.expression);
    exits ||=
      ts.isPropertyAccessExpression(callee) &&
      callee.name.text === 'exit' &&
      ts.isIdentifier(callee.expression) &&
      callee.expression.text === 'process' &&
      isGlobalIdentifier(callee.expression, checker);
  });
  return exits;
}

function checkIntervals(sourceFile: SourceFile, file: string, checker: CheckerAdapter, findings: Finding[]): void {
  if (!sourceFile.text.includes('setInterval')) return;
  if (importsModule(sourceFile, (moduleName) => frontendFramework.test(moduleName))) return;
  const handled = collectHandledNames(sourceFile, checker);
  walkNodes(sourceFile, (node: Node) => {
    if (!ts.isCallExpression(node) || !isIntervalCall(node, checker)) return;
    const owner = enclosingFunction(node);
    if (!owner || isStartupFunction(owner) || insideFrontendLifecycle(node, checker)) return;
    if (insideAppLifetimeService(node, checker) || callbackExitsProcess(node, checker)) return;
    if (isDiscarded(outermostWrapper(node)) && isSingletonInitializer(owner)) return;
    if (!intervalLeaks(node, checker, handled)) return;
    const finding = findingAt(
      sourceFile,
      file,
      node,
      'interval-not-cleared',
      'This setInterval handle is discarded or never passed to clearInterval, so the timer keeps running after its owner is gone and each call adds another. Keep the handle and clear it when the owner stops.',
    );
    const assignment = outermostWrapper(node).parent;
    const cleanup = ts.isBinaryExpression(assignment) && propertyCleanup(assignment.left, checker);
    if (cleanup && handled.cleanupOwners.get(cleanup.property)?.has(cleanup.owner)) {
      finding.contextualReason =
        'Another method clears this timer field on the same record type. Verify that cleanup receives this instance.';
    } else if (isDiscarded(outermostWrapper(node)) && privateStartupTimer(owner, checker)) {
      finding.contextualReason =
        'This timer starts from the constructor of a module-level instance. Check whether it should run for the lifetime of the application.';
    }
    findings.push(finding);
  });
}

export { checkIntervals, isIntervalCall };
