// `knex-scope-unverified`: an awaited Knex query on a table that `knexScopes` protects must pin the
// configured column to the trusted authorization helper with `.where({ column: value })`,
// `.where(column, value)` or `.where(column, '=', value)`. Needs resolved knex types.
import { ts } from '../../performance/engine/compiler.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { typeFromPackage } from '../../performance/analysis/package-types.js';
import { declaredInPackage, propertyName, stringValue } from '../../performance/schema/ts-helpers.js';
import { plainSyntax, scopeMessage, scopedDocument, scopedFilter } from './object-filter.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, ScopePolicy, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';

const { plain, scalar, trustedValue } = scopeEvidence();
const ruleId = 'knex-scope-unverified';
const packages = ['knex'];
// `'invoice'` or `'invoice as i'`: the table and its optional alias.
const tableReference = /^([a-z_]\w*(?:\.[a-z_]\w*)?)(?:\s+as\s+([a-z_]\w*))?$/i;
const rawJoinReference =
  /^\s*(?:(?:inner|cross|(?:left|right|full)(?:\s+outer)?)\s+)?join\s+([a-z_]\w*(?:\.[a-z_]\w*)?)(?:\s+(?:as\s+)?(?!on\b|using\b)([a-z_]\w*))?(?=\s+(?:on|using)\b|\s*$)/i;
const identifier = /^[a-z_]\w*$/i;
const tableSteps = new Set(['from', 'table', 'into', 'fromRaw']);
const scopingSteps = new Set(['where', 'andWhere']);
// Steps that replace or widen the WHERE, or hand the builder to other code.
const widening = /^(?:or[A-Z]|union|clear|modify$|with(?!Schema$))/;
const joins = /Join$|^join(?:Raw)?$/;

interface Step {
  name: string;
  call: CallExpression;
}

interface TableTarget {
  table: string;
  alias: string | undefined;
  requireQualifier?: boolean;
}

interface KnexQuery {
  tables: TableTarget[];
  steps: Step[];
  site: Node;
}

function isKnexInstance(node: Expression, checker: CheckerAdapter): boolean {
  return typeFromPackage(checker.getTypeAtLocation(node), packages, ['Knex', 'Transaction']);
}

// Knex accepts literal table references and object maps of aliases to tables.
function readTableReferences(argument: Expression | undefined): TableTarget[] {
  if (!argument) return [];
  const value = ts.skipOuterExpressions(argument);
  const reference = stringValue(value);
  if (reference !== undefined) {
    const match = tableReference.exec(reference);
    return match ? [{ table: match[1], alias: match[2] }] : [];
  }
  if (!ts.isObjectLiteralExpression(value)) return [];
  const targets = new Map<string, TableTarget>();
  for (const property of value.properties) {
    if (!ts.isPropertyAssignment(property)) continue;
    const alias = propertyName(property);
    const table = stringValue(ts.skipOuterExpressions(property.initializer));
    const match = table && tableReference.exec(table);
    if (!alias || !identifier.test(alias) || !match || match[2] || effectiveProperty(value, alias) !== property)
      continue;
    targets.set(alias, { table: match[1], alias, requireQualifier: value.properties.length > 1 });
  }
  return [...targets.values()];
}

// Walks from the outermost call down to `db('invoice')` or `db.from('invoice')`.
function readQuery(top: CallExpression, checker: CheckerAdapter): KnexQuery | undefined {
  const steps: Step[] = [];
  let reference: Expression | undefined;
  let current: Expression = top;
  while (ts.isCallExpression(current)) {
    const callee = plain(current.expression);
    // `db('invoice')` or `this.knex('invoice')`.
    if (isKnexInstance(callee, checker)) {
      reference = current.arguments[0];
      break;
    }
    if (!ts.isPropertyAccessExpression(callee) || !declaredInPackage(callee.name, checker, packages)) return;
    const name = callee.name.text;
    steps.unshift({ name, call: current });
    current = plain(callee.expression);
  }
  // The last table setter replaces earlier selections, including a callable Knex root.
  const tableSelection = steps.findLast((step) => tableSteps.has(step.name));
  if (tableSelection) reference = tableSelection.name === 'fromRaw' ? undefined : tableSelection.call.arguments[0];
  const tables = readTableReferences(reference);
  const site = ts.isPropertyAccessExpression(top.expression) ? top.expression.name : top.expression;
  return { tables, steps, site };
}

// The chain ends here and its result is awaited, returned or chained with `then`.
function executedTop(call: CallExpression): boolean {
  let node: Node = call;
  while (ts.isParenthesizedExpression(node.parent)) node = node.parent;
  const parent = node.parent;
  if (ts.isPropertyAccessExpression(parent) && parent.expression === node) return parent.name.text === 'then';
  return (
    ts.isAwaitExpression(parent) || ts.isReturnStatement(parent) || (ts.isArrowFunction(parent) && parent.body === node)
  );
}

