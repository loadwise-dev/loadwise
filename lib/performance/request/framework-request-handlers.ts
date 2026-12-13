// Request handlers of Koa, SvelteKit, Remix / React Router, Nuxt (h3) and AdonisJS. The shared
// detector in request-handlers.ts asks here after its own shapes. Each framework needs its own
// evidence: a registration call, a framework file location, or an import.
import { ts } from '../../shared/analysis/compiler.js';
import { bindingScopeOf, findLexicalDeclaration } from '../../security/lexical-declaration.js';
import {
  apiImport,
  bindingOf,
  effectiveProperty,
  exportedNames,
  findVariableDeclarationInScope,
  handlerExportNames,
  hasNamedExportModifier,
  importBindings,
  importsFrom,
  isFrameworkGlobal,
  isRegisteredHandler,
  memberOf,
  namedHandlerBindings,
  nonReassignedInitializer,
  recordNamedHandler,
  staticPropertyName,
} from './framework-handler-imports.js';
import type { HandlerBindings } from './framework-handler-imports.js';
import type {
  BinaryExpression,
  BindingName,
  CallExpression,
  Expression,
  FunctionLikeDeclaration,
  Identifier,
  MethodDeclaration,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  PropertyAssignment,
  SourceFile,
  TypeNode,
} from 'typescript';

type FrameworkHandlerKind = 'koa' | 'sveltekit' | 'remix' | 'h3' | 'adonis';

const KOA_ROUTE_METHODS = new Set(['get', 'post', 'put', 'patch', 'delete', 'del', 'all', 'head', 'options', 'use']);
const KOA_PACKAGES = /^(?:koa|@koa\/router|koa-router)$/;
const KOA_ROUTER_PACKAGES = new Set(['@koa/router', 'koa-router']);
const KOA_ASSIGNED_FIELDS = new Set(['body', 'status', 'type']);
const KOA_INPUT_FIELDS = new Set(['query', 'params']);
const KOA_CONTEXT_CALLS = new Set(['redirect', 'throw', 'assert']);
const KOA_CONTEXT_NAME = 'ctx';
const RESPONSE_BODY = 'body';
// The native engine swaps the active `ts` module after this one loads, and its SyntaxKind numbering
// differs from the bundled compiler's, so token kinds are read from the active module, not captured.
let assignmentOperatorsFor: typeof ts.SyntaxKind | undefined;
let assignmentOperators = new Set<number>();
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
const REMIX_ADAPTERS = /^(?:@remix-run\/|@react-router\/)/;
const REMIX_ROUTE_TYPES = /^\.\/\+types\//;
const REACT_ROUTER_ROUTE = /(?:^|[/\\])app[/\\]routes[/\\]/;
const REACT_ROUTER_PACKAGE = 'react-router';
const H3_FACTORIES = new Set(['defineEventHandler', 'eventHandler', 'defineCachedEventHandler']);
const H3_MODULES = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
const H3_HANDLER_MEMBER = 'handler';
// h3's `send(event, data)` writes the data to the response itself.
const H3_SEND = 'send';
// Nuxt and Nitro auto-import the factories in these folders only.
const NUXT_SERVER_FILE = /(?:^|[/\\])server[/\\](?:api|routes|middleware)[/\\]/;
const ADONIS_CONTROLLER_FILE = /(?:^|[/\\])app[/\\]controllers[/\\]/;
const ADONIS_CONTEXT_MODULE = /^(?:@adonisjs\/(?:core(?:\/http)?|http-server)|@ioc:Adonis\/Core\/HttpContext)$/;
const ADONIS_ROUTER_MODULES = /^(?:@adonisjs\/(?:core\/services\/router|http-server)|@ioc:Adonis\/Core\/Route)$/;
const ADONIS_ROUTE_METHODS = new Set(['get', 'post', 'put', 'patch', 'delete', 'any', 'head', 'options', 'route']);
const ADONIS_CONTEXT_TYPES = new Set(['HttpContext', 'HttpContextContract']);
const ADONIS_CONTEXT_FIELDS = new Set(['request', 'response', 'params']);
// `response.ok(rows)` and its siblings are the AdonisJS senders that carry the body they are given.
const ADONIS_RESPONSE_METHODS = new Set(['ok', 'created', 'accepted']);
const ADONIS_RESPONSE_FIELD = 'response';
// `json(rows)` and React Router's `data(rows)` wrap the rows in the response.
const RESPONSE_HELPERS: Record<string, RegExp> = {
  json: /^(?:@sveltejs\/kit|@remix-run\/(?:node|cloudflare|deno|server-runtime))$/,
  data: /^(?:react-router|@remix-run\/(?:node|cloudflare|deno|server-runtime))$/,
};
const UNROUTABLE_MODIFIERS = ts.ModifierFlags.Private | ts.ModifierFlags.Protected | ts.ModifierFlags.Static;

