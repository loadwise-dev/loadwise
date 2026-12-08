import { ts } from '../engine/compiler.js';
import { isFunctionWithBody } from '../analysis/call-syntax.js';
import { controllerAction, mountedNestWebhooks, reportWebhookInsert } from './webhook-frameworks.js';
import { declaredInPackage, initializerOf, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { constInitializer, effectiveProperty, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../../security/bindings.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  ClassDeclaration,
  Expression,
  FunctionDeclaration,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  SourceFile,
  Statement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

const expressPackages = ['express', '@types/express', '@types/express-serve-static-core'];
const adonisPackages = ['@adonisjs/http-server'];
const routePackages = [
  ...expressPackages,
  ...adonisPackages,
  'fastify',
  'hono',
  '@koa/router',
  'koa-router',
  '@types/koa-router',
  '@types/koa__router',
];
const webhookSegment = /webhook/i;
const nestCore = '@nestjs/core';
const nestCommon = '@nestjs/common';

function joinPaths(prefix: string, path: string): string {
  return (
    '/' +
    [prefix, path]
      .map((segment) => segment.replaceAll(/^\/+|\/+$/g, ''))
      .filter(Boolean)
      .join('/')
  );
}

function memberCall(node: Node) {
  if (!ts.isCallExpression(node)) return;
  const callee = ts.skipOuterExpressions(node.expression);
  if (ts.isPropertyAccessExpression(callee)) return { call: node, callee };
}

function referenceDeclaration(node: Expression, checker: CheckerAdapter): Node | undefined {
  const symbol = resolvedSymbol(ts.skipOuterExpressions(node), checker);
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

function chainedPrefix(group: CallExpression, checker: CheckerAdapter): string | undefined {
  let current = group;
  let prefix: string | undefined;
  for (;;) {
    const member = current.parent;
    if (!member || !ts.isPropertyAccessExpression(member) || member.expression !== current) return prefix;
    const outer = memberCall(member.parent);
    if (!outer || outer.callee !== member) return prefix;
    if (member.name.text === 'prefix') {
      if (!declaredInPackage(member, checker, adonisPackages)) return;
      const next = stringValue(outer.call.arguments[0]);
      if (next === undefined) return;
      // Adonis prepends each subsequent prefix to the path already built by the group.
      prefix = joinPaths(next, prefix ?? '');
    }
    current = outer.call;
  }
}

// Only direct group callbacks on the same Adonis router contribute URL prefixes. An ordinary
// callback can run after group registration, so its body does not inherit the group.
function adonisGroupedPath(call: CallExpression, receiver: Expression, path: string, checker: CheckerAdapter): string {
  const router = referenceDeclaration(receiver, checker);
  if (!router) return path;
  for (let node: Node | undefined = call.parent; node; node = node.parent) {
    if (!ts.isFunctionLike(node)) continue;
    const group = memberCall(node.parent);
    if (
      !group ||
      group.call.arguments[0] !== node ||
      group.callee.name.text !== 'group' ||
      !declaredInPackage(group.callee, checker, adonisPackages) ||
      referenceDeclaration(group.callee.expression, checker) !== router
    )
      break;
    const prefix = chainedPrefix(group.call, checker);
    if (prefix !== undefined) path = joinPaths(prefix, path);
  }
  return path;
}

function expressRouter(expression: Expression, checker: CheckerAdapter): CallExpression | undefined {
  const initializer = initializerOf(ts.skipOuterExpressions(expression), checker);
  if (!initializer || !ts.isCallExpression(initializer)) return;
  const callee = ts.skipOuterExpressions(initializer.expression);
  const direct = importedFrom(callee, checker);
  if (direct?.module === 'express' && direct.exported === 'Router') return initializer;
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'Router') return;
  const receiver = importedFrom(callee.expression, checker);
  if (receiver?.module === 'express' && (receiver.exported === 'default' || receiver.exported === '*'))
    return initializer;
}

function* literalItems(expressions: readonly Expression[]): IterableIterator<Expression> {
  const pending = expressions.toReversed();
  for (let element = pending.pop(); element; element = pending.pop()) {
    const value = ts.skipOuterExpressions(element);
    if (ts.isArrayLiteralExpression(value)) {
      for (const item of value.elements.toReversed()) pending.push(item);
    } else if (!ts.isSpreadElement(value)) {
      yield value;
    }
  }
}

function statementInitializers(statement: Node): readonly Expression[] {
  if (ts.isExpressionStatement(statement)) return [statement.expression];
  if (!ts.isVariableStatement(statement)) return [];
  return statement.declarationList.declarations.flatMap(({ initializer }) => (initializer ? [initializer] : []));
}

interface MountedRoute {
  call: CallExpression;
  path: string;
}

const expressRoutesBySource = new WeakMap<SourceFile, WeakMap<CheckerAdapter, Map<CallExpression, MountedRoute[]>>>();

function expressRoutes(source: SourceFile, checker: CheckerAdapter): Map<CallExpression, MountedRoute[]> {
  let byChecker = expressRoutesBySource.get(source);
  if (!byChecker) expressRoutesBySource.set(source, (byChecker = new WeakMap()));
  const cached = byChecker.get(checker);
  if (cached) return cached;
  const routes = new Map<CallExpression, MountedRoute[]>();
  for (const initializer of source.statements.flatMap(statementInitializers)) {
    const registration = memberCall(ts.skipOuterExpressions(initializer));
    if (!registration || registration.callee.name.text !== 'post') continue;
    if (!declaredInPackage(registration.callee, checker, expressPackages)) continue;
    const pathArgument = registration.call.arguments[0];
    if (!pathArgument) continue;
    const router = expressRouter(registration.callee.expression, checker);
    if (!router) continue;
    const mounted = routes.get(router) ?? [];
    for (const pathArgumentPart of literalItems([pathArgument])) {
      const path = stringValue(pathArgumentPart);
      if (path !== undefined) mounted.push({ call: registration.call, path });
    }
    routes.set(router, mounted);
  }
  byChecker.set(checker, routes);
  return routes;
}

// Report at the mount. This keeps a cross-file finding with the source that supplies the prefix
// and depends on the imported router, so removing the prefix invalidates the right scan entry.
function expressMountedRoutes(call: CallExpression, checker: CheckerAdapter): MountedRoute[] {
  const mount = memberCall(call);
  if (!mount || mount.callee.name.text !== 'use' || call.arguments.length < 2) return [];
  const prefix = stringValue(call.arguments[0]);
  if (
    prefix === undefined ||
    !webhookSegment.test(prefix) ||
    !declaredInPackage(mount.callee, checker, expressPackages)
  )
    return [];
  const routes: MountedRoute[] = [];
  for (const argument of literalItems(call.arguments.slice(1))) {
    const router = expressRouter(argument, checker);
    if (!router) continue;
    for (const route of expressRoutes(router.getSourceFile(), checker).get(router) ?? []) {
      if (!webhookSegment.test(route.path)) routes.push({ call: route.call, path: joinPaths(prefix, route.path) });
    }
  }
  return routes;
}

interface MountedController {
  controller: ClassDeclaration;
  prefix: string;
}

function literalProperty(object: ObjectLiteralExpression, name: string): Expression | undefined {
  const property = effectiveProperty(object, name, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  if (ts.isPropertyAssignment(property)) return ts.skipOuterExpressions(property.initializer);
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
}

function nestModuleMetadata(node: Node, checker: CheckerAdapter): ObjectLiteralExpression | undefined {
  if (!ts.isCallExpression(node) || !ts.isDecorator(node.parent)) return;
  const binding = importedFrom(node.expression, checker);
  if (binding?.module !== nestCommon || binding.exported !== 'Module') return;
  const metadata = node.arguments[0] && ts.skipOuterExpressions(node.arguments[0]);
  return metadata && ts.isObjectLiteralExpression(metadata) ? metadata : undefined;
}

function controllerListBinding(identifier: Identifier, checker: CheckerAdapter) {
  const parent = identifier.parent;
  if (ts.isShorthandPropertyAssignment(parent) && parent.name === identifier)
    return checker.getShorthandAssignmentValueSymbol(parent);
  return resolvedSymbol(identifier, checker);
}

// A decorator can retain the array reference until the app starts. A local constant is
// only evidence of the initial elements while other code cannot mutate or retain that array.
function staticControllerList(value: Expression | undefined, checker: CheckerAdapter): Expression | undefined {
  if (!value || !ts.isIdentifier(value)) return value;
  const controllers = constInitializer(value, checker);
  if (!controllers || !ts.isArrayLiteralExpression(controllers)) return;
  const symbol = controllerListBinding(value, checker);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration)) return;
  const source = value.getSourceFile();
  const statement = declaration.parent.parent;
  if (statement.parent !== source || !ts.isVariableStatement(statement)) return;
  if (ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)) return;
  const referencedElsewhere = (node: Node): true | undefined => {
    if (
      node !== value &&
      node !== declaration.name &&
      ts.isIdentifier(node) &&
      node.text === value.text &&
      controllerListBinding(node, checker) === symbol
    )
      return true;
    return ts.forEachChild(node, referencedElsewhere);
  };
  return referencedElsewhere(source) ? undefined : controllers;
}

