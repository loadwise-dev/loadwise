// express-cookie-auth-missing-csrf for Koa, Hono and NestJS: a state-changing route whose own handler
// reads the cookie session identity or a credential cookie, in a project whose source shows no CSRF
// defence. Express and Fastify middleware chains are followed in cookie-csrf.ts.
import { credentialCookiePattern, sessionIdentityPattern } from './cookie-credentials.js';
import { importedFrom } from './bindings.js';
import { constantText, memberKeyText } from './constant-text.js';
import { isTestSource } from './file-context.js';
import { ts } from '../performance/engine/compiler.js';
import { walkNodes } from '../reliability/walk.js';
import { staticPropertyName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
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
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../shared/types.js';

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
const KOA_SESSION_MODULES = new Set(['koa-session', 'koa-generic-session']);
const NEST_COOKIE_MODULES = new Set([
  'cookie-parser',
  'express-session',
  'cookie-session',
  '@fastify/cookie',
  '@fastify/session',
  '@fastify/secure-session',
]);
const STRICT_SAME_SITE_PATTERN = /sameSite['"]?\s*:\s*['"`]strict['"`]/i;
// A CSRF package, token header or project guard named for it may verify requests anywhere in the app.
const CSRF_DEFENCE_PATTERN = /csrf|xsrf|csurf/i;
const MESSAGE =
  'This state-changing route reads a cookie session or credential cookie and the project registers no CSRF check. Add CSRF protection or set the cookie to `sameSite: "strict"`.';

interface ProjectEvidence {
  sources: SourceFile[];
  koaSession: boolean;
  nestCookies: boolean;
  defended?: boolean;
}

const evidenceByProgram = new WeakMap<ProgramAdapter, ProjectEvidence>();

function isModuleSpecifier(node: Node) {
  const parent = node.parent;
  if (ts.isImportDeclaration(parent) || ts.isExportDeclaration(parent)) return parent.moduleSpecifier === node;
  if (ts.isExternalModuleReference(parent)) return true;
  return (
    ts.isCallExpression(parent) &&
    parent.arguments[0] === node &&
    (parent.expression.kind === ts.SyntaxKind.ImportKeyword ||
      (ts.isIdentifier(parent.expression) && parent.expression.text === 'require'))
  );
}

// An import, re-export, require() or import() of one of the modules; a comment naming it does not count.
function importsModule(source: SourceFile, modules: Set<string>) {
  if (![...modules].some((module) => source.text.includes(module))) return false;
  let found = false;
  walkNodes(source, (node) => {
    found = ts.isStringLiteralLike(node) && modules.has(node.text) && isModuleSpecifier(node);
    return found;
  });
  return found;
}

// A `sameSite: 'strict'` property in code, not in a comment or string.
function setsStrictSameSite(source: SourceFile) {
  if (!STRICT_SAME_SITE_PATTERN.test(source.text)) return false;
  let found = false;
  walkNodes(source, (node) => {
    if (!ts.isPropertyAssignment(node) || staticPropertyName(node.name)?.toLowerCase() !== 'samesite') return;
    const value = unwrapExpression(node.initializer);
    found = ts.isStringLiteralLike(value) && value.text.toLowerCase() === 'strict';
    return found;
  });
  return found;
}

function projectEvidence(program: ProgramAdapter): ProjectEvidence {
  const cached = evidenceByProgram.get(program);
  if (cached) return cached;
  const all = program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? [];
  const sources = all.filter((source) => isProjectSource(source) && !isTestSource(source.fileName));
  const evidence: ProjectEvidence = {
    sources,
    koaSession: sources.some((source) => importsModule(source, KOA_SESSION_MODULES)),
    nestCookies: sources.some((source) => importsModule(source, NEST_COOKIE_MODULES)),
  };
  evidenceByProgram.set(program, evidence);
  return evidence;
}

// Identifiers and strings only, so a comment that mentions CSRF does not count as a defence.
function mentionsCsrfDefence(source: SourceFile) {
  if (setsStrictSameSite(source)) return true;
  if (!CSRF_DEFENCE_PATTERN.test(source.text)) return false;
  let found = false;
  walkNodes(source, (node) => {
    if (!ts.isIdentifier(node) && !ts.isStringLiteralLike(node)) return;
    found = CSRF_DEFENCE_PATTERN.test(node.text);
    return found;
  });
  return found;
}

// Computed only once a route qualifies, since it walks every project file that mentions CSRF.
function projectDefended(program: ProgramAdapter) {
  const evidence = projectEvidence(program);
  evidence.defended ??= evidence.sources.some(mentionsCsrfDefence);
  return evidence.defended;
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
  // `new Hono().basePath('/api')` returns the same kind of app.
  while (
    created &&
    ts.isCallExpression(created) &&
    ts.isPropertyAccessExpression(created.expression) &&
    created.expression.name.text === 'basePath'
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
  const koaSession = projectEvidence(rule.program).koaSession;
  const isContext = (expression: Expression) => refersTo(expression, context, checker);
  const isSession = (expression: Expression) => storeOf(expression, isContext, checker) === 'session';
  return readsBody(body, (node) => {
    if (koaSession && readsIdentity(node, isSession, checker)) return true;
    if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return false;
    return (
      node.expression.name.text === 'get' &&
      storeOf(node.expression.expression, isContext, checker) === 'cookies' &&
      credentialKey(node.arguments[0], checker)
    );
  });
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
  const names = ts.isArrayLiteralExpression(value) ? value.elements : [value];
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

function routeReadsCredential(call: CallExpression, rule: SecurityRuleContext) {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !ROUTE_METHODS.has(callee.name.text)) return false;
  const framework = constructedFrom(callee.expression, rule.checker, KOA_ROUTER_MODULES)
    ? 'koa'
    : constructedFrom(callee.expression, rule.checker, HONO_MODULES)
      ? 'hono'
      : undefined;
  if (!framework) return false;
  const handler = routeHandler(call, callee.name.text, framework, rule.checker);
  const context = handler?.parameters[0];
  if (!handler || !context) return false;
  return framework === 'koa'
    ? koaHandlerReadsCredential(context, handler.body, rule)
    : honoHandlerReadsCredential(context, handler.body, rule.checker);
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
  return method.parameters.some((parameter) => nestParameterReadsCredential(parameter, body, rule.checker));
}

function reportNode(node: Node, rule: SecurityRuleContext): Node | undefined {
  if (ts.isCallExpression(node) && routeReadsCredential(node, rule)) return node;
  if (ts.isMethodDeclaration(node) && nestRouteReadsCredential(node, rule)) return node.name;
}

export function checkFrameworkCookieAuthCsrf(sourceFile: SourceFile, rule: SecurityRuleContext) {
  if (!/['"](?:@koa\/router|koa-router|hono(?:\/tiny|\/quick)?|@nestjs\/common)['"]/.test(sourceFile.text)) return;
  if (isTestSource(sourceFile.fileName)) return;
  walkNodes(sourceFile, (node) => {
    const target = reportNode(node, rule);
    if (target && !projectDefended(rule.program)) rule.report(target, RULE_ID, MESSAGE);
  });
}
