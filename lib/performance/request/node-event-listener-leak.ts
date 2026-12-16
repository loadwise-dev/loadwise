import { ts } from '../../shared/analysis/compiler.js';
import { isBulkListenerRegistration } from './bulk-listener-registration.js';
import { hasEffectDestroyedFreshNodeCleanup, isStoredReceiverAlias } from './effect-node-cleanup.js';
import { isFixedEmitterLoop, visitsChildPipes } from './fixed-emitter-loop.js';
import { isFreshLoopSocket } from './fresh-loop-socket.js';
import { isFreshMappedElement } from './fresh-mapped-elements.js';
import { enclosingRequestHandler } from './request-handlers.js';
import { isRequestLocalEmitter } from './request-local-emitters.js';
import { frameworkMountHook, isFrameworkUnmountHook, svelteEffectRune } from '../frontend/lifecycle-frameworks.js';
import {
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
  identifiersByName,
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
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const EVENT_ADD_METHODS = new Set(['on', 'addListener', 'addEventListener']);
const EVENT_REMOVE_METHODS = new Set(['off', 'removeListener', 'removeEventListener', 'removeAllListeners']);
const LIFECYCLE_HOOKS = new Set(['useEffect', 'useLayoutEffect', 'onMounted', 'onBeforeMount']);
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

// React and Vue hooks by name; Svelte and Solid mount hooks through their import, and Svelte's `$effect` rune.
function enclosingHookCallback(node: Node, checker: CheckerAdapter): Node | undefined {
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
  return cleanupHandler.getText() === registrationHandler.getText();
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
    if (declaration.getSourceFile() !== sourceFile || !isLiteralList(declaration.initializer)) return false;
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

const READ_STREAM_LOCAL_METHODS = new Set(['on', 'addListener', 'once', 'destroy', 'pipe']);
const TEARDOWN_EVENTS = new Set(['close', 'aborted']);
const TEARDOWN_SUBSCRIBE_METHODS = new Set(['on', 'once', 'addListener']);

function directMemberCall(node: Node | undefined): CallExpression | undefined {
  return node && ts.isExpressionStatement(node) && ts.isCallExpression(node.expression) ? node.expression : undefined;
}

function destroyCallbackTarget(callback: Node): Identifier | undefined {
  if (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) return;
  const body = callback.body;
  const destroy = ts.isBlock(body)
    ? body.statements.length === 1 && directMemberCall(body.statements[0])
    : ts.isCallExpression(body) && body;
  if (
    !destroy ||
    destroy.questionDotToken ||
    destroy.arguments.length ||
    !ts.isPropertyAccessExpression(destroy.expression)
  )
    return;
  const target = destroy.expression;
  if (!target.questionDotToken && target.name.text === 'destroy' && ts.isIdentifier(target.expression))
    return target.expression;
}

function isDisconnectHelperBody(callee: Identifier, checker: CheckerAdapter): boolean {
  let symbol = valueSymbol(callee, checker);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  const fn =
    declaration && ts.isFunctionLike(declaration)
      ? declaration
      : declaration && ts.isVariableDeclaration(declaration) && declaration.initializer
        ? unwrapExpression(declaration.initializer)
        : undefined;
  if (!fn || !ts.isFunctionLike(fn) || !('body' in fn) || !fn.body || fn.parameters.length < 2) return false;
  const body = fn.body;
  const targetParam = fn.parameters[0].name;
  const destroyParam = fn.parameters[1].name;
  if (!ts.isIdentifier(targetParam) || !ts.isIdentifier(destroyParam)) return false;
  const targetSymbol = valueSymbol(targetParam, checker);
  const destroySymbol = valueSymbol(destroyParam, checker);
  if (!targetSymbol || !destroySymbol) return false;
  return containsMatchingNode(
    body,
    (node) => {
      if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return false;
      const access = node.expression;
      if (!TEARDOWN_SUBSCRIBE_METHODS.has(access.name.text) || !ts.isIdentifier(access.expression)) return false;
      if (valueSymbol(access.expression, checker) !== targetSymbol) return false;
      const [event, cb] = node.arguments;
      if (!event || !ts.isStringLiteralLike(event) || !TEARDOWN_EVENTS.has(event.text) || !cb) return false;
      return containsMatchingNode(
        cb,
        (inner) =>
          ts.isCallExpression(inner) &&
          ts.isIdentifier(inner.expression) &&
          valueSymbol(inner.expression, checker) === destroySymbol,
        false,
      );
    },
    false,
  );
}

function requestTeardownDestination(
  statement: Node,
  handler: NonNullable<ReturnType<typeof enclosingRequestHandler>>,
  checker: CheckerAdapter,
): Identifier | undefined {
  const condition = ts.isIfStatement(statement) ? unwrapExpression(statement.expression) : undefined;
  const cleanup = directMemberCall(statement) ?? (condition && ts.isCallExpression(condition) ? condition : undefined);
  if (!cleanup || cleanup.questionDotToken) return;
  const callee = cleanup.expression;
  if (ts.isPropertyAccessExpression(callee) && !callee.questionDotToken && callee.name.text === 'once') {
    const [event, callback] = cleanup.arguments;
    if (!event || !ts.isStringLiteralLike(event) || !callback || !ts.isIdentifier(callee.expression)) return;
    const owner = valueSymbol(callee.expression, checker)?.valueDeclaration;
    if (!owner || (owner !== handler.parameters[0] && owner !== handler.parameters[1])) return;
    if (event.text !== 'close' && (event.text !== 'aborted' || owner !== handler.parameters[0])) return;
    return destroyCallbackTarget(callback);
  }
  if (ts.isIdentifier(callee) && cleanup.arguments.length >= 2) {
    const [ownerArg, callback] = cleanup.arguments;
    if (!ownerArg || !ts.isIdentifier(ownerArg) || !callback) return;
    const owner = valueSymbol(ownerArg, checker)?.valueDeclaration;
    if (!owner || (owner !== handler.parameters[0] && owner !== handler.parameters[1])) return;
    if (!isDisconnectHelperBody(callee, checker)) return;
    return destroyCallbackTarget(callback);
  }
}

function enclosingChainedStatement(call: CallExpression): Node {
  let current: Node = call;
  while (
    ts.isPropertyAccessExpression(current.parent) &&
    current.parent.expression === current &&
    ts.isCallExpression(current.parent.parent) &&
    current.parent.parent.expression === current.parent
  ) {
    current = current.parent.parent;
  }
  return current.parent;
}

function isRequestOwnedReadStream(
  call: CallExpression,
  declaration: VariableDeclaration,
  receiver: Identifier,
  handler: NonNullable<ReturnType<typeof enclosingRequestHandler>>,
  checker: CheckerAdapter,
): boolean {
  const body = handler.body;
  const statement = declaration.parent.parent;
  const registrationStatement = enclosingChainedStatement(call);
  if (
    !ts.isBlock(body) ||
    !ts.isVariableStatement(statement) ||
    statement.parent !== body ||
    !ts.isExpressionStatement(registrationStatement) ||
    registrationStatement.parent !== body
  )
    return false;
  const start = body.statements.indexOf(statement);
  const registration = body.statements.indexOf(registrationStatement);
  if (start < 0 || registration <= start) return false;
  const symbol = valueSymbol(receiver, checker);
  const hasTeardown = body.statements.slice(start + 1, registration).some((candidate) => {
    const target = requestTeardownDestination(candidate, handler, checker);
    return target !== undefined && valueSymbol(target, checker) === symbol;
  });
  if (!hasTeardown) return false;
  return (identifiersByName(body).get(receiver.text) ?? []).every((reference) => {
    if (reference === declaration.name || valueSymbol(reference, checker) !== symbol) return true;
    const member = reference.parent;
    if (
      !ts.isPropertyAccessExpression(member) ||
      member.expression !== reference ||
      !READ_STREAM_LOCAL_METHODS.has(member.name.text)
    )
      return false;
    const use = member.parent;
    if (!ts.isCallExpression(use) || use.expression !== member) return false;
    const terminal = enclosingChainedStatement(use);
    return ts.isExpressionStatement(terminal) || (ts.isArrowFunction(use.parent) && use.parent.body === use);
  });
}

function isRequestOwnedStreamCall(
  callee: PropertyAccessExpression,
  call: CallExpression,
  handler: NonNullable<ReturnType<typeof enclosingRequestHandler>>,
  checker: CheckerAdapter,
): boolean {
  const receiver = callee.expression;
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = valueSymbol(receiver, checker)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isVariableStatement(declaration.parent.parent))
    return false;
  if ((declaration.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return false;
  const init = declaration.initializer ? unwrapExpression(declaration.initializer) : undefined;
  const callInit = init && ts.isAwaitExpression(init) ? unwrapExpression(init.expression) : init;
  if (!callInit || !ts.isCallExpression(callInit)) return false;
  return isRequestOwnedReadStream(call, declaration, receiver, handler, checker);
}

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

function isRequestScopedEmitter(callee: PropertyAccessExpression): boolean {
  return ts.isIdentifier(callee.expression) && REQUEST_SCOPED_EMITTERS.has(callee.expression.text);
}

function checkNodeEventListenerLeak(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !EVENT_ADD_METHODS.has(callee.name.text)) return;
  if (callee.name.text === 'addEventListener' && hasOnceOrSignalOption(call)) return;
  const hook = enclosingHookCallback(call, context.checker);
  const loop = repeatingLoop(call, context.checker);
  const handler = enclosingRequestHandler(call);
  if (!hook && !loop && !handler) return;
  if (loop && !hook && !handler && isBoundedLoopRegistration(call, callee, loop, context.checker)) return;
  if (isFreshReceiver(callee, call, hook, handler, context.checker)) return;
  if (!loop && !hook && handler && isRequestOwnedStreamCall(callee, call, handler, context.checker)) return;
  if (!loop && !hook && handler && isRequestLocalEmitter(callee, handler, context.checker)) return;
  if (callsOwnRegistryMethod(callee)) return;
  if (handler && !loop && !hook && isRequestScopedEmitter(callee)) return;
  const cleanupScope = hook ?? ts.findAncestor(call, ts.isFunctionLike);
  if (cleanupScope && hasListenerCleanup(cleanupScope, call, Boolean(hook), context.checker)) return;
  if (cleanupScope && removesStoredSubscription(call, cleanupScope, context.checker)) return;
  if (hook && isNonEscapingLocalTarget(callee, hook, context.checker)) return;
  if (hook && hasEffectDestroyedFreshNodeCleanup(hook, callee, loop, context.checker)) return;
  if (hook) {
    const enclosingFn = ts.findAncestor(hook.parent, ts.isFunctionLike);
    if (enclosingFn && hasUnmountCleanup(enclosingFn, call, hook, context.checker)) return;
  }
  let reason: string | undefined;
  if (hook && !loop && callee.name.text === 'on' && usesHookDisposer(call, hook, context.checker))
    reason = 'The hook uses the subscription result for cleanup. Verify that it unsubscribes this listener.';
  if (hook && !loop && callee.name.text === 'addEventListener' && removesVueRefListener(call, hook, context.checker))
    reason =
      'The unmount hook removes the listener through the same ref. Check that it still points at the mounted target.';
  if (!hook && loop && visitsChildPipes(loop, call, context.checker))
    reason = 'This loop visits each output pipe of a newly spawned child once. Verify that the pipes remain distinct.';
  context.report(
    call,
    'node-event-listener-leak',
    'Event listener registered inside a repeated or per-request context without matching cleanup leaks listeners over time.',
    reason,
  );
}

export { checkNodeEventListenerLeak, resolveConstAlias };