function nestModuleControllers(module: ClassDeclaration, checker: CheckerAdapter): ClassDeclaration[] {
  for (const modifier of module.modifiers ?? []) {
    if (!ts.isDecorator(modifier)) continue;
    const metadata = nestModuleMetadata(modifier.expression, checker);
    const controllers = staticControllerList(metadata && literalProperty(metadata, 'controllers'), checker);
    if (!controllers || !ts.isArrayLiteralExpression(controllers)) continue;
    return controllers.elements.flatMap((element) => {
      const controller = !ts.isSpreadElement(element) && initializerOf(element, checker);
      return controller && ts.isClassDeclaration(controller) ? [controller] : [];
    });
  }
  return [];
}

function isNestRouterImport(call: CallExpression, checker: CheckerAdapter): boolean {
  const imports = call.parent;
  if (!ts.isArrayLiteralExpression(imports) || !ts.isPropertyAssignment(imports.parent)) return false;
  const property = imports.parent;
  if (staticPropertyName(property.name) !== 'imports') return false;
  const metadata = nestModuleMetadata(property.parent.parent, checker);
  return metadata !== undefined && metadata === property.parent && literalProperty(metadata, 'imports') === imports;
}

function isNestRouterModule(expression: Expression, checker: CheckerAdapter): boolean {
  const receiver = ts.skipOuterExpressions(expression);
  if (ts.isPropertyAccessExpression(receiver) && receiver.name.text === 'RouterModule') {
    const namespace = importedFrom(receiver.expression, checker);
    return namespace?.module === nestCore && namespace.exported === '*';
  }
  const binding = importedFrom(receiver, checker);
  return binding?.module === nestCore && binding.exported === 'RouterModule';
}