// `=`, `??=`, `||=` and `&&=` write the assigned value into the response body.
function isValueAssignmentOperator(kind: number): boolean {
  const kinds = ts.SyntaxKind;
  if (assignmentOperatorsFor !== kinds) {
    assignmentOperatorsFor = kinds;
    assignmentOperators = new Set<number>([
      kinds.EqualsToken,
      kinds.QuestionQuestionEqualsToken,
      kinds.BarBarEqualsToken,
      kinds.AmpersandAmpersandEqualsToken,
    ]);
  }
  return assignmentOperators.has(kind);
}

function koaBodyReceiver(value: Node): Identifier | undefined {
  const node = ts.skipOuterExpressions(value);
  if (!ts.isPropertyAccessExpression(node) || node.name.text !== RESPONSE_BODY) return;
  const owner = ts.skipOuterExpressions(node.expression);
  const root = ts.isPropertyAccessExpression(owner) && owner.name.text === 'response' ? owner.expression : owner;
  if (ts.isIdentifier(root) && root.text === KOA_CONTEXT_NAME) return root;
}

function isKoaOnlyUse(node: Node, handler: FunctionLikeDeclaration): boolean {
  if (!ts.isPropertyAccessExpression(node)) return false;
  const parent = node.parent;
  const isAssigned =
    ts.isBinaryExpression(parent) && parent.left === node && isValueAssignmentOperator(parent.operatorToken.kind);
  const body = isAssigned && koaBodyReceiver(node);
  if (body) return bindingScopeOf(body) === handler;
  const receiver = node.expression;
  if (!ts.isIdentifier(receiver) || receiver.text !== KOA_CONTEXT_NAME) return false;
  if (bindingScopeOf(receiver) !== handler) return false;
  if (
    node.name.text === 'request' ||
    KOA_INPUT_FIELDS.has(node.name.text) ||
    (isAssigned && KOA_ASSIGNED_FIELDS.has(node.name.text))
  )
    return true;
  return ts.isCallExpression(parent) && parent.expression === node && KOA_CONTEXT_CALLS.has(node.name.text);
}

// A nested function that declares its own `ctx` reads that binding, so its uses do not count.
function usesKoaContext(body: Node, handler: FunctionLikeDeclaration): boolean {
  const redeclares = (node: Node) =>
    ts.isFunctionLike(node) &&
    node.parameters.some((parameter) => ts.isIdentifier(parameter.name) && parameter.name.text === KOA_CONTEXT_NAME);
  const visit = (node: Node): boolean =>
    isKoaOnlyUse(node, handler) || (!redeclares(node) && !!ts.forEachChild(node, visit));
  return !!ts.forEachChild(body, visit);
}

function koaTypePackage(type: TypeNode | undefined): string | undefined {
  if (!type || !ts.isTypeReferenceNode(type)) return;
  const name = type.typeName;
  const binding = ts.isIdentifier(name) ? bindingOf(name) : memberOf(name.left, name.right.text);
  if (binding && KOA_PACKAGES.test(binding.module)) return binding.module;
}

function declaredKoaTypePackage(identifier: Identifier): string | undefined {
  const scope = bindingScopeOf(identifier);
  if (!scope) return;
  if (ts.isFunctionLike(scope)) {
    const param = scope.parameters.find((p) => ts.isIdentifier(p.name) && p.name.text === identifier.text);
    if (param) return koaTypePackage(param.type);
  }
  const decl = findVariableDeclarationInScope(scope, identifier.text);
  if (decl) return koaTypePackage(decl.type);
}

