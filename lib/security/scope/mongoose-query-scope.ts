import { typeFromPackage } from '../../performance/analysis/package-types.js';
import { ts } from '../../performance/engine/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { effectiveProperty, outermostExpression, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { declaredInPackage, packageOf, stringValue } from '../../performance/schema/ts-helpers.js';
import {
  chainedCalls,
  methodName,
  mongoSyntax,
  receiverOf,
  resolvedDeclaration,
  scopedFilter,
} from './object-filter.js';
import { pipelineExposed, storedPipelineUse } from './mongoose-aggregation-scope.js';
import type {
  Block,
  CallExpression,
  Expression,
  Node,
  ObjectLiteralExpression,
  SourceFile,
  Statement,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, ScopePolicy } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const { plain, scalar, trustedValue } = scopeEvidence();
const mongoosePackages = ['mongoose'];

const pathOperators = new Set([
  'in',
  'nin',
  'ne',
  'gt',
  'gte',
  'lt',
  'lte',
  'exists',
  'regex',
  'all',
  'elemMatch',
  'mod',
  'size',
  'type',
]);

function declaredQueryMethod(call: CallExpression, checker: CheckerAdapter): boolean {
  const member = call.expression;
  if (!ts.isElementAccessExpression(member)) return declaredInPackage(member, checker, mongoosePackages);
  const name = methodName(call);
  return (
    !!name &&
    checker
      .getTypeAtLocation(member.expression)
      .getProperty(name)
      ?.declarations?.some((declaration) => mongoosePackages.includes(packageOf(declaration) ?? '')) === true
  );
}

type QueryStep = ReturnType<typeof chainedCalls>[number];

function asyncReturn(statement: Node): boolean {
  const owner = ts.findAncestor(statement, ts.isFunctionLike);
  return (
    !!owner &&
    ts.canHaveModifiers(owner) &&
    ts.getModifiers(owner)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword) === true
  );
}

function asyncIterationQuery(node: Node): Expression | undefined {
  if (ts.isForOfStatement(node) && node.awaitModifier) return node.expression;
}

const promiseHandlers = new Set(['then', 'catch', 'finally']);

function isMongooseQueryReceiver(call: CallExpression, checker: CheckerAdapter): boolean {
  const receiver = receiverOf(call);
  return (
    !!receiver &&
    typeFromPackage(checker.getTypeAtLocation(ts.skipOuterExpressions(receiver)), mongoosePackages, ['Query'])
  );
}

function isQueryPromiseMethod(call: CallExpression, checker: CheckerAdapter): boolean {
  const name = methodName(call);
  return (
    !!name &&
    promiseHandlers.has(name) &&
    (declaredQueryMethod(call, checker) || isMongooseQueryReceiver(call, checker))
  );
}

function afterQueryExec(name: string, owner: Expression, checker: CheckerAdapter): boolean {
  if (!promiseHandlers.has(name)) return false;
  let call: Expression | undefined = unwrapExpression(owner);
  while (call && ts.isCallExpression(call) && !ts.isOptionalChain(call)) {
    const method = methodName(call);
    if (method === 'exec') return declaredQueryMethod(call, checker);
    if (!method || !promiseHandlers.has(method)) return false;
    if (declaredQueryMethod(call, checker) || isMongooseQueryReceiver(call, checker)) return true;
    call = unwrapExpression(receiverOf(call));
  }
  return false;
}

