// Whether a route a rule reported is covered by a rate limiter, CSRF protection or authentication
// check that `security.models` declares. The rules keep their own recognition; this accepts a
// declared function only where it runs before the route's own work on every path: registered as
// middleware ahead of the handler, wrapped around it, set as a guard, or called by the handler
// before anything other than reading the request. A call after other work, or in a branch, protects
// only some requests and does not count, and neither does a check that returns a promise nobody
// waits for. A mount for every route elsewhere in the project counts
// too, with wording that asks for its order to be confirmed.
import { syntaxKindSet, ts } from '../shared/analysis/compiler.js';
import { mayBeThenableType } from '../shared/analysis/thenable-type.js';
import { stripExpression } from './bindings.js';
import { frameworkMiddlewareFiles } from './auth-crypto/rate-limit-middleware.js';
import { isProjectSource } from './taint/summaries.js';
import { projectSources } from './project-model-resolution.js';
import type {
  CallExpression,
  Expression,
  FunctionDeclaration,
  NewExpression,
  Node,
  ObjectLiteralExpression,
  SignatureDeclaration,
  SourceFile,
  Statement,
  VariableStatement,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter } from '../shared/types.js';
import type { ModelGroup } from '../shared/project-models.js';
import type { DeclaredModel, ProjectModels } from './project-model-resolution.js';

/** A use of a declared function that applies it to a route. */
interface AppliedModel {
  model: DeclaredModel;
  at: Node;
}

interface CoveredRule {
  group: ModelGroup;
  /** How the finding's reason names what the declaration provides. */
  role: string;
}

interface CoverageSearch {
  group: ModelGroup;
  models: ProjectModels;
  checker: CheckerAdapter;
}

const coveredRules = new Map<string, CoveredRule>([
  ['auth-route-without-rate-limit', { group: 'rateLimiters', role: 'a rate limiter' }],
  ['express-cookie-auth-missing-csrf', { group: 'csrfProtections', role: 'a CSRF protection' }],
  ['server-action-missing-auth', { group: 'authChecks', role: 'an authentication check' }],
]);
// Calls that put middleware, a hook, a plugin or a guard in front of routes.
const mountMethods = new Set(['use', 'register', 'addHook', 'middleware', 'apply', 'useGlobalGuards']);
// Paths that stand for every route.
const rootPaths = new Set(['', '/', '*', '/*']);
// Nest decorators whose arguments run before the handler.
const guardDecorators = new Set(['UseGuards', 'UseInterceptors', 'UsePipes']);
// Nest provider tokens that apply a class to every route, and the keys that name the class.
const globalProviderTokens = new Set(['APP_GUARD', 'APP_INTERCEPTOR']);
const providerValueKeys = new Set(['useClass', 'useExisting']);
// Calls that read or parse the request. A handler may make these before its declared check; any
// other call before it may be the work the check is there to protect.
const requestReadingCalls = new Set([
  'Boolean',
  'Number',
  'String',
  'URL',
  'URLSearchParams',
  'cookies',
  'entries',
  'formData',
  'fromEntries',
  'get',
  'getAll',
  'has',
  'headers',
  'json',
  'parse',
  'safeParse',
  'text',
  'toLowerCase',
  'toString',
  'trim',
]);
const shortCircuitOperators = syntaxKindSet(() => [
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.QuestionQuestionToken,
  ts.SyntaxKind.AmpersandAmpersandEqualsToken,
  ts.SyntaxKind.BarBarEqualsToken,
  ts.SyntaxKind.QuestionQuestionEqualsToken,
]);
// A named handler or middleware is followed to its declaration this many references away.
const maxHandlerHops = 2;

function declaredModel(reference: Node, { models, group }: CoverageSearch): DeclaredModel | undefined {
  const value = stripExpression(reference);
  return ts.isIdentifier(value) || ts.isPropertyAccessExpression(value)
    ? models.declaredAt(value, group)[0]
    : undefined;
}

// `withAuth(handler)` or `withAuth(options)(handler)`: the declared function a call invokes.
function calledModel(call: CallExpression, search: CoverageSearch): DeclaredModel | undefined {
  const callee = stripExpression(call.expression);
  return (
    declaredModel(callee, search) ??
    (ts.isCallExpression(callee) ? declaredModel(callee.expression, search) : undefined)
  );
}

