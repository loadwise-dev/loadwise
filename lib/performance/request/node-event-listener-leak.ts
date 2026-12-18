import { ts } from '../../shared/analysis/compiler.js';
import { isBulkListenerRegistration } from './bulk-listener-registration.js';
import { hasEffectDestroyedFreshNodeCleanup, isStoredReceiverAlias } from './effect-node-cleanup.js';
import { isFixedEmitterLoop, visitsChildPipes } from './fixed-emitter-loop.js';
import { isFreshLoopSocket } from './fresh-loop-socket.js';
import { isFreshMappedElement } from './fresh-mapped-elements.js';
import { isRequestOwnedReadStream, isRequestOwnedStreamCall } from './request-owned-streams.js';
import { enclosingRequestHandler } from './request-handlers.js';
import { isRequestLocalEmitter } from './request-local-emitters.js';
import { isFrameworkUnmountHook } from '../frontend/lifecycle-frameworks.js';
import {
  enclosingHookCallback,
  isNonEscapingLocalTarget,
  removesStoredSubscription,
  removesVueRefListener,
  usesHookDisposer,
} from './framework-listener-cleanup.js';
import { propertyName } from '../schema/ts-helpers.js';
import { resolveImportedBinding, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import {
  ARRAY_LOOP_METHODS,
  containsMatchingNode,
  enclosingLoop,
  isGlobalMethodCall,
  valueSymbol,
} from './phase5-ast.js';
import type {
  CallExpression,
  ClassLikeDeclaration,
  Expression,
  PropertyDeclaration,
  Identifier,
  Node,
  PropertyAccessExpression,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const REACT_EFFECT_HOOKS = new Set(['useEffect', 'useLayoutEffect']);
const EVENT_ADD_METHODS = new Set(['on', 'addListener', 'addEventListener']);
const EVENT_REMOVE_METHODS = new Set(['off', 'removeListener', 'removeEventListener', 'removeAllListeners']);
const UNMOUNT_HOOKS = new Set(['onBeforeUnmount', 'onUnmounted']);
const REQUEST_SCOPED_EMITTERS = new Set([
  'req',
  '_req',
  'request',
  '_request',
  'res',
  '_res',
  'response',
  '_response',
  'reply',
  '_reply',
  'socket',
  'stream',
]);

function hasOnceOrSignalOption(call: CallExpression): boolean {
  const options = call.arguments[2];
  if (!options) return false;
  const expr = ts.skipOuterExpressions(options);
  if (!ts.isObjectLiteralExpression(expr)) return false;
  return expr.properties.some((prop) => {
    const name = propertyName(prop);
    if (name === 'signal') return true;
    return name === 'once' && ts.isPropertyAssignment(prop) && prop.initializer.kind === ts.SyntaxKind.TrueKeyword;
  });
}

// Outside a lifecycle hook any removal by handler counts, but `removeAllListeners` must always clear the
// registration's own emitter, since it takes no handler to match.
function hasListenerCleanup(
  scope: Node,
  registration: CallExpression,
  matchesHandler: boolean,
  checker: CheckerAdapter,
): boolean {
  return containsMatchingNode(
    scope,
    (node) => {
      if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return false;
      const method = node.expression.name.text;
      if (method === 'removeAllListeners') return removesAllListeners(node, registration, checker);
      return (
        EVENT_REMOVE_METHODS.has(method) &&
        (!matchesHandler || matchesCleanupTarget(node, registration, scope, checker))
      );
    },
    false,
  );
}

function isSameEvent(cleanEvent: Expression, regEvent: Expression): boolean {
  const cleanupEvent = ts.skipOuterExpressions(cleanEvent);
  const registrationEvent = ts.skipOuterExpressions(regEvent);
  return ts.isStringLiteralLike(cleanupEvent) && ts.isStringLiteralLike(registrationEvent)
    ? cleanupEvent.text === registrationEvent.text
    : cleanupEvent.getText() === registrationEvent.getText();
}

const DERIVING_LIST_METHODS = new Set(['map', 'flatMap', 'filter']);
const MAX_ALIAS_HOPS = 3;

// Follows `const alias = value` a few steps, so `const bus = emitter` and `emitter` compare as one emitter.
function resolveConstAlias(expression: Expression, checker: CheckerAdapter): Expression {
  let current = ts.skipOuterExpressions(expression);
  for (let hop = 0; hop < MAX_ALIAS_HOPS && ts.isIdentifier(current); hop++) {
    const declaration = valueSymbol(current, checker)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) break;
    if (!(declaration.parent.flags & ts.NodeFlags.Const)) break;
    current = ts.skipOuterExpressions(declaration.initializer);
  }
  return current;
}

function isSameEmitter(cleanup: CallExpression, registration: CallExpression, checker: CheckerAdapter): boolean {
  const cleanupCallee = ts.skipOuterExpressions(cleanup.expression);
  const registrationCallee = ts.skipOuterExpressions(registration.expression);
  if (!ts.isPropertyAccessExpression(cleanupCallee) || !ts.isPropertyAccessExpression(registrationCallee)) return false;
  const cleanupReceiver = ts.skipOuterExpressions(cleanupCallee.expression);
  const registrationReceiver = ts.skipOuterExpressions(registrationCallee.expression);
  return (
    cleanupReceiver.getText() === registrationReceiver.getText() ||
    resolveConstAlias(cleanupReceiver, checker).getText() === resolveConstAlias(registrationReceiver, checker).getText()
  );
}

// `emitter.removeAllListeners()` clears every event, `emitter.removeAllListeners(event)` only that one.
function removesAllListeners(
  cleanupCall: CallExpression,
  registration: CallExpression,
  checker: CheckerAdapter,
): boolean {
  if (!isSameEmitter(cleanupCall, registration, checker)) return false;
  const [cleanEvent] = cleanupCall.arguments;
  const [regEvent] = registration.arguments;
  if (!cleanEvent) return true;
  if (regEvent === undefined) return false;
  return (
    isSameEvent(cleanEvent, regEvent) ||
    isSameEvent(resolveConstAlias(cleanEvent, checker), resolveConstAlias(regEvent, checker))
  );
}

function matchesCleanupTarget(
  cleanupCall: CallExpression,
  registration: CallExpression,
  hook?: Node,
  checker?: CheckerAdapter,
): boolean {
  const cleanCallee = ts.skipOuterExpressions(cleanupCall.expression);
  if (!ts.isPropertyAccessExpression(cleanCallee) || !EVENT_REMOVE_METHODS.has(cleanCallee.name.text)) return false;
  const regCallee = ts.skipOuterExpressions(registration.expression);
  if (!ts.isPropertyAccessExpression(regCallee)) return false;
  const cleanupReceiver = ts.skipOuterExpressions(cleanCallee.expression);
  const regReceiver = ts.skipOuterExpressions(regCallee.expression);
  if (cleanupReceiver.getText() !== regReceiver.getText()) {
    if (!hook || !checker || !isStoredReceiverAlias(cleanupReceiver, regReceiver, registration, hook, checker))
      return false;
  }
  const [cleanEvent, cleanHandler] = cleanupCall.arguments;
  const [regEvent, regHandler] = registration.arguments;
  if (!cleanEvent || !regEvent || !isSameEvent(cleanEvent, regEvent)) return false;
  if (!cleanHandler || !regHandler) return false;
  const cleanupHandler = ts.skipOuterExpressions(cleanHandler);
  const registrationHandler = ts.skipOuterExpressions(regHandler);
  if (ts.isArrowFunction(registrationHandler) || ts.isFunctionExpression(registrationHandler)) return false;
  // `this.onData.bind(this)` makes a new function on every call, so matching text removes nothing.
  if (isBindCall(registrationHandler)) return false;
  return cleanupHandler.getText() === registrationHandler.getText();
}

function isBindCall(expression: Expression): boolean {
  return (
    ts.isCallExpression(expression) &&
    ts.isPropertyAccessExpression(expression.expression) &&
    expression.expression.name.text === 'bind'
  );
}

function hasUnmountCleanup(
  enclosingFn: Node,
  registration: CallExpression,
  hook: Node,
  checker: CheckerAdapter,
): boolean {
  return containsMatchingNode(
    enclosingFn,
    (node) => {
      if (!ts.isCallExpression(node)) return false;
      const callee = ts.skipOuterExpressions(node.expression);
      const isUnmountHook =
        (ts.isIdentifier(callee) && UNMOUNT_HOOKS.has(callee.text)) || isFrameworkUnmountHook(node, checker);
      if (!isUnmountHook) return false;
      const [callback] = node.arguments;
      return (
        callback !== undefined &&
        containsMatchingNode(
          callback,
          (inner) => ts.isCallExpression(inner) && matchesCleanupTarget(inner, registration, hook, checker),
          false,
        )
      );
    },
    false,
  );
}

function isLiteralList(node: Expression | undefined): boolean {
  const value = unwrapExpression(node);
  return (
    value !== undefined &&
    ts.isArrayLiteralExpression(value) &&
    value.elements.every((element) => ts.isStringLiteralLike(element) || ts.isNumericLiteral(element))
  );
}

// `['a', 'b'].flatMap((name) => [name + '.hot', name + '.cold'])`: computed once from literals, so it is as
// fixed as the literal list it starts from.
function isDerivedLiteralList(node: Expression | undefined): boolean {
  const value = unwrapExpression(node);
  if (value === undefined || isLiteralList(value)) return value !== undefined;
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  const [callback] = value.arguments;
  return (
    DERIVING_LIST_METHODS.has(value.expression.name.text) &&
    value.arguments.length === 1 &&
    ts.isArrowFunction(callback) &&
    isDerivedLiteralList(value.expression.expression)
  );
}

// Array callbacks can receive the collection itself. Keep the finding if we cannot rule out that escape.
function readsListByIteration(call: CallExpression): boolean {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !ARRAY_LOOP_METHODS.has(callee.name.text)) return false;
  const [callback] = call.arguments;
  if (!callback || !ts.isArrowFunction(callback)) return false;
  const listParameterIndex = callee.name.text === 'reduce' ? 3 : 2;
  return (
    callback.parameters.length <= listParameterIndex &&
    !callback.parameters.some((parameter) => parameter.dotDotDotToken)
  );
}

