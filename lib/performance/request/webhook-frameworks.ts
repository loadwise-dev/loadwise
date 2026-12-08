// webhook-missing-idempotency-check for handlers whose route is not an `app.post('/webhook', fn)`
// call: NestJS controller methods, file-routed handlers (Next.js, Remix and React Router, SvelteKit,
// Nuxt) and AdonisJS controller actions named in `router.post('/webhooks/...', [Controller, 'method'])`.
import { ts } from '../engine/compiler.js';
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
import type { CallExpression, ClassDeclaration, Expression, MethodDeclaration, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

interface WebhookHandler {
  handler: FunctionWithBody;
  route: string;
}

const webhookPath = /webhook/i;
const nestModule = '@nestjs/common';
const postExport = new Set(['POST']);
const actionExport = new Set(['action']);
const eventHandlerFactories = new Set(['defineEventHandler', 'eventHandler']);
// AdonisJS calls `handle` when a controller tuple names no method.
const adonisDefaultAction = 'handle';
// `export default handler` -> `const handler = defineEventHandler(fn)` -> `fn`, with one spare hop.
const maxHandlerHops = 4;
// Route segments that are not part of the URL: Next.js and SvelteKit `(group)` folders and Remix
// `_layout` pathless segments.
const pathlessSegment = /^(?:\(.*\)|_.*)$/;

// The URL path of a file route, without the segments that never reach the URL.
function fileRoute(path: string): string {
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

// `@Post('stripe')` and `@Controller({ path: 'webhooks' })`. Undefined when the decorator is
// absent; an empty string when its path is missing or not a literal.
function nestDecoratorPath(
  node: ClassDeclaration | MethodDeclaration,
  decoratorName: string,
  checker: CheckerAdapter,
): string | undefined {
  for (const modifier of node.modifiers ?? []) {
    if (!ts.isDecorator(modifier) || !ts.isCallExpression(modifier.expression)) continue;
    const decorator = modifier.expression;
    const binding = importedFrom(decorator.expression, checker);
    if (binding?.module !== nestModule || binding.exported !== decoratorName) continue;
    const argument = decorator.arguments[0] && ts.skipOuterExpressions(decorator.arguments[0]);
    if (argument && ts.isStringLiteralLike(argument)) return argument.text;
    if (!argument || !ts.isObjectLiteralExpression(argument)) return '';
    const path = argument.properties.find(
      (property) =>
        ts.isPropertyAssignment(property) && ts.isIdentifier(property.name) && property.name.text === 'path',
    );
    const value = path && ts.isPropertyAssignment(path) ? ts.skipOuterExpressions(path.initializer) : undefined;
    return value && ts.isStringLiteralLike(value) ? value.text : '';
  }
}

function nestWebhook(fn: FunctionWithBody, checker: CheckerAdapter, prefix = ''): WebhookHandler | undefined {
  if (!ts.isMethodDeclaration(fn) || !ts.isClassDeclaration(fn.parent)) return;
  const methodPath = nestDecoratorPath(fn, 'Post', checker);
  if (methodPath === undefined) return;
  const controllerPath = nestDecoratorPath(fn.parent, 'Controller', checker);
  if (controllerPath === undefined) return;
  const route = joinRoute(prefix, controllerPath, methodPath);
  return webhookPath.test(route) ? { handler: fn, route } : undefined;
}

export function mountedNestWebhooks(
  controller: ClassDeclaration,
  prefix: string,
  checker: CheckerAdapter,
): WebhookHandler[] {
  return controller.members.flatMap((member) => {
    if (!isFunctionWithBody(member) || nestWebhook(member, checker)) return [];
    const mounted = nestWebhook(member, checker, prefix);
    return mounted ? [mounted] : [];
  });
}

// The function behind an exported route: the declaration itself, `export const POST = async () =>
// {}`, Nuxt's `defineEventHandler(fn)` or `defineEventHandler({ handler: fn })`, or a function
// declared elsewhere in the file and exported by name.
function handlerFunction(node: Node | undefined, checker: CheckerAdapter, hops = 0): FunctionWithBody | undefined {
  if (!node || hops > maxHandlerHops) return;
  if (isFunctionWithBody(node)) return node;
  if (ts.isVariableDeclaration(node)) return handlerFunction(node.initializer, checker, hops + 1);
  const value = ts.skipOuterExpressions(node);
  if (ts.isIdentifier(value))
    return handlerFunction(checker.getSymbolAtLocation(value)?.valueDeclaration, checker, hops + 1);
  if (ts.isObjectLiteralExpression(value)) {
    const handler = value.properties.find(
      (property) =>
        ts.isPropertyAssignment(property) && ts.isIdentifier(property.name) && property.name.text === 'handler',
    );
    return handler && ts.isPropertyAssignment(handler)
      ? handlerFunction(handler.initializer, checker, hops + 1)
      : undefined;
  }
  if (!ts.isCallExpression(value) || !ts.isIdentifier(value.expression)) return;
  if (!eventHandlerFactories.has(value.expression.text)) return;
  return handlerFunction(value.arguments[0], checker, hops + 1);
}

const fileWebhooks = new WeakMap<SourceFile, readonly WebhookHandler[]>();

// Handlers of a file whose route, given by its location, names a webhook.
function fileRouteWebhooks(source: SourceFile, checker: CheckerAdapter): readonly WebhookHandler[] {
  const cached = fileWebhooks.get(source);
  if (cached) return cached;
  const path = scopedPath(source);
  const routes: [string, readonly { handler: Node }[]][] = [];
  const next = nextRoute.exec(path);
  if (next) routes.push([fileRoute(next[1]), namedExports(source, postExport)]);
  const pages = nextPagesApi.exec(path);
  if (pages) routes.push([joinRoute('api', pages[1]), defaultExport(source)]);
  const remix = remixRoute.exec(path);
  if (remix) routes.push([fileRoute(remix[1].replaceAll('.', '/')), namedExports(source, actionExport)]);
  const endpoint = svelteKitEndpoint.exec(path);
  if (endpoint) routes.push([fileRoute(endpoint[1]), namedExports(source, postExport)]);
  const nuxt = nuxtRoute.exec(path);
  if (nuxt && (!nuxt[2] || nuxt[2] === 'post')) routes.push([joinRoute(nuxt[1]), defaultExport(source)]);
  const webhooks: WebhookHandler[] = [];
  for (const [route, exported] of routes) {
    if (!webhookPath.test(route)) continue;
    for (const { handler } of exported) {
      const fn = handlerFunction(handler, checker);
      if (fn) webhooks.push({ handler: fn, route });
    }
  }
  fileWebhooks.set(source, webhooks);
  return webhooks;
}

function enclosingFunction(node: Node): FunctionWithBody | undefined {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isFunctionLike(current)) return isFunctionWithBody(current) ? current : undefined;
  }
}

// The Nest or file-routed webhook handler whose own body (not a nested callback) holds `call`.
function enclosingWebhookHandler(call: CallExpression, checker: CheckerAdapter): WebhookHandler | undefined {
  const fn = enclosingFunction(call);
  if (!fn) return;
  return (
    nestWebhook(fn, checker) ??
    fileRouteWebhooks(call.getSourceFile(), checker).find((webhook) => webhook.handler === fn)
  );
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

export { controllerAction, enclosingWebhookHandler, reportWebhookInsert };
