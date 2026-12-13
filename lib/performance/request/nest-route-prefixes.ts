import { ts } from '../../shared/analysis/compiler.js';
import { initializerOf, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { constInitializer, effectiveProperty, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../../security/bindings.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  ClassDeclaration,
  Expression,
  Identifier,
  MethodDeclaration,
  Node,
  ObjectLiteralExpression,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const webhookSegment = /webhook/i;
const nestCore = '@nestjs/core';
const nestCommon = '@nestjs/common';

export interface MountedController {
  controller: ClassDeclaration;
  prefix: string;
}

function trimSlashes(segment: string): string {
  let start = 0;
  let end = segment.length;
  while (segment[start] === '/') start++;
  while (end > start && segment[end - 1] === '/') end--;
  return segment.slice(start, end);
}

export function joinPaths(...segments: readonly string[]): string {
  return '/' + segments.map(trimSlashes).filter(Boolean).join('/');
}

export function memberCall(node: Node) {
  if (!ts.isCallExpression(node)) return;
  const callee = ts.skipOuterExpressions(node.expression);
  if (ts.isPropertyAccessExpression(callee)) return { call: node, callee };
}

function literalProperty(object: ObjectLiteralExpression, name: string): Expression | undefined {
  const property = effectiveProperty(object, name, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  return ts.isPropertyAssignment(property) ? ts.skipOuterExpressions(property.initializer) : undefined;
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

function expandControllerList(
  list: Expression,
  checker: CheckerAdapter,
  visited = new Set<Expression>(),
): ClassDeclaration[] {
  const resolved = staticControllerList(list, checker);
  if (!resolved || !ts.isArrayLiteralExpression(resolved) || visited.has(resolved)) return [];
  visited.add(resolved);
  return resolved.elements.flatMap((element) => {
    if (ts.isSpreadElement(element)) {
      return expandControllerList(ts.skipOuterExpressions(element.expression), checker, visited);
    }
    const controller = initializerOf(element, checker);
    return controller && ts.isClassDeclaration(controller) ? [controller] : [];
  });
}

function nestModuleControllers(module: ClassDeclaration, checker: CheckerAdapter): ClassDeclaration[] {
  for (const modifier of module.modifiers ?? []) {
    if (!ts.isDecorator(modifier)) continue;
    const metadata = nestModuleMetadata(modifier.expression, checker);
    const controllers = staticControllerList(metadata && literalProperty(metadata, 'controllers'), checker);
    if (!controllers || !ts.isArrayLiteralExpression(controllers)) continue;
    return expandControllerList(controllers, checker);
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
    const childPrefix = path === '' && prefix !== '' ? undefined : combined;
    const moduleProp = effectiveProperty(route, 'module', { guardSpreadGetters: true });
    const moduleExpr = literalProperty(route, 'module');
    const module = targetModuleClass(moduleExpr, checker);
    if (moduleProp !== undefined && !module) return;
    if (module && path !== '') prefixes.set(module, combined);
    const children = literalProperty(route, 'children');
    if (!children) continue;
    if (!ts.isArrayLiteralExpression(children)) return;
    for (const child of children.elements.toReversed()) pending.push({ route: child, prefix: childPrefix });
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
  const imports = staticControllerList(literalProperty(metadata, 'imports'), checker);
  return imports && ts.isArrayLiteralExpression(imports) ? imports : undefined;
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

// A dynamic module supplies the module Nest actually loads: the class its returned object names, not
// the static-method receiver. The returned object can also add controllers to that module. Only a
// statically visible object-literal return is evidence; an unresolved return supplies nothing, so the
// modules it might load are never assumed loaded (the documented single-file, static-only limit).
interface DynamicModule {
  module: ClassDeclaration;
  controllers: ClassDeclaration[];
}

function staticMethodReturn(call: CallExpression, checker: CheckerAdapter): Expression | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const receiver = initializerOf(callee.expression, checker);
  if (!receiver || !ts.isClassDeclaration(receiver)) return;
  const method = receiver.members.find(
    (member): member is MethodDeclaration =>
      ts.isMethodDeclaration(member) &&
      (ts.isIdentifier(member.name) || ts.isStringLiteral(member.name)) &&
      member.name.text === callee.name.text,
  );
  if (!method || !method.body || !ts.isBlock(method.body)) return;
  const body: Node = method.body;
  const returns: Expression[] = [];
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) {
      if (node.expression) returns.push(ts.skipOuterExpressions(node.expression));
      return;
    }
    ts.forEachChild(node, visit);
  };
  visit(body);
  // Exactly one literal return is evidence; branches, helpers and absent values are not.
  const [only] = returns;
  return returns.length === 1 ? only : undefined;
}

function dynamicModule(element: Expression, checker: CheckerAdapter): DynamicModule | undefined {
  const call = ts.skipOuterExpressions(element);
  if (!ts.isCallExpression(call)) return;
  const returned = staticMethodReturn(call, checker);
  if (!returned || !ts.isObjectLiteralExpression(returned)) return;
  const module = targetModuleClass(literalProperty(returned, 'module'), checker);
  if (!module) return;
  const controllers = literalProperty(returned, 'controllers');
  return { module, controllers: controllers ? expandControllerList(controllers, checker) : [] };
}

// One entry of an `imports` array and the modules it loads: a class, the module a dynamic-module call
// returns, or every module of a statically resolvable spread array. An unresolved spread contributes
// nothing, so a module it might hold is never assumed loaded.
function importedModules(
  element: Expression,
  checker: CheckerAdapter,
  visited: Set<ArrayLiteralExpression>,
): DynamicModule[] {
  if (ts.isSpreadElement(element)) {
    const spread = staticControllerList(ts.skipOuterExpressions(element.expression), checker);
    if (!spread || !ts.isArrayLiteralExpression(spread) || visited.has(spread)) return [];
    visited.add(spread);
    return spread.elements.flatMap((nested) => importedModules(nested, checker, visited));
  }
  if (isNestRouterRegisterCall(element, checker)) return [];
  const dynamic = dynamicModule(element, checker);
  if (dynamic) return [dynamic];
  const imported = initializerOf(element, checker);
  return imported && ts.isClassDeclaration(imported) ? [{ module: imported, controllers: [] }] : [];
}

function enqueueImportedModule(
  imported: DynamicModule,
  checker: CheckerAdapter,
  loaded: Map<ClassDeclaration, ClassDeclaration[]>,
  visitedMetadata: Set<ObjectLiteralExpression>,
  pending: ObjectLiteralExpression[],
): void {
  const controllers = loaded.get(imported.module);
  if (controllers) {
    for (const controller of imported.controllers) if (!controllers.includes(controller)) controllers.push(controller);
    return;
  }
  loaded.set(imported.module, [...imported.controllers]);
  enqueueNestModuleMetadata(imported.module, checker, visitedMetadata, pending);
}

function nestLoadedModules(
  metadata: ObjectLiteralExpression,
  checker: CheckerAdapter,
): Map<ClassDeclaration, ClassDeclaration[]> {
  const loaded = new Map<ClassDeclaration, ClassDeclaration[]>();
  const pending: ObjectLiteralExpression[] = [metadata];
  const visitedMetadata = new Set<ObjectLiteralExpression>([metadata]);
  const visitedSpreads = new Set<ArrayLiteralExpression>();
  for (let current = pending.pop(); current; current = pending.pop()) {
    const imports = nestModuleImportsArray(current, checker);
    if (!imports) continue;
    for (const element of imports.elements) {
      for (const imported of importedModules(element, checker, visitedSpreads))
        enqueueImportedModule(imported, checker, loaded, visitedMetadata, pending);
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
export function nestMountedControllers(call: CallExpression, checker: CheckerAdapter): MountedController[] {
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
  for (const module of loadedModules.keys()) relevantSources.add(module.getSourceFile());
  for (const otherCall of collectOtherNestRouterCalls(relevantSources, imports, checker)) {
    const otherPrefixes = nestRouterPrefixes(otherCall, checker);
    if (!otherPrefixes) return [];
    for (const [module, otherPrefix] of otherPrefixes) {
      if (prefixes.has(module) && prefixes.get(module) !== otherPrefix) overridden.add(module);
    }
  }
  return [...prefixes].flatMap(([module, prefix]) => {
    if (!prefix || !webhookSegment.test(prefix) || !loadedModules.has(module) || overridden.has(module)) return [];
    // The registered module's @Module controllers plus the controllers a dynamic-module return added.
    const controllers = [...nestModuleControllers(module, checker)];
    for (const controller of loadedModules.get(module) ?? [])
      if (!controllers.includes(controller)) controllers.push(controller);
    return controllers.map((controller) => ({ controller, prefix }));
  });
}
