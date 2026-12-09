// Request handlers of Koa, SvelteKit, Remix / React Router, Nuxt (h3) and AdonisJS. The shared
// detector in request-handlers.ts asks here after its own shapes. Each framework needs its own
// evidence: a registration call, a framework file location, or an import.
import { ts } from '../engine/compiler.js';
import { bindingScopeOf, findLexicalDeclaration } from '../../security/lexical-declaration.js';
import type {
  BinaryExpression,
  BindingName,
  CallExpression,
  Declaration,
  Expression,
  FunctionDeclaration,
  FunctionLikeDeclaration,
  Identifier,
  Node,
  PropertyAccessExpression,
  SourceFile,
  TypeNode,
  VariableDeclaration,
} from 'typescript';

type FrameworkHandlerKind = 'koa' | 'sveltekit' | 'remix' | 'h3' | 'adonis';

const KOA_ROUTE_METHODS = new Set(['get', 'post', 'put', 'patch', 'delete', 'del', 'all', 'head', 'options', 'use']);
const KOA_PACKAGES = /^(?:koa|@koa\/router|koa-router)$/;
const KOA_ROUTER_PACKAGES = new Set(['@koa/router', 'koa-router']);
const KOA_ASSIGNED_FIELDS = new Set(['body', 'status', 'type']);
const KOA_CONTEXT_CALLS = new Set(['redirect', 'throw', 'assert']);
const KOA_CONTEXT_NAME = 'ctx';
const RESPONSE_BODY = 'body';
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
const REMIX_ADAPTERS = /^(?:@remix-run\/|@react-router\/)/;
const REMIX_ROUTE_TYPES = /^\.\/\+types\//;
const REACT_ROUTER_ROUTE = /(?:^|[/\\])app[/\\]routes[/\\]/;
const REACT_ROUTER_PACKAGE = 'react-router';
const H3_FACTORIES = new Set(['defineEventHandler', 'eventHandler', 'defineCachedEventHandler']);
const H3_MODULES = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
// Nuxt and Nitro auto-import the factories in these folders only.
const NUXT_SERVER_FILE = /(?:^|[/\\])server[/\\](?:api|routes|middleware)[/\\]/;
const ADONIS_CONTROLLER_FILE = /(?:^|[/\\])app[/\\]controllers[/\\]/;
const ADONIS_CONTEXT_MODULE = /^(?:@adonisjs\/(?:core(?:\/http)?|http-server)|@ioc:Adonis\/Core\/HttpContext)$/;
const ADONIS_CONTEXT_TYPES = new Set(['HttpContext', 'HttpContextContract']);
const ADONIS_CONTEXT_FIELDS = new Set(['request', 'response', 'params']);
// `json(rows)` and React Router's `data(rows)` wrap the rows in the response.
const RESPONSE_HELPERS: Record<string, RegExp> = {
  json: /^(?:@sveltejs\/kit|@remix-run\/(?:node|cloudflare|deno|server-runtime))$/,
  data: /^(?:react-router|@remix-run\/(?:node|cloudflare|deno|server-runtime))$/,
};
const UNROUTABLE_MODIFIERS = ts.ModifierFlags.Private | ts.ModifierFlags.Protected | ts.ModifierFlags.Static;

function hasNamedExportModifier(declaration: Declaration): boolean {
  const flags = ts.getCombinedModifierFlags(declaration);
  return (flags & (ts.ModifierFlags.Export | ts.ModifierFlags.Default)) === ts.ModifierFlags.Export;
}

function handlerDeclaration(fn: FunctionLikeDeclaration): FunctionDeclaration | VariableDeclaration | undefined {
  if (ts.isFunctionDeclaration(fn)) return fn;
  let value: Node = fn;
  while (value.parent && ts.skipOuterExpressions(value.parent) === fn) value = value.parent;
  const declaration = value.parent;
  if (ts.isVariableDeclaration(declaration) && declaration.initializer === value) return declaration;
}

