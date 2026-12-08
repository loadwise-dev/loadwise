// Where request data enters a handler (design section 2.2). Every source is recognised from
// project-local syntax: decorators and type names through their import binding, handler shapes
// through call and parameter names.
import { ts } from '../../performance/engine/compiler.js';
import {
  isHonoHandler,
  isFastifyHandler,
  isPagesApiHandler,
  isServerAction,
} from '../../performance/request/request-handlers.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../bindings.js';
import type {
  CallExpression,
  Decorator,
  Expression,
  Identifier,
  MethodDeclaration,
  Node,
  ParameterDeclaration,
  SignatureDeclaration,
} from 'typescript';
import type { CheckerAdapter, ParameterSource, TaintContainer, TaintField } from '../../shared/types.js';

// A container field is either another container, or a tainted value: whole (an object of client
// fields) or a scalar. Fields not listed (req.user, req.session, ctx.state, file.path) are server
// data and stay clean.
const whole: TaintField = { taint: 'whole' };
const scalar: TaintField = { taint: 'scalar' };

const upload: TaintContainer = { fields: { originalname: scalar, mimetype: scalar, buffer: scalar } };
const expressRequest: TaintContainer = {
  fields: {
    body: whole,
    query: whole,
    params: whole,
    headers: whole,
    cookies: whole,
    signedCookies: whole,
    url: scalar,
    originalUrl: scalar,
    path: scalar,
    hostname: scalar,
    file: upload,
    files: { element: upload, fields: {} },
  },
  calls: { get: scalar, header: scalar },
};
const koaRequest: TaintContainer = {
  fields: {
    body: whole,
    query: whole,
    headers: whole,
    header: whole,
    url: scalar,
    originalUrl: scalar,
    path: scalar,
    querystring: scalar,
    search: scalar,
    rawBody: scalar,
    href: scalar,
    host: scalar,
    hostname: scalar,
    files: whole,
  },
  calls: { get: scalar },
};
const koaContext: TaintContainer = {
  fields: { ...koaRequest.fields, params: whole, request: koaRequest, cookies: { calls: { get: scalar } } },
  calls: { get: scalar },
};
const searchParams: TaintContainer = { calls: { get: scalar, getAll: whole } };
const webRequest: TaintContainer = {
  fields: {
    url: scalar,
    headers: { calls: { get: scalar } },
    nextUrl: { fields: { searchParams, pathname: scalar, search: scalar } },
  },
  calls: { json: whole, formData: whole, text: scalar },
};
const honoContext: TaintContainer = {
  fields: {
    req: {
      fields: { url: scalar, path: scalar },
      calls: {
        query: scalar,
        queries: whole,
        param: scalar,
        json: whole,
        header: scalar,
        text: scalar,
        parseBody: whole,
        formData: whole,
        valid: whole,
      },
    },
  },
};
// A server action's `FormData` argument: every entry is client text.
const formData: TaintContainer = { calls: { get: scalar, getAll: whole } };
const oakContext: TaintContainer = {
  fields: {
    request: {
      fields: {
        url: { fields: { searchParams, pathname: scalar, search: scalar } },
        headers: { calls: { get: scalar } },
        body: { calls: { json: whole, text: scalar } },
      },
    },
    cookies: { calls: { get: scalar } },
  },
};
const oakRouterContext: TaintContainer = { fields: { ...oakContext.fields, params: whole } };
const oakModule = /^(?:@oakserver\/oak|(?:jsr:)?@oak\/oak(?:@[^/]+)?(?:\/(context|router))?)$/;
// The second argument of an App Router handler carries the dynamic route segments.
const nextRouteContext: TaintContainer = { fields: { params: whole } };
const trpcOptions: TaintContainer = { fields: { input: whole } };
const remixArguments: TaintContainer = { fields: { request: webRequest, params: whole } };

