import { ts } from '../../performance/engine/compiler.js';
import { typeFromPackage } from '../../performance/analysis/package-types.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  staticMemberName,
} from '../../shared/analysis/ast-semantics.js';
import { stringValue } from '../../performance/schema/ts-helpers.js';
import { methodName, mongoSyntax, receiverOf, resolvedDeclaration, scopedFilter } from './object-filter.js';
import { declaredQueryMethod, mongoosePackages, scopeChange } from './mongoose-query-scope.js';
import type { QueryStep } from './mongoose-query-scope.js';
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
} from 'typescript';
import type { CheckerAdapter, ScopePolicy } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const { plain, trustedValue } = scopeEvidence();

type HookEffect = 'replaced' | 'opaque';

type QueryReceiver = (expression: Expression | undefined) => boolean;

interface MiddlewareBindings {
  queries: ReadonlySet<Node>;
  filters: ReadonlySet<Node>;
}

function referencesBinding(node: Node, binding: Node, checker: CheckerAdapter): true | undefined {
  if (ts.isIdentifier(node) && resolvedDeclaration(node, checker) === binding) return true;
  return ts.forEachChild(node, (child) => referencesBinding(child, binding, checker));
}

function precedingReference(identifier: Identifier, block: Block, checker: CheckerAdapter, start = 0) {
  const use = ts.findAncestor(identifier, (node) => node.parent === block);
  const useIndex = block.statements.findIndex((statement) => statement === use);
  const binding = resolvedDeclaration(identifier, checker);
  if (useIndex < start || !binding) return undefined;
  return {
    statement: block.statements
      .slice(start, useIndex)
      .findLast((statement) => referencesBinding(statement, binding, checker)),
  };
}