// Value exports can use the local declaration name or publish it under an alias.
function exportedNames(declaration: FunctionDeclaration | VariableDeclaration): string[] {
  const name = declaration.name;
  if (!name || !ts.isIdentifier(name)) return [];
  const result = hasNamedExportModifier(declaration) ? [name.text] : [];
  const statement = ts.isFunctionDeclaration(declaration) ? declaration : declaration.parent.parent;
  const file = statement.parent;
  if (!ts.isSourceFile(file)) return result;
  for (const item of file.statements) {
    if (!ts.isExportDeclaration(item) || item.isTypeOnly || item.moduleSpecifier) continue;
    const clause = item.exportClause;
    if (!clause || !ts.isNamedExports(clause)) continue;
    for (const specifier of clause.elements) {
      if (!specifier.isTypeOnly && (specifier.propertyName ?? specifier.name).text === name.text)
        result.push(specifier.name.text);
    }
  }
  return result;
}

function handlerExportNames(fn: FunctionLikeDeclaration): string[] {
  const declaration = handlerDeclaration(fn);
  return declaration ? exportedNames(declaration) : [];
}

function koaBodyReceiver(value: Node): Identifier | undefined {
  const node = ts.skipOuterExpressions(value);
  if (!ts.isPropertyAccessExpression(node) || node.name.text !== RESPONSE_BODY) return;
  const owner = ts.skipOuterExpressions(node.expression);
  const root = ts.isPropertyAccessExpression(owner) && owner.name.text === 'response' ? owner.expression : owner;
  if (ts.isIdentifier(root) && root.text === KOA_CONTEXT_NAME) return root;
}

// Uses only a Koa context has, unlike a canvas or bot context also called ctx.
function isKoaOnlyUse(node: Node, handler: FunctionLikeDeclaration): boolean {
  if (!ts.isPropertyAccessExpression(node)) return false;
  const parent = node.parent;
  const isAssigned =
    ts.isBinaryExpression(parent) && parent.left === node && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken;
  const body = isAssigned && koaBodyReceiver(node);
  if (body) return bindingScopeOf(body) === handler;
  const receiver = node.expression;
  if (!ts.isIdentifier(receiver) || receiver.text !== KOA_CONTEXT_NAME) return false;
  if (bindingScopeOf(receiver) !== handler) return false;
  if (node.name.text === 'request' || (isAssigned && KOA_ASSIGNED_FIELDS.has(node.name.text))) return true;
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

function isAssignmentOperator(kind: number): boolean {
  return kind >= ts.SyntaxKind.FirstAssignment && kind <= ts.SyntaxKind.LastAssignment;
}

function targetAssignsName(target: Node, name: string, scope: Node): boolean {
  const value = ts.skipOuterExpressions(target);
  if (ts.isIdentifier(value)) return value.text === name && bindingScopeOf(value) === scope;
  if (ts.isObjectLiteralExpression(value)) {
    return value.properties.some((prop) => {
      if (ts.isShorthandPropertyAssignment(prop)) return prop.name.text === name && bindingScopeOf(prop.name) === scope;
      if (ts.isPropertyAssignment(prop)) return targetAssignsName(prop.initializer, name, scope);
      return ts.isSpreadAssignment(prop) && targetAssignsName(prop.expression, name, scope);
    });
  }
  if (ts.isArrayLiteralExpression(value)) {
    return value.elements.some((element) =>
      ts.isSpreadElement(element)
        ? targetAssignsName(element.expression, name, scope)
        : targetAssignsName(element, name, scope),
    );
  }
  return false;
}

function hasReassignmentBetween(scope: Node, name: string, afterPos: number, beforePos: number): boolean {
  let reassigned = false;
  (function visit(node: Node): void {
    if (reassigned || node.getStart() >= beforePos || node.getEnd() <= afterPos) return;
    if (
      ts.isBinaryExpression(node) &&
      isAssignmentOperator(node.operatorToken.kind) &&
      targetAssignsName(node.left, name, scope)
    ) {
      reassigned = true;
      return;
    }
    if (
      (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken) &&
      targetAssignsName(node.operand, name, scope)
    ) {
      reassigned = true;
      return;
    }
    if (
      (ts.isForOfStatement(node) || ts.isForInStatement(node)) &&
      !ts.isVariableDeclarationList(node.initializer) &&
      targetAssignsName(node.initializer, name, scope)
    ) {
      reassigned = true;
      return;
    }
    ts.forEachChild(node, visit);
  })(scope);
  return reassigned;
}

function findVariableDeclarationInScope(scope: Node, name: string): VariableDeclaration | undefined {
  const statements = ts.isCaseBlock(scope)
    ? scope.clauses.flatMap((clause) => clause.statements)
    : ts.isBlock(scope) || ts.isModuleBlock(scope) || ts.isSourceFile(scope)
      ? scope.statements
      : [];
  for (const statement of statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const decl of statement.declarationList.declarations) {
      if (ts.isIdentifier(decl.name) && decl.name.text === name) return decl;
    }
  }
}

