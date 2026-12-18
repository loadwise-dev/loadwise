import { consumesCookieCredential, guardsOnCookieIdentity } from './cookie-credentials.js';
import {
  coversMethod,
  csrfVerdict,
  endsChain,
  importedRouter,
  laxCookie,
  laxReason,
  laxSessionMiddleware,
  middlewareKinds,
  middlewareVerdict,
  ownValue,
  reachableMiddleware,
  strictCookie,
} from './cookie-csrf-middleware.js';
import type { CsrfCoverage, MiddlewareKind } from './cookie-csrf-middleware.js';
import { mountedFactories, returnedRouter } from './express-router-factories.js';
import { importedFrom } from './bindings.js';
import { isTestSource } from './file-context.js';
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from '../reliability/walk.js';
import { unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { constantDeclaration } from './request-forgery/shared.js';
import { statelessPassport } from './cookie-csrf-passport.js';
import { isProjectSource } from './taint/summaries.js';
import type {
  CallExpression,
  Expression,
  FunctionDeclaration,
  Identifier,
  Node,
  ParameterDeclaration,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { ProgramAdapter, SecurityRuleContext } from '../shared/types.js';

const routes = new Set(['post', 'put', 'patch', 'delete']);

function expressAppParameter(identifier: Identifier, context: SecurityRuleContext): ParameterDeclaration | undefined {
  const declaration = context.checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration) || !declaration.type) return;
  if (!ts.isTypeReferenceNode(declaration.type) || !ts.isIdentifier(declaration.type.typeName)) return;
  const typeName = declaration.type.typeName;
  if (typeName.text === 'ReturnType' && declaration.type.typeArguments?.length === 1) {
    const inner = declaration.type.typeArguments[0];
    if (ts.isTypeQueryNode(inner) && ts.isIdentifier(inner.exprName)) {
      const binding = importedFrom(inner.exprName, context.checker);
      if (binding?.module === 'express' && ['*', 'default'].includes(binding.exported ?? '')) return declaration;
    }
  }
  const binding = importedFrom(typeName, context.checker);
  if (binding?.module === 'express' && ['Express', 'Router'].includes(binding.exported ?? '')) return declaration;
}

function routerBinding(
  call: CallExpression,
  context: SecurityRuleContext,
): VariableDeclaration | ParameterDeclaration | undefined {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !ts.isIdentifier(callee.expression)) return;
  const declaration = constantDeclaration(callee.expression, context.checker);
  if (!declaration) return expressAppParameter(callee.expression, context);
  const factory = declaration.initializer && unwrapExpression(declaration.initializer);
  if (!factory || !ts.isCallExpression(factory)) return;
  const binding = context.libraryCall(factory);
  if (!binding?.module || !['express', 'fastify'].includes(binding.module)) return;
  if (!['*', 'default', 'Router', 'fastify'].includes(binding.method ?? binding.exported ?? '')) return;
  return declaration;
}

interface Mount {
  prefix: string;
  /** `custom` is project-local middleware that may verify requests, such as an Origin check. */
  kind: MiddlewareKind | 'csrf-plugin' | 'terminal' | 'custom';
  /** A route handler answers only its own path, not the paths below it. */
  exact?: boolean;
  csrf?: CsrfCoverage;
  unknownScope?: boolean;
  /** The session cookie visibly sets SameSite=Lax. */
  lax?: boolean;
}

interface ApplicationMiddleware {
  middleware: Mount[];
  unorderedProtection: boolean;
}

interface ParentMount {
  prefix: string;
  application: ApplicationMiddleware;
  preceding: number;
}

const parentMounts = new WeakMap<ProgramAdapter, Map<VariableDeclaration, ParentMount[]>>();
const plainPath = /^\/[\w./~-]*$/;

type MountApplications = Map<VariableDeclaration, ApplicationMiddleware>;

