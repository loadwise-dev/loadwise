import { ts } from '../../performance/engine/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { effectiveProperty, outermostExpression } from '../../shared/analysis/ast-semantics.js';
import { declaredInPackage, packageOf, stringValue } from '../../performance/schema/ts-helpers.js';
import {
  chainedCalls,
  methodName,
  mongoSyntax,
  receiverOf,
  resolvedDeclaration,
  scopedFilter,
} from './object-filter.js';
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

function storedQueryUse(statement: Statement, declaration: VariableDeclaration, checker: CheckerAdapter) {
  const expression =
    ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1
      ? statement.declarationList.declarations[0].initializer
      : ts.isExpressionStatement(statement) || ts.isReturnStatement(statement)
        ? statement.expression
        : undefined;
  if (!expression) return;
  const value = plain(expression);
  const awaited = ts.isAwaitExpression(value);
  let receiver = awaited ? plain(value.expression) : value;
  const steps: QueryStep[] = [];
  while (ts.isCallExpression(receiver)) {
    const called = methodName(receiver);
    const owner = receiverOf(receiver);
    if (!called || !owner || ts.isOptionalChain(receiver) || !declaredQueryMethod(receiver, checker)) return;
    steps.unshift({ name: called, call: receiver });
    receiver = plain(owner);
  }
  if (ts.isIdentifier(receiver) && resolvedDeclaration(receiver, checker) === declaration) return { steps, awaited };
}

interface StoredQueryTrace {
  steps: QueryStep[];
  opaque: boolean;
  execution?: Statement;
}

function executesQuery(steps: readonly QueryStep[], checker: CheckerAdapter): boolean {
  return steps.some(
    (step) => (step.name === 'exec' || step.name === 'then') && declaredQueryMethod(step.call, checker),
  );
}

function inspectStoredQuery(
  declaration: VariableDeclaration,
  statement: Statement,
  block: Block | SourceFile,
  assigned: boolean,
  checker: CheckerAdapter,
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
    const use = storedQueryUse(next, declaration, checker);
    if (!use) return { steps: changes, opaque: true };
    changes.push(...use.steps);
    if (use.awaited || executesQuery(use.steps, checker)) return { steps: changes, opaque: false, execution: next };
    if (ts.isReturnStatement(next)) return { steps: changes, opaque: !asyncReturn(next) };
    if (ts.isVariableStatement(next) || !use.steps.length) return { steps: changes, opaque: true };
  }
  return { steps: changes, opaque: false };
}

// Inspect direct query uses in this block. An escape leaves the effective filter uncertain.
function storedQuerySteps(end: Expression, checker: CheckerAdapter): StoredQueryTrace {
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
  return inspectStoredQuery(declaration, statement, block, assigned, checker);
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

function replacedCloneFilter(call: CallExpression, scope: ScopePolicy, checker: CheckerAdapter) {
  const chain = chainedCalls(call, true);
  const end = outermostExpression(chain.at(-1)?.call ?? call);
  const stored = storedQuerySteps(end, checker);
  const steps = [...chain, ...stored.steps];
  if (!stored.execution && !ts.isAwaitExpression(end.parent) && !executesQuery(steps, checker)) return;
  const index = steps.findLastIndex((step) => step.name === 'setQuery' && declaredQueryMethod(step.call, checker));
  if (index < 0) return;
  const replacement = steps[index].call;
  const filter = replacement.arguments[0];
  const change = steps
    .slice(index + 1)
    .map((step) => scopeChange(step, scope, checker, { queryFilter: filter }))
    .findLast((state) => state !== undefined);
  if (change === 'trusted') return;
  if (change === 'unscoped' || !scopedFilter(filter, scope, checker, mongoSyntax(scope.field))) {
    return { site: replacement.expression, opaque: change === 'opaque' };
  }
}

function laterCloneFilterChanges(
  source: Expression,
  execution: Statement | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
) {
  const declaration = source.parent;
  const block = execution?.parent;
  if (!execution || !block || (!ts.isBlock(block) && !ts.isSourceFile(block))) return [];
  if (
    !ts.isVariableDeclaration(declaration) ||
    !ts.isVariableDeclarationList(declaration.parent) ||
    !(declaration.parent.flags & ts.NodeFlags.Const)
  )
    return [];
  const changes: NonNullable<ReturnType<typeof replacedCloneFilter>>[] = [];
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node) && methodName(node) === 'clone' && declaredQueryMethod(node, checker)) {
      const receiver = receiverOf(node);
      if (receiver && ts.isIdentifier(receiver) && resolvedDeclaration(receiver, checker) === declaration) {
        const change = replacedCloneFilter(node, scope, checker);
        if (change) changes.push(change);
      }
    }
    ts.forEachChild(node, visit);
  };
  block.statements.slice(block.statements.indexOf(execution) + 1).forEach(visit);
  return changes;
}

export { asyncReturn, declaredQueryMethod, laterCloneFilterChanges, mongoosePackages, scopeChange, storedQuerySteps };
export type { QueryStep };
