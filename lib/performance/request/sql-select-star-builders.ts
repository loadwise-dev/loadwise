// Query-builder forms of sql-select-star-in-query: Knex `.select('*')`, `.select()`, `.columns('*')` and
// a read that never picks columns, and Kysely `.selectAll()` on a `selectFrom` chain. The chain must
// start at a recognised client; anything else stays quiet.
import { ts } from '../engine/compiler.js';
import { importedClient } from '../models/client-imports.js';
import { knexDatabaseTypes } from '../orm/knex-loop-operations.js';
import { symbolDeclarations } from '../schema/ts-helpers.js';
import { outermostExpression } from '../../shared/analysis/ast-semantics.js';
import { bindingUses } from './http-options-writes.js';
import type { CallExpression, Expression, Identifier, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

interface ChainStep {
  call: CallExpression;
  name: string;
}

interface BuilderChain {
  top: CallExpression;
  // Innermost first; a chain that starts by calling the client (`knex('users')`) has `tableCall` set.
  steps: ChainStep[];
  tableCall: boolean;
  fromBuilderType: boolean;
}

const RULE_ID = 'sql-select-star-in-query';
// A bare or table-qualified wildcard, matching the raw SQL check's `u.*`.
const STAR_PROJECTION = /^(?:[\w$]+\.)?\*$/;
const KNEX_PACKAGES = ['knex'];
const KYSELY_PACKAGES = ['kysely'];
const KYSELY_CLIENT_TYPES = ['Kysely', 'Transaction'];
const KNEX_COLUMN_STEPS = new Set(['select', 'columns', 'column']);
// A Knex chain that only filters, joins, orders and pages keeps every column of its table.
const KNEX_ROW_READ_STEPS = new Set([
  'where',
  'andWhere',
  'orWhere',
  'whereRaw',
  'andWhereRaw',
  'orWhereRaw',
  'whereNot',
  'andWhereNot',
  'orWhereNot',
  'whereIn',
  'andWhereIn',
  'orWhereIn',
  'whereNotIn',
  'andWhereNotIn',
  'orWhereNotIn',
  'whereNull',
  'andWhereNull',
  'orWhereNull',
  'whereNotNull',
  'andWhereNotNull',
  'orWhereNotNull',
  'whereBetween',
  'andWhereBetween',
  'orWhereBetween',
  'whereNotBetween',
  'andWhereNotBetween',
  'orWhereNotBetween',
  'whereLike',
  'andWhereLike',
  'orWhereLike',
  'whereILike',
  'andWhereILike',
  'orWhereILike',
  'whereExists',
  'orWhereExists',
  'whereNotExists',
  'orWhereNotExists',
  'join',
  'innerJoin',
  'leftJoin',
  'leftOuterJoin',
  'rightJoin',
  'rightOuterJoin',
  'fullOuterJoin',
  'crossJoin',
  'joinRaw',
  'groupBy',
  'groupByRaw',
  'having',
  'havingRaw',
  'distinct',
  'distinctOn',
  'orderBy',
  'orderByRaw',
  'limit',
  'offset',
  'first',
  'forUpdate',
  'forShare',
  'skipLocked',
  'noWait',
]);
const KNEX_TABLE_ENTRY_STEPS = new Set(['from', 'table']);
const PROMISE_STEPS = new Set(['then', 'catch', 'finally']);
// Writes, aggregates, single-column reads and subqueries are not row reads, and a chain that is
// only printed or compiled never runs.
const KNEX_NON_ROW_STEPS = new Set([
  'insert',
  'update',
  'upsert',
  'del',
  'delete',
  'increment',
  'decrement',
  'truncate',
  'count',
  'countDistinct',
  'min',
  'max',
  'sum',
  'sumDistinct',
  'avg',
  'avgDistinct',
  'pluck',
  'as',
  'union',
  'unionAll',
  'modify',
  'clearSelect',
  'clear',
  'toSQL',
  'toString',
  'toQuery',
]);
const KYSELY_NON_ROW_STEPS = new Set(['as', 'compile', 'union', 'unionAll', 'clearSelect']);
const SINGLE_ROW_STEPS = new Set(['first', 'executeTakeFirst', 'executeTakeFirstOrThrow']);
const SINGLE_ROW_REASON =
  'A single-row lookup transfers little data; an explicit column list still keeps newly added sensitive columns out of the result.';
const SELECT_STAR_COST =
  'which transfers columns the code may not need, defeats covering-index scans, and exposes any column added later. List the columns you need.';

function isKnexClient(expression: Expression, context: PerformanceRuleContext): boolean {
  return (
    context.isPackageType(expression, KNEX_PACKAGES, knexDatabaseTypes) ||
    importedClient(expression, context.checker)?.packageName === 'knex'
  );
}

function isKyselyClient(expression: Expression, context: PerformanceRuleContext): boolean {
  return (
    context.isPackageType(expression, KYSELY_PACKAGES, KYSELY_CLIENT_TYPES) ||
    importedClient(expression, context.checker)?.packageName === 'kysely'
  );
}

// The outermost call of the method chain `call` belongs to.
function chainTop(call: CallExpression): CallExpression {
  let top = call;
  for (;;) {
    // `(db('t').select()).select('id')` continues the same chain past the parentheses.
    const outer = outermostExpression(top);
    const access = outer.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== outer) return top;
    const next = access.parent;
    if (!ts.isCallExpression(next) || next.expression !== access) return top;
    top = next;
  }
}