const nestDecorators: Record<string, ReadonlySet<string>> = {
  '@nestjs/common': new Set([
    'Body',
    'Query',
    'Param',
    'Headers',
    'HostParam',
    'RawBody',
    'Req',
    'Request',
    'UploadedFile',
    'UploadedFiles',
  ]),
  '@nestjs/graphql': new Set(['Args']),
  '@nestjs/websockets': new Set(['MessageBody']),
};
// A pipe that parses the value into a number, boolean, UUID, enum or date leaves no injectable
// text.
const parsingPipes = new Set([
  'ParseIntPipe',
  'ParseFloatPipe',
  'ParseBoolPipe',
  'ParseUUIDPipe',
  'ParseEnumPipe',
  'ParseDatePipe',
]);
const routeMethods = new Set(['get', 'post', 'put', 'patch', 'delete', 'del', 'all', 'use', 'head', 'options']);
// Fastify derives `ip`, `ips` and `protocol` from X-Forwarded-* headers when `trustProxy` is on,
// and `raw` is the Node request. `routerPath` is the matched route pattern, so it stays clean.
const fastifyRequest: TaintContainer = {
  fields: {
    ...expressRequest.fields,
    ip: scalar,
    ips: whole,
    protocol: scalar,
    raw: { fields: { url: scalar, headers: whole } },
  },
  calls: expressRequest.calls,
};
const svelteKitEvent: TaintContainer = {
  fields: {
    request: webRequest,
    params: whole,
    url: { fields: { searchParams, pathname: scalar, search: scalar } },
    cookies: { calls: { get: scalar, getAll: whole } },
  },
};
const h3Event: TaintContainer = {
  fields: {
    node: { fields: { req: { fields: { url: scalar, headers: whole } } } },
    context: { fields: { params: whole } },
  },
};
// AdonisJS reads request data through `request` methods; `params` is also on the context itself.
const adonisRequest: TaintContainer = {
  calls: {
    input: scalar,
    param: scalar,
    header: scalar,
    cookie: scalar,
    url: scalar,
    completeUrl: scalar,
    raw: scalar,
    // An explicit key allowlist: its values are still client text, but it is not the whole body.
    only: scalar,
    except: whole,
    all: whole,
    body: whole,
    qs: whole,
    params: whole,
    headers: whole,
  },
};
const adonisContext: TaintContainer = { fields: { request: adonisRequest, params: whole } };
const elysiaContext: TaintContainer = {
  fields: {
    body: whole,
    query: whole,
    params: whole,
    headers: whole,
    cookie: whole,
    request: webRequest,
    path: scalar,
  },
};
const hapiRequest: TaintContainer = {
  fields: {
    payload: whole,
    query: whole,
    params: whole,
    headers: whole,
    state: whole,
    path: scalar,
    url: { fields: { searchParams, pathname: scalar } },
  },
};

const typedRequests: Record<string, Record<string, TaintContainer>> = {
  express: { Request: expressRequest },
  fastify: { FastifyRequest: fastifyRequest },
  koa: { Context: koaContext, ParameterizedContext: koaContext },
  '@koa/router': { RouterContext: koaContext },
  'koa-router': { RouterContext: koaContext },
  hono: { Context: honoContext },
  'next/server': { NextRequest: webRequest },
  '@sveltejs/kit': { RequestEvent: svelteKitEvent },
  h3: { H3Event: h3Event },
  elysia: { Context: elysiaContext },
  '@hapi/hapi': { Request: hapiRequest },
  '@adonisjs/core/http': { HttpContext: adonisContext },
  '@ioc:Adonis/Core/HttpContext': { HttpContextContract: adonisContext },
};
const routeHandlerNames = new Set(['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']);

function decoratorCall(decorator: Decorator) {
  const expression = decorator.expression;
  return ts.isCallExpression(expression) && ts.isIdentifier(expression.expression) ? expression : undefined;
}

// A same-named pipe of the project can return its input unchanged, so only the `@nestjs/common`
// export counts, under whatever local name it is imported.
function isParsingPipe(argument: Expression, checker: CheckerAdapter) {
  const node = ts.isNewExpression(argument) ? argument.expression : argument;
  const binding = importedFrom(node, checker);
  return binding?.module === '@nestjs/common' && binding.exported !== undefined && parsingPipes.has(binding.exported);
}

