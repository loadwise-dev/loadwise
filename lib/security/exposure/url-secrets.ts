// secret-in-url-query: a credential is read from, or sent in, a URL query string.
import { ts } from '../../shared/analysis/compiler.js';
import { hasScopedLinkToken } from './link-token.js';
import { hasFunctionBody } from '../../performance/analysis/function-kinds.js';
import { enclosingRequestHandler, isRequestHandler } from '../../performance/request/request-handlers.js';
import { frameworkHandlerKind, isKoaRegistration } from '../../performance/request/framework-request-handlers.js';
import { inputPath, isFrameworkRequestInput } from '../../performance/request/request-input-frameworks.js';
import {
  constInitializer,
  effectiveProperty,
  outermostExpression,
  referencesOf,
} from '../../shared/analysis/ast-semantics.js';
import { declaredTypeImport, libraryCall } from '../bindings.js';
import { bindingScopeOf } from '../lexical-declaration.js';
import { nestSource, parameterSource } from '../taint/sources.js';
import { unwrap, nameText, methodName, objectLiteralOf, findProperty } from './literals.js';
import type { BindingElement, CallExpression, Expression, Identifier, Node, ParameterDeclaration } from 'typescript';
import type { RequestHandlerFunction } from '../../performance/types/request-handler.js';
import type { CheckerAdapter, SecurityRuleContext, TaintField } from '../../shared/types.js';

const ruleId = 'secret-in-url-query';
const message =
  'A credential is passed in a URL query string, so it ends up in access logs, browser history and the Referer header. Send it in a header or the request body.';
const linkTokenReason =
  'Single-use link tokens (reset, verify, invite, unsubscribe) are normally carried in the URL. Confirm this is not a long-lived credential.';
const browserLinkMessage =
  'A query token in a download or authorization handler can leak through logs and browser history. Use a narrowly scoped, short-lived token if a link is required.';
const thirdPartyReason =
  'Some third-party APIs (for example Google Maps or the Meta Graph API) document their key in the query string. Restrict the key to your domain or IP.';
// Compared after lower-casing and dropping `_` and `-`, so `api_key`, `apiKey` and `api-key` match
// alike.
const credentialNames = new Set([
  'password',
  'passwd',
  'pwd',
  'secret',
  'clientsecret',
  'apikey',
  'accesstoken',
  'authtoken',
  'token',
]);
const linkTokenHandlerPattern = /reset|verif|confirm|invit|unsubscribe|activat|magic|redeem/i;
const expiryNames = new Set(['expires', 'expiry', 'exp']);
const bodyMethods = new Set(['post', 'put', 'patch', 'postForm', 'putForm', 'patchForm']);
const requestFunctions = new Set(['fetch', 'axios', 'got', 'ky', 'get', ...bodyMethods, 'delete', 'head', 'request']);
const thirdPartyHostPattern =
  /googleapis\.com|maps\.google|mapbox\.com|openweathermap\.org|graph\.(?:facebook|instagram)\.com|graph\.threads\.net/i;
const queryNamePattern = /[?&]([\w-]+)=$/;
const searchParamsReaders = new Set(['get', 'getAll']);
const maxQueryAliasDepth = 6;
const annotatedQueryRequest: TaintField = { fields: { query: { taint: 'whole' } } };
const koaQueryRequest: TaintField = { fields: { ...annotatedQueryRequest.fields, request: annotatedQueryRequest } };
const expressMethods = new Set(['use', 'all', 'get', 'post', 'put', 'patch', 'delete', 'head', 'options']);

function normalize(name: string) {
  return name.toLowerCase().replaceAll(/[_-]/g, '');
}

function isCredentialName(name: string) {
  return credentialNames.has(normalize(name));
}

// Exports a file-based router (Next.js, Remix, SvelteKit) serves from the file itself.
const fileRouteExports = new Set(['loader', 'action', 'GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']);

const isExported = (node: Node) =>
  ts.canHaveModifiers(node) && (ts.getModifiers(node) ?? []).some(({ kind }) => kind === ts.SyntaxKind.ExportKeyword);