function isKnexBuilderType(expression: Expression, context: PerformanceRuleContext): boolean {
  return context.isPackageType(expression, KNEX_PACKAGES, ['QueryBuilder']);
}

function isKyselyBuilderType(expression: Expression, context: PerformanceRuleContext): boolean {
  return context.isPackageType(expression, KYSELY_PACKAGES, ['SelectQueryBuilder']);
}

function hasOnlySafeBuilderUse(declaration: VariableDeclaration, target: Identifier, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(declaration.name)) return false;
  const uses = bindingUses(declaration, checker);
  return uses.length === 1 && uses[0] === target;
}

function localBuilderInitializer(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isIdentifier(expression)) return;
  for (const declaration of symbolDeclarations(expression, checker)) {
    if (
      ts.isVariableDeclaration(declaration) &&
      declaration.initializer &&
      declaration.getSourceFile() === expression.getSourceFile() &&
      hasOnlySafeBuilderUse(declaration, expression, checker)
    ) {
      return ts.skipOuterExpressions(declaration.initializer);
    }
  }
}

// The steps from a client to the chain's outermost call, or undefined when the chain does not start at
// a client `isClient` recognises (or a typed/local builder variable).
function builderChain(
  call: CallExpression,
  isClient: (expression: Expression) => boolean,
  isBuilderType: (expression: Expression) => boolean,
  checker: CheckerAdapter,
): BuilderChain | undefined {
  const top = chainTop(call);
  const steps: ChainStep[] = [];
  const visited = new Set<Node>();
  let current: Expression = top;
  for (;;) {
    if (ts.isCallExpression(current)) {
      const callee = ts.skipOuterExpressions(current.expression);
      if (isClient(callee)) return { top, steps, tableCall: true, fromBuilderType: false };
      if (!ts.isPropertyAccessExpression(callee)) return;
      steps.unshift({ call: current, name: callee.name.text });
      current = ts.skipOuterExpressions(callee.expression);
      continue;
    }
    if (steps.length && isClient(current)) return { top, steps, tableCall: false, fromBuilderType: false };
    if (ts.isIdentifier(current) && !visited.has(current)) {
      visited.add(current);
      const initializer = localBuilderInitializer(current, checker);
      if (initializer) {
        current = initializer;
        continue;
      }
    }
    if (steps.length && isBuilderType(current)) return { top, steps, tableCall: false, fromBuilderType: true };
    return;
  }
}

// A chain passed to another call (directly or via a local variable) is a subquery or an
// INSERT ... SELECT, not rows the code reads.
function isCallArgument(node: Expression): boolean {
  const outer = outermostExpression(node);
  const parent = outer.parent;
  return (ts.isCallExpression(parent) || ts.isNewExpression(parent)) && parent.expression !== outer;
}

