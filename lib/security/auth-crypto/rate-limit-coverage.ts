// Where rate limiters are applied in a program: which apps and routers carry one, how routers are mounted, and
// which files connect a route to a limiter.
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import { unwrap, methodName } from '../exposure/literals.js';
import { isProjectSource } from '../taint/summaries.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { dynamicPath, joinedPath, prefixLimited, usePathOf } from './mount-paths.js';
import type {
  CallExpression,
  Expression,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  ResolutionMode,
  SourceFile,
  SyntaxKind,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter } from '../../shared/types.js';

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
// Only a limiter mounted at the application root can cover every route in a file
// that imports a limiter.
const globalUse =
  /\.(?:use|register)\(\s*(?:['"`](?:\/|\*|\/\*)['"`]\s*,\s*)?(?:await\s+)?[\w.]*(?:ratelimit|limiter|slowdown|throttl)/i;
const nestApplicationType = /Nest\w*Application/;
const nestGlobalGuard = /APP_GUARD[\s\S]{0,120}Throttler|Throttler[\s\S]{0,120}APP_GUARD/;
const middlewareCall = /\.(?:use|register)\s*\(/;
const middlewareMethods = new Set(['use', 'register']);
const maxMountDepth = 4;

// Files that import each other, by file name.
interface ImportGraph {
  imports: Map<string, Set<string>>;
  importedBy: Map<string, Set<string>>;
}

// An `app.use(...)` call. Express runs middleware in registration order, so the call is kept to compare it with
// the route or mount it should precede.
interface UseCall {
  call: CallExpression;
  /** Registered under an `if`, a loop or a logical expression, so it may not run. */
  conditional: boolean;
}

interface LimiterUse extends UseCall {
  /** The path prefix it covers, or undefined when it covers the whole app or router (also at a run-time path). */
  prefix: string | undefined;
}

interface MountUse extends UseCall {
  parent: Node;
  path: string;
}

// Where limiters are applied, keyed by the declaration of the app or router, and how routers are
// mounted on apps.
interface MiddlewareUses {
  limited: Map<Node, Set<string>>;
  /** `app.use(limiter)` and `app.use('/auth', limiter)`, by the app or router they are applied to. */
  limiterUses: Map<Node, LimiterUse[]>;
  /** `app.use('/auth', authRouter)`: where a router is mounted, by router. */
  routerMounts: Map<Node, MountUse[]>;
}

// How a limiter covers a route: on every path that reaches it, or only on some runs.
type Coverage = 'covered' | 'conditional' | undefined;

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

function setFor<Key, Item>(map: Map<Key, Set<Item>>, key: Key): Set<Item> {
  let items = map.get(key);
  if (!items) map.set(key, (items = new Set<Item>()));
  return items;
}

function listFor<Key, Item>(map: Map<Key, Item[]>, key: Key): Item[] {
  let items = map.get(key);
  if (!items) map.set(key, (items = []));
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
  const uses: MiddlewareUses = { limited: new Map(), limiterUses: new Map(), routerMounts: new Map() };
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
        if (target) recordUse(node, target, context, uses);
      }
      ts.forEachChild(node, visit);
    })(source);
  }
  return uses;
}

function recordUse(call: CallExpression, target: Node, context: CheckerHolder, uses: MiddlewareUses) {
  const path = usePathOf(call, context.checker);
  const useCall = { call, conditional: runsConditionally(call) };
  for (const argument of call.arguments) {
    if (isLimiter(argument, context)) {
      // A limiter at a run-time path keeps its earlier reading as covering the app it is applied to.
      const wholeReceiver = path === undefined || path === dynamicPath;
      if (wholeReceiver) setFor(uses.limited, target).add(call.getSourceFile().fileName);
      listFor(uses.limiterUses, target).push({ ...useCall, prefix: wholeReceiver ? undefined : path });
      continue;
    }
    const mounted = isReference(argument) && receiverDeclaration(argument, context.checker);
    if (mounted) listFor(uses.routerMounts, mounted).push({ ...useCall, parent: target, path: path ?? '' });
  }
}