// Single-file AST limitation: imported router instances without a local `new Koa()` /
// `new Router()` initializer or Koa/Router type annotation lack single-file provenance and are
// not matched to avoid false positives.
function koaReceiverPackage(receiver: Expression): string | undefined {
  let raw = receiver;
  while (ts.isParenthesizedExpression(raw)) raw = raw.expression;
  if (ts.isAsExpression(raw) || ts.isSatisfiesExpression(raw)) {
    const typed = koaTypePackage(raw.type);
    if (typed) return typed;
  }
  const value = ts.skipOuterExpressions(receiver);
  if (ts.isIdentifier(value)) {
    const typed = declaredKoaTypePackage(value);
    if (typed) return typed;
  }
  const initializer = ts.isIdentifier(value) ? nonReassignedInitializer(value) : value;
  if (!initializer || !ts.isNewExpression(initializer)) return;
  const constructor = apiImport(ts.skipOuterExpressions(initializer.expression));
  if (constructor && !constructor.typeOnly && KOA_PACKAGES.test(constructor.module)) return constructor.module;
}

function isKoaRoutePathNode(node: Node, active: Set<Node>, memo: Map<Node, boolean>): boolean {
  if (!ts.isExpression(node)) return false;
  const value = ts.skipOuterExpressions(node);
  const cached = memo.get(value);
  if (cached !== undefined) return cached;
  if (active.has(value)) return false;

  const resolved = ts.isIdentifier(value) ? nonReassignedInitializer(value) : value;
  if (!resolved) {
    const result = ts.isIdentifier(value);
    memo.set(value, result);
    return result;
  }

  const resolvedCached = memo.get(resolved);
  if (resolvedCached !== undefined) {
    memo.set(value, resolvedCached);
    return resolvedCached;
  }
  if (active.has(resolved)) return false;

  active.add(value);
  active.add(resolved);
  let result = false;
  if (ts.isStringLiteralLike(resolved)) {
    result = resolved.text.startsWith('/');
  } else if (ts.isRegularExpressionLiteral(resolved)) {
    result = true;
  } else if (ts.isArrayLiteralExpression(resolved)) {
    result =
      resolved.elements.length > 0 && resolved.elements.every((element) => isKoaRoutePathNode(element, active, memo));
  }
  active.delete(value);
  active.delete(resolved);
  memo.set(value, result);
  memo.set(resolved, result);
  return result;
}

function isKoaRoutePath(node: Node): boolean {
  return isKoaRoutePathNode(node, new Set(), new Map());
}

function isKoaMethodList(node: Expression): boolean {
  const value = ts.skipOuterExpressions(node);
  const resolved = ts.isIdentifier(value) ? nonReassignedInitializer(value) : value;
  if (!resolved) return ts.isIdentifier(value);
  if (!ts.isArrayLiteralExpression(resolved) || !resolved.elements.length) return false;
  return resolved.elements.every(
    (method) => ts.isStringLiteralLike(method) && KOA_ROUTE_METHODS.has(method.text.toLowerCase()),
  );
}

function isKoaRegisterSlot(call: CallExpression, position: number): boolean {
  const [route, methods] = call.arguments;
  return position >= 2 && !!route && isKoaRoutePath(route) && !!methods && isKoaMethodList(methods);
}

function isKoaRegistrationSlot(call: CallExpression, access: PropertyAccessExpression, position: number): boolean {
  const method = access.name.text;
  if (position < 0 || (!KOA_ROUTE_METHODS.has(method) && method !== 'register')) return false;
  const owner = koaReceiverPackage(access.expression);
  if (!owner) return false;
  if (method === 'use') return true;
  if (!KOA_ROUTER_PACKAGES.has(owner)) return false;
  if (method === 'register') return isKoaRegisterSlot(call, position);
  return call.arguments.slice(0, position).some(isKoaRoutePath);
}

const namedKoaHandlers = new WeakMap<SourceFile, HandlerBindings>();
const namedH3Handlers = new WeakMap<SourceFile, HandlerBindings>();
const namedSvelteKitActions = new WeakMap<SourceFile, HandlerBindings>();