// The parameter's NestJS source decorator, or undefined. A parsing pipe makes the value clean
// (null).
function nestSource(parameter: ParameterDeclaration, checker: CheckerAdapter): ParameterSource | null | undefined {
  for (const decorator of ts.getDecorators(parameter) ?? []) {
    const call = decoratorCall(decorator);
    const binding = call && importedFrom(call.expression, checker);
    if (!call || !binding || binding.exported === undefined || !nestDecorators[binding.module]?.has(binding.exported))
      continue;
    if (call.arguments.some((argument) => isParsingPipe(argument, checker))) return null;
    const label = `@${binding.exported}(${call.arguments[0] && ts.isStringLiteralLike(call.arguments[0]) ? call.arguments[0].getText() : ''}) ${parameter.name.getText()}`;
    if (binding.exported === 'Req' || binding.exported === 'Request') return { container: expressRequest, label };
    if (binding.exported === 'UploadedFile') return { container: upload, label };
    if (binding.exported === 'UploadedFiles') return { container: { element: upload, fields: {} }, label };
    const named = call.arguments[0] && ts.isStringLiteralLike(call.arguments[0]);
    return { taint: named ? 'scalar' : 'whole', label };
  }
}

function typedSource(parameter: ParameterDeclaration, checker: CheckerAdapter): ParameterSource | undefined {
  const type = parameter.type;
  if (!type || !ts.isTypeReferenceNode(type) || !ts.isIdentifier(type.typeName)) return;
  const binding = importedFrom(type.typeName, checker);
  if (binding?.exported === undefined) return;
  const oak = oakModule.exec(binding.module);
  const container =
    oak && binding.exported === 'Context' && oak[1] !== 'router'
      ? oakContext
      : oak && binding.exported === 'RouterContext' && oak[1] !== 'context'
        ? oakRouterContext
        : typedRequests[binding.module]?.[binding.exported];
  return container && { container, label: parameter.name.getText() };
}

// `router.get(path, handler)` or `app.use(handler)`. With `withPath`, the first argument must be a
// literal route path, so callbacks of unrelated `.get(key, (error, value) => ...)` APIs are not
// mistaken for handlers.
function isRouteCallback(fn: Node, withPath: boolean) {
  const call = fn.parent;
  if (!ts.isCallExpression(call) || !call.arguments.some((argument) => argument === fn)) return false;
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || !routeMethods.has(callee.name.text)) return false;
  const [route] = call.arguments;
  return !withPath || (ts.isStringLiteralLike(route) && route.text.startsWith('/'));
}

const koaResponseFields = new Set(['body', 'status', 'type']);
const koaContextCalls = new Set(['redirect', 'throw', 'assert']);

// `ctx.request.x`, `ctx.body = x`, `ctx.status = n`, `ctx.redirect(...)` or `ctx.throw(...)`:
// a use only a Koa context has, unlike a canvas or bot context also called `ctx`.
// A nested function declaring its own `ctx` reads that binding instead; a closure over the
// parameter still counts.
function isKoaContextUse(node: Node, context: ParameterDeclaration, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(node) || !ts.isIdentifier(node.expression)) return false;
  if (!ts.isIdentifier(context.name) || node.expression.text !== context.name.text) return false;
  if (checker.getSymbolAtLocation(node.expression)?.valueDeclaration !== context) return false;
  const member = node.name.text;
  if (member === 'request') return true;
  const parent = node.parent;
  if (koaResponseFields.has(member))
    return (
      ts.isBinaryExpression(parent) && parent.left === node && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
    );
  return koaContextCalls.has(member) && ts.isCallExpression(parent) && parent.expression === node;
}

// A Koa middleware declared apart from its registration, as route modules export them:
// `(ctx)` or `(ctx, next)` whose body uses the context the way only Koa does.
function isDetachedKoaMiddleware(fn: SignatureDeclaration, checker: CheckerAdapter): boolean {
  const [context, next] = fn.parameters;
  if (!context || !ts.isIdentifier(context.name) || context.name.text !== 'ctx') return false;
  if (fn.parameters.length > 2 || (next && !(ts.isIdentifier(next.name) && next.name.text === 'next'))) return false;
  const body = 'body' in fn ? fn.body : undefined;
  const visit = (node: Node): boolean => isKoaContextUse(node, context, checker) || !!ts.forEachChild(node, visit);
  return !!body && visit(body) && isExportedOrRegistered(fn, checker);
}

const commonJsExportTarget = /^(?:module\.exports(?:\.[\w$]+)?|exports\.[\w$]+)$/;

