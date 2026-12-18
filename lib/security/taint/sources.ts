// Where request data enters a handler (design section 2.2). Every source is recognised from
// project-local syntax: decorators and type names through their import binding, handler shapes
// through call and parameter names.
import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import {
  isHonoHandler,
  isFastifyHandler,
  isPagesApiHandler,
  isServerAction,
} from '../../performance/request/request-handlers.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import {
  upload,
  expressRequest,
  koaContext,
  webRequest,
  honoContext,
  formData,
  oakContext,
  oakRouterContext,
  oakModule,
  nextRouteContext,
  trpcOptions,
  remixArguments,
  nestDecorators,
  parsingPipes,
  routeMethods,
  fastifyRequest,
  requestUrl,
  svelteKitEvent,
  svelteKitLoadEvent,
  universalLoadSinks,
  adonisContext,
  typedRequests,
} from './source-containers.js';
import { importedFrom } from '../bindings.js';
import { exportedLocal, h3Helper, svelteKitHandler } from './meta-framework-sources.js';
import type {
  BindingElement,
  CallExpression,
  Decorator,
  Expression,
  MethodDeclaration,
  Node,
  ParameterDeclaration,
  SignatureDeclaration,
} from 'typescript';
import type { CheckerAdapter, ParameterSource, SinkKind, TaintContainer, Trace } from '../../shared/types.js';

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
export function isTrpcResolver(fn: SignatureDeclaration) {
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
const h3ContainerCalls: Record<string, TaintContainer> = { getRequestURL: { ...requestUrl, urlTarget: true } };

// `getQuery(event)`, `readBody(event)` or `getRequestURL(event)` of h3, Nitro or Nuxt.
function h3SourceCall(call: CallExpression, checker: CheckerAdapter): ParameterSource | undefined {
  const helper = h3Helper(call, checker);
  if (helper === undefined) return;
  const label = call.getText();
  if (h3WholeCalls.has(helper)) return { taint: 'whole', label };
  if (h3ScalarCalls.has(helper)) return { taint: 'scalar', label };
  const container = h3ContainerCalls[helper];
  return container && { container, label };
}

const socketReceiverPattern = /(?:^|\.)(?:ws|wss|socket|io)$/i;

const primitiveKeywords = syntaxKindSet(() => [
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
  sinkKind: SinkKind | undefined,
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
  const svelteKit = svelteKitHandler(fn, exported, checker);
  if (svelteKit === 'server') return { container: svelteKitEvent, label };
  if (svelteKit === 'universal' && sinkKind && universalLoadSinks.has(sinkKind))
    return { container: svelteKitLoadEvent, label };
  if (isAdonisControllerAction(parameter, fn)) return { container: adonisContext, label };
}

// For a parameter: { taint: 'whole' | 'scalar', label }, { container, label }, null when a pipe
// sanitises it, or undefined when it is not a request source. Some sources count only for the
// sink kind being traced; without one, only sources every rule shares count.
function parameterSource(
  parameter: ParameterDeclaration,
  checker: CheckerAdapter,
  sinkKind?: SinkKind,
): ParameterSource | null | undefined {
  const fn = parameter.parent;
  if (!ts.isFunctionLike(fn)) return;
  const nest = nestSource(parameter, checker);
  if (nest !== undefined) return nest;
  return typedSource(parameter, checker) ?? shapeSource(parameter, fn, checker, sinkKind);
}

// What part of the request a traced value was read from, following CodeQL's request input kinds.
// A third party (a link the visitor clicks, a form another site submits) controls the URL, the query
// and route parameters and the body, but not the visitor's headers or cookies.
export type RequestInputKind = 'parameter' | 'url' | 'body' | 'header' | 'cookie' | 'message';

type TraceSource = Pick<Trace, 'label' | 'sourceNode' | 'sourceKind'>;

const thirdPartyKinds: ReadonlySet<RequestInputKind> = new Set(['parameter', 'url', 'body']);

// Field, method and decorator names of the request models above, by the kind of input they read.
// `get` is absent: `req.get(name)` reads a header but `searchParams.get(name)` a parameter, so it
// only counts through the container read before it.
const requestMemberKinds: Readonly<Record<string, RequestInputKind>> = {
  headers: 'header',
  header: 'header',
  getHeader: 'header',
  getHeaders: 'header',
  Headers: 'header',
  HostParam: 'header',
  host: 'header',
  hostname: 'header',
  ip: 'header',
  ips: 'header',
  protocol: 'header',
  cookies: 'cookie',
  signedCookies: 'cookie',
  cookie: 'cookie',
  getCookie: 'cookie',
  state: 'cookie',
  query: 'parameter',
  queries: 'parameter',
  querystring: 'parameter',
  qs: 'parameter',
  search: 'parameter',
  searchParams: 'parameter',
  params: 'parameter',
  param: 'parameter',
  input: 'parameter',
  only: 'parameter',
  except: 'parameter',
  all: 'parameter',
  getQuery: 'parameter',
  getRouterParam: 'parameter',
  getRouterParams: 'parameter',
  Query: 'parameter',
  Param: 'parameter',
  Args: 'parameter',
  url: 'url',
  originalUrl: 'url',
  path: 'url',
  pathname: 'url',
  href: 'url',
  nextUrl: 'url',
  completeUrl: 'url',
  getRequestURL: 'url',
  body: 'body',
  rawBody: 'body',
  payload: 'body',
  json: 'body',
  text: 'body',
  formData: 'body',
  parseBody: 'body',
  file: 'body',
  files: 'body',
  readBody: 'body',
  readRawBody: 'body',
  readFormData: 'body',
  readMultipartFormData: 'body',
  Body: 'body',
  RawBody: 'body',
  MessageBody: 'body',
  UploadedFile: 'body',
  UploadedFiles: 'body',
};

function ownKind(name: string | undefined): RequestInputKind | undefined {
  return name !== undefined && Object.hasOwn(requestMemberKinds, name) ? requestMemberKinds[name] : undefined;
}

// Hono's `c.req.valid(target)` returns what the validator for that target parsed, so the target names
// the input; an unknown target leaves the kind unknown.
const honoValidTargets: Readonly<Record<string, string>> = {
  header: 'headers',
  cookie: 'cookies',
  query: 'query',
  param: 'params',
  json: 'json',
  form: 'formData',
};

// `valid('header')` read as the name of the input it validated, or undefined for another call.
function validTargetName(call: CallExpression): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'valid') return;
  const target = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  const name = target && ts.isStringLiteralLike(target) ? target.text : undefined;
  return (name !== undefined && Object.hasOwn(honoValidTargets, name) ? honoValidTargets[name] : undefined) ?? '';
}