function scopedPredicate(
  step: Step,
  target: TableTarget,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  requireQualifier: boolean,
): boolean {
  const table = unqualifiedTable(target.table);
  const syntax = requireQualifier
    ? { fieldKeys: new Set([(target.alias ?? table) + '.' + scope.field]) }
    : plainSyntax(scope.field, [target.table, table, ...(target.alias ? [target.alias] : [])]);
  const [first, second, third] = step.call.arguments;
  if (step.call.arguments.length === 1) return scopedFilter(first, scope, checker, syntax);
  const column = stringValue(first);
  const value = step.call.arguments.length === 2 ? second : stringValue(second) === '=' ? third : undefined;
  if (!column || !syntax.fieldKeys.has(column) || !value || step.call.arguments.length > 3) return false;
  return scalar(checker.getTypeAtLocation(value), false) && trustedValue(value, scope, checker);
}

function missingEvidence(query: KnexQuery, target: TableTarget, scope: ScopePolicy, context: SecurityRuleContext) {
  const checker = context.checker;
  if (!context.strictNullChecks) return { detail: 'Enable strictNullChecks to verify the scope value.' };
  const names = query.steps.map((step) => step.name);
  const insert = query.steps.find((step) => step.name === 'insert');
  if (insert) {
    const data = plain(insert.call.arguments[0]);
    const rows = data && ts.isArrayLiteralExpression(data) ? data.elements : [data];
    if (!rows.length || !rows.every((row) => scopedDocument(row, scope, checker, true)))
      return { detail: 'Each inserted row needs ' + scope.field + ' set by the configured authorization function.' };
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
  const widened = names.some((name) => widening.test(name));
  const joined = names.some((name) => joins.test(name));
  if (verified && !widened && !joined) return;
  return {
    detail:
      "Constrain the query with where('" +
      scope.field +
      "', <authorized scope>) from the configured authorization function.",
    contextualReason:
      verified || widened || joined
        ? 'Review OR conditions, joins and composed builders for the configured scope.'
        : undefined,
  };
}

function unqualifiedTable(table: string): string {
  return table.slice(table.lastIndexOf('.') + 1);
}

function selectedSchema(step: Step | undefined): string | undefined {
  const schema = stringValue(step?.call.arguments[0]);
  if (schema && identifier.test(schema)) return schema;
}

function tablePolicy(scopes: Readonly<Record<string, ScopePolicy>>, table: string, schema: string | undefined) {
  const exact = schema && !table.includes('.') ? schema + '.' + table : table;
  const name = Object.hasOwn(scopes, exact) ? exact : unqualifiedTable(table);
  if (Object.hasOwn(scopes, name)) return { name, scope: scopes[name] };
}

function directlyJoinedTables(step: Step): TableTarget[] {
  if (step.name !== 'joinRaw') return readTableReferences(step.call.arguments[0]);
  const sql = stringValue(step.call.arguments[0]);
  // One literal JOIN target is contextual evidence. The raw clause can contain additional SQL.
  const match = sql && rawJoinReference.exec(sql);
  return match ? [{ table: match[1], alias: match[2] }] : [];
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

function check(call: CallExpression, context: SecurityRuleContext) {
  const scopes = context.policy?.knexScopes;
  if (!scopes || ts.isOptionalChain(call) || !executedTop(call)) return;
  const query = readQuery(call, context.checker);
  if (!query) return;
  const schema = selectedSchema(query.steps.findLast((step) => step.name === 'withSchema'));
  for (const target of query.tables) {
    const policy = tablePolicy(scopes, target.table, schema);
    if (!policy) continue;
    const evidence = missingEvidence(query, target, policy.scope, context);
    if (evidence)
      context.report(query.site, ruleId, scopeMessage(policy.name, evidence.detail), evidence.contextualReason);
  }
  const widened = query.steps.some((step) => widening.test(step.name) || step.name === 'joinRaw');
  let joinSchema: string | undefined;
  for (const join of query.steps) {
    if (join.name === 'withSchema') joinSchema = selectedSchema(join);
    if (!joins.test(join.name)) continue;
    for (const target of directlyJoinedTables(join)) {
      const policy = tablePolicy(scopes, target.table, join.name === 'joinRaw' ? undefined : joinSchema);
      if (!policy) continue;
      const { name, scope } = policy;
      if (
        context.strictNullChecks &&
        !widened &&
        query.steps.some(
          (step) => scopingSteps.has(step.name) && scopedPredicate(step, target, scope, context.checker, true),
        )
      )
        continue;
      const contextual = widened || opaqueJoin(join, scope);
      context.report(
        query.site,
        ruleId,
        scopeMessage(
          name,
          'Constrain the joined table ' + (target.alias ?? target.table) + ' to the configured scope.',
        ),
        contextual ? 'Review raw, composed and scope-dependent join conditions separately.' : undefined,
      );
    }
  }
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
