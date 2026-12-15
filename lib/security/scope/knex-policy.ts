// `knex-scope-unverified`: an awaited Knex query on a table that `knexScopes` protects must pin the
// configured column to the trusted authorization helper with `.where({ column: value })`,
// `.where(column, value)` or `.where(column, '=', value)`. Needs resolved knex types.
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { stringValue } from '../../performance/schema/ts-helpers.js';
import { plainSyntax, scopeMessage, scopedDocument, scopedFilter } from './object-filter.js';
import { composedBuilders, executedTop, knexJoins, readQuery, readTableReferences } from './knex-query.js';
import { sqlIdentifier } from './knex-raw-relations.js';
import { storedBuilderSteps } from './knex-stored-query.js';
import { hasRawScopeDisjunction, rawJoinedTables } from './knex-raw-sql.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, ScopePolicy, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';
import type { KnexQuery, Step, TableTarget } from './knex-query.js';

const { plain, scalar, trustedValue } = scopeEvidence();
const ruleId = 'knex-scope-unverified';
const scopingSteps = new Set(['where', 'andWhere']);
const storedReason = 'Builder stored before execution; verify its scope.';
// Steps that replace or widen the WHERE, or hand the builder to other code.
const widening = /^(?:or[A-Z]|union|clear|modify$|with(?!Schema$))/;

function scopedPredicate(
  step: Step,
  target: TableTarget,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  requireQualifier: boolean,
): boolean {
  if (requireQualifier && target.unknownAlias) return false;
  const table = unqualifiedTable(target.table);
  const qualifiers = target.alias ? [target.alias] : [target.table, table];
  const syntax = requireQualifier
    ? { fieldKeys: new Set(qualifiers.map((qualifier) => qualifier + '.' + scope.field)) }
    : plainSyntax(scope.field, [target.table, table, ...(target.alias ? [target.alias] : [])]);
  const [first, second, third] = step.call.arguments;
  if (step.call.arguments.length === 1) return scopedFilter(first, scope, checker, syntax);
  const column = stringValue(first);
  const value = step.call.arguments.length === 2 ? second : stringValue(second) === '=' ? third : undefined;
  if (!column || !syntax.fieldKeys.has(column) || !value || step.call.arguments.length > 3) return false;
  return scalar(checker.getTypeAtLocation(value), false) && trustedValue(value, scope, checker);
}

function missingEvidence(
  query: KnexQuery,
  target: TableTarget,
  scope: ScopePolicy,
  context: SecurityRuleContext,
  insideComposition: boolean,
) {
  const checker = context.checker;
  if (!context.strictNullChecks) return { detail: 'Enable strictNullChecks to verify the scope value.' };
  const names = query.steps.map((step) => step.name);
  const insert = query.steps.find((step) => step.name === 'insert');
  if (insert) {
    const data = plain(insert.call.arguments[0]);
    const rows = data && ts.isArrayLiteralExpression(data) ? data.elements : [data];
    if (!rows.length || !rows.every((row) => scopedDocument(row, scope, checker, true)))
      return { detail: 'Each inserted row needs ' + scope.field + ' set by the configured authorization function.' };
    if (names.includes('onConflict') && names.includes('merge'))
      return {
        detail: 'Check that the conflict target identifies a row in the authorized scope and the merge preserves it.',
      };
    return;
  }
  const update = query.steps.find((step) => step.name === 'update');
  if (
    update &&
    // `update(data, returning, options)`: only the first argument assigns values.
    !(update.call.arguments.length >= 1 && scopedDocument(update.call.arguments[0], scope, checker, false))
  )
    return { detail: 'Verify the update preserves the authorized scope with an explicit object.' };
  if (names.includes('truncate')) return { detail: "Truncating removes every tenant's rows." };
  const verified = query.steps.some(
    (step) =>
      scopingSteps.has(step.name) && scopedPredicate(step, target, scope, checker, target.requireQualifier === true),
  );
  const widened = query.steps.some(widensScope);
  const joined = !insideComposition && names.some((name) => knexJoins.test(name));
  if (verified && !widened && !joined) return;
  return {
    detail:
      "Constrain the query with where('" +
      scope.field +
      "', <authorized scope>) from the configured authorization function.",
    contextualReason:
      verified && (widened || joined)
        ? 'Review OR conditions, joins and composed builders for the configured scope.'
        : undefined,
  };
}