// The member and call names read from the request root down to `node`: `req.query.next` gives
// `query, next`, `c.req.header('x')` gives `req, header`, `getCookie(event, 'x')` gives `getCookie`.
function accessNames(node: Node): string[] {
  const value = ts.skipOuterExpressions(node);
  if (ts.isPropertyAccessExpression(value)) return [...accessNames(value.expression), value.name.text];
  if (ts.isElementAccessExpression(value)) {
    const key = ts.skipOuterExpressions(value.argumentExpression);
    return [...accessNames(value.expression), ...(ts.isStringLiteralLike(key) ? [key.text] : [])];
  }
  if (ts.isCallExpression(value)) {
    const callee = ts.skipOuterExpressions(value.expression);
    const validated = validTargetName(value);
    if (validated !== undefined && ts.isPropertyAccessExpression(callee))
      return [...accessNames(callee.expression), validated];
    return ts.isIdentifier(callee) ? [callee.text] : accessNames(callee);
  }
  return [];
}

// `const { query: { next } } = req`: the request member names above the bound value, outermost first.
function bindingNames(element: BindingElement): string[] {
  const names: string[] = [];
  let current: Node = element;
  while (ts.isBindingElement(current)) {
    const key = current.propertyName ?? current.name;
    if (ts.isIdentifier(key) || ts.isStringLiteralLike(key)) names.unshift(key.text);
    current = current.parent.parent;
  }
  return ts.isVariableDeclaration(current) && current.initializer
    ? [...accessNames(current.initializer), ...names]
    : names;
}

// A NestJS source is labelled with its decorator's exported name, whatever it is imported as.
const decoratorLabel = /^@(\w+)\(/;

// A whole parameter source: a NestJS decorator names its input; the others (a server action's form,
// GraphQL arguments, a socket message) carry what the client sent as the body.
function parameterKind(label: string): RequestInputKind {
  return ownKind(decoratorLabel.exec(label)?.[1]) ?? 'body';
}

// A socket event payload comes from a client that opened the app's own socket, usually after login; a link or a
// cross-site form cannot send one, so it is a `message`, not a `body`.
function parameterSourceKind(parameter: ParameterDeclaration, label: string): RequestInputKind {
  const fn = parameter.parent;
  const socket = ts.isFunctionLike(fn) && socketSource(parameter, fn, fn.parameters.indexOf(parameter));
  return socket && 'taint' in socket ? 'message' : parameterKind(label);
}

function sourceNames(source: Node): string[] | undefined {
  if (ts.isBindingElement(source)) return bindingNames(source);
  if (ts.isPropertyAccessExpression(source) || ts.isElementAccessExpression(source) || ts.isCallExpression(source))
    return accessNames(source);
}

/**
 * The kind of request input a trace starts at, or undefined when its source is not one Loadwise
 * can name. The first name with a known kind decides, so `req.query.headers` is a parameter.
 */
export function requestInputKind(trace: TraceSource): RequestInputKind | undefined {
  return classifiedSource(trace)?.kind;
}

// The kind of a trace's source and whether the name that decided it is the last one read.
function classifiedSource(trace: TraceSource): { kind: RequestInputKind; whole: boolean } | undefined {
  if (trace.sourceKind !== 'request') return;
  const source = trace.sourceNode;
  if (ts.isParameter(source)) return { kind: parameterSourceKind(source, trace.label), whole: false };
  const names = sourceNames(source) ?? [];
  const index = names.findIndex((name) => ownKind(name) !== undefined);
  const kind = ownKind(names[index]);
  return kind && { kind, whole: index === names.length - 1 };
}

/**
 * `req.url`, `req.originalUrl`, `ctx.path`: the request target itself. A browser always sends it as a
 * path on the site it asked, so only a client that writes its own absolute-form request line, not a
 * link, can make it name another host.
 */
export function isRequestTarget(trace: TraceSource): boolean {
  const source = classifiedSource(trace);
  return source?.kind === 'url' && source.whole;
}

/** The URL, a query or route parameter, or the body: what a link or a cross-site form can set. */
export function isThirdPartyControllable(trace: TraceSource): boolean {
  const kind = requestInputKind(trace);
  return kind !== undefined && thirdPartyKinds.has(kind);
}

export { parameterSource, nestSource, h3SourceCall, honoContext };