function collectNamedKoaHandlers(node: Node, handlers: HandlerBindings): void {
  if (!ts.isCallExpression(node)) return;
  const access = node.expression;
  if (!ts.isPropertyAccessExpression(access)) return;
  node.arguments.forEach((argument, position) => {
    if (isKoaRegistrationSlot(node, access, position)) recordNamedHandler(argument, handlers);
  });
}

function koaSlotArgument(
  fn: FunctionLikeDeclaration,
): { call: CallExpression; access: PropertyAccessExpression; position: number } | undefined {
  let node: Node = fn;
  while (node.parent && (ts.skipOuterExpressions(node.parent) === node || ts.isArrayLiteralExpression(node.parent))) {
    node = node.parent;
  }
  const call = node.parent;
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return;
  const position = call.arguments.findIndex((argument) => argument === node);
  if (position < 0) return;
  return { call, access: call.expression, position };
}

function isKoaRegistration(fn: FunctionLikeDeclaration): boolean {
  const slot = koaSlotArgument(fn);
  if (slot) return isKoaRegistrationSlot(slot.call, slot.access, slot.position);

  const file = fn.getSourceFile();
  return (
    importsFrom(file, KOA_PACKAGES) &&
    isRegisteredHandler(fn, namedHandlerBindings(file, namedKoaHandlers, collectNamedKoaHandlers))
  );
}

function isKoaHandler(fn: FunctionLikeDeclaration): boolean {
  const [context, , ...extra] = fn.parameters;
  if (extra.length || !context || !ts.isIdentifier(context.name) || context.name.text !== KOA_CONTEXT_NAME)
    return false;
  return isKoaRegistration(fn) && !!fn.body && usesKoaContext(fn.body, fn);
}

function isExportedSvelteKitActionsObject(objectLiteral: ObjectLiteralExpression): boolean {
  let actions: Node = objectLiteral;
  while (
    ts.isParenthesizedExpression(actions.parent) ||
    ts.isSatisfiesExpression(actions.parent) ||
    ts.isAsExpression(actions.parent)
  ) {
    actions = actions.parent;
  }
  const declaration = actions.parent;
  return ts.isVariableDeclaration(declaration) && exportedNames(declaration).includes(SVELTEKIT_ACTIONS);
}

function collectNamedSvelteKitActions(node: Node, handlers: HandlerBindings): void {
  if (!ts.isObjectLiteralExpression(node) || !isExportedSvelteKitActionsObject(node)) return;
  // Only the members a read actually gets are actions: a later duplicate replaces an earlier one,
  // and a spread may replace any member written before it, which this file cannot resolve.
  const effective = new Set<ObjectLiteralElementLike>();
  const seen = new Set<string>();
  for (let index = node.properties.length - 1; index >= 0; index -= 1) {
    const property = node.properties[index];
    if (ts.isSpreadAssignment(property)) break;
    const key = staticPropertyName(property.name);
    if (key === undefined) break;
    if (seen.has(key)) continue;
    seen.add(key);
    effective.add(property);
  }
  for (const prop of effective) {
    if (ts.isShorthandPropertyAssignment(prop)) recordNamedHandler(prop.name, handlers);
    else if (ts.isPropertyAssignment(prop)) recordNamedHandler(prop.initializer, handlers);
  }
}

// The action a reader of the exported object gets for this member's name, not an overridden one.
function isEffectiveSvelteKitActionMember(
  object: ObjectLiteralExpression,
  member: MethodDeclaration | PropertyAssignment,
): boolean {
  const key = staticPropertyName(member.name);
  return key !== undefined && effectiveProperty(object, key) === member;
}

// `export const actions = { default: async (event) => … }`, possibly with `satisfies Actions`.
function isSvelteKitAction(fn: FunctionLikeDeclaration): boolean {
  const member = ts.isMethodDeclaration(fn)
    ? fn
    : ts.isPropertyAssignment(fn.parent) && fn.parent.initializer === fn
      ? fn.parent
      : undefined;
  if (member && ts.isObjectLiteralExpression(member.parent) && isExportedSvelteKitActionsObject(member.parent)) {
    return isEffectiveSvelteKitActionMember(member.parent, member);
  }
  const file = fn.getSourceFile();
  return isRegisteredHandler(fn, namedHandlerBindings(file, namedSvelteKitActions, collectNamedSvelteKitActions));
}

