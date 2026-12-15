// auth-route-without-rate-limit: a credential endpoint is registered with no rate limiter in sight.
import { workspaceScopedPath } from '../../shared/analysis/execution-context.js';
import { testRelativePath } from '../../performance/request/node-fs-context.js';
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import { trustedBindingAt, withBindingGuidance } from '../trusted-bindings.js';
import { unwrap, methodName, effectiveDataProperty, isTrue } from '../exposure/literals.js';
import { isProjectSource } from '../taint/summaries.js';
import type {
  CallExpression,
  Decorator,
  MethodDeclaration,
  Expression,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  ResolutionMode,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { frameworkMiddlewareLimited } from './rate-limit-middleware.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const ruleId = 'auth-route-without-rate-limit';
const message =
  'This login or credential endpoint has no rate limit, so attackers can try passwords and one-time codes without end (brute force, credential stuffing). Limit attempts per IP and per account with express-rate-limit, @nestjs/throttler, @fastify/rate-limit, @upstash/ratelimit or @adonisjs/limiter. A limit enforced by a gateway, proxy or edge firewall is fine: dismiss this with a review comment.';
const elsewhereReason =
  'A rate-limit package is used in a module this route is connected to by imports; confirm it covers this route (a gateway or proxy limit is also fine).';
const otherReceiverReason =
  'A rate limiter is applied to another app or router in this file; confirm this route passes through it (a gateway or proxy limit is also fine).';

const limiterPackages = [
  'express-rate-limit',
  'rate-limiter-flexible',
  'express-slow-down',
  '@fastify/rate-limit',
  'fastify-rate-limit',
  'hono-rate-limiter',
  '@nestjs/throttler',
  '@upstash/ratelimit',
  '@adonisjs/limiter',
  'sveltekit-rate-limiter',
];
const limiterModules = new Set(limiterPackages);
const limiterImport = new RegExp(`['"](?:${limiterPackages.map((name) => name.replace('/', '\\/')).join('|')})['"]`);
const limiterName = /rate-?limit|limiter|slow-?down|throttl/i;
// `app.use(limiter)`, `app.use('/api', rateLimit(...))`, `fastify.register(rateLimit)` in a file
// that imports a limiter.
const globalUse =
  /\.(?:use|register)\(\s*(?:['"`][^'"`]*['"`]\s*,\s*)?(?:await\s+)?[\w.]*(?:ratelimit|limiter|slowdown|throttl)/i;
const nestApplicationType = /Nest\w*Application/;
const nestGlobalGuard = /APP_GUARD[\s\S]{0,120}Throttler|Throttler[\s\S]{0,120}APP_GUARD/;
const middlewareCall = /\.(?:use|register)\s*\(/;
const middlewareMethods = new Set(['use', 'register']);
// Adonis applies route and group middleware by chaining: `router.post(...).use(throttle)`.
const chainedMiddlewareMethods = new Set(['use', 'middleware']);
// Router mounts followed upwards from a route's router to an app that applies a limiter.
const maxMountDepth = 4;

const credentialPath =
  /(?<![a-z])(?:login|sign-?in|auth\/token|token|register|sign-?up|forgot-?password|reset-?password|password\/reset|verify-otp|otp|2fa|mfa)(?![a-z])/i;
// A Nest handler on a compound `...-token` segment (`queue-token`) is a credential exchange only
// when it takes input; `/token` and `/auth/token` always are.
const standaloneTokenPath = /(?<![a-z-])token(?![a-z])/i;
const registrationMethods = new Set(['post', 'put', 'all']);
const nestMethodDecorators = new Set(['Post', 'Put', 'All']);
// Receivers that send requests rather than register routes.
const clientReceiver =
  /^(?:axios|https?|\w*client|api|request|agent|fetch|got|ky|superagent|supertest|cy|page|session)$/i;
const dataArgument = /^(?:body|data|payload|credentials|creds|params|form|user|dto)$/i;
const registeredTestSource = /(?:\.(?:test|spec)\.[cm]?[jt]sx?$|(?:^|\/)__tests__\/)/;
const nestGuardDecorator = /^@(?:Throttle\b|UseGuards\([^)]*(?:Throttl|RateLimit|Limiter))/;

// Files that import each other, by file name.
interface ImportGraph {
  imports: Map<string, Set<string>>;
  importedBy: Map<string, Set<string>>;
}

// Where limiters are applied, keyed by the declaration of the app or router, and how routers are
// mounted on apps.
interface MiddlewareUses {
  limited: Map<Node, Set<string>>;
  mounts: Map<Node, Set<Node>>;
}

interface ProgramSummary extends MiddlewareUses {
  nestAppLimited: boolean;
  limiterFiles: Set<string>;
  appliedFiles: Set<string>;
  graph: ImportGraph | undefined;
}

// What the checks need of a rule context when they run outside the analyzer's per-file walk.
interface CheckerHolder {
  checker: CheckerAdapter;
}

// The TypeScript 6 program resolves modules itself; the native adapter does not.
interface ModuleResolvingProgram extends ProgramAdapter {
  getResolvedModule?(
    file: SourceFile,
    moduleName: string,
    mode: ResolutionMode,
  ): { resolvedModule?: { resolvedFileName: string } } | undefined;
}

const programSummaries = new WeakMap<ProgramAdapter, ProgramSummary>();
const registeredTestFiles = new WeakMap<SecurityRuleContext, boolean>();

function setFor<Key, Item>(map: Map<Key, Set<Item>>, key: Key): Set<Item> {
  let items = map.get(key);
  if (!items) map.set(key, (items = new Set<Item>()));
  return items;
}

// Files each project file imports, as resolved by the program, plus the reverse edges. The
// TypeScript 7 program has no module resolution API, so there the checker's module symbol for the
// specifier names the file.
function buildImportGraph(program: ModuleResolvingProgram, sources: readonly SourceFile[]): ImportGraph {
  const imports = new Map<string, Set<string>>();
  const importedBy = new Map<string, Set<string>>();
  const options = program.getCompilerOptions();
  const checker = program.getTypeChecker();
  for (const source of sources) {
    for (const importNode of source.imports ?? []) {
      const target = program.getResolvedModule
        ? program.getResolvedModule(source, importNode.text, ts.getModeForUsageLocation(source, importNode, options))
            ?.resolvedModule?.resolvedFileName
        : resolvedSourceFile(checker.getSymbolAtLocation(importNode)?.declarations?.[0]);
      if (!target) continue;
      setFor(imports, source.fileName).add(target);
      setFor(importedBy, target).add(source.fileName);
    }
  }
  return { imports, importedBy };
}

function resolvedSourceFile(declaration: Node | undefined) {
  return declaration && ts.isSourceFile(declaration) ? declaration.fileName : undefined;
}

function reachableFrom(start: string, edges: ReadonlyMap<string, ReadonlySet<string>>) {
  const seen = new Set([start]);
  const queue = [start];
  for (let current = queue.pop(); current !== undefined; current = queue.pop()) {
    for (const next of edges.get(current) ?? []) {
      if (seen.has(next)) continue;
      seen.add(next);
      queue.push(next);
    }
  }
  return seen;
}

// Cached per program: which project files import a limiter, which of them apply one by a text scan,
// the apps and routers a limiter is applied to, the router mounts, and how files import each other.
function summarizeProgram(program: ProgramAdapter): ProgramSummary {
  const cached = programSummaries.get(program);
  if (cached) return cached;
  const sources = (program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []).filter(isProjectSource);
  const limiterSources = sources.filter((source) => limiterImport.test(source.text));
  const appliedSources = limiterSources.filter(
    (source) => globalUse.test(source.text) || nestGlobalGuard.test(source.text),
  );
  const uses = middlewareUses(program, sources);
  const summary: ProgramSummary = {
    nestAppLimited: nestApplicationsLimited(uses, sources),
    limiterFiles: new Set(limiterSources.map((source) => source.fileName)),
    appliedFiles: new Set(appliedSources.map((source) => source.fileName)),
    ...uses,
    graph: limiterSources.length ? buildImportGraph(program, sources) : undefined,
  };
  programSummaries.set(program, summary);
  return summary;
}

// `app.use(limiter)` and `fastify.register(rateLimit)` keyed by the declaration of the app or
// router they apply to, with the files they are in; `app.use('/auth', authRouter)` mounts as router
// declaration -> app declarations.
function middlewareUses(program: ProgramAdapter, sources: readonly SourceFile[]): MiddlewareUses {
  const context: CheckerHolder = { checker: program.getTypeChecker() };
  const limited = new Map<Node, Set<string>>();
  const mounts = new Map<Node, Set<Node>>();
  for (const source of sources) {
    if (!middlewareCall.test(source.text)) continue;
    (function visit(node: Node): void {
      const method = ts.isCallExpression(node) ? methodName(node) : undefined;
      const callee = ts.isCallExpression(node) ? unwrap(node.expression) : undefined;
      if (
        ts.isCallExpression(node) &&
        method !== undefined &&
        middlewareMethods.has(method) &&
        callee &&
        ts.isPropertyAccessExpression(callee)
      ) {
        const target = receiverDeclaration(callee.expression, context.checker);
        if (target) recordUse(node, target, context, limited, mounts);
      }
      ts.forEachChild(node, visit);
    })(source);
  }
  return { limited, mounts };
}

const wholeApplicationPaths = new Set(['/', '*', '/*']);

function recordUse(
  call: CallExpression,
  target: Node,
  context: CheckerHolder,
  limited: Map<Node, Set<string>>,
  mounts: Map<Node, Set<Node>>,
) {
  for (const argument of call.arguments) {
    if (isLimiter(argument, context)) {
      if (isNestApplication(target) && isPathScoped(call)) continue;
      setFor(limited, target).add(call.getSourceFile().fileName);
      continue;
    }
    const mounted = isReference(argument) && receiverDeclaration(argument, context.checker);
    if (!mounted) continue;
    setFor(mounts, mounted).add(target);
  }
}

// `app.use('/health', limiter)` limits only that path, so it cannot stand in for the whole Nest app.
function isPathScoped(call: CallExpression) {
  const [first] = call.arguments;
  return Boolean(first && ts.isStringLiteralLike(first) && !wholeApplicationPaths.has(first.text));
}

function isReference(argument: Expression) {
  const node = unwrap(argument);
  return ts.isIdentifier(node) || ts.isPropertyAccessExpression(node);
}

// The declaration an app or router expression names, through imports, so `app` in a route file and
// the `app` exported by the setup file compare equal.
function receiverDeclaration(expression: Expression, checker: CheckerAdapter): Node | undefined {
  const node = unwrap(expression);
  const name = ts.isIdentifier(node) ? node : ts.isPropertyAccessExpression(node) ? node.name : undefined;
  let symbol = name && checker.getSymbolAtLocation(name);
  if (symbol && hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) symbol = checker.getAliasedSymbol(symbol);
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

// A Nest application: a parameter typed `INestApplication` or a value from `NestFactory.create`. A
// Nest route has no receiver, so a limiter applied to the application covers its controllers.
function isNestApplication(declaration: Node) {
  if (ts.isParameter(declaration))
    return Boolean(declaration.type && nestApplicationType.test(declaration.type.getText()));
  return isNestRoot(declaration);
}

function isNestRoot(declaration: Node) {
  if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  let initializer = unwrap(declaration.initializer);
  if (ts.isAwaitExpression(initializer)) initializer = unwrap(initializer.expression);
  const callee = ts.isCallExpression(initializer) ? unwrap(initializer.expression) : undefined;
  return Boolean(
    callee &&
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'NestFactory' &&
    callee.name.text === 'create',
  );
}

function nestRoots(sources: readonly SourceFile[]) {
  const roots: Node[] = [];
  for (const source of sources) {
    if (!source.text.includes('NestFactory')) continue;
    (function visit(node: Node): void {
      if (isNestRoot(node)) roots.push(node);
      ts.forEachChild(node, visit);
    })(source);
  }
  return roots;
}

// Controllers carry no link to an application, so a limiter on a Nest application covers them only
// when it is unambiguous: every `NestFactory.create` application is limited, or there is at most one.
function nestApplicationsLimited(uses: MiddlewareUses, sources: readonly SourceFile[]) {
  if (![...uses.limited.keys()].some(isNestApplication)) return false;
  const roots = nestRoots(sources);
  return roots.length <= 1 || roots.every((root) => uses.limited.has(root));
}

// The route's app or router applies a limiter, or an app or router it is mounted on does.
function limitedReceiver(summary: ProgramSummary, receiver: Node) {
  const seen = new Set([receiver]);
  let current = [receiver];
  for (let depth = 0; depth <= maxMountDepth && current.length; depth++) {
    if (current.some((declaration) => summary.limited.has(declaration))) return true;
    current = current
      .flatMap((declaration) => [...(summary.mounts.get(declaration) ?? [])])
      .filter((parent) => !seen.has(parent) && seen.add(parent));
  }
  return false;
}

function appliedInFile(summary: ProgramSummary, fileName: string) {
  return [...summary.limited.values()].some((files) => files.has(fileName));
}

// A limiter file counts as connected when it is the route's file, one the route's file imports, or
// app setup that imports it.
function limiterIsConnected(summary: ProgramSummary, routeFile: string) {
  if (!summary.limiterFiles.size || !summary.graph) return false;
  const { imports, importedBy } = summary.graph;
  const connected = new Set([...reachableFrom(routeFile, imports), ...reachableFrom(routeFile, importedBy)]);
  return [...summary.limiterFiles].some((file) => connected.has(file));
}

function propertyNameOf(property: ObjectLiteralElementLike) {
  return property.name && (ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name))
    ? property.name.text
    : undefined;
}

function isLimiter(expression: Expression | undefined, context: CheckerHolder, depth = 0): boolean {
  const node = unwrap(expression);
  if (!node || depth > 3) return false;
  if (ts.isArrayLiteralExpression(node)) return node.elements.some((element) => isLimiter(element, context, depth + 1));
  if (ts.isObjectLiteralExpression(node)) return objectHasLimiter(node, context, depth + 1);
  if (ts.isCallExpression(node) || ts.isNewExpression(node)) return isLimiter(node.expression, context, depth + 1);
  if (ts.isPropertyAccessExpression(node))
    return limiterName.test(node.name.text) || isLimiter(node.expression, context, depth + 1);
  if (!ts.isIdentifier(node)) return false;
  const module = importedFrom(node, context.checker)?.module;
  if (limiterName.test(node.text) || (module !== undefined && limiterModules.has(module))) return true;
  const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
  return Boolean(
    declaration && ts.isVariableDeclaration(declaration) && isLimiter(declaration.initializer, context, depth + 1),
  );
}

// Fastify route options: `{ config: { rateLimit: { max: 5 } } }`.
function objectHasLimiter(object: ObjectLiteralExpression, context: CheckerHolder, depth: number): boolean {
  return object.properties.some((property) => {
    const name = propertyNameOf(property);
    if (name && limiterName.test(name)) return true;
    return ts.isPropertyAssignment(property) && isLimiter(property.initializer, context, depth);
  });
}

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
  reportUnlimited(
    call,
    context,
    receiverDeclaration(registration.receiver, context.checker),
    routeMessage,
    adonisRoute,
  );
}

// Silent when the route's own app or router applies a limiter. A limiter applied in another file
// cannot be tied to this route's app, so the text scan of those files still accepts it; one applied
// in this file covers something else. A Nest route has no receiver, and a global throttler guard
// covers every controller. A limit in framework middleware covers every file-routed or Adonis route.
function reportUnlimited(
  node: Node,
  context: SecurityRuleContext,
  receiver?: Node,
  routeMessage = message,
  frameworkRoute = false,
) {
  if (frameworkRoute && frameworkMiddlewareLimited(context.program)) return;
  const summary = summarizeProgram(context.program);
  if (receiver && limitedReceiver(summary, receiver)) return;
  if (!receiver && summary.nestAppLimited) return;
  const fileName = node.getSourceFile().fileName;
  if ([...summary.appliedFiles].some((file) => !receiver || file !== fileName)) return;
  if (summary.appliedFiles.has(fileName) || appliedInFile(summary, fileName))
    context.report(node, ruleId, routeMessage, otherReceiverReason);
  else if (limiterIsConnected(summary, fileName)) context.report(node, ruleId, routeMessage, elsewhereReason);
  else if (isSetupRegistration(node, context.checker))
    context.report(
      node,
      ruleId,
      'This registration endpoint has no visible rate limiter. Verify that it closes after initial setup.',
      'The route declares public setup access. Confirm that a guard enforces one-time registration.',
    );
  else context.report(node, ruleId, routeMessage);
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
  reportUnlimited(call, context);
}

// The file's path relative to its project, with forward slashes.
function scopedPath(source: SourceFile) {
  return normalizeSlashes(workspaceScopedPath(source.fileName, testRelativePath));
}

function isRegisteredTest(source: SourceFile) {
  return registeredTestSource.test(scopedPath(source));
}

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
};
