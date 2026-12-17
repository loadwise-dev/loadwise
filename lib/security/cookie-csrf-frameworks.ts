// express-cookie-auth-missing-csrf for Koa, Hono and NestJS: a state-changing route whose own handler
// reads the cookie session identity or a credential cookie without a CSRF defence on the route.
// Express and Fastify middleware chains are followed in cookie-csrf.ts.
import { credentialCookiePattern, sessionIdentityPattern } from './cookie-credentials.js';
import { importedFrom } from './bindings.js';
import { constantText, memberKeyText } from './constant-text.js';
import { isTestSource } from './file-context.js';
import { ts } from '../shared/analysis/compiler.js';
import { hasBitFlag, isMemberCall } from '../shared/analysis/ast-helpers.js';
import { walkNodes } from '../reliability/walk.js';
import {
  importedMember,
  isImmutableVariable,
  memberAccess,
  staticPropertyName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { laxCookie, laxReason, ownValue } from './cookie-csrf-middleware.js';
import { constantDeclaration } from './request-forgery/shared.js';
import { isProjectSource } from './taint/summaries.js';
import type {
  BindingElement,
  CallExpression,
  Expression,
  MethodDeclaration,
  Node,
  ParameterDeclaration,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext, SymbolAdapter } from '../shared/types.js';

const RULE_ID = 'express-cookie-auth-missing-csrf';
// `del` is Koa Router's alias for `delete`.
const STATE_CHANGING_METHODS = new Set(['post', 'put', 'patch', 'delete', 'del']);
// Hono `on(methods, path, handler)` and Koa Router `register(path, methods, middleware)` name their methods.
const ROUTE_METHODS = new Set([...STATE_CHANGING_METHODS, 'on', 'register']);
const NEST_ROUTE_DECORATORS = new Set(['Post', 'Put', 'Patch', 'Delete']);
const NEST_REQUEST_DECORATORS = new Set(['Req', 'Request']);
const KOA_ROUTER_MODULES = new Set(['@koa/router', 'koa-router']);
const HONO_MODULES = new Set(['hono', 'hono/tiny', 'hono/quick']);
// The key's position in `getCookie(c, key)` and `getSignedCookie(c, secret, key)`.
const HONO_COOKIE_KEY_INDEX: Record<string, number> = { getCookie: 1, getSignedCookie: 2 };
const CHAINABLE_METHODS = new Set(['basePath', 'use']);
const KOA_SESSION_PATTERN = /['"](?:koa-session|koa-generic-session)['"]/;
const NEST_COOKIE_MIDDLEWARE_PATTERN =
  /['"](?:cookie-parser|express-session|cookie-session|@fastify\/cookie|@fastify\/session|@fastify\/secure-session)['"]/;
const MESSAGE =
  'This state-changing route reads a cookie session or credential cookie without a verified CSRF check. Add CSRF protection or set the cookie to `sameSite: "strict"`.';

interface ProjectEvidence {
  koaSession: boolean;
  nestCookies: boolean;
}

const evidenceByProgram = new WeakMap<ProgramAdapter, ProjectEvidence>();

function projectEvidence(program: ProgramAdapter): ProjectEvidence {
  const cached = evidenceByProgram.get(program);
  if (cached) return cached;
  const all = program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? [];
  const sources = all.filter((source) => isProjectSource(source) && !isTestSource(source.fileName));
  const evidence: ProjectEvidence = {
    // A package reference only supplies context. The route itself still has to read a credential.
    koaSession: sources.some((source) => KOA_SESSION_PATTERN.test(source.text)),
    nestCookies: sources.some((source) => NEST_COOKIE_MIDDLEWARE_PATTERN.test(source.text)),
  };
  evidenceByProgram.set(program, evidence);
  return evidence;
}

function protectiveMiddleware(argument: Expression, checker: CheckerAdapter, session: boolean) {
  const middleware = unwrapExpression(argument);
  if (!ts.isCallExpression(middleware) && !ts.isNewExpression(middleware)) return false;
  const binding = importedMember(middleware.expression, checker);
  if (binding?.module === 'hono/csrf' && binding.exported === 'csrf') return true;
  if (binding?.module === 'koa-csrf' && binding.exported === 'default') return true;
  if (!session || binding?.module !== 'koa-session') return false;
  const options = middleware.arguments?.[0];
  const sameSite = options && ts.isObjectLiteralExpression(options) && ownValue(options, 'sameSite');
  return !!sameSite && ts.isStringLiteralLike(sameSite) && sameSite.text.toLowerCase() === 'strict';
}

// A koa-session middleware that visibly sets SameSite=Lax.
function laxKoaSession(argument: Expression, checker: CheckerAdapter) {
  const middleware = unwrapExpression(argument);
  if (!ts.isCallExpression(middleware) && !ts.isNewExpression(middleware)) return false;
  const binding = importedMember(middleware.expression, checker);
  return binding?.module === 'koa-session' && laxCookie(middleware.arguments?.[0], 'koa-session');
}

function middlewareMount(statement: Node, checker: CheckerAdapter) {
  if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) return;
  const call = statement.expression;
  const method = memberAccess(call.expression);
  if (method?.name !== 'use') return;
  const owner = checker.getSymbolAtLocation(method.receiver);
  const [first, second] = call.arguments;
  if (!owner || !first) return;
  if (ts.isStringLiteralLike(first)) return second && { owner, path: first.text, middleware: second };
  return { owner, path: undefined, middleware: first };
}

function mountsRouter(middleware: Expression, target: SymbolAdapter, checker: CheckerAdapter) {
  if (!ts.isCallExpression(middleware)) return false;
  const routes = memberAccess(middleware.expression);
  return routes?.name === 'routes' && checker.getSymbolAtLocation(routes.receiver) === target;
}

// `const router = new Router().use(session(...))`: the `use` calls chained onto the router's own
// declaration mount their middleware on that router before any route is added.
function chainedMountDefends(
  call: CallExpression,
  router: Expression,
  checker: CheckerAdapter,
  protects: (argument: Expression) => boolean,
) {
  const value = unwrapExpression(router);
  const initializer = ts.isIdentifier(value) ? constantDeclaration(value, checker)?.initializer : undefined;
  let chained = initializer && unwrapExpression(initializer);
  while (chained && ts.isCallExpression(chained) && ts.isPropertyAccessExpression(chained.expression)) {
    if (chained.expression.name.text === 'use') {
      const [first, second] = chained.arguments;
      const prefixed = first && ts.isStringLiteralLike(first);
      const middleware = prefixed ? second : first;
      const covers = !prefixed || ['*', '/*', constantText(call.arguments[0], checker)].includes(first.text);
      if (middleware && covers && protects(middleware)) return true;
    }
    chained = unwrapExpression(chained.expression.expression);
  }
  return false;
}

function routeDefended(
  call: CallExpression,
  router: Expression,
  checker: CheckerAdapter,
  protects: (argument: Expression) => boolean,
) {
  if (call.arguments.slice(0, -1).some(protects)) return true;
  if (chainedMountDefends(call, router, checker, protects)) return true;
  const target = checker.getSymbolAtLocation(router);
  const scope = ts.findAncestor(call, (node) => ts.isBlock(node) || ts.isSourceFile(node));
  if (!target || !scope) return false;
  const defended = new Set<SymbolAdapter>();
  for (const statement of scope.statements) {
    const mount = middlewareMount(statement, checker);
    if (!mount) continue;
    const { owner, path, middleware } = mount;
    // A Koa app can protect the router before mounting router.routes().
    if (path === undefined) {
      if (defended.has(owner) && mountsRouter(middleware, target, checker)) return true;
    } else {
      if (owner !== target || !['*', '/*', constantText(call.arguments[0], checker)].includes(path)) continue;
    }
    if (!protects(middleware)) continue;
    if (owner === target && statement.end <= call.pos) return true;
    defended.add(owner);
  }
  return false;
}

function isWritten(access: Node) {
  const parent = access.parent;
  if (ts.isDeleteExpression(parent)) return true;
  return (
    ts.isBinaryExpression(parent) &&
    parent.left === access &&
    parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  );
}

function refersTo(expression: Expression, parameter: ParameterDeclaration, checker: CheckerAdapter) {
  const value = unwrapExpression(expression);
  return ts.isIdentifier(value) && checker.getSymbolAtLocation(value)?.valueDeclaration === parameter;
}

function bindingKey(element: BindingElement) {
  const key = element.propertyName ?? (ts.isIdentifier(element.name) ? element.name : undefined);
  return element.dotDotDotToken || !key ? undefined : staticPropertyName(key);
}

// The property a `const` name holds: `const session = ctx.session` or `const { session } = ctx`,
// whose owner `isOwner` accepts.
function aliasedStore(identifier: Expression, isOwner: (expression: Expression) => boolean, checker: CheckerAdapter) {
  if (!ts.isIdentifier(identifier)) return;
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (declaration && ts.isBindingElement(declaration)) {
    const variable = declaration.parent.parent;
    if (!ts.isObjectBindingPattern(declaration.parent) || !ts.isVariableDeclaration(variable)) return;
    if (!(variable.parent.flags & ts.NodeFlags.Const) || !variable.initializer) return;
    return isOwner(variable.initializer) ? bindingKey(declaration) : undefined;
  }
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return;
  const initializer = declaration.initializer && unwrapExpression(declaration.initializer);
  return initializer && ts.isPropertyAccessExpression(initializer) && isOwner(initializer.expression)
    ? initializer.name.text
    : undefined;
}

// The name of the `<owner>.<store>` property an expression reads directly or through a `const` alias.
function storeOf(expression: Expression, isOwner: (expression: Expression) => boolean, checker: CheckerAdapter) {
  const store = unwrapExpression(expression);
  if (ts.isPropertyAccessExpression(store)) return isOwner(store.expression) ? store.name.text : undefined;
  return aliasedStore(store, isOwner, checker);
}

// `<session>.userId` read (not written), or `const { userId } = <session>`, where `session` is the
// session object.
function readsIdentity(node: Node, isSession: (expression: Expression) => boolean, checker: CheckerAdapter) {
  if (ts.isVariableDeclaration(node) && ts.isObjectBindingPattern(node.name)) {
    return (
      !!node.initializer &&
      isSession(node.initializer) &&
      node.name.elements.some((element) => sessionIdentityPattern.test(bindingKey(element) ?? ''))
    );
  }
  if (!ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return false;
  if (isWritten(node) || !isSession(node.expression)) return false;
  return sessionIdentityPattern.test(memberKeyText(node, checker) ?? '');
}

// Nested functions are skipped: a helper declared in the handler may never run on this route.
function readsBody(body: Node | undefined, reads: (node: Node) => boolean): boolean {
  function visit(node: Node): boolean | undefined {
    if (ts.isFunctionLike(node)) return;
    return reads(node) || ts.forEachChild(node, visit);
  }
  return !!body && !!(reads(body) || ts.forEachChild(body, visit));
}

function inlineHandler(argument: Expression | undefined) {
  const value = argument && unwrapExpression(argument);
  return value && (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) ? value : undefined;
}

function constructedFrom(receiver: Expression, checker: CheckerAdapter, modules: Set<string>) {
  const value = unwrapExpression(receiver);
  const initializer = ts.isIdentifier(value) ? constantDeclaration(value, checker)?.initializer : undefined;
  let created = initializer && unwrapExpression(initializer);
  // `new Hono().basePath('/api')` and `new Router().use(...)` return the same kind of app.
  while (
    created &&
    ts.isCallExpression(created) &&
    ts.isPropertyAccessExpression(created.expression) &&
    CHAINABLE_METHODS.has(created.expression.name.text)
  )
    created = unwrapExpression(created.expression.expression);
  if (!created || !ts.isNewExpression(created) || !ts.isIdentifier(created.expression)) return false;
  return modules.has(importedFrom(created.expression, checker)?.module ?? '');
}

function credentialKey(key: Expression | undefined, checker: CheckerAdapter) {
  return credentialCookiePattern.test(constantText(key, checker) ?? '');
}

// Koa: `ctx.session.userId` behind koa-session, or `ctx.cookies.get('session')`, also through a
// `const` alias of `ctx.session` or `ctx.cookies`.
function koaHandlerReadsCredential(context: ParameterDeclaration, body: Node, rule: SecurityRuleContext) {
  const { checker } = rule;
  const isContext = (expression: Expression) => refersTo(expression, context, checker);
  const isSession = (expression: Expression) => storeOf(expression, isContext, checker) === 'session';
  const cookie = readsBody(body, (node) => {
    if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return false;
    return (
      node.expression.name.text === 'get' &&
      storeOf(node.expression.expression, isContext, checker) === 'cookies' &&
      credentialKey(node.arguments[0], checker)
    );
  });
  if (cookie) return 'cookie';
  if (projectEvidence(rule.program).koaSession && readsBody(body, (node) => readsIdentity(node, isSession, checker)))
    return 'session';
}

// `getCookie` or `cookies.getCookie` with `import * as cookies from 'hono/cookie'`.
function honoCookieExport(callee: Expression, checker: CheckerAdapter) {
  const value = unwrapExpression(callee);
  if (ts.isIdentifier(value)) {
    const binding = importedFrom(value, checker);
    return binding?.module === 'hono/cookie' ? binding.exported : undefined;
  }
  if (!ts.isPropertyAccessExpression(value) || !ts.isIdentifier(value.expression)) return;
  const namespace = importedFrom(value.expression, checker);
  return namespace?.module === 'hono/cookie' && namespace.exported === '*' ? value.name.text : undefined;
}

// Hono: `getCookie(c, 'session')` or `getSignedCookie(c, secret, 'session')` from hono/cookie.
function honoHandlerReadsCredential(context: ParameterDeclaration, body: Node, checker: CheckerAdapter) {
  return readsBody(body, (node) => {
    if (!ts.isCallExpression(node)) return false;
    const keyIndex = HONO_COOKIE_KEY_INDEX[honoCookieExport(node.expression, checker) ?? ''];
    return (
      keyIndex !== undefined &&
      credentialKey(node.arguments[keyIndex], checker) &&
      refersTo(node.arguments[0], context, checker)
    );
  });
}

function changesState(methods: Expression | undefined, checker: CheckerAdapter) {
  const value = methods && unwrapExpression(methods);
  if (!value) return false;
  const initializer = ts.isIdentifier(value)
    ? unwrapExpression(constantDeclaration(value, checker)?.initializer)
    : undefined;
  const array = initializer ?? value;
  const names = ts.isArrayLiteralExpression(array) ? array.elements : [value];
  return names.some((name) => STATE_CHANGING_METHODS.has(constantText(name, checker)?.toLowerCase() ?? ''));
}

function isRoutePath(path: Expression | undefined) {
  const value = path && unwrapExpression(path);
  return !!value && (ts.isStringLiteralLike(value) || ts.isArrayLiteralExpression(value));
}

// The inline handler of a state-changing route: `post(path, ..., handler)`, Hono
// `on(methods, path, ..., handler)` or Koa Router `register(path, methods, middleware)`.
function routeHandler(call: CallExpression, method: string, framework: 'koa' | 'hono', checker: CheckerAdapter) {
  const [first, second, third] = call.arguments;
  if (STATE_CHANGING_METHODS.has(method))
    return call.arguments.length >= 2 && first && ts.isStringLiteralLike(first)
      ? inlineHandler(call.arguments.at(-1))
      : undefined;
  if (method === 'on' && framework === 'hono')
    return call.arguments.length >= 3 && changesState(first, checker) && isRoutePath(second)
      ? inlineHandler(call.arguments.at(-1))
      : undefined;
  if (method !== 'register' || framework !== 'koa' || !isRoutePath(first) || !changesState(second, checker)) return;
  const middleware = third && unwrapExpression(third);
  return inlineHandler(middleware && ts.isArrayLiteralExpression(middleware) ? middleware.elements.at(-1) : middleware);
}

// The finding for a route that reads a credential without a defence; `contextualReason` is set when
// only a SameSite=Lax koa-session cookie covers it.
function routeFinding(call: CallExpression, rule: SecurityRuleContext): { contextualReason?: string } | undefined {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !ROUTE_METHODS.has(callee.name.text)) return;
  const framework = constructedFrom(callee.expression, rule.checker, KOA_ROUTER_MODULES)
    ? 'koa'
    : constructedFrom(callee.expression, rule.checker, HONO_MODULES)
      ? 'hono'
      : undefined;
  if (!framework) return;
  const handler = routeHandler(call, callee.name.text, framework, rule.checker);
  const context = handler?.parameters[0];
  if (!handler || !context) return;
  const credential =
    framework === 'koa'
      ? koaHandlerReadsCredential(context, handler.body, rule)
      : honoHandlerReadsCredential(context, handler.body, rule.checker);
  if (!credential) return;
  const session = credential === 'session';
  if (
    routeDefended(call, callee.expression, rule.checker, (argument) =>
      protectiveMiddleware(argument, rule.checker, session),
    )
  )
    return;
  const laxCovered =
    session &&
    routeDefended(call, callee.expression, rule.checker, (argument) => laxKoaSession(argument, rule.checker));
  return laxCovered ? { contextualReason: laxReason } : {};
}

function nestDecoratorName(node: Node, checker: CheckerAdapter) {
  if (!ts.isDecorator(node)) return;
  const call = unwrapExpression(node.expression);
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression)) return;
  const binding = importedFrom(call.expression, checker);
  return binding?.module === '@nestjs/common' ? binding.exported : undefined;
}

