// auth-route-without-rate-limit: a credential endpoint is registered with no rate limiter in sight.
import { workspaceScopedPath } from '../../shared/analysis/execution-context.js';
import { testRelativePath } from '../../performance/request/node-fs-context.js';
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import { trustedBindingAt, withBindingGuidance } from '../trusted-bindings.js';
import { unwrap, methodName, effectiveDataProperty, isTrue } from '../exposure/literals.js';

import type { CallExpression, Decorator, MethodDeclaration, Expression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { frameworkMiddlewareLimited } from './rate-limit-middleware.js';
import { credentialVerifier } from './credential-verification.js';

import {
  appliedInFile,
  chainAppliesLimiter,
  isLimiter,
  limiterIsConnected,
  limitedReceiver,
  receiverDeclaration,
  summarizeProgram,
} from './rate-limit-coverage.js';
import type { CheckerHolder } from './rate-limit-coverage.js';

const ruleId = 'auth-route-without-rate-limit';
const message =
  'This login or credential endpoint has no rate limit, so attackers can try passwords and one-time codes without end (brute force, credential stuffing). Limit attempts per IP and per account with express-rate-limit, @nestjs/throttler, @fastify/rate-limit, @upstash/ratelimit or @adonisjs/limiter. A limit enforced by a gateway, proxy or edge firewall is fine: dismiss this with a review comment.';
const elsewhereReason =
  'A rate-limit package is used in a module this route is connected to by imports; confirm it covers this route (a gateway or proxy limit is also fine).';
const setupRegistrationReason =
  'A public setup registration is normally closed by the application guard once the first account exists; confirm the guard does so.';
const conditionalLimiterReason =
  'A rate limiter covers this route only when a condition holds; confirm it is installed wherever the route is served (a gateway or proxy limit is also fine).';
const uncoveredLimiterReason =
  'A rate limiter is applied on the way to this route, but after the route or its router is registered, or on another path; confirm the route passes through a limiter (a gateway or proxy limit is also fine).';
const otherReceiverReason =
  'A rate limiter is applied to another app or router in this file; confirm this route passes through it (a gateway or proxy limit is also fine).';

// Adonis applies route and group middleware by chaining: `router.post(...).use(throttle)`.
const chainedMiddlewareMethods = new Set(['use', 'middleware']);
// Router mounts followed upwards from a route's router to an app that applies a limiter.

const credentialPath =
  /(?<![a-z])(?:login|sign-?in|auth\/token|token|register|sign-?up|forgot-?password|reset-?password|password\/reset|verify-otp|otp|2fa|mfa)(?![a-z])/i;
// A Nest handler on a compound `...-token` segment (`queue-token`) is a credential exchange only
// when it takes input; `/token` and `/auth/token` always are.
const standaloneTokenPath = /(?<![a-z-])token(?![a-z])/i;
const tokenExchangeReason =
  'This route exchanges a token, code or secret the application issued rather than accepting a password or a short code; confirm the credential it takes is single-use or high-entropy.';
// A token route that takes a password (an OAuth password grant) can still be brute forced.
const passwordInput = /pass(?:word|wd|phrase)/i;
const registrationMethods = new Set(['post', 'put', 'all']);
const nestMethodDecorators = new Set(['Post', 'Put', 'All']);
// Receivers that send requests rather than register routes.
const clientReceiver =
  /^(?:axios|https?|\w*client|api|request|agent|fetch|got|ky|superagent|supertest|cy|page|session)$/i;
const dataArgument = /^(?:body|data|payload|credentials|creds|params|form|user|dto)$/i;
const registeredTestSource = /(?:\.(?:test|spec)\.[cm]?[jt]sx?$|(?:^|\/)__tests__\/)/;
const nestGuardDecorator = /^@(?:Throttle\b|UseGuards\([^)]*(?:Throttl|RateLimit|Limiter))/;

function isHandler(argument: Expression) {
  const node = unwrap(argument);
  if (ts.isArrowFunction(node) || ts.isFunctionExpression(node) || ts.isPropertyAccessExpression(node)) return true;
  if (controllerTuple(node)) return true;
  return ts.isIdentifier(node) && !dataArgument.test(node.text);
}

// Adonis `[SessionController, 'store']`, where the controller is a class or a lazy
// `() => import('#controllers/session_controller')`.
function controllerTuple(node: Expression) {
  if (!ts.isArrayLiteralExpression(node) || node.elements.length !== 2) return;
  const [controller, method] = node.elements;
  if (!ts.isIdentifier(controller) || !ts.isStringLiteralLike(method)) return;
  return { controller, method: method.text };
}

function isDynamicImport(node: Node): node is CallExpression {
  return ts.isCallExpression(node) && node.expression.kind === ts.SyntaxKind.ImportKeyword;
}

function defaultExportedClass(source: SourceFile) {
  return source.statements.find(
    (statement) =>
      ts.isClassDeclaration(statement) &&
      statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.DefaultKeyword),
  );
}

