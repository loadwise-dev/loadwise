import { ts } from '../../performance/engine/compiler.js';
import { typeFromPackage } from '../../performance/analysis/package-types.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  resolveImportedBinding,
  resolveRequiredModule,
  staticMemberName,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { declaredInPackage, stringValue } from '../../performance/schema/ts-helpers.js';
import { methodName, mongoSyntax, receiverOf, resolvedDeclaration, scopedFilter } from './object-filter.js';
import { declaredQueryMethod, mongoosePackages as packages, scopeChange } from './mongoose-query-scope.js';
import type {
  ArrowFunction,
  Block,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Identifier,
  Node,
  SourceFile,
  VariableDeclaration,
  VariableStatement,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter, ScopePolicy, SecurityRuleContext } from '../../shared/types.js';

const { plain, trustedValue } = scopeEvidence();

const globalPluginEvidence = new WeakMap<ProgramAdapter, boolean>();

type Assignments = ReadonlyMap<Node, readonly Expression[]>;

function pluginReceiver(
  receiver: Expression,
  checker: CheckerAdapter,
  assignments: Assignments,
  seen = new Set<Node>(),
): boolean {
  const expression = plain(receiver);
  const binding = resolveImportedBinding(expression, checker) ?? resolveRequiredModule(expression, checker);
  if (
    (binding?.module === 'mongoose' && ['*', 'default', 'mongoose', 'connection'].includes(binding.exported ?? '')) ||
    typeFromPackage(checker.getTypeAtLocation(expression), packages, ['Connection', 'Mongoose'])
  )
    return true;
  if (!ts.isIdentifier(expression)) return false;
  const declaration = resolvedDeclaration(expression, checker);
  if (!declaration || (!ts.isVariableDeclaration(declaration) && !ts.isParameter(declaration)) || seen.has(declaration))
    return false;
  seen.add(declaration);
  if (declaration.initializer && pluginReceiver(declaration.initializer, checker, assignments, seen)) return true;
  return assignments.get(declaration)?.some((value) => pluginReceiver(value, checker, assignments, seen)) ?? false;
}

function pluginTarget(target: Expression, checker: CheckerAdapter, assignments: Assignments): boolean {
  const binding = resolveImportedBinding(target, checker);
  if (binding?.module === 'mongoose' && binding.exported === 'plugin') return true;
  if (ts.isPropertyAccessExpression(target))
    return target.name.text === 'plugin' && pluginReceiver(target.expression, checker, assignments);
  if (ts.isElementAccessExpression(target) && pluginReceiver(target.expression, checker, assignments)) {
    const key = plain(target.argumentExpression);
    const method =
      staticMemberName(target) ?? (ts.isIdentifier(key) ? stringValue(constInitializer(key, checker)) : undefined);
    return method === undefined || method === 'plugin';
  }
  return false;
}

function pluginAlias(target: Expression, checker: CheckerAdapter, assignments: Assignments, seen: Set<Node>): boolean {
  const callee = plain(target);
  if (pluginTarget(callee, checker, assignments)) return true;
  if (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) {
    const method = staticMemberName(callee);
    return (method === 'call' || method === 'apply') && pluginAlias(callee.expression, checker, assignments, seen);
  }
  if (ts.isCallExpression(callee)) {
    const bound = plain(callee.expression);
    return (
      (ts.isPropertyAccessExpression(bound) || ts.isElementAccessExpression(bound)) &&
      staticMemberName(bound) === 'bind' &&
      pluginAlias(bound.expression, checker, assignments, seen)
    );
  }
  if (!ts.isIdentifier(callee)) return false;
  const declaration = resolvedDeclaration(callee, checker);
  if (!declaration || seen.has(declaration)) return false;
  seen.add(declaration);
  if (ts.isVariableDeclaration(declaration) || ts.isParameter(declaration)) {
    const values = assignments.get(declaration) ?? [];
    if (declaration.initializer && pluginAlias(declaration.initializer, checker, assignments, seen)) return true;
    return values.some((value) => pluginAlias(value, checker, assignments, seen));
  }
  if (!ts.isBindingElement(declaration) || !ts.isObjectBindingPattern(declaration.parent)) return false;
  const variable = declaration.parent.parent;
  const name = declaration.propertyName
    ? staticPropertyName(declaration.propertyName)
    : ts.isIdentifier(declaration.name)
      ? declaration.name.text
      : undefined;
  return (
    name === 'plugin' &&
    ts.isVariableDeclaration(variable) &&
    !!variable.initializer &&
    pluginReceiver(variable.initializer, checker, assignments)
  );
}