// The function body or file whose statements run the call in order.
function executionScope(node: Node) {
  return ts.findAncestor(node.parent, (ancestor) => ts.isFunctionLike(ancestor) || ts.isSourceFile(ancestor));
}

// The call sits under an `if`, a `switch` case, a loop, a `catch`, a conditional or a logical expression
// within its function, so it may not run.
function runsConditionally(call: CallExpression) {
  const scope = executionScope(call);
  for (let node: Node = call; node.parent && node.parent !== scope; node = node.parent) {
    const parent = node.parent;
    if (ts.isIfStatement(parent) && parent.expression !== node) return true;
    if (ts.isConditionalExpression(parent) && parent.condition !== node) return true;
    if (ts.isBinaryExpression(parent) && parent.right === node && isLogicalOperator(parent.operatorToken.kind))
      return true;
    if (ts.isIterationStatement(parent, false) || ts.isCaseOrDefaultClause(parent) || ts.isCatchClause(parent))
      return true;
  }
  return false;
}

function isLogicalOperator(kind: SyntaxKind) {
  return (
    kind === ts.SyntaxKind.AmpersandAmpersandToken ||
    kind === ts.SyntaxKind.BarBarToken ||
    kind === ts.SyntaxKind.QuestionQuestionToken
  );
}

// Middleware registered after a route or mount in the same function does not run for it. Calls in different
// files or functions have no order the analysis can see, so they keep counting.
function registeredBefore(use: CallExpression, registration: Node) {
  if (use.getSourceFile() !== registration.getSourceFile()) return true;
  if (executionScope(use) !== executionScope(registration)) return true;
  return use.getStart() < registration.getStart();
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

// The route's app or router applies a limiter before `registration`, or every app or router it is mounted on
// does before mounting it: to every path, or to a prefix that holds the route's path as seen from that app. One
// unprotected mount leaves the route reachable without a limit.
function limitedReceiver(
  summary: ProgramSummary,
  receiver: Node,
  registration: Node,
  routePath = '',
  depth = 0,
): Coverage {
  const own = ownLimiterCoverage(summary.limiterUses.get(receiver), registration, routePath);
  if (own === 'covered') return own;
  const mounts = summary.routerMounts.get(receiver);
  if (!mounts?.length || depth >= maxMountDepth) return own;
  let coverage: Coverage = 'covered';
  for (const mount of mounts) {
    const parentCoverage = limitedReceiver(
      summary,
      mount.parent,
      mount.call,
      joinedPath(mount.path, routePath),
      depth + 1,
    );
    if (!parentCoverage) return own;
    if (parentCoverage === 'conditional') coverage = parentCoverage;
  }
  return coverage;
}

// Whether the route's app or router, or an app or router it is mounted on, applies a limiter at all: the coverage
// was then decided from those uses, so an order-blind text match elsewhere must not overrule it.
function chainAppliesLimiter(summary: ProgramSummary, receiver: Node, depth = 0): boolean {
  if (summary.limiterUses.get(receiver)?.length) return true;
  if (depth >= maxMountDepth) return false;
  return (summary.routerMounts.get(receiver) ?? []).some((mount) =>
    chainAppliesLimiter(summary, mount.parent, depth + 1),
  );
}

function ownLimiterCoverage(uses: readonly LimiterUse[] | undefined, registration: Node, path: string): Coverage {
  let coverage: Coverage;
  for (const use of uses ?? []) {
    if (!registeredBefore(use.call, registration)) continue;
    if (use.prefix !== undefined && !prefixLimited(use.prefix, path)) continue;
    if (!use.conditional) return 'covered';
    coverage = 'conditional';
  }
  return coverage;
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

export {
  appliedInFile,
  chainAppliesLimiter,
  isLimiter,
  limiterIsConnected,
  limitedReceiver,
  receiverDeclaration,
  summarizeProgram,
};
export type { CheckerHolder };