function storedQueryUse(statement: Statement, declaration: VariableDeclaration, checker: CheckerAdapter) {
  const iteration = asyncIterationQuery(statement);
  const expression =
    iteration ??
    (ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1
      ? statement.declarationList.declarations[0].initializer
      : ts.isExpressionStatement(statement) || ts.isReturnStatement(statement)
        ? statement.expression
        : undefined);
  if (!expression) return;
  const value = plain(expression);
  const awaited = ts.isAwaitExpression(value);
  let receiver = awaited ? plain(value.expression) : value;
  const steps: QueryStep[] = [];
  while (ts.isCallExpression(receiver)) {
    const called = methodName(receiver);
    const owner = receiverOf(receiver);
    if (!called || !owner || ts.isOptionalChain(receiver)) return;
    if (!declaredQueryMethod(receiver, checker) && !afterQueryExec(called, owner, checker)) return;
    steps.unshift({ name: called, call: receiver });
    receiver = plain(owner);
  }
  if (ts.isIdentifier(receiver) && resolvedDeclaration(receiver, checker) === declaration)
    return { steps, awaited: awaited || !!iteration };
}

interface StoredQueryTrace {
  steps: QueryStep[];
  opaque: boolean;
  execution?: Statement;
}

const queryExecutors = new Set(['exec', 'then', 'catch', 'finally']);
const cursorConsumers = new Set(['next', 'eachAsync', 'forEach', 'resume', 'pipe', 'on', 'once', 'addListener']);

function executesQuery(steps: readonly QueryStep[], checker: CheckerAdapter): boolean {
  if (
    steps.some(
      (step) =>
        queryExecutors.has(step.name) &&
        (declaredQueryMethod(step.call, checker) || isQueryPromiseMethod(step.call, checker)),
    )
  )
    return true;
  const cursor = steps.findIndex((step) => step.name === 'cursor' && declaredQueryMethod(step.call, checker));
  return cursor >= 0 && steps.slice(cursor + 1).some((step) => cursorConsumers.has(step.name));
}

interface StoredQueryOptions {
  assigned: boolean;
  aggregate: boolean;
}

function inspectStoredQuery(
  declaration: VariableDeclaration,
  statement: Statement,
  block: Block | SourceFile,
  checker: CheckerAdapter,
  { assigned, aggregate }: StoredQueryOptions,
): StoredQueryTrace {
  const changes: QueryStep[] = [];
  const refersToQuery = (node: Node): true | undefined => {
    if (ts.isIdentifier(node) && resolvedDeclaration(node, checker) === declaration) return true;
    return ts.forEachChild(node, refersToQuery);
  };
  if (
    !assigned &&
    ts.isVariableDeclarationList(declaration.parent) &&
    declaration.parent.declarations.slice(declaration.parent.declarations.indexOf(declaration) + 1).some(refersToQuery)
  )
    return { steps: changes, opaque: true };
  for (const next of block.statements.slice(block.statements.indexOf(statement) + 1)) {
    if (!refersToQuery(next)) continue;
    const pipeline = aggregate ? storedPipelineUse(next, declaration, checker) : undefined;
    if (pipeline && declaredQueryMethod(pipeline, checker)) {
      if (pipelineExposed(pipeline, checker)) return { steps: changes, opaque: true };
      continue;
    }
    const use = storedQueryUse(next, declaration, checker);
    if (!use || use.steps.some((step) => step.name === 'clone')) return { steps: changes, opaque: true };
    changes.push(...use.steps);
    if (use.awaited || executesQuery(use.steps, checker)) return { steps: changes, opaque: false, execution: next };
    if (ts.isReturnStatement(next)) {
      return asyncReturn(next) ? { steps: changes, opaque: false, execution: next } : { steps: changes, opaque: true };
    }
    if (ts.isVariableStatement(next) || !use.steps.length) return { steps: changes, opaque: true };
  }
  return { steps: changes, opaque: false };
}

// Inspect direct query uses in this block. An escape leaves the effective filter uncertain.
function storedQuerySteps(end: Expression, checker: CheckerAdapter, aggregate = false): StoredQueryTrace {
  const use = end.parent;
  const assigned =
    ts.isBinaryExpression(use) &&
    use.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    use.right === end &&
    ts.isIdentifier(use.left);
  const declaration = assigned ? resolvedDeclaration(use.left, checker) : use;
  const empty = { steps: [], opaque: false };
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return empty;
  const declarationStatement = declaration.parent.parent;
  const statement = assigned ? use.parent : declarationStatement;
  const block = statement.parent;
  if (
    (!ts.isVariableStatement(statement) && !ts.isExpressionStatement(statement)) ||
    (!ts.isBlock(block) && !ts.isSourceFile(block)) ||
    declarationStatement.parent !== block
  )
    return { steps: [], opaque: true };
  return inspectStoredQuery(declaration, statement, block, checker, { assigned, aggregate });
}