function isSvelteKitHandler(fn: FunctionLikeDeclaration): boolean {
  const module = SVELTEKIT_SERVER_FILE.exec(fn.getSourceFile().fileName)?.[1];
  if (!module) return false;
  const exported = handlerExportNames(fn);
  if (module === SVELTEKIT_ENDPOINT_MODULE) return exported.some((name) => SVELTEKIT_ENDPOINTS.has(name));
  if (exported.includes(SVELTEKIT_LOAD)) return true;
  return module === SVELTEKIT_ACTIONS_MODULE && isSvelteKitAction(fn);
}

function isReactRouterData(node: Node): boolean {
  if (!ts.isCallExpression(node)) return false;
  const binding = apiImport(ts.skipOuterExpressions(node.expression));
  return binding?.module === REACT_ROUTER_PACKAGE && binding.imported === 'data' && !binding.typeOnly;
}

function returnsReactRouterData(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isReturnStatement(node))
    return !!node.expression && isReactRouterData(ts.skipOuterExpressions(node.expression));
  return !!ts.forEachChild(node, (child) => returnsReactRouterData(child) || undefined);
}

function isRemixHandler(fn: FunctionLikeDeclaration): boolean {
  const file = fn.getSourceFile();
  const hasGeneratedTypes = importsFrom(file, REMIX_ROUTE_TYPES);
  if (!hasGeneratedTypes && !REACT_ROUTER_ROUTE.test(file.fileName)) return false;
  if (!handlerExportNames(fn).some((name) => REMIX_EXPORTS.has(name))) return false;
  return (
    hasGeneratedTypes ||
    importsFrom(file, REMIX_ADAPTERS) ||
    (!!fn.body && (isReactRouterData(fn.body) || returnsReactRouterData(fn.body)))
  );
}

function h3HelperName(callee: Expression, names: ReadonlySet<string>): string | undefined {
  const binding = apiImport(callee);
  if (binding) {
    return !binding.typeOnly && H3_MODULES.has(binding.module) && names.has(binding.imported)
      ? binding.imported
      : undefined;
  }
  if (!ts.isIdentifier(callee) || !names.has(callee.text) || !NUXT_SERVER_FILE.test(callee.getSourceFile().fileName))
    return;
  if (!findLexicalDeclaration(callee)) return callee.text;
}

function isH3FactoryCall(call: CallExpression): boolean {
  return h3HelperName(ts.skipOuterExpressions(call.expression), H3_FACTORIES) !== undefined;
}

// `defineEventHandler({ handler: fn })` takes the callback in the options object's `handler` member.
function h3OptionsCall(node: Node): CallExpression | undefined {
  const property = node.parent;
  if (
    !ts.isPropertyAssignment(property) ||
    property.initializer !== node ||
    !ts.isIdentifier(property.name) ||
    property.name.text !== H3_HANDLER_MEMBER
  )
    return;
  const options = property.parent;
  if (!ts.isObjectLiteralExpression(options) || effectiveProperty(options, H3_HANDLER_MEMBER) !== property) return;
  const call = options.parent;
  return call && ts.isCallExpression(call) && call.arguments[0] === options ? call : undefined;
}

function collectNamedH3Handlers(node: Node, handlers: HandlerBindings): void {
  if (!ts.isCallExpression(node) || !isH3FactoryCall(node)) return;
  const [argument] = node.arguments;
  const options = argument && ts.skipOuterExpressions(argument);
  if (options && ts.isObjectLiteralExpression(options)) {
    const property = effectiveProperty(options, H3_HANDLER_MEMBER);
    if (!property || property === 'unknown') return;
    if (ts.isMethodDeclaration(property)) handlers.viaMember.add(property);
    else if (ts.isPropertyAssignment(property)) recordNamedHandler(property.initializer, handlers);
    else recordNamedHandler(property.name, handlers);
    return;
  }
  recordNamedHandler(argument, handlers);
}

const h3ImportFiles = new WeakMap<SourceFile, boolean>();

function importsH3(file: SourceFile): boolean {
  const known = h3ImportFiles.get(file);
  if (known !== undefined) return known;
  const found = [...importBindings(file).values()].some(
    (binding) => !binding.typeOnly && H3_MODULES.has(binding.module),
  );
  h3ImportFiles.set(file, found);
  return found;
}