function isNestedQuery(top: CallExpression, checker: CheckerAdapter): boolean {
  if (isCallArgument(top)) return true;
  const outer = outermostExpression(top);
  const parent = outer.parent;
  if (!ts.isVariableDeclaration(parent) || parent.initializer !== outer || !ts.isIdentifier(parent.name)) return false;
  const uses = bindingUses(parent, checker);
  return uses.length > 0 && uses.every((use) => isCallArgument(use));
}

function isKnexClearSelect(step: ChainStep): boolean {
  if (step.name === 'clearSelect') return true;
  if (step.name !== 'clear') return false;
  if (step.call.arguments.length === 0) return true;
  const arg = ts.skipOuterExpressions(step.call.arguments[0]);
  return ts.isStringLiteralLike(arg) && arg.text === 'select';
}

// Walks the method chain from one bound use. `hit` marks a step `matches` accepted; `end` is the
// innermost call the walk stopped at.
function downstreamChainEnd(
  use: Identifier,
  matches: (name: string, call: CallExpression) => boolean,
): { hit: boolean; end: Expression } {
  let current: Expression = outermostExpression(use);
  let hit = false;
  while (!hit && ts.isPropertyAccessExpression(current.parent) && current.parent.expression === current) {
    const nextCall = current.parent.parent;
    if (!ts.isCallExpression(nextCall) || nextCall.expression !== current.parent) break;
    hit = matches(current.parent.name.text, nextCall);
    current = outermostExpression(nextCall);
  }
  return { hit, end: current };
}

// Queues a local builder variable the chain continues through, so its own uses are walked too.
// Returns false when the holder is not such an alias.
function queueBuilderAlias(
  holder: Node,
  end: Node,
  visited: Set<VariableDeclaration>,
  queue: VariableDeclaration[],
): boolean {
  if (!ts.isVariableDeclaration(holder) || holder.initializer !== end || !ts.isIdentifier(holder.name)) return false;
  if (!visited.has(holder)) {
    visited.add(holder);
    queue.push(holder);
  }
  return true;
}

function hasDownstreamStep(
  top: CallExpression,
  checker: CheckerAdapter,
  matches: (name: string, call: CallExpression) => boolean,
): boolean {
  const outer = outermostExpression(top);
  const parent = outer.parent;
  if (!ts.isVariableDeclaration(parent) || parent.initializer !== outer || !ts.isIdentifier(parent.name)) return false;
  const visited = new Set<VariableDeclaration>([parent]);
  const queue: VariableDeclaration[] = [parent];
  while (queue.length > 0) {
    const declaration = queue.pop();
    if (!declaration) continue;
    for (const use of bindingUses(declaration, checker)) {
      const { hit, end } = downstreamChainEnd(use, matches);
      if (hit) return true;
      const holder = end.parent;
      if (queueBuilderAlias(holder, end, visited, queue)) continue;
      if (
        ts.isAssignmentTarget(end) ||
        (ts.isBinaryExpression(holder) &&
          holder.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
          holder.right === end) ||
        (ts.isCallExpression(holder) && holder.expression !== end) ||
        ts.isNewExpression(holder)
      ) {
        return true;
      }
    }
  }
  return false;
}

// `'*'` or `'users.*'`, alone or inside an array argument such as `['*']`; returns the wildcard text.
function starProjectionText(argument: Expression): string | undefined {
  const value = ts.skipOuterExpressions(argument);
  if (ts.isArrayLiteralExpression(value)) return value.elements.map(starProjectionText).find(Boolean);
  if (ts.isStringLiteralLike(value) && STAR_PROJECTION.test(value.text.trim())) return value.text.trim();
}

function picksColumns(step: ChainStep): boolean {
  if (KNEX_COLUMN_STEPS.has(step.name) || step.name === 'distinct') return step.call.arguments.length > 0;
  return step.name === 'first' && step.call.arguments.length > 0;
}