function targetModuleClass(target: Expression | undefined, checker: CheckerAdapter): ClassDeclaration | undefined {
  if (!target) return;
  if (ts.isIdentifier(target) && ts.isShorthandPropertyAssignment(target.parent) && target.parent.name === target) {
    let symbol = checker.getShorthandAssignmentValueSymbol(target.parent);
    if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
    const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
    if (!declaration) return;
    if (ts.isClassDeclaration(declaration)) return declaration;
    if (
      ts.isVariableDeclaration(declaration) &&
      declaration.initializer &&
      declaration.parent.flags & ts.NodeFlags.Const
    ) {
      const value = ts.skipOuterExpressions(declaration.initializer);
      const resolved =
        ts.isIdentifier(value) || ts.isPropertyAccessExpression(value) ? initializerOf(value, checker) : value;
      return resolved && ts.isClassDeclaration(resolved) ? resolved : undefined;
    }
    return;
  }
  const module = initializerOf(target, checker);
  return module && ts.isClassDeclaration(module) ? module : undefined;
}

// Nest assigns module-path metadata in flattened declaration order. Later entries for the
// same class replace earlier paths, including a later path that cannot be resolved statically.
function nestModulePrefixes(routes: ArrayLiteralExpression, checker: CheckerAdapter) {
  const pending: { route: Expression; prefix: string | undefined }[] = routes.elements
    .toReversed()
    .map((route) => ({ route, prefix: '' }));
  const prefixes = new Map<ClassDeclaration, string | undefined>();
  for (let entry = pending.pop(); entry; entry = pending.pop()) {
    const { route, prefix } = entry;
    if (!ts.isObjectLiteralExpression(route)) return;
    if (
      ['path', 'module', 'children'].some(
        (key) => effectiveProperty(route, key, { guardSpreadGetters: true }) === 'unknown',
      )
    )
      return;
    const pathNode = literalProperty(route, 'path');
    const constant = pathNode && ts.isIdentifier(pathNode) ? initializerOf(pathNode, checker) : undefined;
    const path = stringValue(constant ?? pathNode);
    const combined = prefix !== undefined && path !== undefined ? joinPaths(prefix, path) : undefined;
    const module = targetModuleClass(literalProperty(route, 'module'), checker);
    if (module && (prefix !== '' || path !== '')) prefixes.set(module, combined);
    const children = literalProperty(route, 'children');
    if (!children) continue;
    if (!ts.isArrayLiteralExpression(children)) return;
    for (const child of children.elements.toReversed()) pending.push({ route: child, prefix: combined });
  }
  return prefixes;
}