// A proven h3 import or an unshadowed Nuxt auto-import in a server file.
function isH3EventHandler(fn: FunctionLikeDeclaration): boolean {
  let node: Node = fn;
  while (node.parent && ts.skipOuterExpressions(node.parent) === fn) {
    node = node.parent;
  }
  const call =
    ts.isCallExpression(node.parent) && node.parent.arguments[0] === node ? node.parent : h3OptionsCall(node);
  if (call) return isH3FactoryCall(call);
  const file = fn.getSourceFile();
  if (!importsH3(file) && !NUXT_SERVER_FILE.test(file.fileName)) return false;
  return isRegisteredHandler(fn, namedHandlerBindings(file, namedH3Handlers, collectNamedH3Handlers));
}

function isAdonisContextType(type: TypeNode | undefined): boolean {
  if (!type || !ts.isTypeReferenceNode(type)) return false;
  const name = type.typeName;
  const binding = ts.isIdentifier(name) ? bindingOf(name) : memberOf(name.left, name.right.text);
  return !!binding && ADONIS_CONTEXT_MODULE.test(binding.module) && ADONIS_CONTEXT_TYPES.has(binding.imported);
}

function usesAdonisContextFields(fn: FunctionLikeDeclaration, name: BindingName, requiredName?: string): boolean {
  if (!ts.isIdentifier(name) || !fn.body) return false;
  if (requiredName && name.text !== requiredName) return false;
  const visit = (node: Node): boolean => {
    if (ts.isFunctionLike(node)) return false;
    if (
      ts.isPropertyAccessExpression(node) &&
      ts.isIdentifier(node.expression) &&
      node.expression.text === name.text &&
      bindingScopeOf(node.expression) === fn &&
      ADONIS_CONTEXT_FIELDS.has(node.name.text)
    )
      return true;
    return !!ts.forEachChild(node, visit);
  };
  return !!ts.forEachChild(fn.body, visit);
}

function usesUntypedAdonisContext(fn: FunctionLikeDeclaration, name: BindingName): boolean {
  return importsFrom(fn.getSourceFile(), ADONIS_CONTEXT_MODULE) && usesAdonisContextFields(fn, name, 'ctx');
}

function destructuresAdonisContext(name: BindingName): boolean {
  if (!ts.isObjectBindingPattern(name)) return false;
  return name.elements.some((element) => {
    const key = element.propertyName ?? element.name;
    return ts.isIdentifier(key) && ADONIS_CONTEXT_FIELDS.has(key.text);
  });
}

function isAdonisRouterReceiver(receiver: Expression): boolean {
  const imported = apiImport(ts.skipOuterExpressions(receiver));
  return !!imported && !imported.typeOnly && ADONIS_ROUTER_MODULES.test(imported.module);
}

// Inline Adonis route callback: `router.get('/path', async ({ request }) => ...)`.
function isAdonisRouteCallback(fn: FunctionLikeDeclaration): boolean {
  const call = fn.parent;
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  if (!ADONIS_ROUTE_METHODS.has(call.expression.name.text)) return false;
  const position = call.arguments.findIndex((argument) => argument === fn);
  if (position < 1 || !ts.isStringLiteralLike(call.arguments[0])) return false;
  const context = fn.parameters[0];
  if (!context) return false;
  const hasAdonisType = isAdonisContextType(context.type);
  if (!hasAdonisType && !isAdonisRouterReceiver(call.expression.expression)) return false;
  return (
    hasAdonisType ||
    destructuresAdonisContext(context.name) ||
    (!context.type && usesAdonisContextFields(fn, context.name))
  );
}

// Adonis routes `[Controller, 'method']` only to public instance methods of a controller class.
function isAdonisControllerAction(fn: FunctionLikeDeclaration): boolean {
  if (!ts.isMethodDeclaration(fn) || !ts.isClassLike(fn.parent) || ts.isPrivateIdentifier(fn.name)) return false;
  if (ts.getCombinedModifierFlags(fn) & UNROUTABLE_MODIFIERS) return false;
  if (!ADONIS_CONTROLLER_FILE.test(fn.getSourceFile().fileName)) return false;
  const context = fn.parameters[0];
  return (
    !!context &&
    (isAdonisContextType(context.type) ||
      destructuresAdonisContext(context.name) ||
      (!context.type && usesUntypedAdonisContext(fn, context.name)))
  );
}