function recordAssignment(assignments: Map<Node, Expression[]>, binding: Node, value: Expression): void {
  const existing = assignments.get(binding);
  if (existing) existing.push(value);
  else assignments.set(binding, [value]);
}

function collectPluginArguments(
  call: CallExpression,
  checker: CheckerAdapter,
  assignments: Map<Node, Expression[]>,
): void {
  if (!ts.isIdentifier(call.expression)) return;
  const declaration = resolvedDeclaration(call.expression, checker);
  const initializer = constInitializer(call.expression, checker);
  const wrapper = declaration && ts.isFunctionDeclaration(declaration) ? declaration : initializer;
  if (
    !wrapper ||
    (!ts.isFunctionDeclaration(wrapper) && !ts.isFunctionExpression(wrapper) && !ts.isArrowFunction(wrapper))
  )
    return;
  for (const [index, parameter] of wrapper.parameters.entries()) {
    const argument = call.arguments[index];
    if (!argument || parameter.dotDotDotToken || !ts.isIdentifier(parameter.name)) continue;
    recordAssignment(assignments, parameter, argument);
  }
}

function hasGlobalPlugin(context: SecurityRuleContext): boolean {
  const { checker, program } = context;
  const cached = globalPluginEvidence.get(program);
  if (cached !== undefined) return cached;
  const sources = (program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []).filter(
    (source) => !source.isDeclarationFile,
  );
  const assignments = new Map<Node, Expression[]>();
  const collect = (node: Node): void => {
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isIdentifier(node.left)
    ) {
      const declaration = resolvedDeclaration(node.left, checker);
      if (declaration && ts.isVariableDeclaration(declaration)) recordAssignment(assignments, declaration, node.right);
    }
    if (ts.isCallExpression(node)) collectPluginArguments(node, checker, assignments);
    ts.forEachChild(node, collect);
  };
  for (const source of sources) collect(source);
  const visit = (node: Node): true | undefined => {
    if (ts.isCallExpression(node) && pluginAlias(node.expression, checker, assignments, new Set())) return true;
    return ts.forEachChild(node, visit);
  };
  const hasPlugin = sources.some(visit);
  globalPluginEvidence.set(program, hasPlugin);
  return hasPlugin;
}

function hookEvents(argument: Expression | undefined): string[] | undefined {
  if (!argument) return;
  const value = ts.skipOuterExpressions(argument);
  const events = ts.isArrayLiteralExpression(value) ? value.elements.map(stringValue) : [stringValue(value)];
  if (events.every((event) => event !== undefined)) return events;
}

function addsUnrelatedScalarPaths(call: CallExpression, scope: ScopePolicy, checker: CheckerAdapter): boolean {
  const paths = call.arguments[0] && plain(call.arguments[0]);
  if (call.arguments.length !== 1 || !paths || !ts.isObjectLiteralExpression(paths)) return false;
  return paths.properties.every((property) => {
    if (!ts.isPropertyAssignment(property)) return false;
    const path = staticPropertyName(property.name);
    if (!path || !/^[a-zA-Z_][a-zA-Z0-9_]*$/.test(path) || path === scope.field || scope.field.startsWith(path + '.'))
      return false;
    if (['__proto__', 'constructor', 'prototype'].includes(path)) return false;
    const definition = plain(property.initializer);
    const type =
      ts.isObjectLiteralExpression(definition) && definition.properties.length === 1
        ? effectiveProperty(definition, 'type')
        : undefined;
    const constructor =
      type && type !== 'unknown' && ts.isPropertyAssignment(type) ? plain(type.initializer) : definition;
    return ['String', 'Number', 'Boolean', 'Date'].some((type) => isUnshadowedGlobal(constructor, type, checker));
  });
}

type QueryReceiver = (expression: Expression | undefined) => boolean;