// `export default value`, `module.exports = value`, `exports.name = value`, a property of an
// exported object literal, or an argument of `app.use(value)` / `router.get(path, value)`.
function isPublishedValue(value: Node): boolean {
  const parent = value.parent;
  if (ts.isExportAssignment(parent)) return true;
  if (ts.isBinaryExpression(parent))
    return (
      parent.right === value &&
      parent.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      commonJsExportTarget.test(parent.left.getText())
    );
  if (ts.isPropertyAssignment(parent) && parent.initializer === value) return isPublishedValue(parent.parent);
  if (ts.isShorthandPropertyAssignment(parent) || ts.isObjectLiteralExpression(parent)) return isPublishedValue(parent);
  return isRouteCallback(value, false);
}

// The local binding an export-list entry names: the specifier's own symbol is an alias.
function exportedLocal(reference: Node, checker: CheckerAdapter) {
  const symbol = checker.getSymbolAtLocation(reference);
  return symbol && symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
}

// Whether a reference to the handler's name exports or registers it in its own file.
function publishesHandler(reference: Node, declaration: Node, checker: CheckerAdapter): boolean {
  const parent = reference.parent;
  if (ts.isExportSpecifier(parent))
    return (
      (parent.propertyName ?? parent.name) === reference &&
      !parent.parent.parent.moduleSpecifier &&
      exportedLocal(reference, checker)?.valueDeclaration === declaration
    );
  const symbol = ts.isShorthandPropertyAssignment(parent)
    ? checker.getShorthandAssignmentValueSymbol(parent)
    : checker.getSymbolAtLocation(reference);
  return (
    symbol?.valueDeclaration === declaration &&
    isPublishedValue(ts.isShorthandPropertyAssignment(parent) ? parent : reference)
  );
}

// A detached middleware is an entry point only when its module exports it or registers it with
// Koa; a local helper that merely sets `ctx.body` is not.
function isExportedOrRegistered(fn: SignatureDeclaration, checker: CheckerAdapter): boolean {
  if (exportedName(fn) || isPublishedValue(fn)) return true;
  if (ts.isFunctionDeclaration(fn) && ts.getCombinedModifierFlags(fn) & ts.ModifierFlags.Default) return true;
  const declaration = ts.isFunctionDeclaration(fn) ? fn : fn.parent;
  const name = ts.isFunctionDeclaration(fn)
    ? fn.name
    : ts.isVariableDeclaration(declaration)
      ? declaration.name
      : undefined;
  if (!name || !ts.isIdentifier(name)) return false;
  const visit = (node: Node): boolean =>
    (ts.isIdentifier(node) &&
      node !== name &&
      node.text === name.text &&
      publishesHandler(node, declaration, checker)) ||
    !!ts.forEachChild(node, visit);
  return visit(fn.getSourceFile());
}

function isOakRouterHandler(fn: SignatureDeclaration, checker: CheckerAdapter): boolean {
  const call = fn.parent;
  if (!isRouteCallback(fn, true) || !ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression))
    return false;
  const receiver = ts.skipOuterExpressions(call.expression.expression);
  const constructor = ts.isIdentifier(receiver) ? constInitializer(receiver, checker) : receiver;
  if (!constructor || !ts.isNewExpression(constructor)) return false;
  const target = ts.skipOuterExpressions(constructor.expression);
  const namespace = ts.isPropertyAccessExpression(target) && target.name.text === 'Router';
  const binding = importedFrom(namespace ? target.expression : target, checker);
  if (!binding || binding.exported !== (namespace ? '*' : 'Router')) return false;
  const oak = oakModule.exec(binding.module);
  return !!oak && oak[1] !== 'context';
}

// `.query(({ input }) => ...)` or `.mutation(...)` on a chain that declared `.input(schema)`.
function isTrpcResolver(fn: SignatureDeclaration) {
  const call = fn.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== fn || !ts.isPropertyAccessExpression(call.expression))
    return false;
  if (!['query', 'mutation', 'subscription'].includes(call.expression.name.text)) return false;
  for (let node = call.expression.expression; ts.isCallExpression(node);) {
    if (!ts.isPropertyAccessExpression(node.expression)) return false;
    if (node.expression.name.text === 'input') return true;
    node = node.expression.expression;
  }
  return false;
}