function isNestRouterRegisterCall(node: Node, checker: CheckerAdapter): node is CallExpression {
  const register = memberCall(node);
  return Boolean(
    register && register.callee.name.text === 'register' && isNestRouterModule(register.callee.expression, checker),
  );
}

function nestRouterPrefixes(call: CallExpression, checker: CheckerAdapter) {
  const routes = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  return routes && ts.isArrayLiteralExpression(routes) ? nestModulePrefixes(routes, checker) : undefined;
}

function nestModuleImportsArray(
  metadata: ObjectLiteralExpression,
  checker: CheckerAdapter,
): ArrayLiteralExpression | undefined {
  const imports = literalProperty(metadata, 'imports');
  if (!imports) return;
  if (ts.isArrayLiteralExpression(imports)) return imports;
  if (!ts.isIdentifier(imports)) return;
  const resolved = initializerOf(imports, checker);
  return resolved && ts.isArrayLiteralExpression(resolved) ? resolved : undefined;
}

function enqueueNestModuleMetadata(
  imported: ClassDeclaration,
  checker: CheckerAdapter,
  visitedMetadata: Set<ObjectLiteralExpression>,
  pending: ObjectLiteralExpression[],
): void {
  for (const modifier of imported.modifiers ?? []) {
    if (!ts.isDecorator(modifier)) continue;
    const childMeta = nestModuleMetadata(modifier.expression, checker);
    if (!childMeta || visitedMetadata.has(childMeta)) continue;
    visitedMetadata.add(childMeta);
    pending.push(childMeta);
  }
}

function nestLoadedModules(metadata: ObjectLiteralExpression, checker: CheckerAdapter): Set<ClassDeclaration> {
  const loaded = new Set<ClassDeclaration>();
  const pending: ObjectLiteralExpression[] = [metadata];
  const visitedMetadata = new Set<ObjectLiteralExpression>([metadata]);
  for (let current = pending.pop(); current; current = pending.pop()) {
    const imports = nestModuleImportsArray(current, checker);
    if (!imports) continue;
    for (const element of imports.elements) {
      if (ts.isSpreadElement(element) || isNestRouterRegisterCall(element, checker)) continue;
      const imported = initializerOf(element, checker);
      if (!imported || !ts.isClassDeclaration(imported) || loaded.has(imported)) continue;
      loaded.add(imported);
      enqueueNestModuleMetadata(imported, checker, visitedMetadata, pending);
    }
  }
  return loaded;
}

function collectOtherNestRouterCalls(
  sources: ReadonlySet<SourceFile>,
  ownImports: Node,
  checker: CheckerAdapter,
): CallExpression[] {
  const calls: CallExpression[] = [];
  const visit = (node: Node): void => {
    if (isNestRouterRegisterCall(node, checker) && node.parent !== ownImports && isNestRouterImport(node, checker)) {
      calls.push(node);
    }
    ts.forEachChild(node, visit);
  };
  for (const source of sources) visit(source);
  return calls;
}

// Only consider registrations in effective Nest @Module imports.
function nestMountedControllers(call: CallExpression, checker: CheckerAdapter): MountedController[] {
  if (!isNestRouterRegisterCall(call, checker) || !isNestRouterImport(call, checker)) return [];
  const prefixes = nestRouterPrefixes(call, checker);
  if (!prefixes) return [];
  const imports = call.parent;
  if (!ts.isArrayLiteralExpression(imports) || !ts.isPropertyAssignment(imports.parent)) return [];
  const metadata = imports.parent.parent;
  if (!ts.isObjectLiteralExpression(metadata)) return [];
  const loadedModules = nestLoadedModules(metadata, checker);
  const callIndex = imports.elements.indexOf(call);
  const overridden = new Set<ClassDeclaration>();
  for (const element of imports.elements.slice(callIndex + 1)) {
    if (!isNestRouterRegisterCall(element, checker)) continue;
    const laterPrefixes = nestRouterPrefixes(element, checker);
    if (!laterPrefixes) return [];
    for (const module of laterPrefixes.keys()) overridden.add(module);
  }
  const relevantSources = new Set<SourceFile>([call.getSourceFile()]);
  for (const module of loadedModules) relevantSources.add(module.getSourceFile());
  for (const otherCall of collectOtherNestRouterCalls(relevantSources, imports, checker)) {
    const otherPrefixes = nestRouterPrefixes(otherCall, checker);
    if (!otherPrefixes) return [];
    for (const [module, otherPrefix] of otherPrefixes) {
      if (prefixes.has(module) && prefixes.get(module) !== otherPrefix) overridden.add(module);
    }
  }
  return [...prefixes].flatMap(([module, prefix]) =>
    prefix && webhookSegment.test(prefix) && loadedModules.has(module) && !overridden.has(module)
      ? nestModuleControllers(module, checker).map((controller) => ({ controller, prefix }))
      : [],
  );
}