function controllerClass(controller: Expression, checker: CheckerAdapter): Node | undefined {
  const declaration = receiverDeclaration(controller, checker);
  if (!declaration) return;
  if (ts.isClassDeclaration(declaration)) return declaration;
  if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  const lazy = unwrap(declaration.initializer);
  const body = ts.isArrowFunction(lazy) && !ts.isBlock(lazy.body) ? unwrap(lazy.body) : undefined;
  if (!body || !isDynamicImport(body) || !body.arguments[0]) return;
  const module = checker.getSymbolAtLocation(body.arguments[0])?.declarations?.[0];
  return module && ts.isSourceFile(module) ? defaultExportedClass(module) : undefined;
}

// The method an Adonis controller tuple names, when its class resolves.
function controllerMethod(handler: Expression, checker: CheckerAdapter) {
  const tuple = controllerTuple(unwrap(handler));
  const classNode = tuple && controllerClass(tuple.controller, checker);
  if (!classNode || !ts.isClassDeclaration(classNode)) return;
  return classNode.members.find(
    (member): member is MethodDeclaration =>
      ts.isMethodDeclaration(member) && ts.isIdentifier(member.name) && member.name.text === tuple.method,
  );
}

// A call inside `node` that runs a limiter: `ratelimit.limit(ip)`, `limiter.penalize(key, ...)`,
// `await checkRateLimit(request)`. Constructing a limiter with `new` enforces nothing.
function callsLimiter(node: Node, context: CheckerHolder): boolean {
  if (ts.isCallExpression(node) && isLimiter(node.expression, context)) return true;
  return ts.forEachChild(node, (child) => callsLimiter(child, context) || undefined) ?? false;
}

// `router.post(...).as('login').use(throttle)`: a limiter chained onto the call.
function chainedLimiter(call: CallExpression, context: CheckerHolder) {
  let current: Node = call;
  for (;;) {
    const access = current.parent;
    if (!access || !ts.isPropertyAccessExpression(access) || access.expression !== current) return false;
    const outer = access.parent;
    if (!outer || !ts.isCallExpression(outer) || outer.expression !== access) return false;
    if (
      chainedMiddlewareMethods.has(access.name.text) &&
      outer.arguments.some((argument) => isLimiter(argument, context))
    )
      return true;
    current = outer;
  }
}

// `router` from `@adonisjs/core/services/router`, whatever the handler's shape.
function isAdonisRouter(receiver: Expression, checker: CheckerAdapter) {
  return importedFrom(unwrap(receiver), checker)?.module.startsWith('@adonisjs/') === true;
}

