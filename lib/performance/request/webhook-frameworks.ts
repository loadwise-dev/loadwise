// webhook-missing-idempotency-check for handlers whose route is not an `app.post('/webhook', fn)`
// call: NestJS controller methods, file-routed handlers (Next.js, Remix and React Router, SvelteKit,
// Nuxt) and AdonisJS controller actions named in `router.post('/webhooks/...', [Controller, 'method'])`.
import { ts } from '../engine/compiler.js';
import { constInitializer, effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { isFunctionWithBody } from '../analysis/call-syntax.js';
import { importedFrom } from '../../security/bindings.js';
import { scopedPath } from '../../security/auth-crypto/rate-limits.js';
import {
  defaultExport,
  namedExports,
  nextPagesApi,
  nextRoute,
  nuxtRoute,
  remixRoute,
  svelteKitEndpoint,
} from '../../security/auth-crypto/file-route-rate-limits.js';
import type {
  CallExpression,
  ClassDeclaration,
  Expression,
  ExportSpecifier,
  MethodDeclaration,
  Node,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter, TypeAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

interface WebhookHandler {
  handler: FunctionWithBody;
  route: string;
}

// A file-routed handler and the export that routes it, where a handler from another module is reported.
interface FileRouteWebhook extends WebhookHandler {
  at: Node;
}

const webhookPath = /webhook/i;
const nestModule = '@nestjs/common';
const postExport = new Set(['POST']);
const actionExport = new Set(['action']);
const defaultExportName = new Set(['default']);
const eventHandlerFactories = new Set(['defineEventHandler', 'eventHandler']);
const eventHandlerModules = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
// AdonisJS calls `handle` when a controller tuple names no method.
const adonisDefaultAction = 'handle';
// `export { handler as default }` -> `const handler = defineEventHandler({ handler })` -> `const
// handler = ...` -> `fn`, with one spare hop.
const maxHandlerHops = 7;
// Constants a Nest decorator path is read through: `const paths = [WEBHOOKS]`, `const WEBHOOKS = 'webhooks'`.
const maxPathHops = 4;
// Route segments that are not part of the URL: Next.js and SvelteKit `(group)` folders.
const groupSegment = /^\(.*\)$/;
// Remix also drops `_layout` pathless segments. A leading underscore stays in a SvelteKit URL.
const remixPathlessSegment = /^(?:\(.*\)|_.*)$/;

// The URL path of a file route, without the segments that never reach the URL.
function fileRoute(path: string, pathlessSegment = groupSegment): string {
  return joinRoute(...path.split('/').filter((segment) => !pathlessSegment.test(segment)));
}

function joinRoute(...segments: readonly string[]): string {
  return (
    '/' +
    segments
      .map((segment) => segment.replaceAll(/^\/+|\/+$/g, ''))
      .filter(Boolean)
      .join('/')
  );
}

// The strings a string literal type or a union of them holds, such as a constant object's member.
function literalStrings(type: TypeAdapter): string[] | undefined {
  const members = type.isUnion() ? (type.types ?? []) : [type];
  const values = members.map((member) => member.value);
  return values.length > 0 && values.every((value) => typeof value === 'string') ? values : undefined;
}

// The paths a Nest decorator argument names: a string, an array of strings, a constant holding them,
// or an expression whose type is a string literal. An unknown path is the empty string.
function nestPaths(node: Expression | undefined, checker: CheckerAdapter, hops = 0): string[] {
  const value = node && ts.skipOuterExpressions(node);
  if (!value || hops > maxPathHops) return [''];
  if (ts.isStringLiteralLike(value)) return [value.text];
  if (ts.isArrayLiteralExpression(value))
    return value.elements.flatMap((element) =>
      ts.isSpreadElement(element) ? [''] : nestPaths(element, checker, hops + 1),
    );
  const initializer = ts.isIdentifier(value) ? constInitializer(value, checker) : undefined;
  if (initializer) return nestPaths(initializer, checker, hops + 1);
  return literalStrings(checker.getTypeAtLocation(value)) ?? [''];
}

// `@Post('stripe')`, `@Controller(['webhooks', 'hooks'])` and `@Controller({ path: 'webhooks' })`.
// Undefined when the decorator is absent.
function nestDecoratorPaths(
  node: ClassDeclaration | MethodDeclaration,
  decoratorName: string,
  checker: CheckerAdapter,
): string[] | undefined {
  for (const modifier of node.modifiers ?? []) {
    if (!ts.isDecorator(modifier) || !ts.isCallExpression(modifier.expression)) continue;
    const decorator = modifier.expression;
    const binding = importedFrom(decorator.expression, checker);
    if (binding?.module !== nestModule || binding.exported !== decoratorName) continue;
    const argument = decorator.arguments[0] && ts.skipOuterExpressions(decorator.arguments[0]);
    if (!argument || !ts.isObjectLiteralExpression(argument)) return nestPaths(argument, checker);
    const path = effectiveProperty(argument, 'path', { guardSpreadGetters: true });
    if (path && path !== 'unknown') {
      if (ts.isPropertyAssignment(path)) return nestPaths(path.initializer, checker);
      if (ts.isShorthandPropertyAssignment(path)) return nestPaths(path.name, checker);
    }
    return [''];
  }
}

// A Nest controller or method mapped to several paths is a webhook when any joined path names one.
function nestWebhook(fn: FunctionWithBody, checker: CheckerAdapter): WebhookHandler | undefined {
  if (!ts.isMethodDeclaration(fn) || !ts.isClassDeclaration(fn.parent)) return;
  const methodPaths = nestDecoratorPaths(fn, 'Post', checker);
  if (methodPaths === undefined) return;
  const controllerPaths = nestDecoratorPaths(fn.parent, 'Controller', checker);
  const route = controllerPaths
    ?.flatMap((controllerPath) => methodPaths.map((methodPath) => joinRoute(controllerPath, methodPath)))
    .find((path) => webhookPath.test(path));
  return route === undefined ? undefined : { handler: fn, route };
}

// The declaration a name stands for, through an import or export alias.
function declarationOf(symbol: SymbolAdapter | undefined, checker: CheckerAdapter): Node | undefined {
  const target = symbol && symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
  return target?.valueDeclaration;
}

// Nuxt's `defineEventHandler`, auto-imported or imported under another name.
function isEventHandlerFactory(callee: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(callee)) return false;
  const binding = importedFrom(callee, checker);
  if (!binding) {
    const declarations = checker.getSymbolAtLocation(callee)?.declarations ?? [];
    return (
      eventHandlerFactories.has(callee.text) &&
      declarations.every(
        (declaration) =>
          declaration.getSourceFile().isDeclarationFile || (ts.isFunctionDeclaration(declaration) && !declaration.body),
      )
    );
  }
  return (
    binding.exported !== undefined &&
    eventHandlerModules.has(binding.module) &&
    eventHandlerFactories.has(binding.exported)
  );
}

// The function behind an exported route: the declaration itself, `export const POST = async () =>
// {}`, Nuxt's `defineEventHandler(fn)` or `defineEventHandler({ handler })`, a function declared
// elsewhere in the file or imported, or one exported through `export { handler as POST } from './stripe'`.
function handlerFunction(node: Node | undefined, checker: CheckerAdapter, hops = 0): FunctionWithBody | undefined {
  if (!node || hops > maxHandlerHops) return;
  if (isFunctionWithBody(node)) return node;
  if (ts.isVariableDeclaration(node) || ts.isPropertyAssignment(node))
    return handlerFunction(node.initializer, checker, hops + 1);
  if (ts.isExportSpecifier(node))
    return handlerFunction(declarationOf(checker.getSymbolAtLocation(node.name), checker), checker, hops + 1);
  if (ts.isShorthandPropertyAssignment(node))
    return handlerFunction(declarationOf(checker.getShorthandAssignmentValueSymbol(node), checker), checker, hops + 1);
  const value = ts.skipOuterExpressions(node);
  if (ts.isIdentifier(value))
    return handlerFunction(declarationOf(checker.getSymbolAtLocation(value), checker), checker, hops + 1);
  if (ts.isObjectLiteralExpression(value)) {
    const handler = effectiveProperty(value, 'handler', { guardSpreadGetters: true });
    return handler !== 'unknown' ? handlerFunction(handler, checker, hops + 1) : undefined;
  }
  if (!ts.isCallExpression(value) || !isEventHandlerFactory(value.expression, checker)) return;
  return handlerFunction(value.arguments[0], checker, hops + 1);
}

// `export { handler as POST }` and `export { POST } from './stripe'`, by exported name.
function exportSpecifiers(source: SourceFile, names: ReadonlySet<string>): { at: Node; handler: ExportSpecifier }[] {
  return source.statements.flatMap((statement) =>
    ts.isExportDeclaration(statement) &&
    !statement.isTypeOnly &&
    statement.exportClause &&
    ts.isNamedExports(statement.exportClause)
      ? statement.exportClause.elements
          .filter((specifier) => !specifier.isTypeOnly && names.has(specifier.name.text))
          .map((specifier) => ({ at: specifier.name, handler: specifier }))
      : [],
  );
}

function routeExports(source: SourceFile, names: ReadonlySet<string>): readonly { at: Node; handler: Node }[] {
  return [...namedExports(source, names), ...exportSpecifiers(source, names)];
}

function defaultRouteExports(source: SourceFile): readonly { at: Node; handler: Node }[] {
  return [...defaultExport(source), ...exportSpecifiers(source, defaultExportName)];
}

// Handlers of a file whose route, given by its location, names a webhook.
function fileRouteWebhooks(source: SourceFile, checker: CheckerAdapter): readonly FileRouteWebhook[] {
  const path = scopedPath(source);
  const routes: [string, readonly { at: Node; handler: Node }[]][] = [];
  const next = nextRoute.exec(path);
  if (next) routes.push([fileRoute(next[1]), routeExports(source, postExport)]);
  const pages = nextPagesApi.exec(path);
  if (pages) routes.push([joinRoute('api', pages[1]), defaultRouteExports(source)]);
  const remix = remixRoute.exec(path);
  if (remix)
    routes.push([fileRoute(remix[1].replaceAll('.', '/'), remixPathlessSegment), routeExports(source, actionExport)]);
  const endpoint = svelteKitEndpoint.exec(path);
  if (endpoint) routes.push([fileRoute(endpoint[1]), routeExports(source, postExport)]);
  const nuxt = nuxtRoute.exec(path);
  if (nuxt && (!nuxt[2] || nuxt[2] === 'post')) routes.push([joinRoute(nuxt[1]), defaultRouteExports(source)]);
  const webhooks: FileRouteWebhook[] = [];
  for (const [route, exported] of routes) {
    if (!webhookPath.test(route)) continue;
    for (const { at, handler } of exported) {
      const fn = handlerFunction(handler, checker);
      if (fn) webhooks.push({ at, handler: fn, route });
    }
  }
  return webhooks;
}

function enclosingFunction(node: Node): FunctionWithBody | undefined {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isFunctionLike(current)) return isFunctionWithBody(current) ? current : undefined;
  }
}