function exportedName(fn: SignatureDeclaration): string | undefined {
  if (ts.isFunctionDeclaration(fn)) {
    const exported = ts.getCombinedModifierFlags(fn) & ts.ModifierFlags.Export;
    return exported ? fn.name?.text : undefined;
  }
  const declaration = fn.parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const statement = declaration.parent.parent;
  return ts.isVariableStatement(statement) && ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export
    ? declaration.name.text
    : undefined;
}

function isFormDataParameter(parameter: ParameterDeclaration) {
  const type = parameter.type;
  return !!type && ts.isTypeReferenceNode(type) && ts.isIdentifier(type.typeName) && type.typeName.text === 'FormData';
}

function isNextRouteFile(fn: Node) {
  return /(?:^|[/\\])route\.[cm]?[jt]sx?$/.test(fn.getSourceFile().fileName);
}

// SvelteKit server modules: `+server` exports verb handlers, `+page.server` and `+layout.server`
// export `load`, and `+page.server` exports form `actions`. A universal `+page.ts` load is also
// bundled for the browser, so it cannot use server-only sinks such as `fs`; it is not matched.
const svelteKitServerFile = /(?:^|[/\\])\+(server|page\.server|layout\.server)\.[cm]?[jt]s$/;
const svelteKitEndpointNames = new Set([...routeHandlerNames, 'fallback']);

function svelteKitModule(fn: Node) {
  return svelteKitServerFile.exec(fn.getSourceFile().fileName)?.[1];
}

// `export const actions = { name: async (event) => ... }`, possibly with `satisfies Actions`.
function isSvelteKitAction(fn: SignatureDeclaration): boolean {
  const member = ts.isMethodDeclaration(fn) ? fn : fn.parent;
  if (!ts.isMethodDeclaration(member) && !(ts.isPropertyAssignment(member) && member.initializer === fn)) return false;
  let value: Node = member.parent;
  if (!ts.isObjectLiteralExpression(value)) return false;
  while (
    ts.isSatisfiesExpression(value.parent) ||
    ts.isAsExpression(value.parent) ||
    ts.isParenthesizedExpression(value.parent)
  )
    value = value.parent;
  const declaration = value.parent;
  return (
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer === value &&
    ts.isIdentifier(declaration.name) &&
    declaration.name.text === 'actions' &&
    !!(ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export)
  );
}

function isSvelteKitHandler(fn: SignatureDeclaration, exported: string | undefined): boolean {
  const module = svelteKitModule(fn);
  if (!module) return false;
  if (module === 'server') return !!exported && svelteKitEndpointNames.has(exported);
  if (exported === 'load') return true;
  return module === 'page.server' && isSvelteKitAction(fn);
}

const adonisControllerFile = /(?:^|[/\\])app[/\\]controllers[/\\]/;

const unroutableModifiers = ts.ModifierFlags.Private | ts.ModifierFlags.Protected | ts.ModifierFlags.Static;

// Adonis routes `[Controller, 'method']` only to public instance methods (`keyof InstanceType`),
// so `#private`, `private`, `protected` and `static` helpers are never actions.
function isRoutableMethod(method: MethodDeclaration): boolean {
  return !ts.isPrivateIdentifier(method.name) && !(ts.getCombinedModifierFlags(method) & unroutableModifiers);
}

// An untyped AdonisJS controller action: a method of a class under `app/controllers/` whose first
// parameter, unannotated or `any`, destructures `request` or `params` from the HTTP context.
function isAdonisControllerAction(parameter: ParameterDeclaration, fn: SignatureDeclaration): boolean {
  const untyped = !parameter.type || parameter.type.kind === ts.SyntaxKind.AnyKeyword;
  if (!untyped || !ts.isMethodDeclaration(fn) || !ts.isClassLike(fn.parent) || !isRoutableMethod(fn)) return false;
  if (!adonisControllerFile.test(fn.getSourceFile().fileName) || !ts.isObjectBindingPattern(parameter.name))
    return false;
  return parameter.name.elements.some((element) => {
    const key = element.propertyName ?? element.name;
    return ts.isIdentifier(key) && (key.text === 'request' || key.text === 'params');
  });
}