function middlewareFilter(expression: Expression, isQuery: QueryReceiver, checker: CheckerAdapter): boolean {
  const value = plain(expression);
  const filter = ts.isIdentifier(value) ? constInitializer(value, checker) : value;
  return (
    !!filter &&
    ts.isCallExpression(filter) &&
    methodName(filter) === 'getFilter' &&
    isQuery(receiverOf(filter)) &&
    declaredQueryMethod(filter, checker)
  );
}

function middlewareScopeProperty(
  expression: Expression,
  field: string,
  isQuery: QueryReceiver,
  checker: CheckerAdapter,
): boolean {
  const property = plain(expression);
  if (!ts.isPropertyAccessExpression(property) && !ts.isElementAccessExpression(property)) return false;
  const name = staticMemberName(property);
  return (name === undefined || name === field) && middlewareFilter(property.expression, isQuery, checker);
}

function assignsMiddlewareFilter(
  call: CallExpression,
  field: string,
  isQuery: QueryReceiver,
  checker: CheckerAdapter,
): boolean {
  const [target, ...additions] = call.arguments;
  const receiver = receiverOf(call);
  if (!target || !receiver || methodName(call) !== 'assign' || !isUnshadowedGlobal(receiver, 'Object', checker))
    return false;
  if (!middlewareFilter(target, isQuery, checker)) return false;
  return additions.some((addition) => {
    const value = plain(addition);
    return !ts.isObjectLiteralExpression(value) || !!effectiveProperty(value, field);
  });
}

function middlewareQueryChange(call: CallExpression, scope: ScopePolicy, checker: CheckerAdapter): boolean {
  const name = methodName(call);
  if (!name) return false;
  if (name === 'setQuery') return !scopedFilter(call.arguments[0], scope, checker, mongoSyntax(scope.field));
  const change = scopeChange({ name, call }, scope, checker);
  if (change === 'unscoped') return true;
  if (change !== 'opaque') return false;
  // Selecting a path with where(path) does not apply a predicate by itself.
  return name !== 'where' || stringValue(call.arguments[0]) === undefined;
}

type HookEvidence = 'trusted' | 'replaced' | undefined;
const modelHookEvidence = new WeakMap<ProgramAdapter, WeakMap<CallExpression, Map<string, HookEvidence>>>();

function cachedScopeHook(
  compilation: CallExpression,
  operation: string,
  scope: ScopePolicy,
  context: SecurityRuleContext,
): HookEvidence {
  const program = modelHookEvidence.get(context.program) ?? new WeakMap<CallExpression, Map<string, HookEvidence>>();
  modelHookEvidence.set(context.program, program);
  const model = program.get(compilation) ?? new Map<string, HookEvidence>();
  program.set(compilation, model);
  const key = JSON.stringify([operation, scope]);
  if (!model.has(key)) model.set(key, scopeHookEvidence(compilation, operation, scope, context.checker));
  return model.get(key);
}

interface LocalModelSchema {
  name: Identifier;
  declaration: VariableDeclaration;
  statement: VariableStatement;
  block: Block | SourceFile;
  source: SourceFile;
}

function localModelSchema(compilation: CallExpression, checker: CheckerAdapter): LocalModelSchema | undefined {
  const schema = compilation.arguments[1] && plain(compilation.arguments[1]);
  if (!schema || !ts.isIdentifier(schema)) return;
  const declaration = resolvedDeclaration(schema, checker);
  const source = compilation.getSourceFile();
  const statement = ts.findAncestor(compilation, ts.isVariableStatement);
  const block = statement?.parent;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.getSourceFile() !== source ||
    !statement ||
    !(statement.declarationList.flags & ts.NodeFlags.Const) ||
    !block ||
    (!ts.isSourceFile(block) && !ts.isBlock(block)) ||
    ts.findAncestor(declaration, ts.isVariableStatement)?.parent !== block
  )
    return;
  return { name: schema, declaration, statement, block, source };
}

interface RegisteredHook {
  callback: Expression;
  directProof: boolean;
}

type SchemaCallResult = 'opaque' | 'skip' | RegisteredHook | undefined;

