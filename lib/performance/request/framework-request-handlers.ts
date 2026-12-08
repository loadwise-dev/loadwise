// Request handlers of Koa, SvelteKit, Remix / React Router, Nuxt (h3) and AdonisJS. The shared
// detector in request-handlers.ts asks here after its own shapes. Each framework needs its own
// evidence: a registration call, a framework file location, or an import.
import { ts } from '../engine/compiler.js';
import type {
  BinaryExpression,
  BindingName,
  CallExpression,
  Declaration,
  FunctionLikeDeclaration,
  Node,
  SourceFile,
  TypeNode,
} from 'typescript';

type FrameworkHandlerKind = 'koa' | 'sveltekit' | 'remix' | 'h3' | 'adonis';

const KOA_ROUTE_METHODS = new Set(['get', 'post', 'put', 'patch', 'delete', 'del', 'all', 'head', 'options', 'use']);
const KOA_ASSIGNED_FIELDS = new Set(['body', 'status', 'type']);
const KOA_CONTEXT_CALLS = new Set(['redirect', 'throw', 'assert']);
const KOA_CONTEXT_NAME = 'ctx';
const KOA_NEXT_NAME = 'next';
// SvelteKit server modules. A universal `+page.ts` load also runs in the browser, so it is not one.
const SVELTEKIT_SERVER_FILE = /(?:^|[/\\])\+(server|page\.server|layout\.server)\.[cm]?[jt]s$/;
const SVELTEKIT_ENDPOINT_MODULE = 'server';
const SVELTEKIT_ACTIONS_MODULE = 'page.server';
const SVELTEKIT_ENDPOINTS = new Set(['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS', 'fallback']);
const SVELTEKIT_LOAD = 'load';
const SVELTEKIT_ACTIONS = 'actions';
const REMIX_EXPORTS = new Set(['loader', 'action']);
// Remix runs a route module's `loader` and `action` on the server. React Router does so in framework
// mode, which its server adapters and route typegen (`./+types/<route>`) mark.
const REMIX_MODULE = /^(?:@remix-run\/|@react-router\/|\.\/\+types\/)/;
const H3_FACTORIES = new Set(['defineEventHandler', 'eventHandler', 'defineCachedEventHandler']);
const H3_MODULES = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
// Nuxt and Nitro auto-import the factories in these folders only.
const NUXT_SERVER_FILE = /(?:^|[/\\])server[/\\](?:api|routes|middleware)[/\\]/;
const ADONIS_CONTROLLER_FILE = /(?:^|[/\\])app[/\\]controllers[/\\]/;
const ADONIS_CONTEXT_TYPES = new Set(['HttpContext', 'HttpContextContract']);
const ADONIS_CONTEXT_FIELDS = new Set(['request', 'response', 'params']);
// `ctx.body = rows` is how a Koa handler answers.
const KOA_RESPONSE_TARGETS = new Set([`${KOA_CONTEXT_NAME}.body`, `${KOA_CONTEXT_NAME}.response.body`]);
// `json(rows)` and React Router's `data(rows)` wrap the rows in the response.
const RESPONSE_HELPERS: Record<string, RegExp> = {
  json: /^(?:@sveltejs\/kit|@remix-run\/(?:node|cloudflare|deno|server-runtime))$/,
  data: /^(?:react-router|@remix-run\/(?:node|cloudflare|deno|server-runtime))$/,
};
const UNROUTABLE_MODIFIERS = ts.ModifierFlags.Private | ts.ModifierFlags.Protected | ts.ModifierFlags.Static;

function hasExportModifier(declaration: Declaration): boolean {
  return (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) !== 0;
}

// The name `fn` is exported under, looking through `(async (event) => ...) satisfies PageServerLoad`.
function exportedBindingName(fn: FunctionLikeDeclaration): string | undefined {
  if (ts.isFunctionDeclaration(fn)) return hasExportModifier(fn) ? fn.name?.text : undefined;
  let value: Node = fn;
  while (
    ts.isParenthesizedExpression(value.parent) ||
    ts.isSatisfiesExpression(value.parent) ||
    ts.isAsExpression(value.parent)
  )
    value = value.parent;
  const declaration = value.parent;
  const named =
    ts.isVariableDeclaration(declaration) && declaration.initializer === value && ts.isIdentifier(declaration.name);
  return named && hasExportModifier(declaration) ? declaration.name.text : undefined;
}

