// Recognizes what middleware mounted ahead of a cookie-authenticated route does: package cookie, session and CSRF
// middleware by import, and project middleware by what it reads from the request or what its factory returns.
import { importedFrom } from './bindings.js';
import { constantText, memberKeyText } from './constant-text.js';
import { forwardedHandler } from './cookie-credentials.js';
import { returnedRouter } from './express-router-factories.js';
import { returnedValues } from './request-forgery/upload-client-names.js';
import { constantDeclaration, scopeOf } from './request-forgery/shared.js';
import { isProjectSource } from './taint/summaries.js';
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from '../reliability/walk.js';
import { effectiveProperty, forEachExecutedNode, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  ParameterDeclaration,
  VariableDeclaration,
} from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';

const cookies = new Set(['cookie-parser', 'express-session', 'cookie-session', '@fastify/session', '@fastify/cookie']);

function ownValue(object: ObjectLiteralExpression, key: string) {
  const property = effectiveProperty(object, key, { guardSpreadGetters: true });
  return property && property !== 'unknown' && ts.isPropertyAssignment(property)
    ? unwrapExpression(property.initializer)
    : undefined;
}

function sameSiteValue(options: Expression | undefined, sessionModule: string) {
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  // cookie-session and koa-session take the cookie attributes directly in their options.
  const cookie = ['cookie-session', 'koa-session'].includes(sessionModule) ? options : ownValue(options, 'cookie');
  const value = cookie && ts.isObjectLiteralExpression(cookie) && ownValue(cookie, 'sameSite');
  return value && ts.isStringLiteralLike(value) ? value.text.toLowerCase() : undefined;
}

function strictCookie(options: Expression | undefined, sessionModule: string) {
  return sameSiteValue(options, sessionModule) === 'strict';
}

// Lax cookies are withheld from cross-site requests that change state, so every checked route method is covered.
const laxReason =
  'The session cookie sets SameSite=Lax, which stops browsers sending it on cross-site POST, PUT, PATCH and DELETE requests; confirm no same-site origin (such as another subdomain) is untrusted.';

// Only a literal string counts, as for `strict`.
function laxCookie(options: Expression | undefined, sessionModule: string) {
  return sameSiteValue(options, sessionModule) === 'lax';
}

// A session middleware that visibly sets SameSite=Lax.
function laxSessionMiddleware(argument: Expression, context: SecurityRuleContext): boolean {
  const value = unwrapExpression(argument);
  if (!ts.isCallExpression(value)) return false;
  const binding = context.libraryCall(value);
  const method = binding?.method ?? binding?.exported;
  if (!binding?.module || !cookies.has(binding.module) || binding.module === 'cookie-parser') return false;
  return ['*', 'default'].includes(method ?? '') && laxCookie(value.arguments[0], binding.module);
}

// csrf-csrf and csrf-sync return their protection middleware inside a destructured result.
function destructuredProtection(identifier: Identifier, context: SecurityRuleContext) {
  const element = context.checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!element || !ts.isBindingElement(element) || element.dotDotDotToken) return;
  const declaration = element.parent.parent;
  const factory =
    ts.isObjectBindingPattern(element.parent) &&
    ts.isVariableDeclaration(declaration) &&
    declaration.parent.flags & ts.NodeFlags.Const &&
    declaration.initializer;
  if (!factory) return;
  const call = unwrapExpression(factory);
  if (!ts.isCallExpression(call)) return;
  const binding = context.libraryCall(call);
  const method = binding?.method ?? binding?.exported;
  const property = element.propertyName ?? element.name;
  const key = ts.isIdentifier(property) || ts.isStringLiteralLike(property) ? property.text : undefined;
  if (binding?.module === 'csrf-csrf' && method === 'doubleCsrf')
    return key === 'doubleCsrfProtection' ? 'csrf' : 'passive';
  if (binding?.module === 'csrf-sync' && method === 'csrfSync')
    return key === 'csrfSynchronisedProtection' ? 'csrf' : 'passive';
}

// Middleware in nested arrays shares the same chain and stops at the first terminal handler.
function* reachableMiddleware(argumentsList: readonly Expression[]): Iterable<Expression> {
  for (const argument of argumentsList) {
    const value = unwrapExpression(argument);
    if (ts.isArrayLiteralExpression(value)) yield* reachableMiddleware(value.elements);
    else yield value;
    if (endsChain(value)) break;
  }
}