// The route call or a `router.group(() => { ... })` around it chains a limiter.
function routeChainLimited(call: CallExpression, context: CheckerHolder) {
  if (chainedLimiter(call, context)) return true;
  for (let node: Node | undefined = call.parent; node; node = node.parent) {
    if (!ts.isArrowFunction(node) && !ts.isFunctionExpression(node)) continue;
    const group = node.parent;
    if (group && ts.isCallExpression(group) && methodName(group) === 'group' && chainedLimiter(group, context))
      return true;
  }
  return false;
}

function receiverName(receiver: Expression) {
  const node = unwrap(receiver);
  if (ts.isIdentifier(node)) return node.text;
  return ts.isPropertyAccessExpression(node) ? node.name.text : undefined;
}

function pathOf(argument: Expression | undefined) {
  const node = unwrap(argument);
  return node && ts.isStringLiteralLike(node) ? node.text : undefined;
}

// { path, handlers, receiver } of `app.post('/login', ...)` or `router.route('/login').post(...)`,
// else undefined.
interface RouteRegistration {
  path: string | undefined;
  handlers: Expression[];
  receiver: Expression;
}

function routeRegistration(call: CallExpression, context: SecurityRuleContext): RouteRegistration | undefined {
  const method = methodName(call);
  const callee = unwrap(call.expression);
  if (!method || !registrationMethods.has(method) || !ts.isPropertyAccessExpression(callee)) return;
  const receiver = unwrap(callee.expression);
  if (ts.isCallExpression(receiver)) {
    const routeCallee = unwrap(receiver.expression);
    if (methodName(receiver) !== 'route' || !ts.isPropertyAccessExpression(routeCallee)) return;
    return { path: pathOf(receiver.arguments[0]), handlers: [...call.arguments], receiver: routeCallee.expression };
  }
  const name = receiverName(receiver);
  if (!name || clientReceiver.test(name) || importedFrom(receiver, context.checker)?.module === 'axios') return;
  const [path, ...handlers] = call.arguments;
  return { path: pathOf(path), handlers, receiver };
}

function checkRoute(call: CallExpression, context: SecurityRuleContext) {
  const registration = routeRegistration(call, context);
  if (!registration?.path || !credentialPath.test(registration.path)) return;
  const { handlers } = registration;
  if (!handlers.length || !isHandler(handlers[handlers.length - 1])) return;
  if (handlers.some((handler) => isLimiter(handler, context)) || routeChainLimited(call, context)) return;
  const handler = handlers[handlers.length - 1];
  const controllerRoute = controllerTuple(unwrap(handler)) !== undefined;
  const adonisRoute = controllerRoute || isAdonisRouter(registration.receiver, context.checker);
  const method = controllerRoute ? controllerMethod(handler, context.checker) : undefined;
  if (method?.body && callsLimiter(method.body, context)) return;
  const binding =
    context.policy?.security?.trustedBindings?.length && !ts.isOptionalChain(call)
      ? handlers
          .slice(0, -1)
          .map((handler) => trustedBindingAt(handler, 'auth-route-middleware', context))
          .find((match) => match !== undefined)
      : undefined;
  const routeMessage = withBindingGuidance(
    message,
    binding,
    'is registered before the credential handler. Verify that it limits attempts for this route.',
  );
  const routeHandlers = method ? [...handlers, method] : handlers;
  reportUnlimited(call, context, {
    receiver: receiverDeclaration(registration.receiver, context.checker),
    routePath: registration.path,
    routeMessage,
    frameworkRoute: adonisRoute,
    pathReason: tokenExchangeReasonFor(registration.path, routeHandlers),
    handlers: routeHandlers,
  });
}

// Passwords, logins, reset requests and short codes can be guessed; a token route that takes none of them
// exchanges a credential the application issued.
function tokenExchangeReasonFor(routePath: string, handlers: readonly Node[]): string | undefined {
  if (!credentialPath.test(routePath) || directAuthPath.test(routePath)) return undefined;
  if (handlers.some((handler) => passwordInput.test(handler.getText()))) return undefined;
  return tokenExchangeReason;
}