// `limiter`, `limiter({ max: 5 })`, `new SessionGuard()` or a list of them: a declared function
// handed over as middleware. A mention inside any other expression is not one.
function middlewareValue(node: Node, search: CoverageSearch): AppliedModel | undefined {
  const value = stripExpression(ts.isSpreadElement(node) ? node.expression : node);
  if (ts.isArrayLiteralExpression(value)) {
    for (const element of value.elements) {
      const applied = middlewareValue(element, search);
      if (applied) return applied;
    }
    return;
  }
  const named = ts.isCallExpression(value) || ts.isNewExpression(value) ? value.expression : value;
  const model = declaredModel(named, search);
  return model && { model, at: value };
}

function exits(statement: Statement | undefined): boolean {
  if (!statement) return false;
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  return ts.isBlock(statement) && exits(statement.statements.at(-1));
}

// Whether `child` runs whenever `parent` does. A branch counts when its alternative leaves the
// function, and a `try` block when a failure in it leaves the function too.
function runsWith(child: Node, parent: Node): boolean {
  // `check()?.id` runs the check; `maybe?.run(check())` may not.
  if (ts.isOptionalChain(parent)) return parent.expression === child;
  if (ts.isIfStatement(parent)) {
    if (child === parent.expression) return true;
    return exits(child === parent.thenStatement ? parent.elseStatement : parent.thenStatement);
  }
  if (ts.isConditionalExpression(parent)) return child === parent.condition;
  if (ts.isBinaryExpression(parent))
    return child === parent.left || !shortCircuitOperators.has(parent.operatorToken.kind);
  if (ts.isTryStatement(parent))
    return child !== parent.tryBlock || !parent.catchClause || exits(parent.catchClause.block);
  if (ts.isForStatement(parent)) return child === parent.initializer;
  if (ts.isIterationStatement(parent, false)) return child !== parent.statement;
  return !ts.isCaseOrDefaultClause(parent) && !ts.isCatchClause(parent) && !ts.isFunctionLike(parent);
}

// The call runs on every path through `body`, whatever the request holds.
function runsOnEveryPath(call: CallExpression, body: Node): boolean {
  if (call.questionDotToken) return false;
  for (let child: Node = call; child !== body; child = child.parent) {
    if (!runsWith(child, child.parent)) return false;
  }
  return true;
}

