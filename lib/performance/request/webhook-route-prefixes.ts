import { ts } from '../../shared/analysis/compiler.js';
import { isFunctionWithBody } from '../analysis/call-syntax.js';
import { controllerAction, mountedNestWebhooks, reportWebhookInsert } from './webhook-frameworks.js';
import { joinPaths, memberCall, nestMountedControllers } from './nest-route-prefixes.js';
import { declaredInPackage, initializerOf, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { constInitializer, effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../../security/bindings.js';
import type {
  CallExpression,
  Expression,
  FunctionDeclaration,
  Identifier,
  Node,
  PropertyAccessExpression,
  SourceFile,
  Statement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

const expressPackages = ['express', '@types/express', '@types/express-serve-static-core'];
const adonisPackages = ['@adonisjs/http-server'];
const routePackages = [
  ...expressPackages,
  ...adonisPackages,
  'fastify',
  'hono',
  '@koa/router',
  'koa-router',
  '@types/koa-router',
  '@types/koa__router',
];
const webhookSegment = /webhook/i;

function referenceDeclaration(node: Expression, checker: CheckerAdapter): Node | undefined {
  const symbol = resolvedSymbol(ts.skipOuterExpressions(node), checker);
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

function chainedPrefix(group: CallExpression, checker: CheckerAdapter): string | undefined {
  let current = group;
  let prefix: string | undefined;
  for (;;) {
    const member = current.parent;
    if (!member || !ts.isPropertyAccessExpression(member) || member.expression !== current) return prefix;
    const outer = memberCall(member.parent);
    if (!outer || outer.callee !== member) return prefix;
    if (member.name.text === 'prefix') {
      if (!declaredInPackage(member, checker, adonisPackages)) return;
      const next = stringValue(outer.call.arguments[0]);
      if (next === undefined) return;
      // Adonis prepends each subsequent prefix to the path already built by the group.
      prefix = joinPaths(next, prefix ?? '');
    }
    current = outer.call;
  }
}

function adonisRouterIdentity(node: Expression, checker: CheckerAdapter): Node | undefined {
  let current = ts.skipOuterExpressions(node);
  for (let hop = 0; hop < 5; hop++) {
    const declaration = referenceDeclaration(current, checker);
    if (!declaration || !ts.isVariableDeclaration(declaration)) return declaration;
    if (!(declaration.parent.flags & ts.NodeFlags.Const) && !declaration.getSourceFile().isDeclarationFile) return;
    if (!declaration.initializer) return declaration;
    const value = ts.skipOuterExpressions(declaration.initializer);
    if (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value)) return declaration;
    current = value;
  }
  const tail = referenceDeclaration(current, checker);
  return tail &&
    ts.isVariableDeclaration(tail) &&
    !(tail.parent.flags & ts.NodeFlags.Const) &&
    !tail.getSourceFile().isDeclarationFile
    ? undefined
    : tail;
}

// Only direct group callbacks on the same Adonis router contribute URL prefixes. An ordinary
// callback can run after group registration, so its body does not inherit the group.
function adonisGroupedPath(call: CallExpression, receiver: Expression, path: string, checker: CheckerAdapter): string {
  const router = adonisRouterIdentity(receiver, checker);
  if (!router) return path;
  for (let node: Node | undefined = call.parent; node; node = node.parent) {
    if (!ts.isFunctionLike(node)) continue;
    const group = memberCall(node.parent);
    if (
      !group ||
      group.call.arguments[0] !== node ||
      group.callee.name.text !== 'group' ||
      !declaredInPackage(group.callee, checker, adonisPackages) ||
      adonisRouterIdentity(group.callee.expression, checker) !== router
    )
      break;
    const prefix = chainedPrefix(group.call, checker);
    if (prefix !== undefined) path = joinPaths(prefix, path);
  }
  return path;
}

function expressRouter(expression: Expression, checker: CheckerAdapter): CallExpression | undefined {
  const initializer = initializerOf(ts.skipOuterExpressions(expression), checker);
  if (!initializer || !ts.isCallExpression(initializer)) return;
  const callee = ts.skipOuterExpressions(initializer.expression);
  const direct = importedFrom(callee, checker);
  if (direct?.module === 'express' && direct.exported === 'Router') return initializer;
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'Router') return;
  const receiver = importedFrom(callee.expression, checker);
  if (receiver?.module === 'express' && (receiver.exported === 'default' || receiver.exported === '*'))
    return initializer;
}

function* literalItems(expressions: readonly Expression[]): IterableIterator<Expression> {
  const pending = expressions.toReversed();
  for (let element = pending.pop(); element; element = pending.pop()) {
    const value = ts.skipOuterExpressions(element);
    if (ts.isArrayLiteralExpression(value)) {
      for (const item of value.elements.toReversed()) pending.push(item);
    } else if (!ts.isSpreadElement(value)) {
      yield value;
    }
  }
}

function statementInitializers(statement: Node): readonly Expression[] {
  if (ts.isExpressionStatement(statement)) return [statement.expression];
  if (!ts.isVariableStatement(statement)) return [];
  return statement.declarationList.declarations.flatMap(({ initializer }) => (initializer ? [initializer] : []));
}

interface MountedRoute {
  call: CallExpression;
  path: string;
  callbackArgs: readonly Expression[];
}

const expressRoutesBySource = new WeakMap<SourceFile, WeakMap<CheckerAdapter, Map<CallExpression, MountedRoute[]>>>();

function expressRoutes(source: SourceFile, checker: CheckerAdapter): Map<CallExpression, MountedRoute[]> {
  let byChecker = expressRoutesBySource.get(source);
  if (!byChecker) expressRoutesBySource.set(source, (byChecker = new WeakMap()));
  const cached = byChecker.get(checker);
  if (cached) return cached;
  const routes = new Map<CallExpression, MountedRoute[]>();
  for (const initializer of source.statements.flatMap(statementInitializers)) {
    const registration = memberCall(ts.skipOuterExpressions(initializer));
    if (!registration || registration.callee.name.text !== 'post') continue;
    if (!declaredInPackage(registration.callee, checker, expressPackages)) continue;
    let router = expressRouter(registration.callee.expression, checker);
    let pathArgument = registration.call.arguments[0];
    let callbackArgs: readonly Expression[] = registration.call.arguments.slice(1);
    if (!router) {
      const routeCall = memberCall(ts.skipOuterExpressions(registration.callee.expression));
      if (
        !routeCall ||
        routeCall.callee.name.text !== 'route' ||
        !declaredInPackage(routeCall.callee, checker, expressPackages)
      )
        continue;
      router = expressRouter(routeCall.callee.expression, checker);
      pathArgument = routeCall.call.arguments[0];
      callbackArgs = registration.call.arguments;
    }
    if (!router || !pathArgument) continue;
    const mounted = routes.get(router) ?? [];
    for (const pathArgumentPart of literalItems([pathArgument])) {
      const path = stringValue(pathArgumentPart);
      if (path !== undefined) mounted.push({ call: registration.call, path, callbackArgs });
    }
    routes.set(router, mounted);
  }
  byChecker.set(checker, routes);
  return routes;
}

function mountedRouterRoutes(
  router: CallExpression,
  prefixes: readonly string[],
  checker: CheckerAdapter,
): MountedRoute[] {
  const routerRoutes = expressRoutes(router.getSourceFile(), checker).get(router) ?? [];
  // A route whose own path already names a webhook is reported as a direct registration. Every other
  // path of the same call still gains the mounted prefix, so keep it here.
  const nonDirect = routerRoutes.filter((route) => !webhookSegment.test(route.path));
  return prefixes.flatMap((prefix) =>
    nonDirect.map((route) => ({
      call: route.call,
      callbackArgs: route.callbackArgs,
      path: joinPaths(prefix, route.path),
    })),
  );
}

// Report at the mount. This keeps a cross-file finding with the source that supplies the prefix
// and depends on the imported router, so removing the prefix invalidates the right scan entry.
function expressMountedRoutes(call: CallExpression, checker: CheckerAdapter): MountedRoute[] {
  const mount = memberCall(call);
  if (!mount || mount.callee.name.text !== 'use' || call.arguments.length < 2) return [];
  if (!declaredInPackage(mount.callee, checker, expressPackages)) return [];
  const prefixes: string[] = [];
  for (const prefixPart of literalItems([call.arguments[0]])) {
    const prefix = stringValue(prefixPart);
    if (prefix !== undefined && webhookSegment.test(prefix)) prefixes.push(prefix);
  }
  if (prefixes.length === 0) return [];
  const routes: MountedRoute[] = [];
  for (const argument of literalItems(call.arguments.slice(1))) {
    const router = expressRouter(argument, checker);
    if (router) {
      for (const route of mountedRouterRoutes(router, prefixes, checker)) routes.push(route);
    }
  }
  return routes;
}

interface WebhookRegistration {
  handler: FunctionWithBody;
  route: string;
}

// The chained `router.route('/webhooks')` call a `.post(...)` registration continues, when the
// registration is a chained route rather than a direct `.post(path, ...)` call.
function chainedRoutePath(call: CallExpression, checker: CheckerAdapter): Expression | undefined {
  const registration = memberCall(call);
  if (!registration) return;
  const routeCall = memberCall(ts.skipOuterExpressions(registration.callee.expression));
  if (!routeCall || routeCall.callee.name.text !== 'route') return;
  if (!declaredInPackage(routeCall.callee, checker, expressPackages)) return;
  return routeCall.call.arguments[0];
}

function webhookHandler(checker: CheckerAdapter, callbackArgs: readonly Expression[]): FunctionWithBody | undefined {
  if (callbackArgs.length === 0) return;
  const lastArg = ts.skipOuterExpressions(callbackArgs[callbackArgs.length - 1]);
  const action = controllerAction(lastArg, checker);
  if (action) return action;
  const items = [...literalItems(callbackArgs)];
  const last = items[items.length - 1];
  return isFunctionWithBody(last) ? last : undefined;
}

interface DirectWebhook extends WebhookRegistration {
  callbackArgs: readonly Expression[];
}

function directWebhook(call: CallExpression, checker: CheckerAdapter): DirectWebhook | undefined {
  const registration = memberCall(call);
  if (!registration || !declaredInPackage(registration.callee, checker, routePackages)) return;
  // A chained `router.route('/path').post(...)` call reads its path from the `.route(...)` call: the
  // `.post(...)` argument is the handler, not a path.
  const chained = chainedRoutePath(call, checker);
  const pathArg = chained ?? call.arguments[0];
  if (!pathArg) return;
  const callbackArgs = chained === undefined ? call.arguments.slice(1) : call.arguments;
  for (const pathPart of literalItems([pathArg])) {
    const path = stringValue(pathPart);
    if (path === undefined) continue;
    const route = adonisGroupedPath(call, registration.callee.expression, path, checker);
    if (!webhookSegment.test(route)) continue;
    const handler = webhookHandler(checker, callbackArgs);
    if (handler) return { handler, route, callbackArgs };
  }
}

function identifierBindingSymbol(node: Identifier, checker: CheckerAdapter) {
  const parent = node.parent;
  if (ts.isShorthandPropertyAssignment(parent) && parent.name === node) {
    return checker.getShorthandAssignmentValueSymbol(parent);
  }
  return checker.getSymbolAtLocation(node);
}

// Avoid following a declaration across a possible mutation or escape before registration.
function unchangedBindingBefore(
  identifier: Identifier,
  declaration: Statement,
  selection: Node,
  checker: CheckerAdapter,
): boolean {
  const source = selection.getSourceFile();
  if (declaration.parent !== source) return false;
  const symbol = checker.getSymbolAtLocation(identifier);
  if (!symbol) return false;
  const registration = ts.findAncestor(
    selection,
    (node): node is Statement => node.parent === source && ts.isStatement(node),
  );
  if (!registration) return false;
  const start = source.statements.indexOf(declaration);
  const finish = source.statements.indexOf(registration);
  if (start < 0 || finish < 0) return false;
  const precedingStart = ts.isFunctionDeclaration(declaration) ? 0 : start + 1;
  if (finish < precedingStart) return false;
  const position = selection.getStart(source);
  const references = (node: Node, checkPosition: boolean): true | undefined => {
    if (ts.isExportDeclaration(node)) return undefined;
    if (
      ts.isIdentifier(node) &&
      node.text === identifier.text &&
      (!checkPosition || node.getStart(source) < position) &&
      identifierBindingSymbol(node, checker) === symbol
    )
      return true;
    return ts.forEachChild(node, (child) => references(child, checkPosition));
  };
  if (
    source.statements
      .slice(precedingStart, finish + 1)
      .some((statement) => statement !== declaration && references(statement, true))
  )
    return false;
  return !source.statements.some(
    (statement) => statement !== declaration && ts.isFunctionDeclaration(statement) && references(statement, false),
  );
}

function unchangedExpressCallback(
  access: PropertyAccessExpression,
  checker: CheckerAdapter,
): FunctionWithBody | undefined {
  const receiver = ts.skipOuterExpressions(access.expression);
  if (!ts.isIdentifier(receiver)) return;
  const object = constInitializer(receiver, checker);
  if (!object || !ts.isObjectLiteralExpression(object)) return;
  const binding = checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!binding || !ts.isVariableDeclaration(binding)) return;
  if (!ts.isVariableDeclarationList(binding.parent) || binding.parent.declarations.length !== 1) return;
  const statement = binding.parent.parent;
  if (!ts.isVariableStatement(statement) || !unchangedBindingBefore(receiver, statement, access, checker)) return;
  const property = effectiveProperty(object, access.name.text, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  if (ts.isGetAccessorDeclaration(property) || ts.isSetAccessorDeclaration(property)) return;
  const handler = ts.isPropertyAssignment(property) ? ts.skipOuterExpressions(property.initializer) : property;
  return isFunctionWithBody(handler) ? handler : undefined;
}

function isUnchangedCrossFileFunction(
  value: Identifier,
  handler: FunctionDeclaration,
  checker: CheckerAdapter,
): boolean {
  const source = handler.getSourceFile();
  if (handler.parent !== source) return false;
  if (!handler.name) return true;
  const symbol = resolvedSymbol(value, checker);
  if (!symbol) return false;
  const name = handler.name.text;
  const references = (node: Node): true | undefined => {
    if (ts.isExportDeclaration(node)) return undefined;
    if (ts.isIdentifier(node) && node.text === name && identifierBindingSymbol(node, checker) === symbol) return true;
    return ts.forEachChild(node, references);
  };
  return !source.statements.some((statement) => statement !== handler && references(statement));
}

function effectiveArity(handler: FunctionWithBody): number {
  let arity = 0;
  for (const parameter of handler.parameters) {
    if (parameter.dotDotDotToken || parameter.initializer) break;
    if (ts.isIdentifier(parameter.name) && parameter.name.text === 'this') continue;
    arity++;
  }
  return arity;
}

function expressCallbacksForArguments(
  argumentsList: readonly Expression[],
  checker: CheckerAdapter,
): FunctionWithBody[] {
  const callbacks: FunctionWithBody[] = [];
  const push = (handler: FunctionWithBody | undefined): void => {
    if (handler && effectiveArity(handler) <= 3) callbacks.push(handler);
  };
  for (const value of literalItems(argumentsList)) {
    if (isFunctionWithBody(value)) {
      push(value);
      continue;
    }
    if (ts.isPropertyAccessExpression(value)) {
      push(unchangedExpressCallback(value, checker));
      continue;
    }
    if (!ts.isIdentifier(value)) continue;
    const handler = referenceDeclaration(value, checker);
    if (isFunctionWithBody(handler)) {
      if (
        ts.isFunctionDeclaration(handler) &&
        (handler.getSourceFile() === value.getSourceFile()
          ? !unchangedBindingBefore(value, handler, value, checker)
          : !isUnchangedCrossFileFunction(value, handler, checker))
      )
        continue;
      push(handler);
      continue;
    }
    const initializer = initializerOf(value, checker);
    if (isFunctionWithBody(initializer)) push(initializer);
  }
  return callbacks;
}

// A callback reaches the chain only when earlier middleware calls `next()`. An Express middleware
// that cannot receive `next` (at most two parameters, no rest or default parameter) cannot pass the
// request on, so the callbacks after it never run.
function cannotContinueRoute(handler: FunctionWithBody): boolean {
  if (handler.parameters.some((parameter) => parameter.dotDotDotToken || parameter.initializer)) return false;
  return effectiveArity(handler) <= 2;
}

// Only the callbacks Express can reach run: a callback that cannot receive `next` ends the chain, so
// the callbacks packed after it (directly or in an array) never run. A recognized guard also stops
// the search, because an insert after it is already guarded.
function expressCallbacks(
  callbackArgs: readonly Expression[],
  checker: CheckerAdapter,
  hasIdempotencyGuard?: (handler: FunctionWithBody) => boolean,
): FunctionWithBody[] {
  const callbacks = expressCallbacksForArguments(callbackArgs, checker);
  const ended = callbacks.findIndex(cannotContinueRoute);
  const reachable = ended >= 0 ? callbacks.slice(0, ended + 1) : callbacks;
  if (!hasIdempotencyGuard) return reachable;
  const guardIndex = reachable.findIndex(hasIdempotencyGuard);
  return guardIndex >= 0 ? reachable.slice(0, guardIndex + 1) : reachable;
}

function mountedWebhooks(
  call: CallExpression,
  method: string,
  checker: CheckerAdapter,
  hasIdempotencyGuard?: (handler: FunctionWithBody) => boolean,
): WebhookRegistration[] {
  if (method === 'use') {
    return expressMountedRoutes(call, checker).flatMap(({ callbackArgs, path }) =>
      expressCallbacks(callbackArgs, checker, hasIdempotencyGuard).map((handler) => ({ handler, route: path })),
    );
  }
  if (method === 'register') {
    return nestMountedControllers(call, checker).flatMap(({ controller, prefix }) =>
      mountedNestWebhooks(controller, prefix, checker),
    );
  }
  return [];
}

function checkPostWebhook(
  call: CallExpression,
  context: PerformanceRuleContext,
  findUnguardedInsert: (handler: FunctionWithBody) => CallExpression | undefined,
  hasIdempotencyGuard?: (handler: FunctionWithBody) => boolean,
): void {
  const registration = directWebhook(call, context.checker);
  if (!registration) return;
  const callbacks = expressCallbacksForArguments(registration.callbackArgs, context.checker);
  // Inserts before a recognized guard are unguarded. Without a guard only callbacks on the delivery
  // path can insert: a recognized guard or an Express middleware chain callback that cannot receive
  // `next` stops the chain. A controller tuple such as Adonis' `[Controller, 'action']` is a single
  // handler argument, not a middleware chain, and a callback array is flattened first so its members
  // count as the chain.
  const middlewareChain = callbacks.length > 1;
  const inspected: FunctionWithBody[] = [];
  let guarded = false;
  let chainEnded = false;
  for (const callback of callbacks) {
    inspected.push(callback);
    if (hasIdempotencyGuard?.(callback)) {
      guarded = true;
      break;
    }
    if (middlewareChain && cannotContinueRoute(callback)) {
      chainEnded = true;
      break;
    }
  }
  for (const callback of inspected) {
    const insert = findUnguardedInsert(callback);
    if (!insert) continue;
    const location = insert.getSourceFile() === call.getSourceFile() ? insert : call;
    reportWebhookInsert(location, registration.route, context);
    return;
  }
  if (guarded || chainEnded) return;
  const insert = findUnguardedInsert(registration.handler);
  if (!insert) return;
  // A controller action in another file is reported at the route that names it.
  const location = insert.getSourceFile() === call.getSourceFile() ? insert : call;
  reportWebhookInsert(location, registration.route, context);
}

function checkWebhookIdempotency(
  call: CallExpression,
  context: PerformanceRuleContext,
  findUnguardedInsert: (handler: FunctionWithBody) => CallExpression | undefined,
  hasIdempotencyGuard?: (handler: FunctionWithBody) => boolean,
): void {
  const method = memberCall(call)?.callee.name.text;
  if (!method) return;
  if (method === 'post') {
    checkPostWebhook(call, context, findUnguardedInsert, hasIdempotencyGuard);
    return;
  }
  if (method !== 'use' && method !== 'register') return;
  const reportedRoutes = new Set<string>();
  for (const webhook of mountedWebhooks(call, method, context.checker, hasIdempotencyGuard)) {
    if (reportedRoutes.has(webhook.route) || !findUnguardedInsert(webhook.handler)) continue;
    reportedRoutes.add(webhook.route);
    reportWebhookInsert(call, webhook.route, context);
  }
}

export { checkWebhookIdempotency };