function nonReassignedInitializer(identifier: Identifier): Expression | undefined {
  const lexical = findLexicalDeclaration(identifier);
  if (lexical?.kind === 'const') return ts.skipOuterExpressions(lexical.initializer);
  const scope = bindingScopeOf(identifier);
  if (!scope) return;
  const decl = findVariableDeclarationInScope(scope, identifier.text);
  if (!decl?.initializer || decl.getStart() >= identifier.getStart()) return;
  if (hasReassignmentBetween(scope, identifier.text, decl.getEnd(), identifier.getStart())) return;
  return ts.skipOuterExpressions(decl.initializer);
}

function koaReceiverPackage(receiver: Expression): string | undefined {
  const value = ts.skipOuterExpressions(receiver);
  const initializer = ts.isIdentifier(value) ? nonReassignedInitializer(value) : value;
  if (!initializer || !ts.isNewExpression(initializer)) return;
  const constructor = apiImport(ts.skipOuterExpressions(initializer.expression));
  if (constructor && !constructor.typeOnly && KOA_PACKAGES.test(constructor.module)) return constructor.module;
}

function isLiteralRoutePath(node: Node): boolean {
  return ts.isStringLiteralLike(node) && node.text.startsWith('/');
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
  return position >= 2 && !!route && isLiteralRoutePath(route) && !!methods && isKoaMethodList(methods);
}

function isKoaRegistrationSlot(call: CallExpression, access: PropertyAccessExpression, position: number): boolean {
  const method = access.name.text;
  if (position < 0 || (!KOA_ROUTE_METHODS.has(method) && method !== 'register')) return false;
  const owner = koaReceiverPackage(access.expression);
  if (!owner) return false;
  if (method === 'use') return true;
  if (!KOA_ROUTER_PACKAGES.has(owner)) return false;
  if (method === 'register') return isKoaRegisterSlot(call, position);
  return call.arguments.slice(0, position).some(isLiteralRoutePath);
}

type HandlerBindings = Map<Node, Map<string, Identifier[]>>;

const namedKoaHandlers = new WeakMap<SourceFile, HandlerBindings>();
const namedH3Handlers = new WeakMap<SourceFile, HandlerBindings>();

function recordNamedHandler(argument: Expression | undefined, handlers: HandlerBindings): void {
  if (!argument) return;
  const value = ts.skipOuterExpressions(argument);
  if (ts.isArrayLiteralExpression(value)) {
    for (const element of value.elements) recordNamedHandler(element, handlers);
    return;
  }
  if (!ts.isIdentifier(value)) return;
  const scope = bindingScopeOf(value);
  if (!scope) return;
  const names = handlers.get(scope) ?? new Map<string, Identifier[]>();
  const refs = names.get(value.text) ?? [];
  refs.push(value);
  names.set(value.text, refs);
  handlers.set(scope, names);
}

function collectNamedKoaHandlers(call: CallExpression, handlers: HandlerBindings): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access)) return;
  call.arguments.forEach((argument, position) => {
    if (isKoaRegistrationSlot(call, access, position)) recordNamedHandler(argument, handlers);
  });
}