function decoratorNames(node: Node, checker: CheckerAdapter) {
  return (ts.canHaveDecorators(node) ? (ts.getDecorators(node) ?? []) : []).map((decorator) =>
    nestDecoratorName(decorator, checker),
  );
}

// `@Session() session` then `session.userId`, or `@Req() req` then `req.session.userId` or
// `req.cookies.refresh_token`.
function nestParameterReadsCredential(parameter: ParameterDeclaration, body: Node, checker: CheckerAdapter) {
  const names = decoratorNames(parameter, checker);
  const isParameter = (expression: Expression) => refersTo(expression, parameter, checker);
  if (names.includes('Session')) return readsBody(body, (node) => readsIdentity(node, isParameter, checker));
  if (!names.some((name) => NEST_REQUEST_DECORATORS.has(name ?? ''))) return false;
  const requestStore = (expression: Expression) => storeOf(expression, isParameter, checker);
  return readsBody(body, (node) => {
    if (readsIdentity(node, (expression) => requestStore(expression) === 'session', checker)) return true;
    if (!ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return false;
    if (isWritten(node)) return false;
    const store = requestStore(node.expression);
    return (
      (store === 'cookies' || store === 'signedCookies') &&
      credentialCookiePattern.test(memberKeyText(node, checker) ?? '')
    );
  });
}

function nestRouteReadsCredential(method: MethodDeclaration, rule: SecurityRuleContext) {
  const body = method.body;
  if (!body || !projectEvidence(rule.program).nestCookies) return false;
  if (!decoratorNames(method, rule.checker).some((name) => NEST_ROUTE_DECORATORS.has(name ?? ''))) return false;
  if ([method, method.parent].some((target) => hasCsrfGuard(target, rule.checker))) return false;
  return method.parameters.some((parameter) => nestParameterReadsCredential(parameter, body, rule.checker));
}

function isCsrfValidator(expression: Expression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(expression)) return false;
  const key = checker.getSymbolAtLocation(expression)?.valueDeclaration;
  if (!key || !ts.isBindingElement(key) || bindingKey(key) !== 'validateRequest') return false;
  if (!ts.isObjectBindingPattern(key.parent)) return false;
  const declaration = key.parent.parent;
  if (!ts.isVariableDeclaration(declaration) || !isImmutableVariable(declaration)) return false;
  const factory = unwrapExpression(declaration.initializer);
  if (!factory || !ts.isCallExpression(factory)) return false;
  const binding = importedMember(factory.expression, checker);
  return binding?.module === 'csrf-csrf' && binding.exported === 'doubleCsrf';
}