function middlewareKinds(argument: Expression, context: SecurityRuleContext, method?: string): MiddlewareKind[] {
  const kinds: MiddlewareKind[] = [];
  for (const value of reachableMiddleware([argument])) {
    const verdict = middlewareFactory(value, context);
    if (verdict === 'cookie' || verdict === 'strict') kinds.push(verdict);
    if (csrfVerdict(verdict) && (!method || coversMethod(verdict, method))) kinds.push('csrf');
  }
  return kinds;
}

// csurf's default exclusions apply only to read methods. A supplied dynamic list may also exclude writes.
function csurfVerdict(option: Expression | undefined): MiddlewareVerdict {
  if (!option) return 'csrf';
  const options = unwrapExpression(option);
  if (!ts.isObjectLiteralExpression(options)) return 'custom';
  const property = effectiveProperty(options, 'ignoreMethods', { guardSpreadGetters: true });
  if (!property) return 'csrf';
  if (property === 'unknown' || !ts.isPropertyAssignment(property)) return 'custom';
  const ignored = unwrapExpression(property.initializer);
  if (!ts.isArrayLiteralExpression(ignored)) return 'custom';
  const excluded: string[] = [];
  for (const method of ignored.elements) {
    if (!ts.isStringLiteralLike(method)) return 'custom';
    excluded.push(method.text.toLowerCase());
  }
  return { excludedMethods: excluded };
}

// Recognize middleware factories by import and follow a local immutable middleware alias once.
function middlewareFactory(argument: Expression, context: SecurityRuleContext): MiddlewareVerdict | undefined {
  let value = unwrapExpression(argument);
  if (ts.isIdentifier(value)) {
    const initializer = constantDeclaration(value, context.checker)?.initializer;
    if (initializer) value = unwrapExpression(initializer);
  }
  if (ts.isIdentifier(value)) return destructuredProtection(value, context);
  if (!ts.isCallExpression(value)) return;
  const binding = context.libraryCall(value);
  const method = binding?.method ?? binding?.exported;
  if (!binding?.module) return;
  if (binding.module === 'csurf' && ['default', '*'].includes(method ?? '')) return csurfVerdict(value.arguments[0]);
  if (binding.module === 'lusca' && method === 'csrf') return 'csrf';
  if (!cookies.has(binding.module) || !['*', 'default'].includes(method ?? '')) return;
  if (binding.module !== 'cookie-parser' && strictCookie(value.arguments[0], binding.module)) return 'strict';
  return 'cookie';
}

type MiddlewareKind = 'cookie' | 'csrf' | 'strict';

type CsrfCoverage = 'csrf' | { excludedMethods: readonly string[] };

function csrfVerdict(verdict: MiddlewareVerdict | undefined): verdict is CsrfCoverage {
  return verdict === 'csrf' || typeof verdict === 'object';
}

function excludedMethods(verdict: CsrfCoverage): readonly string[] {
  return verdict === 'csrf' ? [] : verdict.excludedMethods;
}

function coversMethod(verdict: CsrfCoverage, method: string): boolean {
  return !excludedMethods(verdict).includes(method);
}

function isRouterDeclaration(declaration: Node, context: SecurityRuleContext): boolean {
  const initializer = ts.isVariableDeclaration(declaration) && declaration.initializer;
  const call = initializer && unwrapExpression(initializer);
  if (!call || !ts.isCallExpression(call)) return false;
  const binding = context.libraryCall(call);
  return binding?.module === 'express' && ['default', '*', 'Router'].includes(binding.method ?? binding.exported ?? '');
}

function importedRouter(argument: Expression, context: SecurityRuleContext) {
  if (!ts.isIdentifier(argument)) return;
  const symbol = context.checker.getSymbolAtLocation(argument);
  const binding = symbol?.declarations?.[0];
  if (!symbol || !binding || !ts.isImportClause(binding) || binding.isTypeOnly) return;
  const module = binding.parent.moduleSpecifier;
  if (!ts.isStringLiteralLike(module) || !module.text.startsWith('.')) return;
  const target = context.checker.getAliasedSymbol(symbol).valueDeclaration;
  return target && ts.isVariableDeclaration(target) && isRouterDeclaration(target, context) ? target : undefined;
}

// Bounds aliases and factories followed from a mounted middleware; a deeper chain counts as a possible check.
const maxMiddlewareFollowDepth = 4;

type MiddlewareFunction = FunctionDeclaration | ArrowFunction | FunctionExpression;

const requestInputStores = new Set(['headers', 'body', 'query', 'cookies', 'signedCookies']);
const originInputName = /^(?:origin|refer(?:er|rer)|sec-fetch-site|(?:x[-_])?_?[cx]srf(?:[-_]?token)?)$/i;