function namedHandlerBindings(
  file: SourceFile,
  cache: WeakMap<SourceFile, HandlerBindings>,
  collect: (call: CallExpression, bindings: HandlerBindings) => void,
): HandlerBindings {
  const known = cache.get(file);
  if (known) return known;
  const bindings: HandlerBindings = new Map();
  const visit = (node: Node): void => {
    if (ts.isCallExpression(node)) collect(node, bindings);
    ts.forEachChild(node, visit);
  };
  visit(file);
  cache.set(file, bindings);
  return bindings;
}

function isRegisteredLocal(fn: FunctionLikeDeclaration, bindings: HandlerBindings): boolean {
  const declaration = handlerDeclaration(fn);
  const name = declaration?.name;
  if (!name || !ts.isIdentifier(name)) return false;
  const scope = bindingScopeOf(name);
  const refs = scope ? bindings.get(scope)?.get(name.text) : undefined;
  if (!scope || !refs?.length) return false;
  if (!ts.isVariableDeclaration(declaration) || declaration.parent.flags & ts.NodeFlags.Const) return true;
  return refs.some(
    (ref) =>
      declaration.getStart() < ref.getStart() &&
      !hasReassignmentBetween(scope, name.text, declaration.getEnd(), ref.getStart()),
  );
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
    isRegisteredLocal(fn, namedHandlerBindings(file, namedKoaHandlers, collectNamedKoaHandlers))
  );
}

function isKoaHandler(fn: FunctionLikeDeclaration): boolean {
  const [context, next, ...extra] = fn.parameters;
  if (extra.length || !context || !ts.isIdentifier(context.name) || context.name.text !== KOA_CONTEXT_NAME)
    return false;
  if (next && !(ts.isIdentifier(next.name) && next.name.text === KOA_NEXT_NAME)) return false;
  return isKoaRegistration(fn) && !!fn.body && usesKoaContext(fn.body, fn);
}

// `export const actions = { default: async (event) => … }`, possibly with `satisfies Actions`.
function isSvelteKitAction(fn: FunctionLikeDeclaration): boolean {
  const member = ts.isMethodDeclaration(fn) ? fn : fn.parent;
  const isMember = ts.isMethodDeclaration(member) || (ts.isPropertyAssignment(member) && member.initializer === fn);
  if (!isMember || !ts.isObjectLiteralExpression(member.parent)) return false;
  let actions: Node = member.parent;
  while (ts.isSatisfiesExpression(actions.parent) || ts.isAsExpression(actions.parent)) actions = actions.parent;
  const declaration = actions.parent;
  return ts.isVariableDeclaration(declaration) && exportedNames(declaration).includes(SVELTEKIT_ACTIONS);
}

function isSvelteKitHandler(fn: FunctionLikeDeclaration): boolean {
  const module = SVELTEKIT_SERVER_FILE.exec(fn.getSourceFile().fileName)?.[1];
  if (!module) return false;
  const exported = handlerExportNames(fn);
  if (module === SVELTEKIT_ENDPOINT_MODULE) return exported.some((name) => SVELTEKIT_ENDPOINTS.has(name));
  if (exported.includes(SVELTEKIT_LOAD)) return true;
  return module === SVELTEKIT_ACTIONS_MODULE && isSvelteKitAction(fn);
}