// The Nest webhook handler whose own body (not a nested callback) holds `call`.
function enclosingWebhookHandler(call: CallExpression, checker: CheckerAdapter): WebhookHandler | undefined {
  const fn = enclosingFunction(call);
  return fn && nestWebhook(fn, checker);
}

// `() => import('#controllers/webhooks_controller')`, the lazy controller form AdonisJS generates,
// inline or through `const WebhooksController = () => import(...)`.
function lazyImport(node: Expression, checker: CheckerAdapter): CallExpression | undefined {
  let target = node;
  if (ts.isIdentifier(target)) {
    const declaration = checker.getSymbolAtLocation(target)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
    target = ts.skipOuterExpressions(declaration.initializer);
  }
  if (!ts.isArrowFunction(target) || target.parameters.length > 0 || ts.isBlock(target.body)) return;
  const body = ts.skipOuterExpressions(target.body);
  return ts.isCallExpression(body) && body.expression.kind === ts.SyntaxKind.ImportKeyword ? body : undefined;
}

// `export default class WebhooksController {}` in the module a lazy import loads.
function defaultExportedClass(module: Node | undefined): ClassDeclaration | undefined {
  if (!module || !ts.isSourceFile(module)) return;
  return module.statements.find(
    (statement): statement is ClassDeclaration =>
      ts.isClassDeclaration(statement) &&
      !!statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.DefaultKeyword),
  );
}