// `ctx.request…`, `ctx.body = x`, `ctx.status = n`, `ctx.redirect(…)` or `ctx.throw(…)`: uses only a
// Koa context has, unlike a canvas or bot context also called `ctx`.
function isKoaOnlyUse(node: Node, contextName: string): boolean {
  if (!ts.isPropertyAccessExpression(node) || !ts.isIdentifier(node.expression)) return false;
  if (node.expression.text !== contextName) return false;
  const member = node.name.text;
  const parent = node.parent;
  const assigned =
    ts.isBinaryExpression(parent) && parent.left === node && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken;
  const called = ts.isCallExpression(parent) && parent.expression === node;
  return (
    member === 'request' || (assigned && KOA_ASSIGNED_FIELDS.has(member)) || (called && KOA_CONTEXT_CALLS.has(member))
  );
}

// A nested function that declares its own `ctx` reads that binding, so its uses do not count.
function usesKoaContext(body: Node, contextName: string): boolean {
  const redeclares = (node: Node) =>
    ts.isFunctionLike(node) &&
    node.parameters.some((parameter) => ts.isIdentifier(parameter.name) && parameter.name.text === contextName);
  const visit = (node: Node): boolean =>
    isKoaOnlyUse(node, contextName) || (!redeclares(node) && !!ts.forEachChild(node, visit));
  return !!ts.forEachChild(body, visit);
}

// `router.get('/x', async (ctx) => …)` or `app.use(async (ctx, next) => …)`.
function isKoaRegistration(fn: FunctionLikeDeclaration): boolean {
  const call = fn.parent;
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  const method = call.expression.name.text;
  const position = call.arguments.findIndex((argument) => argument === fn);
  if (position < 0 || !KOA_ROUTE_METHODS.has(method)) return false;
  if (method === 'use') return true;
  return call.arguments
    .slice(0, position)
    .some((argument) => ts.isStringLiteralLike(argument) && argument.text.startsWith('/'));
}

function isKoaHandler(fn: FunctionLikeDeclaration): boolean {
  const [context, next, ...extra] = fn.parameters;
  if (extra.length || !context || !ts.isIdentifier(context.name) || context.name.text !== KOA_CONTEXT_NAME)
    return false;
  if (next && !(ts.isIdentifier(next.name) && next.name.text === KOA_NEXT_NAME)) return false;
  return isKoaRegistration(fn) && !!fn.body && usesKoaContext(fn.body, KOA_CONTEXT_NAME);
}

// `export const actions = { default: async (event) => … }`, possibly with `satisfies Actions`.
function isSvelteKitAction(fn: FunctionLikeDeclaration): boolean {
  const member = ts.isMethodDeclaration(fn) ? fn : fn.parent;
  const isMember = ts.isMethodDeclaration(member) || (ts.isPropertyAssignment(member) && member.initializer === fn);
  if (!isMember || !ts.isObjectLiteralExpression(member.parent)) return false;
  let actions: Node = member.parent;
  while (ts.isSatisfiesExpression(actions.parent) || ts.isAsExpression(actions.parent)) actions = actions.parent;
  const declaration = actions.parent;
  return (
    ts.isVariableDeclaration(declaration) &&
    ts.isIdentifier(declaration.name) &&
    declaration.name.text === SVELTEKIT_ACTIONS &&
    hasExportModifier(declaration)
  );
}

function isSvelteKitHandler(fn: FunctionLikeDeclaration): boolean {
  const module = SVELTEKIT_SERVER_FILE.exec(fn.getSourceFile().fileName)?.[1];
  if (!module) return false;
  const exported = exportedBindingName(fn);
  if (module === SVELTEKIT_ENDPOINT_MODULE) return exported !== undefined && SVELTEKIT_ENDPOINTS.has(exported);
  if (exported === SVELTEKIT_LOAD) return true;
  return module === SVELTEKIT_ACTIONS_MODULE && isSvelteKitAction(fn);
}

function importsFrom(file: SourceFile, pattern: RegExp): boolean {
  return file.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteralLike(statement.moduleSpecifier) &&
      pattern.test(statement.moduleSpecifier.text),
  );
}

function isRemixHandler(fn: FunctionLikeDeclaration): boolean {
  const exported = exportedBindingName(fn);
  return exported !== undefined && REMIX_EXPORTS.has(exported) && importsFrom(fn.getSourceFile(), REMIX_MODULE);
}

// The module and exported name a top-level named import binds `localName` to.
function namedImportOf(file: SourceFile, localName: string): { module: string; imported: string } | undefined {
  for (const statement of file.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteralLike(statement.moduleSpecifier)) continue;
    const bindings = statement.importClause?.namedBindings;
    if (!bindings || !ts.isNamedImports(bindings)) continue;
    const element = bindings.elements.find((item) => item.name.text === localName);
    if (element)
      return { module: statement.moduleSpecifier.text, imported: (element.propertyName ?? element.name).text };
  }
}