function importsFrom(file: SourceFile, pattern: RegExp): boolean {
  if (
    file.statements.some(
      (statement) =>
        ts.isImportDeclaration(statement) &&
        ts.isStringLiteralLike(statement.moduleSpecifier) &&
        pattern.test(statement.moduleSpecifier.text),
    )
  )
    return true;
  for (const binding of importBindings(file).values()) {
    if (pattern.test(binding.module)) return true;
  }
  return false;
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

interface FrameworkImport {
  module: string;
  imported: string;
  typeOnly: boolean;
  isTopLevelDeclaration?: boolean;
  declaration?: VariableDeclaration;
}

const fileImports = new WeakMap<SourceFile, Map<string, FrameworkImport>>();

function requireModuleSpecifier(node: Expression): string | undefined {
  const value = ts.skipOuterExpressions(node);
  if (!ts.isCallExpression(value) || value.arguments.length !== 1) return;
  if (!ts.isIdentifier(value.expression) || value.expression.text !== 'require') return;
  const [specifier] = value.arguments;
  if (ts.isStringLiteralLike(specifier)) return specifier.text;
}

function setRequireBinding(
  found: Map<string, FrameworkImport>,
  localName: string,
  module: string,
  imported: string,
  declaration: VariableDeclaration,
): void {
  found.set(localName, { module, imported, typeOnly: false, isTopLevelDeclaration: true, declaration });
}

function recordRequireDeclaration(decl: VariableDeclaration, found: Map<string, FrameworkImport>): void {
  if (!decl.initializer) return;
  const init = ts.skipOuterExpressions(decl.initializer);
  if (ts.isIdentifier(decl.name)) {
    const direct = requireModuleSpecifier(init);
    if (direct) return setRequireBinding(found, decl.name.text, direct, '*', decl);
    if (ts.isPropertyAccessExpression(init)) {
      const fromProp = requireModuleSpecifier(init.expression);
      if (fromProp) setRequireBinding(found, decl.name.text, fromProp, init.name.text, decl);
    }
    return;
  }
  if (!ts.isObjectBindingPattern(decl.name)) return;
  const module = requireModuleSpecifier(init);
  if (!module) return;
  for (const element of decl.name.elements) {
    if (element.dotDotDotToken || !ts.isIdentifier(element.name)) continue;
    const key = element.propertyName ?? element.name;
    if (ts.isIdentifier(key)) setRequireBinding(found, element.name.text, module, key.text, decl);
  }
}

function importBindings(file: SourceFile): Map<string, FrameworkImport> {
  const cached = fileImports.get(file);
  if (cached) return cached;
  const found = new Map<string, FrameworkImport>();
  for (const statement of file.statements) {
    if (ts.isVariableStatement(statement)) {
      for (const decl of statement.declarationList.declarations) recordRequireDeclaration(decl, found);
      continue;
    }
    if (
      ts.isImportEqualsDeclaration(statement) &&
      ts.isExternalModuleReference(statement.moduleReference) &&
      ts.isStringLiteralLike(statement.moduleReference.expression)
    ) {
      found.set(statement.name.text, {
        module: statement.moduleReference.expression.text,
        imported: '*',
        typeOnly: statement.isTypeOnly,
        isTopLevelDeclaration: true,
      });
      continue;
    }
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteralLike(statement.moduleSpecifier)) continue;
    const clause = statement.importClause;
    if (!clause) continue;
    const module = statement.moduleSpecifier.text;
    const typeOnly = clause.isTypeOnly;
    if (clause.name) found.set(clause.name.text, { module, typeOnly, imported: 'default' });
    const bindings = clause.namedBindings;
    if (!bindings) continue;
    if (ts.isNamespaceImport(bindings)) {
      found.set(bindings.name.text, { module, typeOnly, imported: '*' });
      continue;
    }
    for (const entry of bindings.elements) {
      found.set(entry.name.text, {
        module,
        imported: (entry.propertyName ?? entry.name).text,
        typeOnly: typeOnly || entry.isTypeOnly,
      });
    }
  }
  fileImports.set(file, found);
  return found;
}

function isFrameworkGlobal(identifier: Identifier): boolean {
  const name = identifier.text;
  if (importBindings(identifier.getSourceFile()).has(name) || findLexicalDeclaration(identifier)) return false;
  // Class names also occupy the value namespace for a constructor expression.
  for (let scope = identifier.parent; scope; scope = scope.parent) {
    if (ts.isClassExpression(scope) && scope.name?.text === name) return false;
    if (!ts.isSourceFile(scope) && !ts.isBlock(scope) && !ts.isModuleBlock(scope)) continue;
    if (scope.statements.some((statement) => ts.isClassDeclaration(statement) && statement.name?.text === name))
      return false;
  }
  return true;
}

