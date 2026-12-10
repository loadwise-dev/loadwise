// webhook-missing-idempotency-check for handlers whose route is not an `app.post('/webhook', fn)`
// call: NestJS controller methods, file-routed handlers (Next.js, Remix and React Router, SvelteKit,
// Nuxt) and AdonisJS controller actions named in `router.post('/webhooks/...', [Controller, 'method'])`.
import { ts } from '../engine/compiler.js';
import { effectiveProperty, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { valueSymbol } from './phase5-ast.js';
import { isFunctionWithBody } from '../analysis/call-syntax.js';
import { isConstAssertion } from '../collections/collection-bindings.js';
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
  BinaryExpression,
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
const arrayMutators = new Set(['push', 'pop', 'shift', 'unshift', 'splice', 'sort', 'reverse', 'fill', 'copyWithin']);
// Route segments that are not part of the URL: Next.js and SvelteKit `(group)` folders.
const groupSegment = /^\(.*\)$/;
const privateNextSegment = /(?:^|\/)_/;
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

function isAssignmentExpression(node: Node): node is BinaryExpression {
  return (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  );
}

function isMutatedArrayBinding(declaration: Node, checker: CheckerAdapter): boolean {
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const symbol = checker.getSymbolAtLocation(declaration.name);
  if (!symbol) return false;
  let mutated = false;
  const visit = (node: Node): void => {
    if (mutated) return;
    if (ts.isIdentifier(node) && checker.getSymbolAtLocation(node) === symbol) {
      const parent = node.parent;
      if (ts.isElementAccessExpression(parent) && parent.expression === node) {
        const outer = parent.parent;
        if (
          (isAssignmentExpression(outer) && outer.left === parent) ||
          ts.isDeleteExpression(outer) ||
          ((ts.isPrefixUnaryExpression(outer) || ts.isPostfixUnaryExpression(outer)) &&
            (outer.operator === ts.SyntaxKind.PlusPlusToken || outer.operator === ts.SyntaxKind.MinusMinusToken))
        ) {
          mutated = true;
          return;
        }
      } else if (ts.isPropertyAccessExpression(parent) && parent.expression === node) {
        const outer = parent.parent;
        if (
          (arrayMutators.has(parent.name.text) && ts.isCallExpression(outer) && outer.expression === parent) ||
          (parent.name.text === 'length' && isAssignmentExpression(outer) && outer.left === parent)
        ) {
          mutated = true;
          return;
        }
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(declaration.getSourceFile());
  return mutated;
}

// The paths a Nest decorator argument names: a string, an array of strings, a constant holding them,
// or an expression whose type is a string literal. An unknown path is the empty string.
function nestPaths(node: Expression | undefined, checker: CheckerAdapter): string[] {
  const pending = [{ expression: node, crossModule: false }];
  const visited = new Set<Expression>();
  const paths: string[] = [];
  for (let item = pending.pop(); item; item = pending.pop()) {
    const next = item.expression;
    const value = next && ts.skipOuterExpressions(next);
    if (!next || !value || ts.isSpreadElement(value) || visited.has(value)) {
      paths.push('');
      continue;
    }
    visited.add(value);
    if (ts.isStringLiteralLike(value)) {
      paths.push(value.text);
      continue;
    }
    if (ts.isArrayLiteralExpression(value)) {
      // Imported arrays can otherwise be changed by another module before decorator evaluation.
      if (item.crossModule && !isConstAssertion(next)) {
        paths.push('');
        continue;
      }
      for (const element of value.elements.toReversed())
        pending.push({ expression: element, crossModule: item.crossModule });
      continue;
    }
    const declaration = ts.isIdentifier(value) ? declarationOf(valueSymbol(value, checker), checker) : undefined;
    if (
      declaration &&
      ts.isVariableDeclaration(declaration) &&
      declaration.parent.flags & ts.NodeFlags.Const &&
      declaration.initializer &&
      !isMutatedArrayBinding(declaration, checker)
    ) {
      pending.push({
        expression: declaration.initializer,
        crossModule: item.crossModule || declaration.getSourceFile() !== value.getSourceFile(),
      });
    } else paths.push(...(literalStrings(checker.getTypeAtLocation(value)) ?? ['']));
  }
  return paths;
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
function nestWebhook(fn: FunctionWithBody, checker: CheckerAdapter, prefix = ''): WebhookHandler | undefined {
  if (!ts.isMethodDeclaration(fn) || !ts.isClassDeclaration(fn.parent)) return;
  const methodPaths = nestDecoratorPaths(fn, 'Post', checker);
  if (methodPaths === undefined) return;
  const controllerPaths = nestDecoratorPaths(fn.parent, 'Controller', checker);
  const route = controllerPaths
    ?.flatMap((controllerPath) => methodPaths.map((methodPath) => joinRoute(prefix, controllerPath, methodPath)))
    .find((path) => webhookPath.test(path));
  return route === undefined ? undefined : { handler: fn, route };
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

function isMutatedHandlerObject(declaration: Node, checker: CheckerAdapter): boolean {
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  if (!initializer || !ts.isObjectLiteralExpression(initializer)) return false;
  const symbol = checker.getSymbolAtLocation(declaration.name);
  if (!symbol) return false;
  let mutated = false;
  const visit = (node: Node): void => {
    if (mutated) return;
    if (ts.isIdentifier(node) && checker.getSymbolAtLocation(node) === symbol) {
      const parent = node.parent;
      if (
        (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) &&
        parent.expression === node &&
        staticMemberName(parent) === 'handler'
      ) {
        const outer = parent.parent;
        if ((isAssignmentExpression(outer) && outer.left === parent) || ts.isDeleteExpression(outer)) {
          mutated = true;
          return;
        }
      } else if (ts.isCallExpression(parent) && parent.arguments[0] === node) {
        const callee = ts.skipOuterExpressions(parent.expression);
        if (
          ts.isPropertyAccessExpression(callee) &&
          ts.isIdentifier(callee.expression) &&
          callee.expression.text === 'Object' &&
          callee.name.text === 'assign'
        ) {
          mutated = true;
          return;
        }
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(declaration.getSourceFile());
  return mutated;
}

function handlerTarget(node: Node, checker: CheckerAdapter): Node | undefined {
  if (ts.isVariableDeclaration(node)) {
    if (!ts.isVariableDeclarationList(node.parent) || !(node.parent.flags & ts.NodeFlags.Const)) return;
    return isMutatedHandlerObject(node, checker) ? undefined : node.initializer;
  }
  if (ts.isPropertyAssignment(node)) return node.initializer;
  if (ts.isExportSpecifier(node)) return declarationOf(checker.getSymbolAtLocation(node.name), checker);
  if (ts.isShorthandPropertyAssignment(node))
    return declarationOf(checker.getShorthandAssignmentValueSymbol(node), checker);
  const value = ts.skipOuterExpressions(node);
  if (ts.isIdentifier(value)) return declarationOf(checker.getSymbolAtLocation(value), checker);
  if (ts.isObjectLiteralExpression(value)) {
    const handler = effectiveProperty(value, 'handler', { guardSpreadGetters: true });
    return handler !== 'unknown' ? handler : undefined;
  }
  if (!ts.isCallExpression(value) || !isEventHandlerFactory(value.expression, checker)) return;
  return value.arguments[0];
}

// Follow route exports, supported factory options and their aliases until the handler or a cycle.
function handlerFunction(node: Node | undefined, checker: CheckerAdapter): FunctionWithBody | undefined {
  const visited = new Set<Node>();
  while (node && !visited.has(node)) {
    if (isFunctionWithBody(node)) return node;
    visited.add(node);
    node = handlerTarget(node, checker);
  }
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
  if (next && !privateNextSegment.test(next[1])) routes.push([fileRoute(next[1]), routeExports(source, postExport)]);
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