function declaresAtTopLevel(file: SourceFile, name: string): boolean {
  return file.statements.some((statement) => {
    if (ts.isFunctionDeclaration(statement)) return statement.name?.text === name;
    if (!ts.isVariableStatement(statement)) return false;
    return statement.declarationList.declarations.some(
      (declaration) => ts.isIdentifier(declaration.name) && declaration.name.text === name,
    );
  });
}

// `defineEventHandler((event) => …)` imported from h3, or auto-imported in a Nuxt server folder.
function isH3EventHandler(fn: FunctionLikeDeclaration): boolean {
  const call = fn.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== fn) return false;
  const factory = ts.skipOuterExpressions(call.expression);
  if (!ts.isIdentifier(factory)) return false;
  const file = fn.getSourceFile();
  const imported = namedImportOf(file, factory.text);
  if (imported) return H3_MODULES.has(imported.module) && H3_FACTORIES.has(imported.imported);
  return (
    H3_FACTORIES.has(factory.text) && NUXT_SERVER_FILE.test(file.fileName) && !declaresAtTopLevel(file, factory.text)
  );
}

function isAdonisContextType(type: TypeNode | undefined): boolean {
  return (
    !!type &&
    ts.isTypeReferenceNode(type) &&
    ts.isIdentifier(type.typeName) &&
    ADONIS_CONTEXT_TYPES.has(type.typeName.text)
  );
}

function destructuresAdonisContext(name: BindingName): boolean {
  if (!ts.isObjectBindingPattern(name)) return false;
  return name.elements.some((element) => {
    const key = element.propertyName ?? element.name;
    return ts.isIdentifier(key) && ADONIS_CONTEXT_FIELDS.has(key.text);
  });
}

// Adonis routes `[Controller, 'method']` only to public instance methods of a controller class.
function isAdonisControllerAction(fn: FunctionLikeDeclaration): boolean {
  if (!ts.isMethodDeclaration(fn) || !ts.isClassLike(fn.parent) || ts.isPrivateIdentifier(fn.name)) return false;
  if (ts.getCombinedModifierFlags(fn) & UNROUTABLE_MODIFIERS) return false;
  if (!ADONIS_CONTROLLER_FILE.test(fn.getSourceFile().fileName)) return false;
  const context = fn.parameters[0];
  return !!context && (isAdonisContextType(context.type) || destructuresAdonisContext(context.name));
}

const handlerKinds = new WeakMap<FunctionLikeDeclaration, FrameworkHandlerKind | null>();

function computeKind(fn: FunctionLikeDeclaration): FrameworkHandlerKind | undefined {
  if (isAdonisControllerAction(fn)) return 'adonis';
  if (isSvelteKitHandler(fn)) return 'sveltekit';
  if (isRemixHandler(fn)) return 'remix';
  if (isH3EventHandler(fn)) return 'h3';
  if (isKoaHandler(fn)) return 'koa';
}

/** Which of these frameworks registers `fn` as a request handler, if any. */
function frameworkHandlerKind(fn: FunctionLikeDeclaration): FrameworkHandlerKind | undefined {
  if (!fn.body) return undefined;
  const cached = handlerKinds.get(fn);
  if (cached !== undefined) return cached ?? undefined;
  const kind = computeKind(fn);
  handlerKinds.set(fn, kind ?? null);
  return kind;
}

/** `ctx.body = value` in a Koa handler sends `value`. */
function isKoaBodyWrite(assignment: BinaryExpression, value: Node, handler: FunctionLikeDeclaration): boolean {
  return (
    assignment.right === value &&
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    KOA_RESPONSE_TARGETS.has(ts.skipOuterExpressions(assignment.left).getText()) &&
    frameworkHandlerKind(handler) === 'koa'
  );
}

/** `json(rows)` from `@sveltejs/kit` or Remix, or `data(rows)` from React Router. */
function isFrameworkResponseCall(call: CallExpression): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isIdentifier(callee)) return false;
  const imported = namedImportOf(call.getSourceFile(), callee.text);
  const modules = imported && Object.hasOwn(RESPONSE_HELPERS, imported.imported) && RESPONSE_HELPERS[imported.imported];
  return !!modules && modules.test(imported.module);
}

export { frameworkHandlerKind, isKoaBodyWrite, isFrameworkResponseCall };
export type { FrameworkHandlerKind };