// The first parameter's model for handlers recognised by how they are registered.
function registeredHandlerRequest(fn: SignatureDeclaration, checker: CheckerAdapter): TaintContainer | undefined {
  if (isHonoHandler(fn)) return honoContext;
  if (isFastifyHandler(fn)) return fastifyRequest;
  if (isPagesApiHandler(fn)) return expressRequest;
  if (isOakRouterHandler(fn, checker)) return oakRouterContext;
}

const h3WholeCalls = new Set([
  'readBody',
  'getQuery',
  'getRouterParams',
  'getHeaders',
  'readFormData',
  'readMultipartFormData',
]);
const h3ScalarCalls = new Set(['getRouterParam', 'getHeader', 'getCookie', 'readRawBody']);
const nuxtServerFile = /(?:^|[/\\])server[/\\](?:api|routes|middleware)[/\\]/;
const eventHandlerFactories = new Set(['defineEventHandler', 'eventHandler', 'defineCachedEventHandler']);

// Nuxt and Nitro auto-import h3 helpers, so the name has no import (or comes from `#imports`). The
// name must not be declared in the project's own code, the file must be a Nitro server route or
// middleware, and the call must sit inside an event handler.
function isNuxtAutoImport(identifier: Identifier, module: string | undefined, checker: CheckerAdapter): boolean {
  if (module !== undefined && module !== '#imports') return false;
  if (!nuxtServerFile.test(identifier.getSourceFile().fileName)) return false;
  if (module === undefined && hasProjectDeclaration(identifier, checker)) return false;
  return insideEventHandler(identifier, checker);
}

const generatedTypesDirectory = /(?:^|[/\\])\.(?:nuxt|nitro)[/\\]/;

// Nuxt and Nitro generate the auto-import globals into `.d.ts` files under `.nuxt/` or `.nitro/`;
// any other declaration, including a project's own ambient one, is not h3's helper.
function hasProjectDeclaration(identifier: Identifier, checker: CheckerAdapter): boolean {
  const declarations = checker.getSymbolAtLocation(identifier)?.declarations ?? [];
  return declarations.some((declaration) => {
    const file = declaration.getSourceFile();
    return !file.isDeclarationFile || !generatedTypesDirectory.test(file.fileName);
  });
}

// `defineEventHandler(...)` auto-imported, or imported from h3 under any local name.
function isEventHandlerFactory(callee: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(callee)) return false;
  const binding = importedFrom(callee, checker);
  if (binding)
    return (
      ['h3', 'nitropack', '#imports'].includes(binding.module) &&
      eventHandlerFactories.has(binding.exported ?? callee.text)
    );
  return eventHandlerFactories.has(callee.text) && !hasProjectDeclaration(callee, checker);
}

function insideEventHandler(node: Node, checker: CheckerAdapter): boolean {
  for (let current = node.parent; current; current = current.parent) {
    if (!ts.isFunctionLike(current)) continue;
    const call = current.parent;
    if (
      ts.isCallExpression(call) &&
      call.arguments.some((argument) => argument === current) &&
      isEventHandlerFactory(ts.skipOuterExpressions(call.expression), checker)
    )
      return true;
  }
  return false;
}

const socketReceiverPattern = /(?:^|\.)(?:ws|wss|socket|io)$/i;

function h3SourceCall(
  call: CallExpression,
  checker: CheckerAdapter,
): { taint: 'whole' | 'scalar'; label: string } | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isIdentifier(callee)) return;
  const binding = importedFrom(callee, checker);
  const explicit = binding?.module === 'h3' || binding?.module === 'nitropack';
  if (!explicit && !isNuxtAutoImport(callee, binding?.module, checker)) return;
  const exported = binding?.exported ?? callee.text;
  if (h3WholeCalls.has(exported)) return { taint: 'whole', label: call.getText() };
  if (h3ScalarCalls.has(exported)) return { taint: 'scalar', label: call.getText() };
}

const primitiveKeywords = new Set([
  ts.SyntaxKind.StringKeyword,
  ts.SyntaxKind.NumberKeyword,
  ts.SyntaxKind.BooleanKeyword,
]);

// A resolver's parent is the object its field belongs to, so a parent annotated as a primitive
// marks an ordinary two-argument function, not a resolver.
function isPrimitiveParent(parent: ParameterDeclaration | undefined) {
  return parent?.type !== undefined && primitiveKeywords.has(parent.type.kind);
}