function unqualifiedTable(table: string): string {
  return table.slice(table.lastIndexOf('.') + 1);
}

// Undefined means no explicit schema. Null means a withSchema argument could not be resolved.
type SelectedSchema = string | null | undefined;

function selectedSchema(step: Step | undefined, checker: CheckerAdapter): SelectedSchema {
  if (!step) return;
  const argument = step.call.arguments[0] && ts.skipOuterExpressions(step.call.arguments[0]);
  const value = argument && ts.isIdentifier(argument) ? constInitializer(argument, checker) : argument;
  const schema = stringValue(value);
  return schema && sqlIdentifier.test(schema) ? schema : null;
}

function policyNames(scopes: Readonly<Record<string, ScopePolicy>>, table: string, schema: SelectedSchema): string[] {
  const exact = schema && !table.includes('.') ? schema + '.' + table : table;
  const explicit = table.includes('.') || typeof schema === 'string';
  if (explicit || (schema === undefined && Object.hasOwn(scopes, table))) {
    const selected = Object.hasOwn(scopes, exact) ? exact : unqualifiedTable(table);
    return Object.hasOwn(scopes, selected) ? [selected] : [];
  }
  return Object.keys(scopes).filter((name) => name === table || name.endsWith('.' + table));
}

function widensScope(step: Step): boolean {
  if (widening.test(step.name)) return true;
  if (step.name !== 'whereRaw' && step.name !== 'andWhereRaw') return false;
  const sql = stringValue(step.call.arguments[0]);
  if (sql === undefined) return true;
  return hasRawScopeDisjunction(sql);
}

function directlyJoinedTables(step: Step, checker: CheckerAdapter): TableTarget[] {
  if (step.name !== 'joinRaw') return readTableReferences(step.call.arguments[0], checker);
  const sql = stringValue(step.call.arguments[0]);
  if (!sql) return [];
  return rawJoinedTables(sql).map((table) => ({ table, alias: undefined }));
}

function opaqueJoin(step: Step, scope: ScopePolicy): boolean {
  const [, left, operatorOrRight, explicitRight] = step.call.arguments;
  if (!left) return step.name !== 'crossJoin';
  if (step.call.arguments.length !== 3 && step.call.arguments.length !== 4) return true;
  const right = explicitRight ?? operatorOrRight;
  // An equality on the scope column could carry the scope through the other side.
  const simpleOtherColumn = (argument: Expression) => {
    const column = stringValue(argument);
    return !!column && unqualifiedTable(column) !== scope.field;
  };
  return (
    (explicitRight !== undefined && stringValue(operatorOrRight) !== '=') ||
    !simpleOtherColumn(left) ||
    !simpleOtherColumn(right)
  );
}

function uncertainTable(target: TableTarget, name: string, schema: SelectedSchema): boolean {
  return (
    schema === null ||
    target.maybeOverridden === true ||
    (typeof schema !== 'string' && !target.table.includes('.') && name.includes('.'))
  );
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const scopes = context.policy?.knexScopes;
  if (!scopes || ts.isOptionalChain(call)) return;
  if (!executedTop(call, context.checker)) return checkStoredBuilder(call, scopes, context);
  const query = readQuery(call, context.checker);
  if (query) checkQuery(query, scopes, context);
}

// The statements between storing a builder and running it can add, or conditionally skip, its scope.
function checkStoredBuilder(
  call: CallExpression,
  scopes: Readonly<Record<string, ScopePolicy>>,
  context: SecurityRuleContext,
) {
  for (const laterSteps of storedBuilderSteps(call, context.checker, scopingSteps)) {
    const query = readQuery(call, context.checker, laterSteps);
    if (query) checkQuery(query, scopes, context, { storedBeforeExecution: true });
  }
}