function expressApplicationOf(call: CallExpression, context: SecurityRuleContext) {
  if (!ts.isPropertyAccessExpression(call.expression)) return;
  const method = call.expression.name.text;
  if (method !== 'use' && !routes.has(method)) return;
  const foundApp = routerBinding(call, context);
  const app = foundApp && ts.isVariableDeclaration(foundApp) ? foundApp : undefined;
  const factory = app?.initializer && unwrapExpression(app.initializer);
  if (!app || !factory || !ts.isCallExpression(factory)) return;
  const binding = context.libraryCall(factory);
  if (binding?.module !== 'express' || binding.method || !['*', 'default'].includes(binding.exported ?? '')) return;
  return { app, method };
}

function isOrderedMount(call: CallExpression, app: VariableDeclaration): boolean {
  return ts.isExpressionStatement(call.parent) && app.parent.parent.parent === call.parent.parent;
}

function recordRouteMount(
  call: CallExpression,
  method: string,
  application: ApplicationMiddleware,
  isOrdered: boolean,
  context: SecurityRuleContext,
): void {
  // A route-level check can run before a mounted router's matching handler, so its order is unknown.
  application.unorderedProtection ||= call.arguments
    .slice(1)
    .some((argument) => middlewareKinds(argument, context, method).some((kind) => kind !== 'cookie'));
  if (!call.arguments.slice(1).some(endsChain)) return;
  // A terminal handler answers its path before any router mounted after it. Its method is not compared, so a
  // different method keeps the contextual note instead of a default-level finding.
  const [routePath] = call.arguments;
  if (isOrdered && routePath && ts.isStringLiteralLike(routePath)) {
    application.middleware.push({ prefix: routePath.text, kind: 'terminal', exact: true });
  } else {
    application.unorderedProtection = true;
  }
}

function recordParentMount(
  call: CallExpression,
  application: ApplicationMiddleware,
  index: Map<VariableDeclaration, ParentMount[]>,
  context: SecurityRuleContext,
): void {
  const [prefix, argument] = call.arguments;
  if (call.arguments.length !== 2 || !ts.isStringLiteralLike(prefix) || !plainPath.test(prefix.text)) return;
  const router = importedRouter(argument, context);
  if (!router || !application.middleware.length) return;
  const parents = index.get(router) ?? [];
  parents.push({ prefix: prefix.text, application, preceding: application.middleware.length });
  index.set(router, parents);
}

function recordUseMount(
  call: CallExpression,
  app: VariableDeclaration,
  application: ApplicationMiddleware,
  index: Map<VariableDeclaration, ParentMount[]>,
  context: SecurityRuleContext,
): void {
  const additions = mountedMiddleware(call, 'use', app, context);
  if (!isOrderedMount(call, app)) {
    application.unorderedProtection ||= additions.some((mount) => mount.kind !== 'cookie');
    return;
  }
  const [prefix] = call.arguments;
  recordParentMount(call, application, index, context);
  const scoped = Boolean(prefix && ts.isStringLiteralLike(prefix));
  const oneHandler = call.arguments.length === (scoped ? 2 : 1);
  application.middleware.push(...additions.filter((mount) => mount.kind !== 'cookie' || oneHandler));
  if (!call.arguments.slice(scoped ? 1 : 0).some(endsChain)) return;
  const mountPrefix = scoped && ts.isStringLiteralLike(prefix) ? prefix.text.replace(/\/$/, '') || '/' : '/';
  application.middleware.push({ prefix: mountPrefix, kind: 'terminal' });
}

function registerMount(
  call: CallExpression,
  apps: MountApplications,
  index: Map<VariableDeclaration, ParentMount[]>,
  context: SecurityRuleContext,
): void {
  const found = expressApplicationOf(call, context);
  if (!found) return;
  const { app, method } = found;
  const application = apps.get(app) ?? { middleware: [], unorderedProtection: false };
  apps.set(app, application);
  if (method !== 'use') recordRouteMount(call, method, application, isOrderedMount(call, app), context);
  else recordUseMount(call, app, application, index, context);
}