// The handler is a top-level route export, so its file is the route and the file name says what it
// serves. Any other handler (an Express or Nest route in a controller file) has its own route.
function isFileRouteExport(handler: Node): boolean {
  if (ts.isFunctionDeclaration(handler) && ts.isSourceFile(handler.parent))
    return isExported(handler) && handler.name !== undefined && fileRouteExports.has(handler.name.text);
  const declaration = handler.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== handler) return false;
  const statement = declaration.parent.parent;
  return (
    ts.isIdentifier(declaration.name) &&
    fileRouteExports.has(declaration.name.text) &&
    ts.isVariableStatement(statement) &&
    ts.isSourceFile(statement.parent) &&
    isExported(statement)
  );
}

// The handler's name, decorators, route path and, for a file-based route (Remix `invite-accept.tsx`),
// its file name: the words that say what a `token` parameter is for.
function handlerPurposeText(handler: Node) {
  const fileName = isFileRouteExport(handler) ? (handler.getSourceFile().fileName.split('/').at(-1) ?? '') : '';
  const parts = [(ts.isFunctionLike(handler) ? handler.name?.getText() : undefined) ?? '', fileName];
  if (ts.isMethodDeclaration(handler)) for (const modifier of handler.modifiers ?? []) parts.push(modifier.getText());
  const route = ts.isCallExpression(handler.parent) ? handler.parent.arguments[0] : undefined;
  if (route && ts.isStringLiteralLike(route)) parts.push(route.text);
  return parts.join(' ');
}

function queryField(node: Node): { name: string; receiver: Expression } | undefined {
  if (ts.isPropertyAccessExpression(node)) return { name: node.name.text, receiver: node.expression };
  if (ts.isElementAccessExpression(node) && ts.isStringLiteralLike(node.argumentExpression))
    return { name: node.argumentExpression.text, receiver: node.expression };
}

type AdonisSource = 'context' | 'request';

function adonisRequestSource(
  expression: Expression,
  parameter: ParameterDeclaration,
  checker: CheckerAdapter,
  seen = new Set<Node>(),
): AdonisSource | undefined {
  const value = unwrap(expression);
  if (ts.isPropertyAccessExpression(value) && value.name.text === 'request') {
    if (adonisRequestSource(value.expression, parameter, checker, seen) === 'context') return 'request';
    return;
  }
  if (!ts.isIdentifier(value)) return;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (declaration === parameter) return 'context';
  if (!declaration || seen.has(declaration)) return;
  seen.add(declaration);
  if (ts.isBindingElement(declaration)) return adonisRequestFromBinding(declaration, parameter, checker, seen);
  if (ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const && declaration.initializer)
    return adonisRequestSource(declaration.initializer, parameter, checker, seen);
}

function adonisRequestFromBinding(
  declaration: BindingElement,
  parameter: ParameterDeclaration,
  checker: CheckerAdapter,
  seen: Set<Node>,
): AdonisSource | undefined {
  if (!ts.isObjectBindingPattern(declaration.parent) || declaration.initializer || declaration.dotDotDotToken) return;
  if (nameText(declaration.propertyName ?? declaration.name) !== 'request') return;
  const owner = declaration.parent.parent;
  if (owner === parameter) return 'request';
  if (seen.has(owner)) return;
  seen.add(owner);
  if (
    ts.isVariableDeclaration(owner) &&
    owner.parent.flags & ts.NodeFlags.Const &&
    owner.initializer &&
    adonisRequestSource(owner.initializer, parameter, checker, seen) === 'context'
  )
    return 'request';
}

function isAdonisQuery(call: CallExpression, parameter: ParameterDeclaration, checker: CheckerAdapter): boolean {
  const callee = unwrap(call.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'qs' &&
    adonisRequestSource(callee.expression, parameter, checker) === 'request'
  );
}

