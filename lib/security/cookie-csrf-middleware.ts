// Recognizes what middleware mounted ahead of a cookie-authenticated route does: package cookie, session and CSRF
// middleware by import, and project middleware by what it reads from the request or what its factory returns.
import { importedFrom } from './bindings.js';
import { returnedRouter } from './express-router-factories.js';
import { returnedValues } from './request-forgery/upload-client-names.js';
import { constantDeclaration } from './request-forgery/shared.js';
import { isProjectSource } from './taint/summaries.js';
import { ts } from '../performance/engine/compiler.js';
import { walkNodes } from '../reliability/walk.js';
import { effectiveProperty, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type {
  ArrowFunction,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Identifier,
  Node,
  ObjectLiteralExpression,
} from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';

const cookies = new Set(['cookie-parser', 'express-session', 'cookie-session', '@fastify/session', '@fastify/cookie']);

function ownValue(object: ObjectLiteralExpression, key: string) {
  const property = effectiveProperty(object, key, { guardSpreadGetters: true });
  return property && property !== 'unknown' && ts.isPropertyAssignment(property)
    ? unwrapExpression(property.initializer)
    : undefined;
}

function strictCookie(options: Expression | undefined, sessionModule: string) {
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  const cookie = sessionModule === 'cookie-session' ? options : ownValue(options, 'cookie');
  const value = cookie && ts.isObjectLiteralExpression(cookie) && ownValue(cookie, 'sameSite');
  return !!value && ts.isStringLiteralLike(value) && value.text.toLowerCase() === 'strict';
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

// Request fields that route or identify a request but cannot show which site sent it.
const nonOriginRequestFields = new Set([
  'path',
  'method',
  'url',
  'originalUrl',
  'baseUrl',
  'params',
  'accountability',
  'user',
  'ip',
]);

// A handler can tell a cross-site request apart only through its headers, body, query or cookies, or by passing the
// whole request on. One that reads only routing fields or derived identity, such as an OAuth scope gate, cannot.
// A missing body or a destructured request parameter is not read, so it stays a possible check.
function mayVerifyOrigin(handler: MiddlewareFunction, context: SecurityRuleContext): boolean {
  const request = handler.parameters[0];
  if (!handler.body || !request || !ts.isIdentifier(request.name)) return true;
  const response = handler.parameters[1];
  const requestName = request.name.text;
  const responseName = response && ts.isIdentifier(response.name) ? response.name.text : undefined;
  let verifies = false;
  walkNodes(handler.body, (node) => {
    if (!ts.isIdentifier(node) || (node.text !== requestName && node.text !== responseName)) return;
    const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
    const access = node.parent;
    const requestViaResponse =
      response &&
      declaration === response &&
      ((ts.isPropertyAccessExpression(access) && access.expression === node && access.name.text === 'req') ||
        (ts.isElementAccessExpression(access) &&
          access.expression === node &&
          ts.isStringLiteralLike(access.argumentExpression) &&
          access.argumentExpression.text === 'req'));
    if (declaration !== request && !requestViaResponse) return;
    const requestValue = requestViaResponse ? access : node;
    const parent = requestValue.parent;
    if (ts.isPropertyAccessExpression(parent) && parent.name === requestValue) return;
    verifies = !(
      ts.isPropertyAccessExpression(parent) &&
      parent.expression === requestValue &&
      nonOriginRequestFields.has(parent.name.text)
    );
    return verifies;
  });
  return verifies;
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
  if (ts.isVariableDeclaration(declaration)) {
    if (!declaration.initializer) return 'unknown';
    if (!(declaration.parent.flags & ts.NodeFlags.Const)) return 'custom';
    const initializer = unwrapExpression(declaration.initializer);
    if (!called) return middlewareVerdict(initializer, context, depth + 1);
    if (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
      return functionVerdict(initializer, true, context, depth);
    // `const makeGuard = sameOrigin;` calls the aliased factory.
    if (ts.isIdentifier(initializer)) return referenceVerdict(initializer, true, context, depth + 1);
    // A factory built at runtime, such as `const makeGuard = buildFactory();`, cannot be read, so it may verify.
    return 'custom';
  }
  if (!ts.isFunctionDeclaration(declaration)) return 'unknown';
  // A factory that returns a router mounts routes, which `mountedFactories` follows instead.
  const router = returnedRouter(declaration, context.checker);
  if (router && isRouterDeclaration(router, context)) return 'passive';
  return functionVerdict(declaration, called, context, depth);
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
  middlewareKinds,
  middlewareVerdict,
  ownValue,
  reachableMiddleware,
  strictCookie,
};
export type { CsrfCoverage, MiddlewareKind };