function queryHookOptions(expression: Expression) {
  const options = plain(expression);
  if (!ts.isObjectLiteralExpression(options)) return { literal: false, queryDisabled: false };
  const literal = options.properties.every(
    (property) =>
      ts.isPropertyAssignment(property) &&
      ['query', 'document'].includes(staticPropertyName(property.name) ?? '') &&
      (plain(property.initializer).kind === ts.SyntaxKind.TrueKeyword ||
        plain(property.initializer).kind === ts.SyntaxKind.FalseKeyword),
  );
  const query = effectiveProperty(options, 'query');
  const queryDisabled =
    !!query &&
    query !== 'unknown' &&
    ts.isPropertyAssignment(query) &&
    plain(query.initializer).kind === ts.SyntaxKind.FalseKeyword;
  return { literal, queryDisabled };
}

function preHookRegistration(call: CallExpression, operation: string, direct: boolean): SchemaCallResult {
  const events = hookEvents(call.arguments[0]);
  if (!events) return 'opaque';
  if (!events.includes(operation)) return;
  const [, optionsOrCallback, specifiedCallback] = call.arguments;
  const options = specifiedCallback && optionsOrCallback ? queryHookOptions(optionsOrCallback) : undefined;
  if (options?.queryDisabled) return 'skip';
  const callback = specifiedCallback ?? optionsOrCallback;
  if (!direct || ts.isOptionalChain(call) || !callback || call.arguments.length > 3) return 'opaque';
  return { callback, directProof: !specifiedCallback || options?.literal === true };
}

function schemaCall(
  candidate: CallExpression,
  model: LocalModelSchema,
  operation: string,
  scope: ScopePolicy,
  checker: CheckerAdapter,
): SchemaCallResult {
  const receiver = receiverOf(candidate);
  if (!receiver || !ts.isIdentifier(receiver) || resolvedDeclaration(receiver, checker) !== model.declaration) return;
  const direct = ts.isExpressionStatement(candidate.parent) && candidate.parent.parent === model.block;
  if (direct && candidate.pos >= model.statement.pos) return 'skip';
  const method = methodName(candidate);
  if (!declaredInPackage(candidate.expression, checker, packages)) return 'opaque';
  if (method === 'pre') return preHookRegistration(candidate, operation, direct);
  if (method !== 'index' && !(method === 'add' && addsUnrelatedScalarPaths(candidate, scope, checker))) return 'opaque';
}

function opaqueSchemaReference(candidate: Node, model: LocalModelSchema, checker: CheckerAdapter): boolean {
  if (
    !ts.isIdentifier(candidate) ||
    candidate.text !== model.name.text ||
    candidate === model.name ||
    candidate.parent === model.declaration ||
    resolvedDeclaration(candidate, checker) !== model.declaration
  )
    return false;
  const access = candidate.parent;
  return (
    !ts.isPropertyAccessExpression(access) ||
    access.expression !== candidate ||
    !ts.isCallExpression(access.parent) ||
    access.parent.expression !== access
  );
}

function registeredHooks(model: LocalModelSchema, operation: string, scope: ScopePolicy, checker: CheckerAdapter) {
  const hooks: RegisteredHook[] = [];
  let opaque = false;
  const visit = (candidate: Node): void => {
    if (opaque) return;
    if (opaqueSchemaReference(candidate, model, checker)) {
      opaque = true;
      return;
    }
    const result = ts.isCallExpression(candidate) ? schemaCall(candidate, model, operation, scope, checker) : undefined;
    if (result === 'opaque') {
      opaque = true;
      return;
    }
    if (result === 'skip') return;
    if (result) hooks.push(result);
    ts.forEachChild(candidate, visit);
  };
  ts.forEachChild(model.source, visit);
  return { hooks, opaque };
}
type HookCallback = ArrowFunction | FunctionExpression | FunctionDeclaration;

interface HookContext {
  checker: CheckerAdapter;
  scope: ScopePolicy;
  source: SourceFile;
}

function localCallback(value: Expression, source: SourceFile, checker: CheckerAdapter): HookCallback | undefined {
  const expression = plain(value);
  const declaration = ts.isIdentifier(expression) ? resolvedDeclaration(expression, checker) : undefined;
  if (declaration && ts.isFunctionDeclaration(declaration) && declaration.getSourceFile() === source)
    return declaration;
  const callback = ts.isIdentifier(expression) ? constInitializer(expression, checker) : expression;
  if (
    callback &&
    (ts.isFunctionExpression(callback) || ts.isArrowFunction(callback)) &&
    callback.getSourceFile() === source
  )
    return callback;
}