function sameBlockInitializer(identifier: Identifier, binding: Node, checker: CheckerAdapter) {
  if (!ts.isVariableDeclaration(binding) || !ts.isVariableDeclarationList(binding.parent)) return;
  if (!hasBitFlag(binding.parent.flags, ts.NodeFlags.Let)) return;
  const definition = binding.parent.parent;
  if (!ts.isVariableStatement(definition) || !ts.isBlock(definition.parent)) return;
  const preceding = precedingReference(
    identifier,
    definition.parent,
    checker,
    definition.parent.statements.indexOf(definition) + 1,
  );
  if (!preceding) return;
  if (!preceding.statement) return binding.initializer;
  if (!ts.isExpressionStatement(preceding.statement)) return;
  const expression = plain(preceding.statement.expression);
  if (!ts.isBinaryExpression(expression) || expression.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  if (ts.isIdentifier(expression.left) && resolvedDeclaration(expression.left, checker) === binding)
    return expression.right;
}

function filterSelection(value: Expression, isQuery: QueryReceiver, checker: CheckerAdapter): boolean {
  const filter = plain(value);
  return (
    ts.isCallExpression(filter) &&
    methodName(filter) === 'getFilter' &&
    isQuery(receiverOf(filter)) &&
    declaredQueryMethod(filter, checker)
  );
}

function middlewareFilter(
  expression: Expression,
  isQuery: QueryReceiver,
  filters: ReadonlySet<Node>,
  checker: CheckerAdapter,
): boolean {
  const value = plain(expression);
  if (!ts.isIdentifier(value)) return filterSelection(value, isQuery, checker);
  const binding = resolvedDeclaration(value, checker);
  if (!binding) return false;
  if (filters.has(binding) && ts.isParameter(binding) && ts.isFunctionLike(binding.parent)) {
    const owner = binding.parent;
    if ('body' in owner && owner.body && ts.isBlock(owner.body)) {
      const preceding = precedingReference(value, owner.body, checker);
      return !!preceding && !preceding.statement;
    }
    return true;
  }
  const selection = constInitializer(value, checker) ?? sameBlockInitializer(value, binding, checker);
  return !!selection && filterSelection(selection, isQuery, checker);
}

function middlewareScopeProperty(expression: Expression, field: string, isFilter: QueryReceiver): boolean {
  const property = plain(expression);
  if (!ts.isPropertyAccessExpression(property) && !ts.isElementAccessExpression(property)) return false;
  const name = staticMemberName(property);
  return (name === undefined || name === field) && isFilter(property.expression);
}

function assignsMiddlewareFilter(
  call: CallExpression,
  field: string,
  isFilter: QueryReceiver,
  checker: CheckerAdapter,
): boolean {
  const [target, ...additions] = call.arguments;
  const receiver = receiverOf(call);
  if (!target || !receiver || methodName(call) !== 'assign' || !isUnshadowedGlobal(receiver, 'Object', checker))
    return false;
  if (!isFilter(target)) return false;
  return additions.some((addition) => {
    const value = plain(addition);
    return !ts.isObjectLiteralExpression(value) || !!effectiveProperty(value, field);
  });
}

interface MiddlewareQueryPosition {
  activePath?: string;
  step?: QueryStep;
}

function middlewareQueryPosition(isQuery: QueryReceiver, checker: CheckerAdapter) {
  const observed = new WeakMap<CallExpression, MiddlewareQueryPosition | undefined>();
  function position(call: CallExpression): MiddlewareQueryPosition | undefined {
    if (observed.has(call)) return observed.get(call);
    const receiver = receiverOf(call);
    const parent = receiver && plain(receiver);
    const prior = parent && (isQuery(parent) ? {} : ts.isCallExpression(parent) ? position(parent) : undefined);
    const name = methodName(call);
    const step = prior && name && declaredQueryMethod(call, checker) ? { name, call } : undefined;
    const activePath = name === 'where' ? (stringValue(call.arguments[0]) ?? prior?.activePath) : prior?.activePath;
    const result = step && { activePath, step };
    observed.set(call, result);
    return result;
  }
  return position;
}

function middlewareQueryChange(
  call: CallExpression,
  upstream: MiddlewareQueryPosition,
  scope: ScopePolicy,
  checker: CheckerAdapter,
): boolean {
  const name = methodName(call);
  if (!name) return false;
  if (name === 'setQuery') return !scopedFilter(call.arguments[0], scope, checker, mongoSyntax(scope.field));
  const change = scopeChange({ name, call }, scope, checker, {
    activePath: upstream.activePath,
    priorStep: upstream.step,
  });
  if (change === 'unscoped') return true;
  if (change !== 'opaque') return false;
  // Selecting a path with where(path) does not apply a predicate by itself.
  return name !== 'where' || stringValue(call.arguments[0]) === undefined;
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

interface MiddlewareReceivers {
  query: QueryReceiver;
  filter: QueryReceiver;
  queryPosition: ReturnType<typeof middlewareQueryPosition>;
}

const consoleOutputs = new Set(['debug', 'dir', 'error', 'info', 'log', 'table', 'warn']);
const objectReaders = new Set(['hasOwn', 'is', 'isExtensible', 'isFrozen', 'isSealed', 'keys']);

function knownNonOpaqueCall(node: CallExpression, checker: CheckerAdapter): boolean {
  const owner = receiverOf(node);
  const name = methodName(node);
  if (!owner || !name) return false;
  return (
    (consoleOutputs.has(name) && isUnshadowedGlobal(owner, 'console', checker)) ||
    ((name === 'assign' || objectReaders.has(name)) && isUnshadowedGlobal(owner, 'Object', checker))
  );
}

function opaqueMiddlewareCall(node: CallExpression, receivers: MiddlewareReceivers, checker: CheckerAdapter): boolean {
  if (knownNonOpaqueCall(node, checker)) return false;
  return node.arguments.some((argument) => receivers.query(argument) || receivers.filter(argument));
}

function middlewareCallEffect(
  node: CallExpression,
  receivers: MiddlewareReceivers,
  visited: Set<Node>,
  context: HookContext,
): HookEffect | undefined {
  const { checker, scope, source } = context;
  if (assignsMiddlewareFilter(node, scope.field, receivers.filter, checker)) return 'replaced';
  const receiver = receiverOf(node);
  const owner = receiver && plain(receiver);
  const upstream = receivers.query(owner)
    ? {}
    : owner && ts.isCallExpression(owner)
      ? receivers.queryPosition(owner)
      : undefined;
  if (upstream && declaredQueryMethod(node, checker))
    return middlewareQueryChange(node, upstream, scope, checker) ? 'replaced' : undefined;
  if (upstream && owner && typeFromPackage(checker.getTypeAtLocation(owner), mongoosePackages, ['Query']))
    return 'opaque';
  const helper = localCallback(node.expression, source, checker);
  if (!helper?.body) return opaqueMiddlewareCall(node, receivers, checker) ? 'opaque' : undefined;
  const queries = new Set<Node>(helper.parameters.filter((_, index) => receivers.query(node.arguments[index])));
  const filters = new Set<Node>(helper.parameters.filter((_, index) => receivers.filter(node.arguments[index])));
  if (ts.isArrowFunction(helper) || queries.size > 0 || filters.size > 0)
    return filterEffect(helper.body, context, { queries, filters }, visited);
}

function directlyMutatesFilter(
  node: Node,
  scope: ScopePolicy,
  filter: QueryReceiver,
  checker: CheckerAdapter,
): boolean {
  if (ts.isDeleteExpression(node)) return middlewareScopeProperty(node.expression, scope.field, filter);
  if (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) {
    return (
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken) &&
      middlewareScopeProperty(node.operand, scope.field, filter)
    );
  }
  if (!ts.isBinaryExpression(node)) return false;
  const operation = node.operatorToken.kind;
  if (operation < ts.SyntaxKind.FirstAssignment || operation > ts.SyntaxKind.LastAssignment) return false;
  return (
    middlewareScopeProperty(node.left, scope.field, filter) &&
    (operation !== ts.SyntaxKind.EqualsToken || !trustedValue(node.right, scope, checker))
  );
}

function filterEffect(
  body: Node,
  context: HookContext,
  incoming?: MiddlewareBindings,
  visited = new Set<Node>(),
): HookEffect | undefined {
  if (visited.has(body)) return;
  visited.add(body);
  const bindings: MiddlewareBindings = incoming ?? { queries: new Set(), filters: new Set() };
  const { scope, checker } = context;
  const query: QueryReceiver = (value) => hookQueryReceiver(value, bindings.queries, checker);
  const filter: QueryReceiver = (value) => !!value && middlewareFilter(value, query, bindings.filters, checker);
  const receivers = { query, filter, queryPosition: middlewareQueryPosition(query, checker) };
  const visit = (node: Node): HookEffect | undefined => {
    if (ts.isFunctionLike(node)) return;
    if (directlyMutatesFilter(node, scope, filter, checker)) return 'replaced';
    const direct = ts.isCallExpression(node) ? middlewareCallEffect(node, receivers, visited, context) : undefined;
    return direct ?? ts.forEachChild(node, visit);
  };
  const found = visit(body);
  visited.delete(body);
  return found;
}

export { filterEffect, localCallback };
export type { HookCallback, HookEffect };