function singleRowReason(steps: readonly ChainStep[]): string | undefined {
  return steps.some((step) => SINGLE_ROW_STEPS.has(step.name)) ? SINGLE_ROW_REASON : undefined;
}

// `.select('*')`, `.columns('*')`, or `.select()` with no other column list on the chain.
function knexStarProjection(call: CallExpression, steps: readonly ChainStep[]): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !KNEX_COLUMN_STEPS.has(callee.name.text)) return;
  const name = callee.name.text;
  const star = call.arguments.map(starProjectionText).find(Boolean);
  if (star) return `.${name}('${star}')`;
  if (name !== 'select' || call.arguments.length) return;
  return steps.some((step) => step.call !== call && picksColumns(step)) ? undefined : '.select()';
}

function checkKnexStarProjection(call: CallExpression, context: PerformanceRuleContext): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !KNEX_COLUMN_STEPS.has(callee.name.text)) return false;
  const chain = builderChain(
    call,
    (expression) => isKnexClient(expression, context),
    (expression) => isKnexBuilderType(expression, context),
    context.checker,
  );
  if (!chain || isNestedQuery(chain.top, context.checker)) return false;
  const callIndex = chain.steps.findIndex((step) => step.call === call);
  const laterSteps = callIndex === -1 ? chain.steps : chain.steps.slice(callIndex + 1);
  if (
    chain.steps.some(
      (step) => KNEX_NON_ROW_STEPS.has(step.name) && step.name !== 'clearSelect' && step.name !== 'clear',
    ) ||
    laterSteps.some(isKnexClearSelect) ||
    hasDownstreamStep(
      chain.top,
      context.checker,
      (name, nextCall) => KNEX_NON_ROW_STEPS.has(name) || isKnexClearSelect({ call: nextCall, name }),
    )
  ) {
    return false;
  }
  let lastClearIndex = -1;
  for (let i = chain.steps.length - 1; i >= 0; i--) {
    if (isKnexClearSelect(chain.steps[i])) {
      lastClearIndex = i;
      break;
    }
  }
  const activeSteps = lastClearIndex === -1 ? chain.steps : chain.steps.slice(lastClearIndex + 1);
  const form = knexStarProjection(call, activeSteps);
  if (!form) return false;
  if (
    form === '.select()' &&
    hasDownstreamStep(chain.top, context.checker, (name, nextCall) => picksColumns({ call: nextCall, name }))
  ) {
    return false;
  }
  context.report(
    callee.name,
    RULE_ID,
    `Knex query selects every column with \`${form}\`, ${SELECT_STAR_COST}`,
    singleRowReason(chain.steps),
  );
  return true;
}

function isAwaited(node: Expression): boolean {
  return ts.isAwaitExpression(outermostExpression(node).parent);
}

function isDeferredKnexExecution(call: CallExpression, checker: CheckerAdapter): boolean {
  const outer = outermostExpression(call);
  const declaration = outer.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== outer ||
    !ts.isIdentifier(declaration.name)
  ) {
    return false;
  }
  let executed = false;
  for (const reference of bindingUses(declaration, checker)) {
    const use = outermostExpression(reference);
    const parent = use.parent;
    if (ts.isAssignmentTarget(use)) return false;
    if (ts.isPropertyAccessExpression(parent) && parent.expression === use) {
      // `q.then(...)` is a CallExpression visited by `checkKnexImplicitStar` directly via `builderChain`.
      if (!PROMISE_STEPS.has(parent.name.text)) return false;
      continue;
    }
    if (isAwaited(use)) {
      executed = true;
      continue;
    }
    return false;
  }
  return executed;
}