function isGraphqlResolverArgs(parameter: ParameterDeclaration, fn: SignatureDeclaration, index: number): boolean {
  if (index !== 1 || fn.parameters.length < 2 || fn.parameters.length > 4) return false;
  if (isPrimitiveParent(fn.parameters[0])) return false;
  const first = fn.parameters[0]?.name;
  const second = parameter.name;
  const firstText = ts.isIdentifier(first) ? first.text : undefined;
  const secondText = ts.isIdentifier(second) ? second.text : undefined;
  return Boolean(
    firstText &&
    /^(?:_?parent|_?root|_?source|_)$/.test(firstText) &&
    (secondText === 'args' || ts.isObjectBindingPattern(second)),
  );
}

function socketSource(
  parameter: ParameterDeclaration,
  fn: SignatureDeclaration,
  index: number,
): ParameterSource | undefined {
  const call = fn.parent;
  if (!ts.isCallExpression(call) || call.arguments[1] !== fn || !ts.isPropertyAccessExpression(call.expression)) return;
  if (call.expression.name.text !== 'on' || !socketReceiverPattern.test(call.expression.expression.getText())) return;
  const [event] = call.arguments;
  if (!event || !ts.isStringLiteralLike(event)) return;
  const label = parameter.name.getText();
  if (event.text === 'connection') return index === 1 ? { container: expressRequest, label } : undefined;
  return index === 0 ? { taint: 'whole', label } : undefined;
}

function shapeSource(
  parameter: ParameterDeclaration,
  fn: SignatureDeclaration,
  checker: CheckerAdapter,
): ParameterSource | undefined {
  const index = fn.parameters.indexOf(parameter);
  const name = ts.isIdentifier(parameter.name) ? parameter.name.text : undefined;
  if (isServerAction(fn))
    return isFormDataParameter(parameter)
      ? { container: formData, label: parameter.name.getText() }
      : { taint: 'whole', label: parameter.name.getText() };
  const exported = exportedName(fn);
  if (index === 1 && exported && isNextRouteFile(fn) && routeHandlerNames.has(exported))
    return { container: nextRouteContext, label: parameter.name.getText() };
  const socket = socketSource(parameter, fn, index);
  if (socket) return socket;
  if (isGraphqlResolverArgs(parameter, fn, index)) return { taint: 'whole', label: parameter.name.getText() };
  if (index !== 0) return;
  const label = parameter.name.getText();
  const registered = registeredHandlerRequest(fn, checker);
  if (registered) return { container: registered, label };
  const second = fn.parameters[1]?.name;
  const secondName = second && ts.isIdentifier(second) ? second.text : undefined;
  if (/^(?:req|request)$/.test(name ?? '') && /^(?:res|response|reply)$/.test(secondName ?? ''))
    return { container: expressRequest, label };
  if (name === 'ctx' && (isRouteCallback(fn, false) || isDetachedKoaMiddleware(fn, checker)))
    return { container: koaContext, label };
  if (fn.parameters.length >= 2 && isRouteCallback(fn, true) && name) return { container: expressRequest, label };
  if (isTrpcResolver(fn)) return { container: trpcOptions, label: ts.isIdentifier(parameter.name) ? label : 'tRPC' };
  if (exported && isNextRouteFile(fn) && routeHandlerNames.has(exported)) return { container: webRequest, label };
  if (exported === 'loader' || exported === 'action') return { container: remixArguments, label };
  if (isSvelteKitHandler(fn, exported)) return { container: svelteKitEvent, label };
  if (isAdonisControllerAction(parameter, fn)) return { container: adonisContext, label };
}

// For a parameter: { taint: 'whole' | 'scalar', label }, { container, label }, null when a pipe
// sanitises it, or undefined when it is not a request source.
function parameterSource(parameter: ParameterDeclaration, checker: CheckerAdapter): ParameterSource | null | undefined {
  const fn = parameter.parent;
  if (!ts.isFunctionLike(fn)) return;
  const nest = nestSource(parameter, checker);
  if (nest !== undefined) return nest;
  return typedSource(parameter, checker) ?? shapeSource(parameter, fn, checker);
}

export { parameterSource, h3SourceCall, honoContext };