function isH3Query(call: CallExpression, handler: RequestHandlerFunction, parameter: ParameterDeclaration): boolean {
  const path = inputPath(call);
  return (
    path?.segments.join('.') === 'getQuery()' &&
    bindingScopeOf(path.root) === handler &&
    isFrameworkRequestInput(handler, parameter, call)
  );
}

function declaredQueryRequest(parameter: ParameterDeclaration, checker: CheckerAdapter): TaintField | undefined {
  if (parameter.parent.parameters[0] !== parameter || !ts.isIdentifier(parameter.name)) return;
  const type = declaredTypeImport(parameter.name, checker);
  if (type?.module === 'next' && type.exported === 'NextApiRequest') return annotatedQueryRequest;
  if ((type?.module === 'express' || type?.module === '@hapi/hapi') && type.exported === 'Request')
    return annotatedQueryRequest;
  if (type?.module === 'fastify' && type.exported === 'FastifyRequest') return annotatedQueryRequest;
  if (type?.module === 'koa' && (type.exported === 'Context' || type.exported === 'ParameterizedContext'))
    return koaQueryRequest;
  if ((type?.module === '@koa/router' || type?.module === 'koa-router') && type.exported === 'RouterContext')
    return koaQueryRequest;
  const callback = parameter.parent;
  const variable = callback.parent;
  if (!ts.isVariableDeclaration(variable) || variable.initializer !== callback || !ts.isIdentifier(variable.name))
    return;
  const binding = declaredTypeImport(variable.name, checker);
  if (binding?.module === 'express' && binding.exported === 'RequestHandler') return annotatedQueryRequest;
}

// Framework registrations can establish a query-bearing request even without installed typings.
function registeredQueryRequest(handler: RequestHandlerFunction, checker: CheckerAdapter): TaintField | undefined {
  if (frameworkHandlerKind(handler) === 'koa' || isKoaRegistration(handler)) return koaQueryRequest;
  const parent = handler.parent;
  const option = ts.isMethodDeclaration(handler)
    ? handler
    : ts.isPropertyAssignment(parent) && parent.initializer === handler
      ? parent
      : undefined;
  const configuration = option?.parent;
  const hapiHandler =
    configuration && ts.isObjectLiteralExpression(configuration) && option && nameText(option.name) === 'handler';
  const call = hapiHandler ? configuration.parent : parent;
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return;
  const receiver = unwrap(call.expression.expression);
  const factory = ts.isIdentifier(receiver) ? constInitializer(receiver, checker) : receiver;
  if (!factory || !ts.isCallExpression(factory)) return;
  const binding = libraryCall(factory, { checker });
  if (
    binding?.module === '@hapi/hapi' &&
    (binding.method === 'server' || binding.exported === 'server') &&
    hapiHandler &&
    call.expression.name.text === 'route' &&
    call.arguments.some((argument) => argument === configuration)
  )
    return annotatedQueryRequest;
  if (
    binding?.module === 'express' &&
    (binding.exported === 'Router' ||
      (binding.exported === 'default' && (!binding.method || binding.method === 'Router'))) &&
    expressMethods.has(call.expression.name.text) &&
    call.arguments.some((argument) => argument === handler)
  )
    return annotatedQueryRequest;
}

function queryAliasInitializer(identifier: Identifier, handler: RequestHandlerFunction, checker: CheckerAdapter) {
  const immutable = constInitializer(identifier, checker);
  if (immutable) return immutable.getSourceFile() === identifier.getSourceFile() ? immutable : undefined;
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !declaration.initializer ||
    !ts.isVariableDeclarationList(declaration.parent) ||
    !(declaration.parent.flags & ts.NodeFlags.Let) ||
    declaration.getSourceFile() !== identifier.getSourceFile() ||
    declaration.end > identifier.pos ||
    !handler.body
  )
    return;
  const reassigned = referencesOf(identifier, handler.body, checker).some((reference) =>
    ts.isAssignmentTarget(outermostExpression(reference)),
  );
  if (!reassigned) return declaration.initializer;
}