const handlerKinds = new WeakMap<FunctionLikeDeclaration, FrameworkHandlerKind | null>();

function computeKind(fn: FunctionLikeDeclaration): FrameworkHandlerKind | undefined {
  if (isAdonisControllerAction(fn) || isAdonisRouteCallback(fn)) return 'adonis';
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

/** `ctx.body = value` (or logical assignment) in a Koa handler sends `value`. */
function isKoaBodyWrite(assignment: BinaryExpression, value: Node, handler: FunctionLikeDeclaration): boolean {
  if (assignment.right !== value || !isValueAssignmentOperator(assignment.operatorToken.kind)) return false;
  const receiver = koaBodyReceiver(assignment.left);
  return (
    !!receiver &&
    frameworkHandlerKind(handler) === 'koa' &&
    bindingScopeOf(receiver) === handler &&
    ts.findAncestor(assignment, ts.isFunctionLike) === handler
  );
}

/** `json(rows)` from `@sveltejs/kit` or Remix, or `data(rows)` from React Router. */
function isFrameworkResponseCall(call: CallExpression): boolean {
  const imported = apiImport(ts.skipOuterExpressions(call.expression));
  const modules = imported && Object.hasOwn(RESPONSE_HELPERS, imported.imported) && RESPONSE_HELPERS[imported.imported];
  return !!modules && !imported.typeOnly && modules.test(imported.module);
}

/** `send(event, rows)` from h3 answers the request with `rows`, so it is a response sink. */
function isH3SendCall(call: CallExpression, value: Node): boolean {
  if (call.arguments[1] !== value) return false;
  const imported = apiImport(ts.skipOuterExpressions(call.expression));
  return !!imported && !imported.typeOnly && imported.imported === H3_SEND && H3_MODULES.has(imported.module);
}

// The response object an AdonisJS action receives: the `response` member of its destructured
// context parameter, whether or not it is aliased.
function destructuredAdonisResponses(handler: FunctionLikeDeclaration): Identifier[] {
  const found: Identifier[] = [];
  for (const parameter of handler.parameters) {
    if (!ts.isObjectBindingPattern(parameter.name)) continue;
    for (const element of parameter.name.elements) {
      if (ts.isOmittedExpression(element) || element.dotDotDotToken) continue;
      const key = element.propertyName ?? element.name;
      if (ts.isIdentifier(key) && key.text === ADONIS_RESPONSE_FIELD && ts.isIdentifier(element.name))
        found.push(element.name);
    }
  }
  return found;
}

function isDirectParameter(identifier: Identifier, handler: FunctionLikeDeclaration): boolean {
  return handler.parameters.some(
    (parameter) => ts.isIdentifier(parameter.name) && parameter.name.text === identifier.text,
  );
}

/** `response.ok(rows)` in an Adonis controller, or the same sender reached as `ctx.response.ok(rows)`. */
function isAdonisResponseCall(call: CallExpression, handler: FunctionLikeDeclaration): boolean {
  if (frameworkHandlerKind(handler) !== 'adonis') return false;
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || !ADONIS_RESPONSE_METHODS.has(callee.name.text)) return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (ts.isPropertyAccessExpression(receiver) && receiver.name.text === ADONIS_RESPONSE_FIELD) {
    const context = ts.skipOuterExpressions(receiver.expression);
    return ts.isIdentifier(context) && bindingScopeOf(context) === handler && isDirectParameter(context, handler);
  }
  // Any other receiver has to be the context's response binding, not an unrelated local or object
  // that happens to be named `response`, `res` or `reply`.
  return (
    ts.isIdentifier(receiver) &&
    bindingScopeOf(receiver) === handler &&
    destructuredAdonisResponses(handler).some((response) => response.text === receiver.text)
  );
}

export {
  frameworkHandlerKind,
  h3HelperName,
  hasNamedExportModifier,
  isAdonisResponseCall,
  isFrameworkGlobal,
  isH3SendCall,
  isKoaBodyWrite,
  isKoaRegistration,
  isFrameworkResponseCall,
};