const expressBodyParsers = new Set(['json', 'raw', 'text', 'urlencoded']);

function feedsExpressBodyParser(request: Expression, context: SecurityRuleContext): boolean {
  const call = request.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== request) return false;
  const factory = unwrapExpression(call.expression);
  if (!ts.isCallExpression(factory)) return false;
  const binding = context.libraryCall(factory);
  return binding?.module === 'express' && expressBodyParsers.has(binding.method ?? binding.exported ?? '');
}

function originInputRead(request: Expression, context: SecurityRuleContext): boolean {
  const access = request.parent;
  if (!(ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) || access.expression !== request)
    return false;
  const field = memberKeyText(access, context.checker);
  if (!field) return false;
  if (originInputName.test(field)) return true;
  const consumer = access.parent;
  if ((field === 'get' || field === 'header') && ts.isCallExpression(consumer) && consumer.expression === access)
    return originInputName.test(constantText(consumer.arguments[0], context.checker) ?? '');
  return requestInputStores.has(field) && originStoreRead(consumer, access, context);
}

function originStoreRead(consumer: Node, store: Expression, context: SecurityRuleContext): boolean {
  if (ts.isVariableDeclaration(consumer) && consumer.initializer === store && ts.isObjectBindingPattern(consumer.name))
    return consumer.name.elements.some((element) => {
      const key = element.propertyName ?? element.name;
      return (
        !element.dotDotDotToken &&
        (ts.isIdentifier(key) || ts.isStringLiteralLike(key)) &&
        originInputName.test(key.text)
      );
    });
  return originInputName.test(memberKeyText(consumer, context.checker) ?? '');
}

function requestExpression(
  node: Identifier,
  request: ParameterDeclaration,
  response: ParameterDeclaration | undefined,
  context: SecurityRuleContext,
) {
  const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (declaration === request) return node;
  if (!response || declaration !== response) return;
  const access = node.parent;
  if (
    (ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) &&
    access.expression === node &&
    memberKeyText(access, context.checker) === 'req'
  )
    return access;
}