function calleeName(call: CallExpression | NewExpression): string | undefined {
  const callee = stripExpression(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  return ts.isPropertyAccessExpression(callee) ? callee.name.text : undefined;
}

// Whether `body` does anything before `call` beyond reading the request: another call, or a return
// that hands a value back. A nested function only runs when something calls it, and a `throw` ends
// the request.
function worksBefore(call: CallExpression, body: Node): boolean {
  const works = (node: Node): boolean => {
    if (node.pos >= call.end || (node !== body && ts.isFunctionLike(node)) || ts.isThrowStatement(node)) return false;
    const isBefore = node.end <= call.pos;
    if (isBefore && ts.isTaggedTemplateExpression(node)) return true;
    if (isBefore && ts.isReturnStatement(node) && node.expression) return true;
    if (isBefore && (ts.isCallExpression(node) || ts.isNewExpression(node))) {
      if (!requestReadingCalls.has(calleeName(node) ?? '')) return true;
    }
    return ts.forEachChild(node, (child) => works(child) || undefined) ?? false;
  };
  return works(body);
}

// `check().then(proceed)`: the call a chain goes on from, when `parent` reads `then` off `value`.
// A second argument to `then`, like `catch`, lets the chain go on after a rejection, and a `finally`
// callback runs whether the check passed or not.
function chainedOn(value: Node, parent: Node): CallExpression | undefined {
  if (!ts.isPropertyAccessExpression(parent) || parent.expression !== value) return;
  const chained = parent.parent;
  if (!ts.isCallExpression(chained) || chained.expression !== parent || chained.arguments.length !== 1) return;
  return parent.name.text === 'then' ? chained : undefined;
}

// A check that returns a promise has neither finished nor rejected until something waits for it,
// so the code after an un-awaited one runs whatever the check decides. It counts when it is
// awaited, or when the handler returns it, alone or with the rest of the work chained onto it. A
// check that only sometimes returns a promise is held to the same rule.
function finishesFirst(call: CallExpression, body: Node, checker: CheckerAdapter): boolean {
  if (!mayBeThenableType(checker.getTypeAtLocation(call), checker)) return true;
  let pending: Node = call;
  for (;;) {
    const parent = pending.parent;
    const next = ts.isParenthesizedExpression(parent) ? parent : chainedOn(pending, parent);
    if (!next) return ts.isAwaitExpression(parent) || ts.isReturnStatement(parent) || pending === body;
    pending = next;
  }
}

// The declared call a handler makes on every path before any work of its own.
function leadingCall(handler: SignatureDeclaration, search: CoverageSearch): AppliedModel | undefined {
  const body = 'body' in handler ? handler.body : undefined;
  if (!body || ts.isFunctionLike(body)) return;
  let found: AppliedModel | undefined;
  (function visit(node: Node): void {
    if (found || (node !== body && ts.isFunctionLike(node))) return;
    const model = ts.isCallExpression(node) ? calledModel(node, search) : undefined;
    const applies =
      model &&
      ts.isCallExpression(node) &&
      runsOnEveryPath(node, body) &&
      finishesFirst(node, body, search.checker) &&
      !worksBefore(node, body);
    if (model && applies) {
      found = { model, at: node };
      return;
    }
    ts.forEachChild(node, visit);
  })(body);
  return found;
}

function isHandlerLike(argument: Expression): boolean {
  const value = stripExpression(argument);
  return ts.isArrowFunction(value) || ts.isFunctionExpression(value) || ts.isIdentifier(value);
}

// What protects the code `node` stands for: a declared wrapper around a handler, or the declared
// call a handler starts with. A named function is followed to its declaration.
function protectionOf(node: Node, search: CoverageSearch, hops = 0): AppliedModel | undefined {
  const value = stripExpression(node);
  if (ts.isFunctionLike(value)) return leadingCall(value, search);
  if (ts.isVariableDeclaration(value)) return value.initializer && protectionOf(value.initializer, search, hops);
  if (ts.isCallExpression(value)) {
    const model = value.arguments.some(isHandlerLike) ? calledModel(value, search) : undefined;
    if (model) return { model, at: value };
    for (const argument of value.arguments) {
      const applied = protectionOf(argument, search, hops);
      if (applied) return applied;
    }
    return;
  }
  if (!ts.isIdentifier(value) || hops >= maxHandlerHops) return;
  const symbol = search.checker.getSymbolAtLocation(value);
  const target = symbol && symbol.flags & ts.SymbolFlags.Alias ? search.checker.getAliasedSymbol(symbol) : symbol;
  const declaration = target?.valueDeclaration;
  return declaration && isProjectSource(declaration.getSourceFile())
    ? protectionOf(declaration, search, hops + 1)
    : undefined;
}

// A first argument that is evidently middleware: a function, or a value whose type can be called.
// Anything else, a computed or untyped value included, may be the path the mount is limited to.
function isMiddlewareArgument(argument: Expression, checker: CheckerAdapter): boolean {
  const value = stripExpression(argument);
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return true;
  return checker.getTypeAtLocation(value).getCallSignatures().length > 0;
}

function isRootPath(argument: Expression): boolean {
  const value = stripExpression(argument);
  return ts.isStringLiteralLike(value) && rootPaths.has(value.text);
}

// `use('/admin', guard)`, `register(plugin, { prefix })` and `apply(guard).forRoutes('admin')`
// reach only some routes, and which ones is not worked out here. Options or a first argument whose
// value is not spelled out at the mount may hold such a path too.
function isScopedMount(call: CallExpression, method: string, checker: CheckerAdapter): boolean {
  const [first, second] = call.arguments;
  if (method === 'register') {
    const options = second && stripExpression(second);
    if (!options) return false;
    return (
      !ts.isObjectLiteralExpression(options) ||
      hasProperty(options, 'prefix') ||
      options.properties.some(ts.isSpreadAssignment)
    );
  }
  if (method === 'apply') {
    const chained = call.parent;
    const routes =
      ts.isPropertyAccessExpression(chained) && chained.name.text === 'forRoutes' && ts.isCallExpression(chained.parent)
        ? chained.parent.arguments
        : undefined;
    return routes?.length !== 1 || !isRootPath(routes[0]);
  }
  if (method !== 'use' && method !== 'middleware') return false;
  return !!first && !isRootPath(first) && !isMiddlewareArgument(first, checker);
}

function hasProperty(object: ObjectLiteralExpression, name: string): boolean {
  return object.properties.some(
    (property) =>
      !!property.name &&
      (ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name)) &&
      property.name.text === name,
  );
}