// A guard must return the result of validating the current HTTP request.
function validatesNestRequest(method: MethodDeclaration, checker: CheckerAdapter) {
  if (method.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword)) return false;
  const statements = method.body?.statements;
  const [context] = method.parameters;
  if (!context || statements?.length !== 1 || !ts.isReturnStatement(statements[0])) return false;
  const result = unwrapExpression(statements[0].expression);
  if (!result || !ts.isCallExpression(result) || !isCsrfValidator(result.expression, checker)) return false;
  const [request] = result.arguments;
  if (!request || !isMemberCall(request) || request.expression.name.text !== 'getRequest') return false;
  const http = request.expression.expression;
  return (
    isMemberCall(http) &&
    http.expression.name.text === 'switchToHttp' &&
    refersTo(http.expression.expression, context, checker)
  );
}

function isCsrfGuard(guard: Expression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(guard)) return false;
  const symbol = checker.getSymbolAtLocation(guard);
  if (!symbol) return false;
  const binding = hasBitFlag(symbol.flags, ts.SymbolFlags.Alias) ? checker.getAliasedSymbol(symbol) : symbol;
  const declaration = binding.valueDeclaration;
  if (!declaration || !ts.isClassDeclaration(declaration)) return false;
  return declaration.members.some(
    (member) =>
      ts.isMethodDeclaration(member) &&
      staticPropertyName(member.name) === 'canActivate' &&
      validatesNestRequest(member, checker),
  );
}