interface WebhookRegistration {
  handler: FunctionWithBody;
  route: string;
}

function webhookHandler(call: CallExpression, checker: CheckerAdapter): FunctionWithBody | undefined {
  const handler =
    call.arguments.length > 1 ? ts.skipOuterExpressions(call.arguments[call.arguments.length - 1]) : undefined;
  return isFunctionWithBody(handler) ? handler : controllerAction(handler, checker);
}

function directWebhook(call: CallExpression, checker: CheckerAdapter): WebhookRegistration | undefined {
  const registration = memberCall(call);
  if (!registration || !declaredInPackage(registration.callee, checker, routePackages)) return;
  const path = stringValue(call.arguments[0]);
  if (path === undefined) return;
  const route = adonisGroupedPath(call, registration.callee.expression, path, checker);
  if (!webhookSegment.test(route)) return;
  const handler = webhookHandler(call, checker);
  return handler && { handler, route };
}

function identifierBindingSymbol(node: Identifier, checker: CheckerAdapter) {
  const parent = node.parent;
  if (ts.isShorthandPropertyAssignment(parent) && parent.name === node) {
    return checker.getShorthandAssignmentValueSymbol(parent);
  }
  return checker.getSymbolAtLocation(node);
}

// Avoid following a declaration across a possible mutation or escape before registration.
function unchangedBindingBefore(
  identifier: Identifier,
  declaration: Statement,
  selection: Node,
  checker: CheckerAdapter,
): boolean {
  const source = selection.getSourceFile();
  if (declaration.parent !== source) return false;
  const symbol = checker.getSymbolAtLocation(identifier);
  if (!symbol) return false;
  const registration = ts.findAncestor(
    selection,
    (node): node is Statement => node.parent === source && ts.isStatement(node),
  );
  if (!registration) return false;
  const start = source.statements.indexOf(declaration);
  const finish = source.statements.indexOf(registration);
  if (start < 0 || finish < 0) return false;
  const precedingStart = ts.isFunctionDeclaration(declaration) ? 0 : start + 1;
  if (finish < precedingStart) return false;
  const position = selection.getStart(source);
  const references = (node: Node, checkPosition: boolean): true | undefined => {
    if (ts.isExportDeclaration(node)) return undefined;
    if (
      ts.isIdentifier(node) &&
      node.text === identifier.text &&
      (!checkPosition || node.getStart(source) < position) &&
      identifierBindingSymbol(node, checker) === symbol
    )
      return true;
    return ts.forEachChild(node, (child) => references(child, checkPosition));
  };
  if (
    source.statements
      .slice(precedingStart, finish + 1)
      .some((statement) => statement !== declaration && references(statement, true))
  )
    return false;
  return !source.statements.some(
    (statement) => statement !== declaration && ts.isFunctionDeclaration(statement) && references(statement, false),
  );
}

function unchangedExpressCallback(
  access: PropertyAccessExpression,
  checker: CheckerAdapter,
): FunctionWithBody | undefined {
  const receiver = ts.skipOuterExpressions(access.expression);
  if (!ts.isIdentifier(receiver)) return;
  const object = constInitializer(receiver, checker);
  if (!object || !ts.isObjectLiteralExpression(object)) return;
  const binding = checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!binding || !ts.isVariableDeclaration(binding)) return;
  if (!ts.isVariableDeclarationList(binding.parent) || binding.parent.declarations.length !== 1) return;
  const statement = binding.parent.parent;
  if (!ts.isVariableStatement(statement) || !unchangedBindingBefore(receiver, statement, access, checker)) return;
  const property = effectiveProperty(object, access.name.text, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  if (ts.isGetAccessorDeclaration(property) || ts.isSetAccessorDeclaration(property)) return;
  const handler = ts.isPropertyAssignment(property) ? ts.skipOuterExpressions(property.initializer) : property;
  return isFunctionWithBody(handler) ? handler : undefined;
}

