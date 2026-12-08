// `mongoose-scope-unverified`: verify the configured row scope for Mongoose model operations.
import { ts } from '../../performance/engine/compiler.js';
import { typeFromPackage } from '../../performance/analysis/package-types.js';
import { outermostExpression } from '../../shared/analysis/ast-semantics.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { declaredInPackage, decoratorCall, decoratorsOf, stringValue } from '../../performance/schema/ts-helpers.js';
import { chainedCalls, methodName, receiverOf, scopeMessage, resolvedDeclaration } from './object-filter.js';
import { mongoEvidence, mongoOperations } from './mongo-operations.js';
import { pipelineExposed } from './mongoose-aggregation-scope.js';
import { cachedScopeHook, hasGlobalPlugin } from './mongoose-scope-middleware.js';
import type { HookEvidence } from './mongoose-scope-middleware.js';
import {
  asyncReturn,
  declaredQueryMethod,
  mongoosePackages as packages,
  scopeChange,
  storedQuerySteps,
} from './mongoose-query-scope.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { QueryStep } from './mongoose-query-scope.js';
import type { CheckerAdapter, ScopePolicy, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';

const { plain } = scopeEvidence();
const ruleId = 'mongoose-scope-unverified';
const aggregateExecutors = new Set(['catch', 'cursor', 'exec', 'explain', 'finally', 'then']);
const primaryKeyCalls = new Set(['findById', 'findByIdAndUpdate', 'findByIdAndDelete']);
// Query methods that add filter conditions after the model call.
const chainedConditions = new Set(['where', 'and', 'or', 'nor', 'merge', 'setQuery', 'find', 'findOne', 'equals']);
const scopePreservingReads = new Set([
  'exec',
  'lean',
  'limit',
  'maxTimeMS',
  'populate',
  'select',
  'session',
  'skip',
  'sort',
  'then',
]);

interface ModelTarget {
  name: string;
  compilation?: CallExpression;
}

// `model('Invoice', schema)` or `mongoose.model(...)`, also behind `models.Invoice ?? ...`.
function compiledModel(initializer: Expression | undefined, checker: CheckerAdapter): ModelTarget | undefined {
  const directCompilation = initializer && plain(initializer);
  let node = directCompilation;
  while (node && ts.isBinaryExpression(node)) node = plain(node.right);
  if (!node || !ts.isCallExpression(node)) return;
  const callee = plain(node.expression);
  const named = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  if (!ts.isIdentifier(named) || named.text !== 'model' || !declaredInPackage(callee, checker, packages)) return;
  const name = stringValue(node.arguments[0]);
  if (name) return { name, compilation: node === directCompilation ? node : undefined };
}

// `@InjectModel(Invoice.name) private invoices: Model<Invoice>` in NestJS names the model by class.
function injectedModel(declaration: Node): string | undefined {
  for (const decorator of decoratorsOf(declaration)) {
    const call = decoratorCall(decorator);
    if (call?.name !== 'InjectModel') continue;
    const argument = call.args[0] && plain(call.args[0]);
    if (
      argument &&
      ts.isPropertyAccessExpression(argument) &&
      argument.name.text === 'name' &&
      ts.isIdentifier(argument.expression)
    )
      return argument.expression.text;
    return stringValue(argument);
  }
}

function modelTarget(receiver: Expression, checker: CheckerAdapter): ModelTarget | undefined {
  const node = plain(receiver);
  if (ts.isCallExpression(node)) return compiledModel(node, checker);
  const name = ts.isPropertyAccessExpression(node) ? node.name : node;
  if (!ts.isIdentifier(name)) return;
  const declaration = resolvedDeclaration(name, checker);
  if (!declaration) return;
  if (ts.isVariableDeclaration(declaration)) return compiledModel(declaration.initializer, checker);
  if (ts.isParameter(declaration) || ts.isPropertyDeclaration(declaration)) {
    const injected = injectedModel(declaration);
    if (injected) return { name: injected };
  }
}

interface ScopedModelQuery {
  operation: string;
  site: Expression;
  model: ModelTarget;
  scope: ScopePolicy;
}

function scopedModelQuery(call: CallExpression, context: SecurityRuleContext): ScopedModelQuery | undefined {
  const scopes = context.policy?.mongooseScopes;
  const operation = methodName(call);
  const receiver = receiverOf(call);
  if (!scopes || !operation || !receiver || ts.isOptionalChain(call)) return;
  if (!(mongoOperations.has(operation) || primaryKeyCalls.has(operation) || ['create', 'exists'].includes(operation)))
    return;
  const access = call.expression;
  const site = ts.isPropertyAccessExpression(access) ? access.name : access;
  if (!declaredQueryMethod(call, context.checker)) return;
  const model = modelTarget(receiver, context.checker);
  if (!model || !Object.hasOwn(scopes, model.name)) return;
  return { operation, site, model, scope: scopes[model.name] };
}

function queryShape(call: CallExpression, operation: string, checker: CheckerAdapter) {
  const directChain = chainedCalls(call, true);
  const end = outermostExpression(directChain.at(-1)?.call ?? call);
  const stored = storedQuerySteps(end, checker, operation === 'aggregate');
  const chain = [...directChain, ...stored.steps];
  const hasFilter = !['create', 'insertMany', 'insertOne', 'aggregate', 'estimatedDocumentCount'].includes(operation);
  const replacedFilter = hasFilter
    ? chain.findLastIndex((step) => step.name === 'setQuery' && declaredQueryMethod(step.call, checker))
    : -1;
  const filterIndex = operation === 'distinct' ? 1 : 0;
  const filterArguments: (Expression | undefined)[] = [...call.arguments];
  if (replacedFilter >= 0) filterArguments[filterIndex] = chain[replacedFilter].call.arguments[0];
  return {
    directChain,
    end,
    stored,
    chain,
    hasFilter,
    filterIndex,
    filterArguments,
    laterSteps: chain.slice(replacedFilter + 1),
  };
}

type QueryShape = ReturnType<typeof queryShape>;

function preservesHookScope(step: QueryStep, checker: CheckerAdapter): boolean {
  if (!scopePreservingReads.has(step.name) || (step.name === 'exec' && step.call.arguments.length !== 0)) return false;
  if (declaredQueryMethod(step.call, checker)) return true;
  return (
    step.name === 'then' &&
    typeFromPackage(checker.getTypeAtLocation(receiverOf(step.call) ?? step.call), packages, ['Query'])
  );
}

function verifiedByHook(
  call: CallExpression,
  operation: string,
  hook: HookEvidence,
  query: QueryShape,
  context: SecurityRuleContext,
): boolean {
  if (operation !== 'find' && operation !== 'findOne') return false;
  // The third argument is query options, which can disable middleware.
  if (hook !== 'trusted' || call.arguments.length > 2 || call.arguments.some(ts.isSpreadElement)) return false;
  const terminal = query.directChain.at(-1)?.name;
  const immediateUse =
    ts.isAwaitExpression(query.end.parent) ||
    ts.isExpressionStatement(query.end.parent) ||
    terminal === 'exec' ||
    terminal === 'then';
  if (!immediateUse) return false;
  const execIndex = query.chain.findIndex(
    (step) =>
      step.name === 'exec' && step.call.arguments.length === 0 && declaredQueryMethod(step.call, context.checker),
  );
  const hookSteps = execIndex >= 0 ? query.chain.slice(0, execIndex + 1) : query.chain;
  return hookSteps.every((step) => preservesHookScope(step, context.checker)) && !hasGlobalPlugin(context);
}

function reportsEscapedQuery(end: Expression): boolean {
  const parent = end.parent;
  return (
    ts.isPropertyAssignment(parent) ||
    ts.isPropertyDeclaration(parent) ||
    ts.isArrayLiteralExpression(parent) ||
    ts.isSpreadElement(parent) ||
    (ts.isBinaryExpression(parent) && parent.right === end && !ts.isIdentifier(parent.left)) ||
    (ts.isReturnStatement(parent) && !asyncReturn(parent)) ||
    (ts.isCallExpression(parent) && parent.arguments.some((argument) => argument === end))
  );
}

function lastScopeChange(query: QueryShape, scope: ScopePolicy, checker: CheckerAdapter) {
  let activePath: string | undefined;
  return query.laterSteps
    .map((step, index) => {
      if (step.name === 'where') activePath = stringValue(step.call.arguments[0]) ?? activePath;
      return scopeChange(step, scope, checker, {
        queryFilter: query.filterArguments[query.filterIndex],
        activePath,
        priorStep: query.laterSteps[index - 1],
        priorStepIsFirst: index === 1,
      });
    })
    .findLast((state) => state !== undefined);
}

function reportScope(
  target: ScopedModelQuery,
  context: SecurityRuleContext,
  detail: string,
  contextualReason?: string,
) {
  const message = scopeMessage(target.model.name, detail);
  if (contextualReason === undefined) context.report(target.site, ruleId, message);
  else context.report(target.site, ruleId, message, contextualReason);
}

function hasOpaqueQueryMethod(step: QueryStep, checker: CheckerAdapter): boolean {
  if (!step.name) return true;
  const receiver = receiverOf(step.call);
  return (
    !!receiver &&
    !declaredQueryMethod(step.call, checker) &&
    typeFromPackage(checker.getTypeAtLocation(ts.skipOuterExpressions(receiver)), packages, ['Query'])
  );
}

function reportQueryChanges(target: ScopedModelQuery, query: QueryShape, context: SecurityRuleContext): boolean {
  if (
    query.stored.opaque ||
    reportsEscapedQuery(query.end) ||
    query.directChain.some((step) => hasOpaqueQueryMethod(step, context.checker))
  ) {
    reportScope(
      target,
      context,
      'Verify the filter when the stored query executes.',
      'The stored query passes through control flow or an unsupported use.',
    );
    return true;
  }
  const changed = lastScopeChange(query, target.scope, context.checker);
  if (!changed || changed === 'trusted') return false;
  reportScope(
    target,
    context,
    'A chained condition changes the scope of the query. Verify the final filter.',
    changed === 'opaque' ? 'Chained query conditions need a separate scope review.' : undefined,
  );
  return true;
}

function hasFluentForeignStages(chain: QueryStep[], checker: CheckerAdapter): boolean {
  return chain.some(
    (step) =>
      ['lookup', 'graphLookup', 'unionWith', 'append', 'facet'].includes(step.name) &&
      declaredQueryMethod(step.call, checker),
  );
}

function aggregateScopeUncertain(query: QueryShape, checker: CheckerAdapter): boolean {
  const accessor = query.directChain.find(
    (step) => step.name === 'pipeline' && declaredQueryMethod(step.call, checker),
  );
  if (accessor) return pipelineExposed(accessor.call, checker);
  if (query.directChain.some((step) => aggregateExecutors.has(step.name) && declaredQueryMethod(step.call, checker)))
    return false;
  return query.stored.opaque || reportsEscapedQuery(query.end);
}

function reportRemainingQueryEvidence(
  target: ScopedModelQuery,
  query: QueryShape,
  hook: HookEvidence,
  provenHook: boolean,
  context: SecurityRuleContext,
): void {
  if (target.operation === 'aggregate' && hasFluentForeignStages(query.chain, context.checker)) {
    reportScope(
      target,
      context,
      'Verify scope in fluent aggregation stages.',
      'Fluent foreign or composed stages need separate scope review.',
    );
    return;
  }
  if (target.operation === 'aggregate' && aggregateScopeUncertain(query, context.checker)) {
    reportScope(
      target,
      context,
      'Verify the pipeline before the aggregate executes.',
      'The aggregate or its mutable pipeline is passed to an unsupported use.',
    );
    return;
  }
  if (hook === 'replaced' || hook === 'opaque') {
    reportScope(
      target,
      context,
      'Verify the filter applied by query middleware.',
      hook === 'replaced'
        ? 'A visible query hook replaces the caller filter without proving the configured scope.'
        : 'A query hook passes the query or its filter to code whose effect on scope cannot be verified.',
    );
    return;
  }
  if (query.hasFilter && !provenHook && reportQueryChanges(target, query, context)) return;
  if (query.chain.some((step) => step.name === 'populate'))
    reportScope(
      target,
      context,
      'Populated documents come from other models. Verify their scope separately.',
      'Populated paths need a separate scope review.',
    );
}

function inspectModelQuery(call: CallExpression, target: ScopedModelQuery, context: SecurityRuleContext): void {
  const { operation, model, scope } = target;
  const query = queryShape(call, operation, context.checker);
  const hookOperation = operation === 'exists' ? 'findOne' : operation;
  const hook =
    model.compilation && query.hasFilter
      ? cachedScopeHook(model.compilation, hookOperation, scope, context)
      : undefined;
  const provenHook = verifiedByHook(call, operation, hook, query, context);
  const evidence = provenHook
    ? undefined
    : mongoEvidence(hookOperation, query.filterArguments, scope, context.checker, true);
  if (evidence) {
    // `Invoice.find().where({ organizationId })` adds its conditions after the call this check reads.
    const chainedFilter = query.laterSteps.some((step) => chainedConditions.has(step.name));
    const contextualReason =
      evidence.contextualReason ??
      (chainedFilter ? 'Chained query conditions need a separate scope review.' : undefined);
    reportScope(target, context, evidence.detail, contextualReason);
    return;
  }
  reportRemainingQueryEvidence(target, query, hook, provenHook, context);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const target = scopedModelQuery(call, context);
  if (!target) return;
  const { operation, scope } = target;
  if (!context.strictNullChecks) {
    reportScope(target, context, 'Enable strictNullChecks to verify the scope value.');
    return;
  }
  if (primaryKeyCalls.has(operation)) {
    reportScope(target, context, 'An _id lookup does not prove the scope. Filter by _id and ' + scope.field + '.');
    return;
  }
  inspectModelQuery(call, target, context);
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