// Silent when the route's own app or router applies a limiter. A limiter applied in another file
// cannot be tied to this route's app, so the text scan of those files still accepts it; one applied
// in this file covers something else. A Nest route has no receiver, and a global throttler guard
// covers every controller. A limit in framework middleware covers every file-routed or Adonis route.
interface UnlimitedReportOptions {
  receiver?: Node;
  /** The route's path on `receiver`, which a path-scoped limiter can cover. */
  routePath?: string;
  routeMessage?: string;
  frameworkRoute?: boolean;
  pathReason?: string;
  // The route's middleware and handler, searched for a credential check that confirms the finding.
  handlers?: readonly Node[];
}

function reportUnlimited(
  node: Node,
  context: SecurityRuleContext,
  {
    receiver,
    routePath,
    routeMessage = message,
    frameworkRoute = false,
    pathReason,
    handlers,
  }: UnlimitedReportOptions = {},
) {
  if (frameworkRoute && frameworkMiddlewareLimited(context.program)) return;
  const summary = summarizeProgram(context.program);
  const coverage = receiver && limitedReceiver(summary, receiver, node, routePath);
  if (coverage === 'covered') return;
  if (!receiver && summary.nestAppLimited) return;
  const fileName = node.getSourceFile().fileName;
  const limiterMissesRoute = receiver !== undefined && !coverage && chainAppliesLimiter(summary, receiver);
  if (
    coverage !== 'conditional' &&
    !limiterMissesRoute &&
    [...summary.appliedFiles].some((file) => !receiver || file !== fileName)
  )
    return;
  // Decided from the evidence alone; the settings keep a finding with a remaining reason contextual.
  const details = confirmedDetails(handlers, context);
  if (coverage === 'conditional') context.report(node, ruleId, routeMessage, conditionalLimiterReason, details);
  else if (limiterMissesRoute) context.report(node, ruleId, routeMessage, uncoveredLimiterReason, details);
  else if (summary.appliedFiles.has(fileName) || appliedInFile(summary, fileName))
    context.report(node, ruleId, routeMessage, otherReceiverReason, details);
  else if (limiterIsConnected(summary, fileName)) context.report(node, ruleId, routeMessage, elsewhereReason, details);
  else if (isSetupRegistration(node, context.checker))
    context.report(
      node,
      ruleId,
      'This registration endpoint has no visible rate limiter. Verify that it closes after initial setup.',
      setupRegistrationReason,
      details,
    );
  else context.report(node, ruleId, routeMessage, pathReason || undefined, details);
}

// A handler that verifies the submitted credentials is a brute-force target, so the finding is confirmed.
function confirmedDetails(handlers: readonly Node[] | undefined, context: SecurityRuleContext) {
  const verifier = handlers && credentialVerifier(handlers, context.checker);
  if (!verifier) return undefined;
  return {
    confidence: 'confirmed' as const,
    confidenceReason: `The handler verifies the submitted credentials (${verifier}) and no rate limiter covers the route.`,
  };
}

function decoratorsOf(node: Node) {
  return ts.canHaveDecorators(node) ? (ts.getDecorators(node) ?? []) : [];
}

function isSetupRegistration(node: Node, checker: CheckerAdapter) {
  if (!ts.isCallExpression(node) || !ts.isDecorator(node.parent)) return false;
  if (!/(?:^|[-/])(?:sign-?up|register)\/?$/i.test(pathOf(node.arguments[0]) ?? '')) return false;
  return decoratorsOf(node.parent.parent).some(({ expression }) => {
    if (!ts.isCallExpression(expression) || importedFrom(expression.expression, checker)?.exported !== 'Authenticated')
      return false;
    const options = unwrap(expression.arguments[0]);
    return (
      !!options &&
      ts.isObjectLiteralExpression(options) &&
      isTrue(effectiveDataProperty(options, 'public')?.value) &&
      isTrue(effectiveDataProperty(options, 'setup')?.value)
    );
  });
}