function isGlobalProvider(provider: ObjectLiteralExpression): boolean {
  return provider.properties.some(
    (property) =>
      ts.isPropertyAssignment(property) &&
      ts.isIdentifier(property.name) &&
      property.name.text === 'provide' &&
      ts.isIdentifier(property.initializer) &&
      globalProviderTokens.has(property.initializer.text),
  );
}

// The declared function a node puts in front of every route, if it mounts one.
function mountedBy(node: Node, search: CoverageSearch): AppliedModel | undefined {
  if (ts.isCallExpression(node)) {
    const callee = stripExpression(node.expression);
    if (!ts.isPropertyAccessExpression(callee) || !mountMethods.has(callee.name.text)) return;
    if (isScopedMount(node, callee.name.text, search.checker)) return;
    return firstMiddleware(node.arguments, search);
  }
  const isProviderValue =
    ts.isPropertyAssignment(node) &&
    ts.isIdentifier(node.name) &&
    providerValueKeys.has(node.name.text) &&
    ts.isObjectLiteralExpression(node.parent) &&
    isGlobalProvider(node.parent);
  return isProviderValue ? middlewareValue(node.initializer, search) : undefined;
}

function firstMiddleware(values: readonly Node[], search: CoverageSearch): AppliedModel | undefined {
  for (const value of values) {
    const applied = middlewareValue(value, search);
    if (applied) return applied;
  }
}

// `app.use(limiter).post('/login', handler)`: a mount earlier in the chain the route call ends.
function chainedMount(call: CallExpression, search: CoverageSearch): AppliedModel | undefined {
  for (let callee = stripExpression(call.expression); ts.isPropertyAccessExpression(callee);) {
    const receiver = stripExpression(callee.expression);
    if (!ts.isCallExpression(receiver)) return;
    const mounted = mountedBy(receiver, search);
    if (mounted) return mounted;
    callee = stripExpression(receiver.expression);
  }
}

// What a call applies to the argument at `handlerIndex`: itself when it is a declared wrapper,
// middleware passed before the handler, or a mount earlier in its chain.
function appliedAround(call: CallExpression, handlerIndex: number, search: CoverageSearch): AppliedModel | undefined {
  const model = calledModel(call, search);
  if (model) return { model, at: call };
  return firstMiddleware(call.arguments.slice(0, handlerIndex), search) ?? chainedMount(call, search);
}

// A route registration: a wrapper or chained mount around it, then its middleware and handlers in the
// order they run. A handler before the protection may already do the work, so nothing after it counts.
function registrationProtection(call: CallExpression, search: CoverageSearch): AppliedModel | undefined {
  const wrapper = calledModel(call, search);
  if (wrapper) return { model: wrapper, at: call };
  const chained = chainedMount(call, search);
  if (chained) return chained;
  for (const argument of call.arguments) {
    const protection = middlewareValue(argument, search) ?? protectionOf(argument, search);
    if (protection) return protection;
    if (isHandlerLike(argument)) return;
  }
}

// `withAuth(handler)` and `app.post('/login', limiter, handler)` around a reported handler.
function wrapperProtection(handler: Node, search: CoverageSearch): AppliedModel | undefined {
  for (let inner = handler, outer = handler.parent; outer; inner = outer, outer = outer.parent) {
    if (ts.isCallExpression(outer) && outer.expression !== inner) {
      const applied = appliedAround(
        outer,
        outer.arguments.findIndex((argument) => argument === inner),
        search,
      );
      if (applied) return applied;
    } else if (!ts.isOuterExpression(outer) && !ts.isAwaitExpression(outer)) {
      return;
    }
  }
}

// A Nest route: the guards set on the handler or on its controller, then the handler itself.
function decoratedProtection(member: Node, search: CoverageSearch): AppliedModel | undefined {
  const owner = member.parent;
  const decorators = [
    ...((ts.canHaveDecorators(member) && ts.getDecorators(member)) || []),
    ...((ts.isClassLike(owner) && ts.getDecorators(owner)) || []),
  ];
  for (const { expression } of decorators) {
    const call = ts.isCallExpression(expression) ? expression : undefined;
    const model = declaredModel(call?.expression ?? expression, search);
    if (model) return { model, at: expression };
    const guards =
      call && guardDecorators.has(calleeName(call) ?? '') ? firstMiddleware(call.arguments, search) : undefined;
    if (guards) return guards;
  }
  return ts.isMethodDeclaration(member) ? leadingCall(member, search) : undefined;
}