function deniesRequest(call: Node, response: ParameterDeclaration | undefined, context: SecurityRuleContext): boolean {
  if (!response || !ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  const { expression: receiver, name } = call.expression;
  if (name.text !== 'sendStatus' && name.text !== 'status') return false;
  const [code] = call.arguments;
  if (!code || !ts.isNumericLiteral(code)) return false;
  return (
    (code.text === '401' || code.text === '403') &&
    context.checker.getSymbolAtLocation(receiver)?.valueDeclaration === response
  );
}

function escapesCatch(node: Node, body: Node): boolean {
  for (let child = node; child !== body; child = child.parent) {
    const ancestor = child.parent;
    if (ts.isTryStatement(ancestor) && child === ancestor.tryBlock && ancestor.catchClause) return false;
  }
  return true;
}

function delegatedOriginCheck(call: CallExpression, requestValue: Expression, context: SecurityRuleContext): boolean {
  const helper = context.checker.getResolvedSignature(call)?.declaration;
  if (
    !helper ||
    !(ts.isFunctionDeclaration(helper) || ts.isFunctionExpression(helper) || ts.isArrowFunction(helper)) ||
    !helper.body ||
    !isProjectSource(helper.getSourceFile())
  )
    return false;
  if (ts.getCombinedModifierFlags(helper) & ts.ModifierFlags.Async && !ts.isAwaitExpression(call.parent)) return false;
  const request = helper.parameters[call.arguments.indexOf(requestValue)];
  if (!request || !ts.isIdentifier(request.name)) return false;
  return readsOriginAndThrows(helper.body, request, request.name.text, context);
}

function readsOriginAndThrows(
  body: Node,
  request: ParameterDeclaration,
  name: string,
  context: SecurityRuleContext,
): boolean {
  let readsOrigin = false;
  let rejects = false;
  forEachExecutedNode(body, (node) => {
    if (ts.isThrowStatement(node) && escapesCatch(node, body)) rejects = true;
    if (
      ts.isIdentifier(node) &&
      node.text === name &&
      context.checker.getSymbolAtLocation(node)?.valueDeclaration === request &&
      originInputRead(node, context)
    )
      readsOrigin = true;
  });
  return readsOrigin && rejects;
}

// Authentication and decoration also read request data. Contextualize a proven cookie scope only when the
// middleware reads verification input or delegates the request to a check that may reject it.
function mayVerifyOrigin(handler: MiddlewareFunction, context: SecurityRuleContext): boolean {
  const request = handler.parameters[0];
  if (!handler.body || !request || !ts.isIdentifier(request.name)) return true;
  const body = handler.body;
  const response = handler.parameters[1];
  const requestName = request.name.text;
  const responseName = response && ts.isIdentifier(response.name) ? response.name.text : undefined;
  let readsInput = false;
  let delegates = false;
  let rejects = false;
  walkNodes(handler.body, (node) => {
    if (deniesRequest(node, response, context)) rejects = true;
    if (!ts.isIdentifier(node) || (node.text !== requestName && node.text !== responseName)) return;
    const value = requestExpression(node, request, response, context);
    if (!value) return;
    if (originInputRead(value, context)) {
      readsInput = true;
      return true;
    }
    const parent = value.parent;
    if (!ts.isCallExpression(parent) || !parent.arguments.includes(value) || feedsExpressBodyParser(value, context))
      return;
    delegates = true;
    if (escapesCatch(parent, body) && delegatedOriginCheck(parent, value, context)) {
      readsInput = true;
      return true;
    }
  });
  return readsInput || (delegates && rejects);
}

// Packages whose middleware parses, logs, compresses or routes requests but never rejects a cross-site one.
const nonVerifyingPackages = new Set([
  'express',
  'body-parser',
  'pino-http',
  'morgan',
  'express-winston',
  'compression',
  'helmet',
]);

/**
 * What a mounted middleware is known to do. `custom` may verify requests, `passive` was read and cannot, and
 * `unknown` is package middleware or a shape that is not followed.
 */
type MiddlewareVerdict = CsrfCoverage | 'cookie' | 'strict' | 'custom' | 'passive' | 'unknown';

// Every path of a factory has to return CSRF protection to count as one; one that may verify keeps it possible.
function returnedVerdict(values: Expression[], context: SecurityRuleContext, depth: number): MiddlewareVerdict {
  // A factory with no readable return stays a possible check.
  if (!values.length) return 'custom';
  const verdicts = values.map((value) => {
    const verdict = middlewareVerdict(value, context, depth);
    // A returned conditional, `.bind()`, binding element or other package call cannot be read, so it may verify.
    return verdict === 'unknown' ? 'custom' : verdict;
  });
  if (verdicts.every(csrfVerdict)) return { excludedMethods: verdicts.flatMap(excludedMethods) };
  return verdicts.every((verdict) => verdict === 'passive') ? 'passive' : 'custom';
}

// A called factory mounts what it returns, so a logger factory returning `pinoHttp()` is package middleware and one
// returning `csurf()` is CSRF protection. Any other function is the handler itself.
function functionVerdict(fn: MiddlewareFunction, called: boolean, context: SecurityRuleContext, depth: number) {
  if (called) return returnedVerdict(returnedValues(fn), context, depth + 1);
  return mayVerifyOrigin(fn, context) ? 'custom' : 'passive';
}

function packageModule(value: Expression, context: SecurityRuleContext) {
  return ts.isCallExpression(value) ? context.libraryCall(value)?.module : importedFrom(value, context.checker)?.module;
}

// A non-inline middleware declared in the project, such as `app.use(requireSameOrigin)` or
// `app.use(sameOrigin())`, that may read where a request came from, so it may be a hand-written CSRF defence.
// Package middleware (`express.json()`, `rateLimit()`) and routers created by Express are not.
function middlewareVerdict(argument: Expression, context: SecurityRuleContext, depth = 0): MiddlewareVerdict {
  if (depth > maxMiddlewareFollowDepth) return 'custom';
  const value = unwrapExpression(argument);
  const recognized = middlewareFactory(value, context);
  if (recognized) return recognized;
  // Use the guarded callback when the wrapper demonstrably forwards the request to it.
  if (ts.isCallExpression(value) && value.arguments.length === 1) {
    const callback = forwardedHandler(value, context.checker);
    if (callback) return functionVerdict(callback, false, context, depth);
  }
  if (ts.isArrayLiteralExpression(value)) {
    const verdicts = [...reachableMiddleware(value.elements)].map((element) =>
      middlewareVerdict(element, context, depth),
    );
    const protections = verdicts.filter(csrfVerdict);
    if (protections.length)
      return {
        excludedMethods: excludedMethods(protections[0]).filter((method) =>
          protections.every((coverage) => !coversMethod(coverage, method)),
        ),
      };
    return (['custom', 'unknown'] as const).find((verdict) => verdicts.includes(verdict)) ?? 'passive';
  }
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return functionVerdict(value, false, context, depth);
  const module = packageModule(value, context);
  if (module && nonVerifyingPackages.has(module)) return 'passive';
  const called = ts.isCallExpression(value);
  const reference = unwrapExpression(called ? value.expression : value);
  if (!ts.isIdentifier(reference)) return 'unknown';
  return referenceVerdict(reference, called, context, depth);
}

// Resolves a mounted middleware name, or the factory it calls, to its project declaration.
function referenceVerdict(
  reference: Identifier,
  called: boolean,
  context: SecurityRuleContext,
  depth: number,
): MiddlewareVerdict {
  if (depth > maxMiddlewareFollowDepth) return 'custom';
  if (importedRouter(reference, context)) return 'passive';
  const symbol = context.checker.getSymbolAtLocation(reference);
  if (!symbol) return 'unknown';
  const imported = symbol.declarations?.some(
    (declaration) => ts.isImportClause(declaration) || ts.isImportSpecifier(declaration),
  );
  const declaration = (imported ? context.checker.getAliasedSymbol(symbol) : symbol).declarations?.[0];
  if (!declaration || !isProjectSource(declaration.getSourceFile())) return 'unknown';
  if (ts.isVariableDeclaration(declaration))
    return variableReferenceVerdict(reference, declaration, called, context, depth);
  if (!ts.isFunctionDeclaration(declaration)) return 'unknown';
  // A factory that returns a router mounts routes, which `mountedFactories` follows instead.
  const router = returnedRouter(declaration, context.checker);
  if (router && isRouterDeclaration(router, context)) return 'passive';
  return functionVerdict(declaration, called, context, depth);
}

function variableReferenceVerdict(
  reference: Identifier,
  declaration: VariableDeclaration,
  called: boolean,
  context: SecurityRuleContext,
  depth: number,
): MiddlewareVerdict {
  if (!declaration.initializer) return 'unknown';
  const initializer = unwrapExpression(declaration.initializer);
  const verdict = variableMiddlewareVerdict(initializer, called, context, depth);
  if (declaration.parent.flags & ts.NodeFlags.Const) {
    if (
      csrfVerdict(verdict) &&
      ts.isArrayLiteralExpression(initializer) &&
      !exclusiveReturnedArray(reference, declaration, context)
    )
      return 'custom';
    return verdict;
  }
  // A mutable initializer is evidence of possible protection only when its value could verify requests.
  return csrfVerdict(verdict) || verdict === 'custom' ? 'custom' : 'unknown';
}

// `const` fixes the binding. Only a locally created array with no other use keeps its original entries.
function exclusiveReturnedArray(
  reference: Identifier,
  declaration: VariableDeclaration,
  context: SecurityRuleContext,
): boolean {
  if (!ts.isReturnStatement(reference.parent)) return false;
  const scope = scopeOf(declaration);
  if (ts.isSourceFile(scope) || scopeOf(reference) !== scope) return false;
  let shared = false;
  walkNodes(scope, (node) => {
    if (node === reference || node === declaration.name || !ts.isIdentifier(node) || node.text !== reference.text)
      return;
    if (context.checker.getSymbolAtLocation(node)?.valueDeclaration === declaration) {
      shared = true;
      return true;
    }
  });
  return !shared;
}

function variableMiddlewareVerdict(
  initializer: Expression,
  called: boolean,
  context: SecurityRuleContext,
  depth: number,
): MiddlewareVerdict {
  if (!called) return middlewareVerdict(initializer, context, depth + 1);
  if (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    return functionVerdict(initializer, true, context, depth);
  if (ts.isIdentifier(initializer)) return referenceVerdict(initializer, true, context, depth + 1);
  // A factory built at runtime, such as `const makeGuard = buildFactory();`, cannot be read.
  return 'custom';
}

// An inline handler without a `next` parameter cannot pass control to later middleware.
// A rest parameter may forward `next`, so it is not treated as terminating.
function cannotContinueChain(argument: Expression) {
  const handler = unwrapExpression(argument);
  return (
    (ts.isArrowFunction(handler) || ts.isFunctionExpression(handler)) &&
    handler.parameters.length < 3 &&
    !handler.parameters.some((parameter) => parameter.dotDotDotToken)
  );
}

// An array argument ends the chain when any of its handlers cannot pass control onward.
function endsChain(argument: Expression): boolean {
  const value = unwrapExpression(argument);
  return ts.isArrayLiteralExpression(value) ? value.elements.some(endsChain) : cannotContinueChain(value);
}

export {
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
};
export type { CsrfCoverage, MiddlewareKind };