function queryRequestMember(
  expression: Expression,
  handler: RequestHandlerFunction,
  checker: CheckerAdapter,
  aliasDepth = 0,
  allowAliases = true,
): TaintField | undefined {
  const value = unwrap(expression);
  if (ts.isIdentifier(value)) {
    const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
    if (declaration && ts.isParameter(declaration)) {
      if (declaration.parent !== handler) return;
      const injected = nestSource(declaration, checker);
      if (injected !== undefined) return injected?.container;
      if (handler.parameters[0] !== declaration) return;
      const proven = declaredQueryRequest(declaration, checker) ?? registeredQueryRequest(handler, checker);
      if (proven) return proven;
      if (
        declaration.type &&
        declaration.type.kind !== ts.SyntaxKind.AnyKeyword &&
        declaration.type.kind !== ts.SyntaxKind.UnknownKeyword
      )
        return;
      return parameterSource(declaration, checker)?.container;
    }
    const initializer =
      allowAliases && aliasDepth < maxQueryAliasDepth ? queryAliasInitializer(value, handler, checker) : undefined;
    return initializer && queryRequestMember(initializer, handler, checker, aliasDepth + 1, allowAliases);
  }
  const field = queryField(value);
  if (!field || (field.name !== 'request' && field.name !== 'query')) return;
  return queryRequestMember(field.receiver, handler, checker, aliasDepth, allowAliases)?.fields?.[field.name];
}

function isQueryObject(
  expression: Expression,
  handler: RequestHandlerFunction,
  checker: CheckerAdapter,
  allowAliases = true,
): boolean {
  const value = unwrap(expression);
  const kind = frameworkHandlerKind(handler);
  if (kind !== 'h3' && kind !== 'adonis')
    return queryRequestMember(value, handler, checker, 0, allowAliases)?.taint === 'whole';
  const parameter = handler.parameters[0];
  if (!parameter || !ts.isCallExpression(value)) return false;
  return kind === 'h3' ? isH3Query(value, handler, parameter) : isAdonisQuery(value, parameter, checker);
}

// True when the handler reads an expiry query value: `@Query('expires')`, `searchParams.get('exp')`,
// `req.query.expires` or `req.query['expiry']`. Other mentions of the word do not count.
function readsExpiryQuery(handler: RequestHandlerFunction, checker: CheckerAdapter) {
  const isExpiryLiteral = (node: Node | undefined) =>
    node !== undefined && ts.isStringLiteralLike(node) && expiryNames.has(node.text);
  const visit = (node: Node): boolean => {
    // A nested function reads its own request, not the handler's, so its expiry reads do not count.
    if (node !== handler && ts.isFunctionLike(node)) return false;
    if (ts.isCallExpression(node)) {
      const callee = unwrap(node.expression);
      const isQueryDecorator = ts.isIdentifier(callee) && callee.text === 'Query';
      const isSearchParamsRead =
        ts.isPropertyAccessExpression(callee) &&
        searchParamsReaders.has(callee.name.text) &&
        unwrap(callee.expression).getText().endsWith('searchParams');
      if ((isQueryDecorator || isSearchParamsRead) && isExpiryLiteral(node.arguments[0])) return true;
    }
    const field = queryField(node);
    if (
      field &&
      expiryNames.has(field.name) &&
      !isWriteOnly(node) &&
      isQueryObject(field.receiver, handler, checker, false)
    )
      return true;
    return ts.forEachChild(node, visit) ?? false;
  };
  return visit(handler);
}

function isResponseParameter(expression: Expression, handler: RequestHandlerFunction, checker: CheckerAdapter) {
  if (!ts.isIdentifier(expression)) return false;
  const parameter = checker.getSymbolAtLocation(expression)?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || parameter.parent !== handler) return false;
  const type = declaredTypeImport(expression, checker);
  return type?.module === 'express' && type.exported === 'Response';
}