// The declared function that runs before the reported route's own work.
function routeProtection(node: Node, search: CoverageSearch): AppliedModel | undefined {
  if (ts.isSourceFile(node)) return;
  const decorator = ts.findAncestor(node, ts.isDecorator);
  if (decorator) return decoratedProtection(decorator.parent, search);
  if (ts.isCallExpression(node)) return registrationProtection(node, search);
  const isDeclarationName = ts.isIdentifier(node) && 'name' in node.parent && node.parent.name === node;
  const route = isDeclarationName ? node.parent : node;
  return protectionOf(route, search) ?? wrapperProtection(route, search);
}

/** A declared function mounted for every route, with the `use` call that mounts it when there is one. */
interface ProjectMount extends AppliedModel {
  call?: CallExpression;
}

function mountsIn(source: SourceFile, search: CoverageSearch): ProjectMount[] {
  const mounts: ProjectMount[] = [];
  (function visit(node: Node): void {
    const mounted = mountedBy(node, search);
    if (mounted) mounts.push({ ...mounted, call: ts.isCallExpression(node) ? node : undefined });
    ts.forEachChild(node, visit);
  })(source);
  return mounts;
}

// The app or router a call registers on: `app` in `app.use(...)`, `app.post(...)` and
// `app.route('/login').post(...)`.
function receiverOf(call: CallExpression): Expression | undefined {
  let callee = stripExpression(call.expression);
  while (ts.isPropertyAccessExpression(callee)) {
    const receiver = stripExpression(callee.expression);
    if (!ts.isCallExpression(receiver)) return receiver;
    callee = stripExpression(receiver.expression);
  }
}

// The declaration a receiver names, through imports, so the same app compares equal across uses.
function receiverDeclaration(receiver: Expression | undefined, checker: CheckerAdapter): Node | undefined {
  const name = receiver && (ts.isPropertyAccessExpression(receiver) ? receiver.name : receiver);
  const symbol = name && checker.getSymbolAtLocation(name);
  const target = symbol && symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
  return target?.valueDeclaration ?? target?.declarations?.[0];
}

// The function body or file whose statements run a call in order.
function executionBody(node: Node): Node | undefined {
  const scope = ts.findAncestor(node.parent, (ancestor) => ts.isFunctionLike(ancestor) || ts.isSourceFile(ancestor));
  if (!scope || ts.isSourceFile(scope)) return scope;
  return 'body' in scope ? scope.body : undefined;
}

// Whether a router declared at `router` is mounted, directly or through other routers, on `app` in `source`.
function mountedOnInFile(router: Node, app: Node, source: SourceFile, checker: CheckerAdapter): boolean {
  const parents = new Map<Node, Node[]>();
  (function visit(node: Node): void {
    const callee = ts.isCallExpression(node) ? stripExpression(node.expression) : undefined;
    if (ts.isCallExpression(node) && callee && ts.isPropertyAccessExpression(callee) && callee.name.text === 'use') {
      const parent = receiverDeclaration(receiverOf(node), checker);
      for (const argument of node.arguments) {
        const value = stripExpression(argument);
        const mounted =
          ts.isIdentifier(value) || ts.isPropertyAccessExpression(value)
            ? receiverDeclaration(value, checker)
            : undefined;
        if (parent && mounted) parents.set(mounted, [...(parents.get(mounted) ?? []), parent]);
      }
    }
    ts.forEachChild(node, visit);
  })(source);
  const seen = new Set<Node>([router]);
  const queue = [router];
  for (let current = queue.pop(); current; current = queue.pop()) {
    for (const parent of parents.get(current) ?? []) {
      if (parent === app) return true;
      if (seen.has(parent)) continue;
      seen.add(parent);
      queue.push(parent);
    }
  }
  return false;
}

// A mount covers the route when it runs whenever its function or file runs, and, in the route's own
// file, when it comes before the route and is on the route's app or one the route's router is mounted
// on. A mount in another file has no order or app the analysis can tie to the route, so the reason
// asks for that to be confirmed.
function mountCovers(mount: ProjectMount, route: Node, checker: CheckerAdapter): boolean {
  const body = mount.call && executionBody(mount.call);
  if (mount.call && (!body || !runsOnEveryPath(mount.call, body))) return false;
  if (mount.at.getSourceFile() !== route.getSourceFile()) return true;
  if (mount.at.end > route.pos) return false;
  const routeApp = ts.isCallExpression(route) ? receiverDeclaration(receiverOf(route), checker) : undefined;
  const mountApp = mount.call && receiverDeclaration(receiverOf(mount.call), checker);
  if (!routeApp || !mountApp || routeApp === mountApp) return true;
  return mountedOnInFile(routeApp, mountApp, route.getSourceFile(), checker);
}