type ScopeChange = 'trusted' | 'unscoped' | 'opaque' | undefined;

interface QueryScopePosition {
  queryFilter?: Expression;
  activePath?: string;
  priorStep?: QueryStep;
  priorStepIsFirst?: boolean;
}

function priorScopeOperand(position: QueryScopePosition, field: string): Expression | undefined {
  const { priorStep, priorStepIsFirst, queryFilter } = position;
  const whereArgs = priorStep?.name === 'where' ? priorStep.call.arguments : undefined;
  if (stringValue(whereArgs?.[0]) !== field) return;
  if (whereArgs?.[1]) return whereArgs[1];
  if (!priorStepIsFirst || whereArgs?.length !== 1 || !queryFilter) return;
  const caller = plain(queryFilter);
  const fieldAssignment = ts.isObjectLiteralExpression(caller) ? effectiveProperty(caller, field) : undefined;
  if (fieldAssignment && fieldAssignment !== 'unknown' && ts.isPropertyAssignment(fieldAssignment))
    return fieldAssignment.initializer;
}

function pathOperatorScopeChange(
  step: QueryStep,
  first: Expression,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  position: QueryScopePosition,
): ScopeChange {
  if (step.name !== 'in') return 'opaque';
  const operand = plain(first);
  const previousValue = priorScopeOperand(position, scope.field);
  if (
    previousValue &&
    scalar(checker.getTypeAtLocation(previousValue), false) &&
    ts.isArrayLiteralExpression(operand) &&
    operand.elements.length &&
    operand.elements.every((value) => ts.isStringLiteralLike(plain(value)) || ts.isNumericLiteral(plain(value)))
  )
    return 'unscoped';
  return 'opaque';
}

function objectChangesScope(
  value: ObjectLiteralExpression,
  queryFilter: Expression | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
): ScopeChange {
  const field = effectiveProperty(value, scope.field);
  if (field === 'unknown') return 'opaque';
  if (field) return scopedFilter(value, scope, checker, mongoSyntax(scope.field)) ? 'trusted' : 'unscoped';
  if (effectiveProperty(value, '$or')) {
    const priorFilter = queryFilter && plain(queryFilter);
    if (!priorFilter || !ts.isObjectLiteralExpression(priorFilter) || !effectiveProperty(priorFilter, scope.field))
      return 'opaque';
  }
}

function orChangesScope(filterExpression: Expression | undefined, field: string): ScopeChange {
  const filter = filterExpression && plain(filterExpression);
  if (
    filter &&
    ts.isObjectLiteralExpression(filter) &&
    effectiveProperty(filter, '$or') &&
    !effectiveProperty(filter, field)
  )
    return 'opaque';
}

function whereChangesScope(
  step: QueryStep,
  value: Expression,
  scope: ScopePolicy,
  checker: CheckerAdapter,
): ScopeChange {
  const path = stringValue(value);
  if (step.name !== 'where' || path === undefined) return 'opaque';
  if (path !== scope.field) return;
  const predicate = step.call.arguments[1];
  if (!predicate) return 'opaque';
  if (trustedValue(predicate, scope, checker) && scalar(checker.getTypeAtLocation(predicate), false)) return 'trusted';
  return 'unscoped';
}