function controllerClass(node: Expression, checker: CheckerAdapter): ClassDeclaration | undefined {
  const controller = ts.skipOuterExpressions(node);
  const imported = lazyImport(controller, checker);
  if (imported) {
    const specifier = imported.arguments[0];
    return specifier && defaultExportedClass(checker.getSymbolAtLocation(specifier)?.valueDeclaration);
  }
  let symbol = checker.getTypeAtLocation(controller).getSymbol();
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  return declaration && ts.isClassDeclaration(declaration) ? declaration : undefined;
}

// The controller method of an AdonisJS route tuple: `[WebhooksController, 'stripe']`.
function controllerAction(handler: Expression | undefined, checker: CheckerAdapter): FunctionWithBody | undefined {
  const tuple = handler && ts.skipOuterExpressions(handler);
  if (!tuple || !ts.isArrayLiteralExpression(tuple) || tuple.elements.length === 0 || tuple.elements.length > 2) return;
  const [controller, method] = tuple.elements;
  const methodName = method === undefined ? adonisDefaultAction : ts.isStringLiteralLike(method) && method.text;
  if (!methodName || ts.isSpreadElement(controller)) return;
  const action = controllerClass(controller, checker)?.members.find(
    (member): member is MethodDeclaration =>
      ts.isMethodDeclaration(member) &&
      (ts.isIdentifier(member.name) || ts.isStringLiteral(member.name)) &&
      member.name.text === methodName,
  );
  return isFunctionWithBody(action) ? action : undefined;
}

function reportWebhookInsert(node: Node, route: string, context: PerformanceRuleContext): void {
  context.report(
    node,
    'webhook-missing-idempotency-check',
    `Webhook route \`${route}\` inserts a row without a visible atomic event-id guard. Concurrent deliveries can both pass a lookup. Enforce a unique event ID and handle duplicate events before applying the effect.`,
    'The check may live in middleware or the insert may be keyed by the event id through a unique index; confirm before changing.',
  );
}

export { controllerAction, enclosingWebhookHandler, fileRouteWebhooks, reportWebhookInsert };