// `await knex('users').where(...)` or `knex.from('users').then(...)`: a read that never names columns,
// so Knex sends `SELECT *`.
function checkKnexImplicitStar(call: CallExpression, context: PerformanceRuleContext): void {
  if (chainTop(call) !== call) return;
  const callee = ts.skipOuterExpressions(call.expression);
  const endsInPromiseStep = ts.isPropertyAccessExpression(callee) && PROMISE_STEPS.has(callee.name.text);
  if (!endsInPromiseStep && !isAwaited(call) && !isDeferredKnexExecution(call, context.checker)) return;
  const chain = builderChain(
    call,
    (expression) => isKnexClient(expression, context),
    (expression) => isKnexBuilderType(expression, context),
    context.checker,
  );
  if (!chain || chain.fromBuilderType || isNestedQuery(chain.top, context.checker)) return;
  const promiseIndex = chain.steps.findIndex((step) => PROMISE_STEPS.has(step.name));
  const querySteps = promiseIndex === -1 ? chain.steps : chain.steps.slice(0, promiseIndex);
  const first = querySteps[0];
  const tableIndex = first?.name === 'queryBuilder' && first.call.arguments.length === 0 ? 1 : 0;
  if (!chain.tableCall && !KNEX_TABLE_ENTRY_STEPS.has(querySteps[tableIndex]?.name ?? '')) return;
  const filterSteps = chain.tableCall ? querySteps : querySteps.slice(tableIndex + 1);
  if (filterSteps.some((step) => !KNEX_ROW_READ_STEPS.has(step.name) || picksColumns(step))) return;
  context.report(
    chain.top,
    RULE_ID,
    `Knex query is read without \`.select(...)\`, so it runs \`SELECT *\`, ${SELECT_STAR_COST}`,
    singleRowReason(querySteps),
  );
}

function kyselyIfMayClearProjection(call: CallExpression): boolean {
  const callback = call.arguments[1];
  if (!callback) return false;
  const fn = ts.skipOuterExpressions(callback);
  if (!ts.isArrowFunction(fn) && !ts.isFunctionExpression(fn)) return true;
  let clears = false;
  (function visit(node: Node): void {
    if (clears) return;
    if (ts.isCallExpression(node)) {
      const callee = ts.skipOuterExpressions(node.expression);
      if (ts.isPropertyAccessExpression(callee)) {
        const name = callee.name.text;
        if (name === 'clearSelect' || name === '$call' || (name === '$if' && kyselyIfMayClearProjection(node))) {
          clears = true;
          return;
        }
      }
    }
    ts.forEachChild(node, visit);
  })(fn.body);
  return clears;
}

function isKyselyClearingOrTransformStep(name: string, call: CallExpression): boolean {
  return name === 'clearSelect' || name === '$call' || (name === '$if' && kyselyIfMayClearProjection(call));
}

// `db.selectFrom('users').selectAll()` or `.selectAll('users')`.
function checkKyselySelectAll(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'selectAll') return;
  const chain = builderChain(
    call,
    (expression) => isKyselyClient(expression, context),
    (expression) => isKyselyBuilderType(expression, context),
    context.checker,
  );
  if (
    !chain ||
    chain.tableCall ||
    (!chain.fromBuilderType && chain.steps[0].name !== 'selectFrom') ||
    isNestedQuery(chain.top, context.checker)
  )
    return;
  const callIndex = chain.steps.findIndex((step) => step.call === call);
  const laterSteps = callIndex === -1 ? chain.steps : chain.steps.slice(callIndex + 1);
  if (
    chain.steps.some((step) => KYSELY_NON_ROW_STEPS.has(step.name) && step.name !== 'clearSelect') ||
    laterSteps.some((step) => isKyselyClearingOrTransformStep(step.name, step.call)) ||
    hasDownstreamStep(
      chain.top,
      context.checker,
      (name, nextCall) => KYSELY_NON_ROW_STEPS.has(name) || isKyselyClearingOrTransformStep(name, nextCall),
    )
  ) {
    return;
  }
  context.report(
    callee.name,
    RULE_ID,
    `Kysely query selects every column with \`.selectAll()\`, ${SELECT_STAR_COST}`,
    singleRowReason(chain.steps),
  );
}

function checkBuilderSelectStar(call: CallExpression, context: PerformanceRuleContext): void {
  if (checkKnexStarProjection(call, context)) return;
  checkKnexImplicitStar(call, context);
  checkKyselySelectAll(call, context);
}

export { checkBuilderSelectStar };