function scopeChange(
  step: QueryStep,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  position: QueryScopePosition = {},
): ScopeChange {
  const first = step.call.arguments[0];
  if (!first) return;
  if (position.activePath === scope.field && pathOperators.has(step.name))
    return pathOperatorScopeChange(step, first, scope, checker, position);
  if (step.name === 'equals') {
    if (position.activePath !== scope.field) return;
    return scalar(checker.getTypeAtLocation(first), false) && trustedValue(first, scope, checker)
      ? 'trusted'
      : 'unscoped';
  }
  if (step.name === 'or') return orChangesScope(position.queryFilter, scope.field);
  if (!['where', 'merge', 'find', 'findOne'].includes(step.name)) return;
  const value = plain(first);
  return ts.isObjectLiteralExpression(value)
    ? objectChangesScope(value, position.queryFilter, scope, checker)
    : whereChangesScope(step, value, scope, checker);
}

function lastScopeChange(
  steps: readonly QueryStep[],
  filter: Expression | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
) {
  let activePath: string | undefined;
  return steps
    .map((step, index) => {
      if (step.name === 'where') activePath = stringValue(step.call.arguments[0]) ?? activePath;
      const state = scopeChange(step, scope, checker, {
        queryFilter: filter,
        activePath,
        priorStep: steps[index - 1],
        priorStepIsFirst: index === 1,
      });
      return state && { step, state };
    })
    .findLast((change) => change !== undefined);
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

function hasOpaqueQueryMethod(step: QueryStep, checker: CheckerAdapter): boolean {
  if (!step.name) return true;
  if (isQueryPromiseMethod(step.call, checker)) return false;
  const receiver = receiverOf(step.call);
  return (
    !!receiver &&
    !declaredQueryMethod(step.call, checker) &&
    typeFromPackage(checker.getTypeAtLocation(ts.skipOuterExpressions(receiver)), mongoosePackages, ['Query'])
  );
}

function cloneFilterChange(
  call: CallExpression,
  sourceFilter: Expression | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
) {
  const chain = chainedCalls(call, true);
  const end = outermostExpression(chain.at(-1)?.call ?? call);
  const stored = storedQuerySteps(end, checker);
  const steps = [...chain, ...stored.steps];
  const executes = cloneExecutes(end, stored, steps, checker);
  const escaped = !executes && (stored.opaque || reportsEscapedQuery(end));
  if (!executes && !escaped) return undefined;
  const index = steps.findLastIndex((step) => step.name === 'setQuery' && declaredQueryMethod(step.call, checker));
  const replacement = steps[index]?.call;
  const filter = replacement ? replacement.arguments[0] : sourceFilter;
  const change = lastScopeChange(steps.slice(index + 1), filter, scope, checker);
  const effectiveFilter = change?.state === 'trusted' ? undefined : filter;
  if (stored.opaque) {
    return {
      site: change?.step.call.expression ?? replacement?.expression ?? call.expression,
      opaque: true,
      effectiveFilter,
      end,
    };
  }
  const opaqueStep = steps.slice(index + 1).find((step) => hasOpaqueQueryMethod(step, checker));
  if (opaqueStep) return { site: opaqueStep.call.expression, opaque: true, effectiveFilter, end };
  if (change?.state === 'trusted') return { effectiveFilter: undefined, opaque: false, end };
  if (change) {
    const definitelyUnscoped =
      replacement &&
      !scopedFilter(filter, scope, checker, mongoSyntax(scope.field)) &&
      change.state === 'opaque' &&
      pathOperators.has(change.step.name) &&
      change.step.name !== 'in';
    return {
      site: definitelyUnscoped ? replacement.expression : change.step.call.expression,
      opaque: definitelyUnscoped ? escaped : change.state === 'opaque' || escaped,
      effectiveFilter,
      end,
    };
  }
  if (replacement && !scopedFilter(filter, scope, checker, mongoSyntax(scope.field))) {
    return { site: replacement.expression, opaque: escaped, effectiveFilter, end };
  }
  if (escaped && !replacement) return { site: call.expression, opaque: true, effectiveFilter, end };
  return { effectiveFilter, opaque: false, end };
}

function cloneExecutes(
  end: Expression,
  stored: StoredQueryTrace,
  steps: QueryStep[],
  checker: CheckerAdapter,
): boolean {
  const parent = end.parent;
  return (
    !!stored.execution ||
    ts.isAwaitExpression(parent) ||
    asyncIterationQuery(parent) === end ||
    (ts.isReturnStatement(parent) && asyncReturn(parent)) ||
    (ts.isArrowFunction(parent) &&
      parent.body === end &&
      ts.isCallExpression(parent.parent) &&
      isQueryPromiseMethod(parent.parent, checker)) ||
    executesQuery(steps, checker)
  );
}

function isReassignedIn(declaration: VariableDeclaration, scope: Node, checker: CheckerAdapter): boolean {
  if (!ts.isVariableDeclarationList(declaration.parent)) return true;
  if (hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return false;
  let reassigned = false;
  const visit = (node: Node): void => {
    if (reassigned) return;
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    ) {
      const left = unwrapExpression(node.left);
      if (left && ts.isIdentifier(left) && resolvedDeclaration(left, checker) === declaration) {
        reassigned = true;
        return;
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(scope);
  return reassigned;
}

function laterCloneFilterChanges(
  source: Expression,
  execution: Statement | undefined,
  sourceFilter: Expression | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
) {
  const declaration = source.parent;
  if (!ts.isVariableDeclaration(declaration)) return [];
  const block = execution?.parent ?? declaration.parent.parent?.parent;
  if (!block || (!ts.isBlock(block) && !ts.isSourceFile(block))) return [];
  if (isReassignedIn(declaration, block, checker)) return [];
  const declStatement = ts.findAncestor(
    declaration,
    (node): node is Statement => node.parent === block && ts.isStatement(node),
  );
  if (!declStatement) return [];
  const startIndex = block.statements.indexOf(declStatement);
  const statements = block.statements.slice(Math.max(0, startIndex));

  const changes: { site: Expression; opaque: boolean }[] = [];
  const visited = new Set<VariableDeclaration>([declaration]);
  const queue: { decl: VariableDeclaration; filter: Expression | undefined; afterPos: number }[] = [
    { decl: declaration, filter: sourceFilter, afterPos: declaration.end },
  ];

  for (const current of queue) {
    const visit = (node: Node): void => {
      if (node.end <= current.afterPos) return;
      if (ts.isFunctionLike(node)) {
        const owner = node.parent;
        if (
          !ts.isCallExpression(owner) ||
          !promiseHandlers.has(methodName(owner) ?? '') ||
          !isQueryPromiseMethod(owner, checker)
        )
          return;
      }
      if (ts.isCallExpression(node) && methodName(node) === 'clone' && declaredQueryMethod(node, checker)) {
        const receiver = unwrapExpression(receiverOf(node));
        if (receiver && ts.isIdentifier(receiver) && resolvedDeclaration(receiver, checker) === current.decl) {
          const result = cloneFilterChange(node, current.filter, scope, checker);
          if (result && 'site' in result && result.site) {
            changes.push({ site: result.site, opaque: result.opaque });
          }
          const nextDecl = result?.end.parent;
          if (
            nextDecl &&
            ts.isVariableDeclaration(nextDecl) &&
            !visited.has(nextDecl) &&
            !isReassignedIn(nextDecl, block, checker)
          ) {
            visited.add(nextDecl);
            queue.push({ decl: nextDecl, filter: result.effectiveFilter, afterPos: nextDecl.end });
          }
        }
      }
      ts.forEachChild(node, visit);
    };
    statements.forEach(visit);
  }
  return changes;
}

export {
  declaredQueryMethod,
  hasOpaqueQueryMethod,
  lastScopeChange,
  laterCloneFilterChanges,
  mongoosePackages,
  reportsEscapedQuery,
  scopeChange,
  storedQuerySteps,
};
export type { QueryStep };