function hasNestLimiter(node: Node) {
  return decoratorsOf(node).some((decorator: Decorator) => nestGuardDecorator.test(decorator.getText()));
}

function controllerPath(classNode: Node) {
  for (const decorator of decoratorsOf(classNode)) {
    const expression = decorator.expression;
    if (
      ts.isCallExpression(expression) &&
      ts.isIdentifier(expression.expression) &&
      expression.expression.text === 'Controller'
    )
      return pathOf(expression.arguments[0]) ?? '';
  }
  return '';
}

const bodyLimiterCall = /\b\w*(?:rateLimit|throttl)\w*\s*\(/i;
const nestPermissionDecorator = /^@(?:RequirePermissions|Permissions|Roles)\b/;
const directAuthPath =
  /(?<![a-z])(?:login|sign-?in|register|sign-?up|forgot-?password|reset-?password|password\/reset|verify-otp|otp|2fa|mfa)(?![a-z])/i;
function hasPermissionDecorator(node: Node) {
  return decoratorsOf(node).some((decorator: Decorator) => nestPermissionDecorator.test(decorator.getText()));
}

function isNestCredentialPath(fullPath: string, method: MethodDeclaration) {
  if (!credentialPath.test(fullPath)) return false;
  return directAuthPath.test(fullPath) || standaloneTokenPath.test(fullPath) || method.parameters.length > 0;
}

// `@Post('login')` on a controller method.
function checkNestRoute(call: CallExpression, context: SecurityRuleContext) {
  const decorator = call.parent;
  const method = decorator.parent;
  const callee = unwrap(call.expression);
  if (!ts.isIdentifier(callee) || !nestMethodDecorators.has(callee.text)) return;
  if (importedFrom(callee, context.checker)?.module !== '@nestjs/common' || !ts.isMethodDeclaration(method)) return;
  const classNode = method.parent;
  const fullPath = `${controllerPath(classNode)}/${pathOf(call.arguments[0]) ?? ''}`;
  if (!isNestCredentialPath(fullPath, method) || hasNestLimiter(method) || hasNestLimiter(classNode)) return;
  if (method.body && bodyLimiterCall.test(method.body.getText())) return;
  if (!directAuthPath.test(fullPath) && (hasPermissionDecorator(method) || hasPermissionDecorator(classNode))) {
    return context.report(
      call,
      ruleId,
      message,
      'This endpoint requires authenticated permissions rather than accepting unauthenticated credentials.',
    );
  }
  reportUnlimited(call, context, { handlers: [method], pathReason: tokenExchangeReasonFor(fullPath, [method]) });
}

// The file's path relative to its project, with forward slashes.
function scopedPath(source: SourceFile) {
  return normalizeSlashes(workspaceScopedPath(source.fileName, testRelativePath));
}

function isRegisteredTest(source: SourceFile) {
  return registeredTestSource.test(scopedPath(source));
}

const registeredTestFiles = new WeakMap<SecurityRuleContext, boolean>();

// Asked once per analysed file rather than per call. Keyed by the analysis, not the SourceFile:
// package boundaries can move between watch refreshes that reuse the SourceFile.
function isRegisteredTestFile(context: SecurityRuleContext) {
  let isTest = registeredTestFiles.get(context);
  if (isTest === undefined) {
    isTest = isRegisteredTest(context.sourceFile);
    registeredTestFiles.set(context, isTest);
  }
  return isTest;
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  if (isRegisteredTestFile(context)) return;
  if (call.parent && ts.isDecorator(call.parent)) checkNestRoute(call, context);
  else checkRoute(call, context);
}

export {
  callsLimiter,
  checkCall,
  directAuthPath,
  isRegisteredTest,
  isLimiter,
  reportUnlimited,
  scopedPath,
  standaloneTokenPath,
  tokenExchangeReasonFor,
};