function mountsCookieMiddleware(source: SourceFile): boolean {
  return (
    isProjectSource(source) &&
    /['"](?:cookie-parser|express-session|cookie-session)['"]/.test(source.text) &&
    !isTestSource(source.fileName)
  );
}

function indexSourceMounts(
  source: SourceFile,
  index: Map<VariableDeclaration, ParentMount[]>,
  context: SecurityRuleContext,
): void {
  const apps: MountApplications = new Map();
  function visit(node: Node): void {
    if (ts.isCallExpression(node)) registerMount(node, apps, index, context);
    ts.forEachChild(node, visit);
  }
  visit(source);
}

// Index direct default imports mounted on an Express application. Registrations in other blocks
// cannot establish an unconditional order. Each mount shares its block's list up to that statement.
function parentMountIndex(context: SecurityRuleContext) {
  const cached = parentMounts.get(context.program);
  if (cached) return cached;
  const index = new Map<VariableDeclaration, ParentMount[]>();
  for (const source of context.program.getSourceFiles?.() ?? context.program.getToolingSourceFiles?.() ?? []) {
    if (mountsCookieMiddleware(source)) indexSourceMounts(source, index, context);
  }
  parentMounts.set(context.program, index);
  return index;
}

function matchesPrefix(path: string, prefix: string): boolean {
  return prefix === '/' || path === prefix || path.startsWith(prefix + '/');
}

const factoryRouterScopes = new WeakMap<ProgramAdapter, Set<VariableDeclaration>>();

function usesInjectedMiddleware(argument: Expression, parameters: Set<Node>, context: SecurityRuleContext): boolean {
  const value = unwrapExpression(argument);
  if (ts.isArrayLiteralExpression(value)) {
    return value.elements.some((element) => usesInjectedMiddleware(element, parameters, context));
  }
  const declaration = ts.isIdentifier(value) ? context.checker.getSymbolAtLocation(value)?.valueDeclaration : undefined;
  return Boolean(declaration && parameters.has(declaration));
}

function factoryRouterProtected(
  factory: FunctionDeclaration,
  child: VariableDeclaration,
  context: SecurityRuleContext,
): boolean {
  if (!factory.body) return false;
  const parameters = new Set<Node>(factory.parameters);
  const protectedRoutes = new Set<string>();
  let protectedRouter = false;
  walkNodes(factory.body, (node) => {
    if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return;
    if (routerBinding(node, context) !== child) return;
    const method = node.expression.name.text;
    if (method === 'use') {
      const middlewareArgs = node.arguments.slice(
        node.arguments[0] && ts.isStringLiteralLike(node.arguments[0]) ? 1 : 0,
      );
      if (
        mountedMiddleware(node, 'use', child, context).some((entry) => entry.kind !== 'cookie') ||
        (parameters.size > 0 && middlewareArgs.some((arg) => usesInjectedMiddleware(arg, parameters, context)))
      ) {
        protectedRouter = true;
        return true;
      }
      return;
    }
    if (!routes.has(method)) return;
    const pathArg = node.arguments[0];
    if (!pathArg || !ts.isStringLiteralLike(pathArg)) return;
    const key = `${method}:${pathArg.text}`;
    let hasProtection = false;
    for (const arg of node.arguments.slice(1)) {
      if (
        middlewareKinds(arg, context, method).some((kind) => kind !== 'cookie') ||
        (parameters.size > 0 && usesInjectedMiddleware(arg, parameters, context))
      ) {
        hasProtection = true;
      }
      if (endsChain(arg)) break;
    }
    if (hasProtection) {
      protectedRoutes.add(key);
    } else if (protectedRoutes.has(key)) {
      protectedRouter = true;
      return true;
    }
  });
  return protectedRouter;
}

function factoryCookieScope(childRouter: VariableDeclaration, context: SecurityRuleContext): boolean {
  const cached = factoryRouterScopes.get(context.program);
  if (cached) return cached.has(childRouter);
  const factories = new Set<FunctionDeclaration>();
  for (const [router, mounts] of parentMountIndex(context)) {
    // A provider's path may vary. Only middleware that covers every path under the parent
    // can establish cookie scope, and any overlapping protection keeps that scope uncertain.
    const covered = mounts.some(({ prefix, application, preceding }) => {
      if (application.unorderedProtection) return false;
      const active = application.middleware.slice(0, preceding);
      return (
        active.some((entry) => entry.kind === 'cookie' && matchesPrefix(prefix, entry.prefix)) &&
        !active.some(
          (entry) =>
            entry.kind !== 'cookie' &&
            (!plainPath.test(entry.prefix) ||
              matchesPrefix(prefix.toLowerCase(), entry.prefix.toLowerCase()) ||
              matchesPrefix(entry.prefix.toLowerCase(), prefix.toLowerCase())),
        )
      );
    });
    if (!covered) continue;
    const nested: FunctionDeclaration[] = [];
    let protectedRouter = false;
    let terminated = false;
    walkNodes(router.getSourceFile(), (node) => {
      if (
        !ts.isCallExpression(node) ||
        !ts.isPropertyAccessExpression(node.expression) ||
        routerBinding(node, context) !== router
      )
        return;
      const method = node.expression.name.text;
      // A route-level check on this router runs before a factory router mounted after it, at a path not compared here.
      if (method !== 'use') {
        if (
          routes.has(method) &&
          node.arguments
            .slice(1)
            .some((argument) => middlewareKinds(argument, context, method).some((kind) => kind !== 'cookie'))
        )
          protectedRouter = true;
        return;
      }
      if (mountedMiddleware(node, 'use', router, context).some((entry) => entry.kind !== 'cookie'))
        protectedRouter = true;
      // A terminal handler registered earlier can end the request before a later mounted factory runs.
      if (!terminated) nested.push(...mountedFactories(node, context.checker));
      if (node.arguments.some(endsChain)) {
        // Inside a helper the call may run before a mount that appears earlier in the file, so the order is unknown.
        if (ts.isExpressionStatement(node.parent) && node.parent.parent === router.getSourceFile()) terminated = true;
        else protectedRouter = true;
      }
    });
    if (!protectedRouter) for (const child of nested) factories.add(child);
  }
  const routers = new Set<VariableDeclaration>();
  for (const factory of factories) {
    const child = returnedRouter(factory, context.checker);
    if (!child || !factory.body) continue;
    if (!factoryRouterProtected(factory, child, context)) routers.add(child);
  }
  factoryRouterScopes.set(context.program, routers);
  return routers.has(childRouter);
}

function parentCookieScope(
  router: VariableDeclaration,
  route: string,
  method: string,
  context: SecurityRuleContext,
): boolean {
  if (!plainPath.test(route)) return false;
  const exported = router
    .getSourceFile()
    .statements.some(
      (statement) =>
        ts.isExportAssignment(statement) &&
        !statement.isExportEquals &&
        ts.isIdentifier(statement.expression) &&
        constantDeclaration(statement.expression, context.checker) === router,
    );
  if (!exported) {
    const body = router.parent.parent.parent;
    return ts.isBlock(body) && ts.isFunctionDeclaration(body.parent) && factoryCookieScope(router, context);
  }
  return (parentMountIndex(context).get(router) ?? []).some(({ prefix, application, preceding }) => {
    if (application.unorderedProtection) return false;
    const fullPath = prefix.replace(/\/$/, '') + route;
    let cookie = false;
    for (let index = 0; index < preceding; index++) {
      const mount = application.middleware[index];
      if (mount.csrf && !coversMethod(mount.csrf, method)) continue;
      if (mount.kind === 'cookie') cookie ||= matchesPrefix(fullPath, mount.prefix);
      else if (
        !plainPath.test(mount.prefix) ||
        (mount.exact
          ? fullPath.toLowerCase() === mount.prefix.toLowerCase()
          : matchesPrefix(fullPath.toLowerCase(), mount.prefix.toLowerCase()))
      )
        return false;
    }
    return cookie;
  });
}

function isRouterCsrfProtection(value: Expression, router: Node, context: SecurityRuleContext) {
  const hook = unwrapExpression(value);
  return (
    ts.isPropertyAccessExpression(hook) &&
    hook.name.text === 'csrfProtection' &&
    ts.isIdentifier(hook.expression) &&
    constantDeclaration(hook.expression, context.checker) === router
  );
}

function mountedMiddleware(call: CallExpression, method: string, router: Node, context: SecurityRuleContext): Mount[] {
  const first = call.arguments[0];
  if (!first) return [];
  if (method === 'addHook') {
    const hook = call.arguments[1];
    const hookName = ts.isStringLiteralLike(first) ? first.text : '';
    return hook && ['onRequest', 'preHandler'].includes(hookName) && isRouterCsrfProtection(hook, router, context)
      ? [{ prefix: '/', kind: 'csrf' }]
      : [];
  }
  if (method === 'register') return registeredFastifyMiddleware(first, call.arguments[1], context);
  return expressUseMounts(call.arguments, first, context);
}

function registeredFastifyMiddleware(
  plugin: Expression,
  options: Expression | undefined,
  context: SecurityRuleContext,
): Mount[] {
  const module = importedFrom(plugin, context.checker)?.module;
  if (module === '@fastify/csrf-protection' || module === 'fastify-csrf') return [{ prefix: '/', kind: 'csrf-plugin' }];
  if (module !== '@fastify/session' && module !== '@fastify/cookie') return [];
  const kind = module === '@fastify/session' && strictCookie(options, module) ? 'strict' : 'cookie';
  return [{ prefix: '/', kind, lax: module === '@fastify/session' && laxCookie(options, module) }];
}

function expressUseMounts(args: readonly Expression[], first: Expression, context: SecurityRuleContext): Mount[] {
  const firstValue = unwrapExpression(first);
  const scoped = ts.isStringLiteralLike(firstValue);
  const prefix = scoped ? firstValue.text.replace(/\/$/, '') || '/' : '/';
  const middleware = [...reachableMiddleware(args.slice(scoped ? 1 : 0))];
  const verdicts = middleware.map((argument) => middlewareVerdict(argument, context));
  const initial = verdicts[0];
  // Only a known handler distinguishes a pathless multi-argument mount from an unresolved scope.
  const pathUnknown =
    !scoped &&
    args.length > 1 &&
    initial !== 'cookie' &&
    initial !== 'strict' &&
    !csrfVerdict(initial) &&
    !(middleware[0] && context.checker.getTypeAtLocation(middleware[0]).getCallSignatures().length);
  const mounts: Mount[] = [];
  for (const [index, verdict] of verdicts.entries()) {
    if (csrfVerdict(verdict)) {
      mounts.push({ prefix, kind: pathUnknown ? 'custom' : 'csrf', csrf: verdict, unknownScope: pathUnknown });
    } else if (verdict === 'custom') {
      mounts.push({ prefix, kind: 'custom', unknownScope: pathUnknown });
    } else if (!pathUnknown && (verdict === 'cookie' || verdict === 'strict')) {
      mounts.push({
        prefix,
        kind: verdict,
        lax: verdict === 'cookie' && laxSessionMiddleware(middleware[index], context),
      });
    }
  }
  return mounts;
}

function fastifyHook(call: CallExpression, router: Node, context: SecurityRuleContext) {
  const options = call.arguments[1];
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  return ['onRequest', 'preHandler'].some((key) => {
    const hook = ownValue(options, key);
    const hooks = hook && ts.isArrayLiteralExpression(hook) ? hook.elements : hook ? [hook] : [];
    return hooks.some((candidate) => isRouterCsrfProtection(candidate, router, context));
  });
}

const cookieJars = new Set(['cookies', 'signedCookies']);

function readsCookieJar(handler: Node | undefined): boolean {
  let reads = false;
  if (handler)
    walkNodes(handler, (node) => {
      if (ts.isPropertyAccessExpression(node) && cookieJars.has(node.name.text)) reads = true;
      return reads;
    });
  return reads;
}

function routeProtection(call: CallExpression, method: string, applicable: Mount[], context: SecurityRuleContext) {
  // Project middleware keeps a route contextual, as before cross-file mounts were followed, without
  // changing what the recognized middleware in the same file proves.
  const customMiddleware = applicable.some(({ kind }) => kind === 'custom');
  const uncertainScope = applicable.some(({ unknownScope }) => unknownScope);
  const kinds = new Set(applicable.filter(({ kind }) => kind !== 'custom').map(({ kind }) => kind));
  const cookieSources = { lax: 0, other: 0 };
  for (const { kind, lax } of applicable) if (kind === 'cookie') cookieSources[lax ? 'lax' : 'other']++;
  for (const argument of call.arguments.slice(1)) {
    const argumentKinds = middlewareKinds(argument, context, method);
    if (argumentKinds.includes('cookie')) cookieSources[laxSessionMiddleware(argument, context) ? 'lax' : 'other']++;
    for (const kind of argumentKinds) kinds.add(kind);
    if (endsChain(argument)) break;
  }
  // Another cookie the route relies on may have no SameSite protection, so every cookie source must be Lax.
  const laxSession = cookieSources.lax > 0 && cookieSources.other === 0;
  return { customMiddleware, uncertainScope, kinds, laxSession };
}

function isCsrfProtected(kinds: Set<string>, call: CallExpression, app: Node, context: SecurityRuleContext): boolean {
  return (
    kinds.has('csrf') ||
    (kinds.has('strict') && !kinds.has('cookie')) ||
    (kinds.has('csrf-plugin') && fastifyHook(call, app, context))
  );
}

function checkRegistration(call: CallExpression, apps: Map<Node, Mount[]>, context: SecurityRuleContext) {
  if (!ts.isPropertyAccessExpression(call.expression)) return;
  const method = call.expression.name.text;
  const mount = method === 'use' || method === 'register' || method === 'addHook';
  if (!mount && !routes.has(method)) return;
  const app = routerBinding(call, context);
  if (!app) return;
  const existing = apps.get(app) ?? [];
  if (mount) {
    existing.push(...mountedMiddleware(call, method, app, context));
    apps.set(app, existing);
    return;
  }
  const path = call.arguments[0];
  if (!path || !ts.isStringLiteralLike(path)) return;
  const applicable = existing.filter(
    ({ prefix, csrf }) => (!csrf || coversMethod(csrf, method)) && matchesPrefix(path.text, prefix),
  );
  const { customMiddleware, uncertainScope, kinds, laxSession } = routeProtection(call, method, applicable, context);
  if (isCsrfProtected(kinds, call, app, context)) return;
  // A handler that still reads the cookie jar uses a cookie credential whatever passport does.
  const stateless =
    !readsCookieJar(call.arguments.at(-1)) &&
    call.arguments.slice(1).some((argument) => statelessPassport(argument, context));
  if (
    call.arguments.slice(1).some((argument) => consumesCookieCredential(argument, context.checker)) ||
    (kinds.has('cookie') && !stateless && guardsOnCookieIdentity(call.arguments.at(-1), context.checker))
  ) {
    const mayBeVerifiedElsewhere =
      uncertainScope ||
      (!kinds.has('cookie') &&
        (customMiddleware || !ts.isVariableDeclaration(app) || !parentCookieScope(app, path.text, method, context)));
    context.report(
      call,
      'express-cookie-auth-missing-csrf',
      'This state-changing route can use an incoming cookie credential or session identity. Check for CSRF protection before the handler changes state.',
      // A router with no recognized mount may be protected by the app that mounts it. A default finding also
      // needs the cookie middleware modeled, on this route, its app or a parent app.
      laxSession
        ? laxReason
        : mayBeVerifiedElsewhere
          ? 'A parent app, gateway or custom middleware may verify requests before this route.'
          : undefined,
    );
    return;
  }
  if (!kinds.has('cookie') || stateless) return;
  context.report(
    call,
    'express-cookie-auth-missing-csrf',
    'This state-changing route has cookie middleware with no recognized CSRF check. Confirm that authentication uses these cookies and that requests are verified.',
    laxSession ? laxReason : 'A gateway, custom middleware or another module may verify requests before this route.',
  );
}

export function checkExpressCookieAuthCsrf(sourceFile: SourceFile, context: SecurityRuleContext) {
  // Only a previous registration in the same block establishes a known middleware chain.
  function visit(scope: Node): void {
    if (ts.isSourceFile(scope) || ts.isBlock(scope)) {
      const apps = new Map<Node, Mount[]>();
      for (const statement of scope.statements) {
        if (!ts.isExpressionStatement(statement)) continue;
        const expression = unwrapExpression(statement.expression);
        const call = ts.isAwaitExpression(expression) ? unwrapExpression(expression.expression) : expression;
        if (ts.isCallExpression(call)) checkRegistration(call, apps, context);
      }
    }
    ts.forEachChild(scope, visit);
  }
  visit(sourceFile);
}