interface QueryCheckState {
  insideComposition?: boolean;
  visited?: Set<Node>;
  storedBeforeExecution?: boolean;
}

function checkQuery(
  query: KnexQuery,
  scopes: Readonly<Record<string, ScopePolicy>>,
  context: SecurityRuleContext,
  { insideComposition = false, visited = new Set<Node>(), storedBeforeExecution = false }: QueryCheckState = {},
): void {
  const { checker } = context;
  if (visited.has(query.site)) return;
  visited.add(query.site);
  const checkBuilder = (builder: CallExpression): void => {
    const nested = readQuery(builder, checker);
    if (nested) checkQuery(nested, scopes, context, { insideComposition: true, visited });
  };
  const nestedReason = insideComposition
    ? 'Verify the scope applied to this branch of the composed query.'
    : storedBeforeExecution
      ? storedReason
      : undefined;
  const schema = selectedSchema(
    query.steps.findLast((step) => step.name === 'withSchema'),
    checker,
  );
  for (const target of query.tables) {
    for (const name of policyNames(scopes, target.table, schema)) {
      const evidence = missingEvidence(query, target, scopes[name], context, insideComposition);
      if (!evidence) continue;
      const reason = uncertainTable(target, name, schema)
        ? 'Verify the effective table alias and schema selected by the query.'
        : undefined;
      context.report(
        query.site,
        ruleId,
        scopeMessage(name, evidence.detail),
        evidence.contextualReason ?? reason ?? nestedReason,
      );
    }
  }
  reportJoins(query, scopes, context, checkBuilder, nestedReason);
}

function checkComposedStep(join: Step, checker: CheckerAdapter, checkBuilder: (builder: CallExpression) => void): void {
  if (join.name === 'union' || join.name === 'unionAll') {
    for (const branch of join.call.arguments) composedBuilders(branch, checker).forEach(checkBuilder);
    return;
  }
  if (join.name !== 'joinRaw' && knexJoins.test(join.name))
    composedBuilders(join.call.arguments[0], checker).forEach(checkBuilder);
}

function reportJoins(
  query: KnexQuery,
  scopes: Readonly<Record<string, ScopePolicy>>,
  context: SecurityRuleContext,
  checkBuilder: (builder: CallExpression) => void,
  nestedReason: string | undefined,
) {
  const widened = query.steps.some((step) => widensScope(step) || step.name === 'joinRaw');
  let joinSchema: SelectedSchema;
  for (const join of query.steps) {
    if (join.name === 'withSchema') joinSchema = selectedSchema(join, context.checker);
    checkComposedStep(join, context.checker, checkBuilder);
    if (!knexJoins.test(join.name)) continue;
    const schema = join.name === 'joinRaw' ? undefined : joinSchema;
    for (const target of directlyJoinedTables(join, context.checker)) {
      reportJoinedTarget(query, target, { join, schema, widened, scopes, nestedReason }, context);
    }
  }
}

function reportJoinedTarget(
  query: KnexQuery,
  target: TableTarget,
  {
    join,
    schema,
    widened,
    scopes,
    nestedReason,
  }: {
    join: Step;
    schema: SelectedSchema;
    widened: boolean;
    scopes: Readonly<Record<string, ScopePolicy>>;
    nestedReason: string | undefined;
  },
  context: SecurityRuleContext,
) {
  for (const name of policyNames(scopes, target.table, schema)) {
    const scope = scopes[name];
    const verified =
      context.strictNullChecks &&
      query.steps.some(
        (step) => scopingSteps.has(step.name) && scopedPredicate(step, target, scope, context.checker, true),
      );
    if (verified && !widened) continue;
    const contextual =
      (verified && widened) ||
      join.name === 'joinRaw' ||
      opaqueJoin(join, scope) ||
      uncertainTable(target, name, schema);
    context.report(
      query.site,
      ruleId,
      scopeMessage(name, 'Constrain the joined table ' + (target.alias ?? target.table) + ' to the configured scope.'),
      contextual ? 'Review raw, composed, or scope-dependent join conditions and schemas separately.' : nestedReason,
    );
  }
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