function hasCsrfGuard(target: Node, checker: CheckerAdapter) {
  return (
    ts.canHaveDecorators(target) &&
    ts.getDecorators(target)?.some((decorator) => {
      if (nestDecoratorName(decorator, checker) !== 'UseGuards' || !ts.isCallExpression(decorator.expression))
        return false;
      return decorator.expression.arguments.some((guard) => isCsrfGuard(guard, checker));
    })
  );
}

function reportNode(node: Node, rule: SecurityRuleContext): { target: Node; contextualReason?: string } | undefined {
  if (ts.isCallExpression(node)) {
    const finding = routeFinding(node, rule);
    return finding && { target: node, ...finding };
  }
  if (ts.isMethodDeclaration(node) && nestRouteReadsCredential(node, rule)) return { target: node.name };
}

export function checkFrameworkCookieAuthCsrf(sourceFile: SourceFile, rule: SecurityRuleContext) {
  if (!/['"](?:@koa\/router|koa-router|hono(?:\/tiny|\/quick)?|@nestjs\/common)['"]/.test(sourceFile.text)) return;
  if (isTestSource(sourceFile.fileName)) return;
  walkNodes(sourceFile, (node) => {
    const report = reportNode(node, rule);
    if (report) rule.report(report.target, RULE_ID, MESSAGE, report.contextualReason);
  });
}