function isUnchangedCrossFileFunction(
  value: Identifier,
  handler: FunctionDeclaration,
  checker: CheckerAdapter,
): boolean {
  const source = handler.getSourceFile();
  if (handler.parent !== source) return false;
  if (!handler.name) return true;
  const symbol = resolvedSymbol(value, checker);
  if (!symbol) return false;
  const name = handler.name.text;
  const references = (node: Node): true | undefined => {
    if (ts.isExportDeclaration(node)) return undefined;
    if (ts.isIdentifier(node) && node.text === name && identifierBindingSymbol(node, checker) === symbol) return true;
    return ts.forEachChild(node, references);
  };
  return !source.statements.some((statement) => statement !== handler && references(statement));
}

function expressCallbacksForArguments(
  argumentsList: readonly Expression[],
  checker: CheckerAdapter,
): FunctionWithBody[] {
  const callbacks: FunctionWithBody[] = [];
  for (const value of literalItems(argumentsList)) {
    if (isFunctionWithBody(value)) {
      callbacks.push(value);
      continue;
    }
    if (ts.isPropertyAccessExpression(value)) {
      const handler = unchangedExpressCallback(value, checker);
      if (handler) callbacks.push(handler);
      continue;
    }
    if (!ts.isIdentifier(value)) continue;
    const handler = referenceDeclaration(value, checker);
    if (isFunctionWithBody(handler)) {
      if (
        ts.isFunctionDeclaration(handler) &&
        (handler.getSourceFile() === value.getSourceFile()
          ? !unchangedBindingBefore(value, handler, value, checker)
          : !isUnchangedCrossFileFunction(value, handler, checker))
      )
        continue;
      callbacks.push(handler);
      continue;
    }
    const initializer = initializerOf(value, checker);
    if (isFunctionWithBody(initializer)) callbacks.push(initializer);
  }
  return callbacks;
}

function expressCallbacks(
  call: CallExpression,
  checker: CheckerAdapter,
  hasIdempotencyGuard?: (handler: FunctionWithBody) => boolean,
): FunctionWithBody[] {
  const callbacks = expressCallbacksForArguments(call.arguments.slice(1), checker);
  if (!hasIdempotencyGuard) return callbacks;
  const guardIndex = callbacks.findIndex(hasIdempotencyGuard);
  return guardIndex >= 0 ? callbacks.slice(0, guardIndex) : callbacks;
}

function mountedWebhooks(
  call: CallExpression,
  method: string,
  checker: CheckerAdapter,
  hasIdempotencyGuard?: (handler: FunctionWithBody) => boolean,
): WebhookRegistration[] {
  if (method === 'use') {
    return expressMountedRoutes(call, checker).flatMap(({ call, path }) =>
      expressCallbacks(call, checker, hasIdempotencyGuard).map((handler) => ({ handler, route: path })),
    );
  }
  if (method === 'register') {
    return nestMountedControllers(call, checker).flatMap(({ controller, prefix }) =>
      mountedNestWebhooks(controller, prefix, checker),
    );
  }
  return [];
}

function checkWebhookIdempotency(
  call: CallExpression,
  context: PerformanceRuleContext,
  findUnguardedInsert: (handler: FunctionWithBody) => CallExpression | undefined,
  hasIdempotencyGuard?: (handler: FunctionWithBody) => boolean,
): void {
  const method = memberCall(call)?.callee.name.text;
  if (!method) return;
  if (method === 'post') {
    const registration = directWebhook(call, context.checker);
    if (!registration) return;
    if (
      hasIdempotencyGuard &&
      expressCallbacksForArguments(call.arguments.slice(1, -1), context.checker).some(hasIdempotencyGuard)
    )
      return;
    const insert = findUnguardedInsert(registration.handler);
    if (!insert) return;
    // A controller action in another file is reported at the route that names it.
    const location = insert.getSourceFile() === call.getSourceFile() ? insert : call;
    reportWebhookInsert(location, registration.route, context);
    return;
  }
  if (method !== 'use' && method !== 'register') return;
  const reportedRoutes = new Set<string>();
  for (const webhook of mountedWebhooks(call, method, context.checker, hasIdempotencyGuard)) {
    if (reportedRoutes.has(webhook.route) || !findUnguardedInsert(webhook.handler)) continue;
    reportedRoutes.add(webhook.route);
    reportWebhookInsert(call, webhook.route, context);
  }
}

export { checkWebhookIdempotency };