function isExported(statement: FunctionDeclaration | VariableStatement): boolean {
  return !!statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword);
}

// The values a framework middleware file exports, which the framework runs before routes.
function exportedValues(source: SourceFile): Node[] {
  const values: Node[] = [];
  for (const statement of source.statements) {
    if (ts.isExportAssignment(statement)) values.push(statement.expression);
    else if (ts.isExportDeclaration(statement) && statement.exportClause && ts.isNamedExports(statement.exportClause))
      values.push(...statement.exportClause.elements.map((element) => element.propertyName ?? element.name));
    else if (ts.isFunctionDeclaration(statement) && isExported(statement)) values.push(statement);
    else if (ts.isVariableStatement(statement) && isExported(statement))
      values.push(...statement.declarationList.declarations);
  }
  return values;
}

// A `matcher` limits framework middleware to some routes, and which ones is not worked out here.
function isLimitedToMatcher(values: readonly Node[]): boolean {
  return values.some((value) => {
    const config = ts.isVariableDeclaration(value) && value.initializer && stripExpression(value.initializer);
    return !!config && ts.isObjectLiteralExpression(config) && hasProperty(config, 'matcher');
  });
}

// Framework middleware runs before every route, so what its exports apply, the routes get.
function frameworkMount(source: SourceFile, search: CoverageSearch): AppliedModel | undefined {
  const values = exportedValues(source);
  if (isLimitedToMatcher(values)) return;
  for (const value of values) {
    const exported = ts.isVariableDeclaration(value) ? value.initializer : value;
    const applied = (exported && middlewareValue(exported, search)) ?? protectionOf(value, search);
    if (applied) return applied;
  }
}

const mountsByProgram = new WeakMap<ProgramAdapter, Map<ModelGroup, ProjectMount[]>>();

// Every place the project mounts a declared function for all routes, found once per scan. A file
// that spells none of the declared names cannot use one, so it is not walked.
function projectMounts(program: ProgramAdapter, search: CoverageSearch): ProjectMount[] {
  let byGroup = mountsByProgram.get(program);
  if (!byGroup) mountsByProgram.set(program, (byGroup = new Map()));
  const cached = byGroup.get(search.group);
  if (cached) return cached;
  const needles = search.models.needles(search.group);
  const frameworkFiles = new Set(frameworkMiddlewareFiles(program));
  const mounts: ProjectMount[] = [];
  for (const source of projectSources(program)) {
    if (!needles.some((needle) => source.text.includes(needle))) continue;
    const frameworkUse = frameworkFiles.has(source) ? frameworkMount(source, search) : undefined;
    mounts.push(...(frameworkUse ? [frameworkUse] : mountsIn(source, search)));
  }
  byGroup.set(search.group, mounts);
  return mounts;
}

interface Coverage extends AppliedModel {
  role: string;
  /** Applied where middleware is mounted rather than in the route itself. */
  mounted: boolean;
}

/**
 * The declared protection that applies to the route `node` reports, for a rule that looks for one.
 * A mount for every route counts from anywhere in the project, as it does for the limiters the
 * rules recognise by name, except one that may not run, and in the route's own file one registered
 * after the route or on an app the route is not served by.
 */
function declaredCoverage(
  node: Node,
  ruleId: string,
  inputs: { models: ProjectModels; program: ProgramAdapter },
): Coverage | undefined {
  const rule = coveredRules.get(ruleId);
  const { models, program } = inputs;
  if (!rule || !models.has(rule.group)) return;
  const search: CoverageSearch = { group: rule.group, models, checker: program.getTypeChecker() };
  const applied = routeProtection(node, search);
  if (applied) return { ...applied, role: rule.role, mounted: false };
  const routeFile = node.getSourceFile();
  const mounts = projectMounts(program, search).filter((mount) => mountCovers(mount, node, search.checker));
  const mount = mounts.find(({ at }) => at.getSourceFile() === routeFile) ?? mounts.at(0);
  return mount && { model: mount.model, at: mount.at, role: rule.role, mounted: true };
}

export { coveredRules, declaredCoverage };