function hookQueryReceiver(value: Expression | undefined, incoming: ReadonlySet<Node>, checker: CheckerAdapter) {
  if (!value) return false;
  const receiver = plain(value);
  if (receiver.kind === ts.SyntaxKind.ThisKeyword) return true;
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = resolvedDeclaration(receiver, checker);
  if (declaration && incoming.has(declaration)) return true;
  const initializer = constInitializer(receiver, checker);
  return initializer?.kind === ts.SyntaxKind.ThisKeyword;
}

function middlewareCallChangesFilter(
  node: CallExpression,
  isQuery: QueryReceiver,
  visited: Set<Node>,
  context: HookContext,
): boolean {
  const { checker, scope, source } = context;
  if (assignsMiddlewareFilter(node, scope.field, isQuery, checker)) return true;
  if (isQuery(receiverOf(node)) && declaredQueryMethod(node, checker))
    return middlewareQueryChange(node, scope, checker);
  const helper = localCallback(node.expression, source, checker);
  if (!helper?.body) return false;
  const parameters = new Set<Node>(helper.parameters.filter((_, index) => isQuery(node.arguments[index])));
  return (
    (ts.isArrowFunction(helper) || parameters.size > 0) && replacesFilter(helper.body, parameters, visited, context)
  );
}

function replacesFilter(body: Node, incoming: ReadonlySet<Node>, visited: Set<Node>, context: HookContext): boolean {
  if (visited.has(body)) return false;
  visited.add(body);
  const { scope, checker } = context;
  const isQuery: QueryReceiver = (value) => hookQueryReceiver(value, incoming, checker);
  const visit = (node: Node): true | undefined => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isDeleteExpression(node) && middlewareScopeProperty(node.expression, scope.field, isQuery, checker))
      return true;
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      middlewareScopeProperty(node.left, scope.field, isQuery, checker) &&
      !trustedValue(node.right, scope, checker)
    )
      return true;
    if (ts.isCallExpression(node) && middlewareCallChangesFilter(node, isQuery, visited, context)) return true;
    return ts.forEachChild(node, visit);
  };
  const found = !!visit(body);
  visited.delete(body);
  return found;
}

function directlyScopesQuery(callback: HookCallback | undefined, scope: ScopePolicy, checker: CheckerAdapter): boolean {
  if (
    !callback?.body ||
    ts.isArrowFunction(callback) ||
    callback.asteriskToken ||
    callback.body.statements.length !== 1
  )
    return false;
  const statement = callback.body.statements[0];
  if (!ts.isExpressionStatement(statement)) return false;
  const predicate = plain(statement.expression);
  return (
    ts.isCallExpression(predicate) &&
    methodName(predicate) === 'where' &&
    receiverOf(predicate)?.kind === ts.SyntaxKind.ThisKeyword &&
    predicate.arguments.length === 1 &&
    declaredInPackage(predicate.expression, checker, packages) &&
    scopedFilter(predicate.arguments[0], scope, checker, mongoSyntax(scope.field))
  );
}

// Only unconditional hooks in the same statement block and registered before compilation can prove scope.
function scopeHookEvidence(
  compilation: CallExpression,
  operation: string,
  scope: ScopePolicy,
  checker: CheckerAdapter,
): HookEvidence {
  const model = localModelSchema(compilation, checker);
  if (!model) return;
  const { hooks, opaque } = registeredHooks(model, operation, scope, checker);
  const context = { checker, scope, source: model.source };
  for (const hook of hooks) {
    const callback = localCallback(hook.callback, model.source, checker);
    if (callback?.body && replacesFilter(callback.body, new Set(), new Set(), context)) return 'replaced';
  }
  if (opaque || hooks.length !== 1 || !hooks[0].directProof) return;
  const callback = localCallback(hooks[0].callback, model.source, checker);
  if (directlyScopesQuery(callback, scope, checker)) return 'trusted';
}

export { cachedScopeHook, hasGlobalPlugin };
export type { HookEvidence };