function bindingOf(identifier: Identifier): FrameworkImport | undefined {
  const file = identifier.getSourceFile();
  const binding = importBindings(file).get(identifier.text);
  if (!binding) return;
  if (!binding.isTopLevelDeclaration) return findLexicalDeclaration(identifier) ? undefined : binding;
  if (bindingScopeOf(identifier) !== file) return undefined;
  const decl = binding.declaration;
  if (decl) {
    if (identifier.getStart() <= decl.getEnd()) return undefined;
    const isConst = ts.isVariableDeclarationList(decl.parent) && (decl.parent.flags & ts.NodeFlags.Const) !== 0;
    if (!isConst && hasReassignmentBetween(file, identifier.text, decl.getEnd(), identifier.getStart()))
      return undefined;
  }
  return binding;
}

function memberOf(namespace: Node, name: string): FrameworkImport | undefined {
  if (!ts.isIdentifier(namespace)) return;
  const binding = bindingOf(namespace);
  if (binding?.imported === '*') return { ...binding, imported: name };
}

function apiImport(callee: Expression): FrameworkImport | undefined {
  if (ts.isIdentifier(callee)) return bindingOf(callee);
  if (ts.isPropertyAccessExpression(callee)) return memberOf(callee.expression, callee.name.text);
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

function collectNamedH3Handlers(call: CallExpression, handlers: HandlerBindings): void {
  if (isH3FactoryCall(call)) recordNamedHandler(call.arguments[0], handlers);
}

// A proven h3 import or an unshadowed Nuxt auto-import in a server file.
function isH3EventHandler(fn: FunctionLikeDeclaration): boolean {
  const call = fn.parent;
  if (ts.isCallExpression(call) && call.arguments[0] === fn) return isH3FactoryCall(call);
  if (!handlerDeclaration(fn)) return false;
  const file = fn.getSourceFile();
  const hasH3Import = [...importBindings(file).values()].some(
    (binding) => !binding.typeOnly && H3_MODULES.has(binding.module),
  );
  return (
    (hasH3Import || NUXT_SERVER_FILE.test(file.fileName)) &&
    isRegisteredLocal(fn, namedHandlerBindings(file, namedH3Handlers, collectNamedH3Handlers))
  );
}

function isAdonisContextType(type: TypeNode | undefined): boolean {
  if (!type || !ts.isTypeReferenceNode(type)) return false;
  const name = type.typeName;
  const binding = ts.isIdentifier(name) ? bindingOf(name) : memberOf(name.left, name.right.text);
  return !!binding && ADONIS_CONTEXT_MODULE.test(binding.module) && ADONIS_CONTEXT_TYPES.has(binding.imported);
}

function usesUntypedAdonisContext(fn: FunctionLikeDeclaration, name: BindingName): boolean {
  if (
    !ts.isIdentifier(name) ||
    name.text !== 'ctx' ||
    !fn.body ||
    !importsFrom(fn.getSourceFile(), ADONIS_CONTEXT_MODULE)
  )
    return false;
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
  return (
    !!context &&
    (isAdonisContextType(context.type) ||
      destructuresAdonisContext(context.name) ||
      (!context.type && usesUntypedAdonisContext(fn, context.name)))
  );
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
  if (assignment.right !== value || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const receiver = koaBodyReceiver(assignment.left);
  return !!receiver && frameworkHandlerKind(handler) === 'koa' && bindingScopeOf(receiver) === handler;
}

/** `json(rows)` from `@sveltejs/kit` or Remix, or `data(rows)` from React Router. */
function isFrameworkResponseCall(call: CallExpression): boolean {
  const imported = apiImport(ts.skipOuterExpressions(call.expression));
  const modules = imported && Object.hasOwn(RESPONSE_HELPERS, imported.imported) && RESPONSE_HELPERS[imported.imported];
  return !!modules && !imported.typeOnly && modules.test(imported.module);
}

export {
  frameworkHandlerKind,
  h3HelperName,
  hasNamedExportModifier,
  isFrameworkGlobal,
  isKoaBodyWrite,
  isFrameworkResponseCall,
};