function browserResponse(handler: RequestHandlerFunction, checker: CheckerAdapter) {
  if (!ts.isMethodDeclaration(handler) || !handler.body) return;
  const get = ts
    .getDecorators(handler)
    ?.map((decorator) => decorator.expression)
    .find(
      (expression): expression is CallExpression =>
        ts.isCallExpression(expression) &&
        ts.isIdentifier(expression.expression) &&
        expression.expression.text === 'Get',
    );
  if (!get) return;
  const route = get.arguments[0];
  const authorization = route && ts.isStringLiteralLike(route) && /(?:^|\/)authorize\/?$/i.test(route.text);
  const visit = (node: Node): 'redirect' | 'download' | undefined => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      const { name, expression } = node.expression;
      const browserAction =
        name.text === 'attachment' || name.text === 'download' || (authorization && name.text === 'redirect');
      if (browserAction && isResponseParameter(expression, handler, checker))
        return name.text === 'redirect' ? 'redirect' : 'download';
    }
    return ts.forEachChild(node, visit);
  };
  return visit(handler.body);
}

function incomingReason(handler: RequestHandlerFunction, credentialName: string, checker: CheckerAdapter) {
  if (normalize(credentialName) !== 'token') return;
  if (linkTokenHandlerPattern.test(handlerPurposeText(handler)) || readsExpiryQuery(handler, checker))
    return linkTokenReason;
}

function reportIncoming(
  node: Node,
  credentialName: string,
  context: SecurityRuleContext,
  handler = enclosingRequestHandler(node),
) {
  if (!isCredentialName(credentialName) || !handler) return;
  const reason = incomingReason(handler, credentialName, context.checker);
  const browserLink = !reason && normalize(credentialName) === 'token' && browserResponse(handler, context.checker);
  const scoped =
    browserLink &&
    handler.body &&
    ts.isBlock(handler.body) &&
    hasScopedLinkToken(node, handler.body, browserLink, context.checker);
  context.report(
    node,
    ruleId,
    browserLink ? browserLinkMessage : message,
    scoped
      ? 'The handler checks a download purpose or looks up a resource-bound link with an expiry setting. Confirm that the token is short-lived and narrowly scoped.'
      : reason,
  );
}

function isWriteOnly(node: Node): boolean {
  const target = outermostExpression(node);
  const parent = target.parent;
  return (
    ts.isDeleteExpression(parent) ||
    (ts.isBinaryExpression(parent) && parent.left === target && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken)
  );
}

function checkFieldAccess(node: Node, context: SecurityRuleContext) {
  const field = queryField(node);
  if (!field || !isCredentialName(field.name) || isWriteOnly(node)) return;
  for (let candidate = node.parent; candidate; candidate = candidate.parent) {
    if (!hasFunctionBody(candidate)) continue;
    const { checker } = context;
    const handler: RequestHandlerFunction = candidate;
    if (
      !isRequestHandler(candidate) &&
      !(handler.parameters[0] && declaredQueryRequest(handler.parameters[0], checker)) &&
      !registeredQueryRequest(handler, checker)
    )
      continue;
    if (isQueryObject(field.receiver, handler, checker)) {
      reportIncoming(node, field.name, context, handler);
      return;
    }
  }
}

// `@Query('password') password: string` on a controller parameter.
function checkQueryDecorator(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  const [name] = call.arguments;
  if (!ts.isIdentifier(callee) || callee.text !== 'Query' || !name || !ts.isStringLiteralLike(name)) return;
  const decorator = call.parent;
  if (!ts.isDecorator(decorator) || !ts.isParameter(decorator.parent)) return;
  reportIncoming(call, name.text, context);
}

// `url.searchParams.get('token')` inside a request handler.
function checkSearchParamsRead(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  const [name] = call.arguments;
  if (!ts.isPropertyAccessExpression(callee) || !searchParamsReaders.has(callee.name.text)) return;
  if (!name || !ts.isStringLiteralLike(name)) return;
  const receiver = unwrap(callee.expression);
  const receiverName = ts.isPropertyAccessExpression(receiver) ? receiver.name.text : receiver.getText();
  if (receiverName === 'searchParams') reportIncoming(call, name.text, context);
}