function isIterationUse(reference: Identifier): boolean {
  const parent = reference.parent;
  const target = ts.isPropertyAccessExpression(parent) && parent.name === reference ? parent : reference;
  const container = target.parent;
  if (ts.isForOfStatement(container)) return container.expression === target;
  return (
    ts.isPropertyAccessExpression(container) &&
    container.expression === target &&
    ts.isCallExpression(container.parent) &&
    container.parent.expression === container &&
    readsListByIteration(container.parent)
  );
}

// Require an explicit module marker before treating a top-level binding as file-local.
function hasModuleSyntax(sourceFile: SourceFile): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) ||
      (ts.isImportEqualsDeclaration(statement) && ts.isExternalModuleReference(statement.moduleReference)) ||
      ts.isExportDeclaration(statement) ||
      ts.isExportAssignment(statement) ||
      (ts.canHaveModifiers(statement) &&
        ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)),
  );
}

function isStaticReadonlyList(declaration: Node): declaration is PropertyDeclaration & { name: Identifier } {
  if (!ts.isPropertyDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const modifiers = ts.getModifiers(declaration);
  return (
    !!modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword) &&
    !!modifiers.some((modifier) => modifier.kind === ts.SyntaxKind.ReadonlyKeyword)
  );
}

function isConstantList(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (isLiteralList(value)) return true;
  if (!value) return false;
  const sourceFile = value.getSourceFile();
  let symbol: ReturnType<typeof valueSymbol>;
  let declaredName: Identifier;
  if (ts.isIdentifier(value)) {
    symbol = valueSymbol(value, checker);
    const declaration = symbol?.declarations?.[0];
    if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
    const list = declaration.parent;
    if ((list.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return false;
    if (list.parent.parent === sourceFile && !hasModuleSyntax(sourceFile)) return false;
    if (declaration.getSourceFile() !== sourceFile || !isDerivedLiteralList(declaration.initializer)) return false;
    if (
      ts.isVariableStatement(list.parent) &&
      list.parent.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
    ) {
      return false;
    }
    declaredName = declaration.name;
  } else if (
    ts.isPropertyAccessExpression(value) &&
    ts.isIdentifier(value.name) &&
    (value.expression.kind === ts.SyntaxKind.ThisKeyword || ts.isIdentifier(value.expression))
  ) {
    symbol = valueSymbol(value.name, checker);
    const declaration = symbol?.declarations?.[0];
    if (!declaration || !isStaticReadonlyList(declaration)) return false;
    if (declaration.getSourceFile() !== sourceFile || !isLiteralList(declaration.initializer)) return false;
    declaredName = declaration.name;
  } else {
    return false;
  }

  return !containsMatchingNode(
    sourceFile,
    (node) =>
      ts.isIdentifier(node) &&
      node.text === declaredName.text &&
      node !== declaredName &&
      (valueSymbol(node, checker) === symbol || ts.isExportSpecifier(node.parent)) &&
      !isIterationUse(node),
    false,
  );
}

function iteratesConstantList(loop: Node, checker: CheckerAdapter): boolean {
  if (ts.isForOfStatement(loop)) return isConstantList(loop.expression, checker);
  return (
    ts.isCallExpression(loop) &&
    ts.isPropertyAccessExpression(loop.expression) &&
    readsListByIteration(loop) &&
    isConstantList(loop.expression.expression, checker)
  );
}

function repeatingLoop(node: Node, checker: CheckerAdapter): Node | undefined {
  let loop = enclosingLoop(node);
  while (loop && iteratesConstantList(loop, checker)) loop = enclosingLoop(loop);
  return loop;
}

const TERMINAL_EVENTS = new Set(['close', 'end', 'finish']);

function isFreshReceiver(
  callee: PropertyAccessExpression,
  call: CallExpression,
  hook: Node | undefined,
  handler: ReturnType<typeof enclosingRequestHandler>,
  checker: CheckerAdapter,
): boolean {
  const receiver = callee.expression;
  if (!ts.isIdentifier(receiver)) return false;
  if (callee.name.text === 'addEventListener' && !hook && isFreshMappedElement(receiver, call, checker)) return true;
  const declaration = valueSymbol(receiver, checker)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isVariableStatement(declaration.parent.parent))
    return false;
  if ((declaration.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return false;
  const allocation = unwrapExpression(declaration.initializer);
  if (!allocation || !ts.isCallExpression(allocation)) return false;
  const loop = enclosingLoop(call);
  if (callee.name.text === 'addEventListener') {
    return (
      !hook &&
      loop !== undefined &&
      enclosingLoop(declaration) === loop &&
      isGlobalMethodCall(allocation, 'document', 'createElement', checker)
    );
  }
  const binding = resolveImportedBinding(unwrapExpression(allocation.expression), checker, {
    includeNamespaceImports: false,
  });
  if (binding?.module === 'fs' && binding.exported === 'createReadStream') {
    return (
      !loop && !hook && handler !== undefined && isRequestOwnedReadStream(call, declaration, receiver, handler, checker)
    );
  }
  // Watch mode creates each watcher for the matching configuration's lifetime.
  if (binding?.module === 'rollup' && binding.exported === 'watch') {
    return !hook && !handler && loop !== undefined && enclosingLoop(declaration) === loop;
  }
  // A multipart parser allocated by the request callback handles a single request.
  return (
    binding?.module === 'busboy' &&
    (binding.exported === 'default' || binding.exported === '*') &&
    !loop &&
    !hook &&
    handler !== undefined &&
    ts.findAncestor(call, ts.isFunctionLike) === handler &&
    ts.findAncestor(declaration, ts.isFunctionLike) === handler
  );
}

// Whether `expression` reads a binding declared inside `loop`, such as the loop variable, so a call like
// `open(id)` can return a different emitter each iteration. `getSharedBus()` cannot show that.
function readsIterationBinding(expression: Expression, loop: Node, checker: CheckerAdapter): boolean {
  return containsMatchingNode(expression, (node) => {
    if (!ts.isIdentifier(node)) return false;
    const declaration = valueSymbol(node, checker)?.valueDeclaration;
    return (
      declaration !== undefined &&
      declaration.getSourceFile() === loop.getSourceFile() &&
      declaration.pos >= loop.pos &&
      declaration.end <= loop.end
    );
  });
}

// `close`, `end` and `finish` fire once and retire the emitter, so a listener for one on an emitter this
// iteration obtained for itself goes away with that emitter. Only a constructor or a call fed by the
// iteration shows the emitter is the iteration's own rather than one shared instance.
function isTerminalListenerOnLoopLocal(
  callee: PropertyAccessExpression,
  call: CallExpression,
  loop: Node | undefined,
  hook: Node | undefined,
  checker: CheckerAdapter,
): boolean {
  const receiver = callee.expression;
  const [event] = call.arguments;
  if (!loop || hook || !ts.isIdentifier(receiver) || !event || !ts.isStringLiteralLike(event)) return false;
  if (!TERMINAL_EVENTS.has(event.text)) return false;
  const declaration = valueSymbol(receiver, checker)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  if ((declaration.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return false;
  if (enclosingLoop(declaration) !== loop) return false;
  const allocation = unwrapExpression(declaration.initializer);
  const allocatedCall =
    allocation && ts.isAwaitExpression(allocation) ? unwrapExpression(allocation.expression) : allocation;
  if (!allocatedCall) return false;
  if (ts.isNewExpression(allocatedCall)) return true;
  return (
    ts.isCallExpression(allocatedCall) &&
    allocatedCall.arguments.some((argument) => readsIterationBinding(argument, loop, checker))
  );
}

function isStatic(node: Node): boolean {
  return (
    ts.canHaveModifiers(node) &&
    (ts.getModifiers(node)?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword) ?? false)
  );
}

// The class member whose body supplies `this`; arrow functions keep the outer `this`, other functions rebind it.
function thisClassMember(receiver: Node): { owner: ClassLikeDeclaration; member: Node } | undefined {
  const member = ts.findAncestor(receiver.parent, (node) => ts.isFunctionLike(node) && !ts.isArrowFunction(node));
  if (
    !member ||
    !(
      ts.isMethodDeclaration(member) ||
      ts.isConstructorDeclaration(member) ||
      ts.isGetAccessorDeclaration(member) ||
      ts.isSetAccessorDeclaration(member)
    ) ||
    !ts.isClassLike(member.parent)
  )
    return undefined;
  return { owner: member.parent, member };
}

// `this.addListener(...)` in a class with no base class that implements that method itself calls the
// class's own registry API, not an EventEmitter or DOM target.
function callsOwnRegistryMethod(callee: PropertyAccessExpression): boolean {
  if (callee.expression.kind !== ts.SyntaxKind.ThisKeyword) return false;
  const context = thisClassMember(callee.expression);
  if (!context) return false;
  const { owner, member } = context;
  if (owner.heritageClauses?.some((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)) return false;
  return owner.members.some(
    (declaration) =>
      ts.isMethodDeclaration(declaration) &&
      declaration.body !== undefined &&
      propertyName(declaration) === callee.name.text &&
      isStatic(declaration) === isStatic(member),
  );
}

function isBoundedLoopRegistration(
  call: CallExpression,
  callee: PropertyAccessExpression,
  loop: Node,
  checker: CheckerAdapter,
): boolean {
  return (
    isBulkListenerRegistration(call, loop, checker) ||
    isFixedEmitterLoop(loop, call, checker) ||
    (callee.name.text !== 'addEventListener' && isFreshLoopSocket(callee.expression, call, loop, checker))
  );
}

// A class registers in one method and removes the same event and handler in another (`init` and `reset`).
function isRemovedByOtherClassMember(call: CallExpression, checker: CheckerAdapter): boolean {
  const context = thisClassMember(call);
  if (!context) return false;
  return context.owner.members.some(
    (member) =>
      member !== context.member &&
      ts.isMethodDeclaration(member) &&
      member.body !== undefined &&
      hasListenerCleanup(member.body, call, true, checker),
  );
}

function isRequestScopedEmitter(callee: PropertyAccessExpression): boolean {
  return ts.isIdentifier(callee.expression) && REQUEST_SCOPED_EMITTERS.has(callee.expression.text);
}

// `useEffect(() => { ... }, [])` with no cleanup of any kind: the callback runs once when the component mounts.
// A cleanup that fails to remove this listener is a different bug and stays firm.
function runsOncePerMount(hook: Node): boolean {
  const effect = hook.parent;
  if (containsMatchingNode(hook, (node) => ts.isReturnStatement(node) && node.expression !== undefined)) return false;
  if (!ts.isCallExpression(effect) || effect.arguments.length !== 2 || effect.arguments[0] !== hook) return false;
  const callee = ts.skipOuterExpressions(effect.expression);
  const name = ts.isPropertyAccessExpression(callee) ? callee.name.text : ts.isIdentifier(callee) ? callee.text : '';
  const dependencies = ts.skipOuterExpressions(effect.arguments[1]);
  return REACT_EFFECT_HOOKS.has(name) && ts.isArrayLiteralExpression(dependencies) && !dependencies.elements.length;
}

interface ListenerSite {
  call: CallExpression;
  callee: PropertyAccessExpression;
  hook: Node | undefined;
  loop: Node | undefined;
  handler: ReturnType<typeof enclosingRequestHandler>;
}

function isHandlerOnlyLocalEmitter(site: ListenerSite, checker: CheckerAdapter): boolean {
  const { call, callee, hook, loop, handler } = site;
  if (loop || hook || !handler) return false;
  return isRequestOwnedStreamCall(callee, call, handler, checker) || isRequestLocalEmitter(callee, handler, checker);
}

// Registrations whose target is bounded, freshly created or owned by the request, so it goes away with it.
function isSelfContainedTarget(site: ListenerSite, checker: CheckerAdapter): boolean {
  const { call, callee, hook, loop, handler } = site;
  if (loop && !hook && !handler && isBoundedLoopRegistration(call, callee, loop, checker)) return true;
  if (isFreshReceiver(callee, call, hook, handler, checker)) return true;
  if (isHandlerOnlyLocalEmitter(site, checker)) return true;
  if (callsOwnRegistryMethod(callee)) return true;
  if (isTerminalListenerOnLoopLocal(callee, call, loop, hook, checker)) return true;
  return !!handler && !loop && !hook && isRequestScopedEmitter(callee);
}

function hasHookCleanup(site: ListenerSite, checker: CheckerAdapter): boolean {
  const { call, callee, hook, loop } = site;
  if (!hook) return false;
  if (isNonEscapingLocalTarget(callee, hook, checker)) return true;
  if (hasEffectDestroyedFreshNodeCleanup(hook, callee, loop, checker)) return true;
  const enclosingFn = ts.findAncestor(hook.parent, ts.isFunctionLike);
  return !!enclosingFn && hasUnmountCleanup(enclosingFn, call, hook, checker);
}

function hasRegistrationCleanup(site: ListenerSite, checker: CheckerAdapter): boolean {
  const { call, hook } = site;
  const cleanupScope = hook ?? ts.findAncestor(call, ts.isFunctionLike);
  if (cleanupScope && hasListenerCleanup(cleanupScope, call, Boolean(hook), checker)) return true;
  if (!hook && isRemovedByOtherClassMember(call, checker)) return true;
  if (cleanupScope && removesStoredSubscription(call, cleanupScope, checker)) return true;
  return hasHookCleanup(site, checker);
}

function hookReviewReason(site: ListenerSite, hook: Node, checker: CheckerAdapter): string | undefined {
  const { call, callee, loop } = site;
  if (!loop && callee.name.text === 'on' && usesHookDisposer(call, hook, checker))
    return 'The hook uses the subscription result for cleanup. Verify that it unsubscribes this listener.';
  if (!loop && callee.name.text === 'addEventListener' && removesVueRefListener(call, hook, checker))
    return 'The unmount hook removes the listener through the same ref. Check that it still points at the mounted target.';
  if (runsOncePerMount(hook))
    return 'This effect has an empty dependency array, so it registers once per mount. It only accumulates if the component is remounted; verify that it stays mounted.';
  return undefined;
}

function leakReviewReason(site: ListenerSite, checker: CheckerAdapter): string | undefined {
  const { call, hook, loop } = site;
  if (hook) return hookReviewReason(site, hook, checker);
  if (loop && visitsChildPipes(loop, call, checker))
    return 'This loop visits each output pipe of a newly spawned child once. Verify that the pipes remain distinct.';
  return undefined;
}

function checkNodeEventListenerLeak(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !EVENT_ADD_METHODS.has(callee.name.text)) return;
  if (callee.name.text === 'addEventListener' && hasOnceOrSignalOption(call)) return;
  const site: ListenerSite = {
    call,
    callee,
    hook: enclosingHookCallback(call, context.checker),
    loop: repeatingLoop(call, context.checker),
    handler: enclosingRequestHandler(call),
  };
  if (!site.hook && !site.loop && !site.handler) return;
  if (isSelfContainedTarget(site, context.checker) || hasRegistrationCleanup(site, context.checker)) return;
  context.report(
    call,
    'node-event-listener-leak',
    'Event listener registered inside a repeated or per-request context without matching cleanup leaks listeners over time.',
    leakReviewReason(site, context.checker),
  );
}

export { checkNodeEventListenerLeak, resolveConstAlias };