function isLiteralValue(expression: Expression) {
  const node = unwrap(expression);
  return ts.isStringLiteralLike(node) || ts.isNumericLiteral(node);
}

// The URL as alternating pieces: literal text, then an expression, so `?token=${x}` and `'?token='
// + x` read alike.
interface TextPiece {
  text: string;
  value?: undefined;
}

interface ValuePiece {
  value: Expression;
  text?: undefined;
}

type UrlPiece = TextPiece | ValuePiece;

function urlPieces(expression: Expression): UrlPiece[] {
  const node = unwrap(expression);
  if (ts.isTemplateExpression(node)) {
    const pieces: UrlPiece[] = [{ text: node.head.text }];
    for (const span of node.templateSpans) pieces.push({ value: span.expression }, { text: span.literal.text });
    return pieces;
  }
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken)
    return [...urlPieces(node.left), ...urlPieces(node.right)];
  return ts.isStringLiteralLike(node) ? [{ text: node.text }] : [{ value: node }];
}

// True when a non-literal value follows `?name=` or `&name=` for a credential name in the URL text.
function hasCredentialInUrl(urlExpression: Expression) {
  let precedingText = '';
  for (const piece of urlPieces(urlExpression)) {
    if (piece.text !== undefined) {
      precedingText += piece.text;
      continue;
    }
    const name = queryNamePattern.exec(precedingText)?.[1];
    if (name && !isLiteralValue(piece.value) && isCredentialName(name)) return true;
    precedingText += ' ';
  }
  return false;
}

function hasCredentialInParams(optionsExpression: Expression, key: 'params' | 'searchParams', checker: CheckerAdapter) {
  const options = objectLiteralOf(optionsExpression, checker);
  const params = options && objectLiteralOf(findProperty(options, key)?.value, checker);
  if (!params) return false;
  return params.properties.some((property) => {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return false;
    const name = nameText(property.name);
    if (!name || !isCredentialName(name)) return false;
    const effective = effectiveProperty(params, name, {
      checker,
      resolveSpread: (value) => objectLiteralOf(value, checker),
    });
    if (!effective || effective === 'unknown') return false;
    return (
      ts.isShorthandPropertyAssignment(effective) ||
      (ts.isPropertyAssignment(effective) && !isLiteralValue(effective.initializer))
    );
  });
}

function requestFunctionName(call: CallExpression) {
  const callee = unwrap(call.expression);
  const name = ts.isIdentifier(callee) ? callee.text : methodName(call);
  return name !== undefined && requestFunctions.has(name) ? name : undefined;
}

function usesSearchParams(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  const receiver = ts.isPropertyAccessExpression(callee) ? unwrap(callee.expression) : callee;
  const client = context.libraryCall(call)?.module ?? (ts.isIdentifier(receiver) ? receiver.text : undefined);
  return client === 'got' || client === 'ky';
}

// `fetch(`${base}?api_key=${key}`)`, `axios.get(url, { params: { api_key: key } })`.
function checkOutgoingRequest(call: CallExpression, context: SecurityRuleContext) {
  const name = requestFunctionName(call);
  if (!name) return;
  const target = call.arguments[0];
  if (!target) return;
  const searchParams = usesSearchParams(call, context);
  const options = call.arguments[!searchParams && bodyMethods.has(name) ? 2 : 1];
  const paramsCandidate = unwrap(options ?? target);
  const canHaveParams = ts.isObjectLiteralExpression(paramsCandidate) || ts.isIdentifier(paramsCandidate);
  if (
    !hasCredentialInUrl(target) &&
    (!canHaveParams ||
      !hasCredentialInParams(paramsCandidate, searchParams ? 'searchParams' : 'params', context.checker))
  )
    return;
  const thirdParty = thirdPartyHostPattern.test(call.getText());
  context.report(call, ruleId, message, thirdParty ? thirdPartyReason : undefined);
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  checkQueryDecorator(call, context);
  checkSearchParamsRead(call, context);
  checkOutgoingRequest(call, context);
}

export { checkCall, checkFieldAccess };
