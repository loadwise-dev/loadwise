// Query-builder forms of sql-select-star-in-query: Knex `.select('*')`, `.select()`, `.columns('*')` and
// a read that never picks columns, and Kysely `.selectAll()` on a `selectFrom` chain. The chain must
// start at a recognised client; anything else stays quiet.
import { ts } from '../../shared/analysis/compiler.js';
import { importedClient } from '../models/client-imports.js';
import { knexDatabaseTypes } from '../orm/knex-loop-operations.js';
import { symbolDeclarations } from '../schema/ts-helpers.js';
import { enclosingFunction, hasBitFlag, isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import { memberAccess, outermostExpression } from '../../shared/analysis/ast-semantics.js';
import { bindingUses } from './http-options-writes.js';
import { callbackClearsOrReplacesProjection } from './sql-select-star-callbacks.js';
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
// Steps that write the query's column list; `.first(...)` forwards to `.select(...)`.
const KNEX_PROJECTION_STEPS = new Set(['select', 'columns', 'column', 'first', 'distinct']);
// Knex clears the projection under both names; `.clear('select')` is spelled `clear('columns')` inside.
const PROJECTION_CLEAR_TARGETS = new Set(['select', 'columns']);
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
const KNEX_NON_PROJECTION_CLAUSES = new Set(['where', 'join', 'group', 'having', 'order', 'limit', 'offset']);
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

// The token the finding points at: the method name when it is written as a property, else the callee.
function calledName(callee: Expression): Node {
  const value = ts.skipOuterExpressions(callee);
  return ts.isPropertyAccessExpression(value) ? value.name : value;
}

// The next `receiver.step(...)` call of the chain `receiver` continues.
function nextChainStep(receiver: Expression): { call: CallExpression; name: string } | undefined {
  const outer = outermostExpression(receiver);
  const access = memberAccess(outer.parent);
  if (!access || access.receiver !== outer) return;
  const call = outer.parent.parent;
  if (!ts.isCallExpression(call) || call.expression !== outer.parent) return;
  return { call, name: access.name };
}

// The outermost call of the method chain `call` belongs to.
function chainTop(call: CallExpression): CallExpression {
  let top = call;
  for (;;) {
    // `(db('t').select()).select('id')` continues the same chain past the parentheses.
    const next = nextChainStep(top);
    if (!next) return top;
    top = next.call;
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
      const access = memberAccess(callee);
      if (!access) return;
      steps.unshift({ call: current, name: access.name });
      current = ts.skipOuterExpressions(access.receiver);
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

// A builder created and then dropped transfers nothing: neither a variable with no bound use nor an
// expression statement executes the query.
function isDeadBuilder(top: CallExpression, checker: CheckerAdapter): boolean {
  const outer = outermostExpression(top);
  const parent = outer.parent;
  if (ts.isExpressionStatement(parent)) return true;
  if (ts.isVariableDeclaration(parent) && parent.initializer === outer && ts.isIdentifier(parent.name)) {
    return bindingUses(parent, checker).length === 0;
  }
  return false;
}

// The text of a string literal, or of a `const` initialised with one. A mutable binding may have been
// reassigned, so its initializer is not evidence of the value the call receives.
function constantText(expression: Expression, checker: CheckerAdapter): string | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isStringLiteralLike(value)) return value.text;
  if (!ts.isIdentifier(value)) return;
  for (const declaration of symbolDeclarations(value, checker)) {
    if (ts.isVariableDeclaration(declaration) && declaration.initializer) {
      const list = declaration.parent;
      if (!ts.isVariableDeclarationList(list) || !hasBitFlag(list.flags, ts.NodeFlags.Const)) continue;
      const initializer = ts.skipOuterExpressions(declaration.initializer);
      if (ts.isStringLiteralLike(initializer)) return initializer.text;
    }
  }
}

// `.clear('select')` and `.clear('columns')` empty the projection. An argument that cannot be read may
// name either, so the wildcard may already be gone; `.clear('where')` leaves the projection alone.
function isKnexClearSelect(step: ChainStep, checker: CheckerAdapter): boolean {
  if (step.name === 'clearSelect') return true;
  if (step.name !== 'clear') return false;
  const [argument] = step.call.arguments;
  if (!argument) return true;
  const target = constantText(argument, checker);
  return target === undefined || PROJECTION_CLEAR_TARGETS.has(target);
}

// Walks the method chain from one bound use. `hit` marks a step `matches` accepted; `end` is the
// innermost call the walk stopped at.
function downstreamChainEnd(
  use: Identifier,
  matches: (name: string, call: CallExpression) => boolean,
): { hit: boolean; end: Expression } {
  let current: Expression = outermostExpression(use);
  let hit = false;
  while (!hit) {
    const next = nextChainStep(current);
    if (!next) break;
    hit = matches(next.name, next.call);
    current = outermostExpression(next.call);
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

// An object or array literal holding the builder: the same mutable object is reached through the
// container, which the walk cannot follow.
function isContainerHolder(holder: Node): boolean {
  return (
    ts.isPropertyAssignment(holder) ||
    ts.isShorthandPropertyAssignment(holder) ||
    ts.isSpreadAssignment(holder) ||
    ts.isSpreadElement(holder) ||
    ts.isArrayLiteralExpression(holder)
  );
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
        isContainerHolder(holder) ||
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

// A step that names the columns to read with at least one argument narrows the projection.
function picksColumns(step: ChainStep): boolean {
  return KNEX_PROJECTION_STEPS.has(step.name) && step.call.arguments.length > 0;
}

function knexClearClause(step: ChainStep): string | undefined {
  if (step.name !== 'clear' || step.call.arguments.length !== 1) return;
  const clause = ts.skipOuterExpressions(step.call.arguments[0]);
  if (ts.isStringLiteralLike(clause)) return clause.text;
}

function clearsKnexNonProjectionClause(step: ChainStep): boolean {
  const clause = knexClearClause(step);
  return clause !== undefined && KNEX_NON_PROJECTION_CLAUSES.has(clause);
}

function isUnknownKnexClear(step: ChainStep, checker: CheckerAdapter): boolean {
  return step.name === 'clear' && !isKnexClearSelect(step, checker) && !clearsKnexNonProjectionClause(step);
}

function singleRowReason(steps: readonly ChainStep[]): string | undefined {
  return steps.some((step) => SINGLE_ROW_STEPS.has(step.name)) ? SINGLE_ROW_REASON : undefined;
}

// The projection a Knex chain runs with, read in order because every step changes the list the query
// executes with: a wildcard stays once selected (`.select()` appends), while `.clear()` empties it.
interface KnexProjection {
  kind: 'none' | 'columns' | 'star';
  // The step that names the wildcard, when `kind` is `star`.
  star?: ChainStep;
  // Whether a `.clear()`/`.clearSelect()` reset the projection earlier on the chain.
  cleared: boolean;
}

function knexProjection(steps: readonly ChainStep[], checker: CheckerAdapter): KnexProjection {
  let sinceClear: ChainStep[] = [];
  let cleared = false;
  for (const step of steps) {
    if (isKnexClearSelect(step, checker)) {
      sinceClear = [];
      cleared = true;
      continue;
    }
    if (KNEX_PROJECTION_STEPS.has(step.name)) sinceClear.push(step);
  }
  for (let index = sinceClear.length - 1; index >= 0; index--) {
    const step = sinceClear[index];
    if (step.call.arguments.some((argument) => starProjectionText(argument) !== undefined)) {
      return { kind: 'star', star: step, cleared };
    }
  }
  return { kind: sinceClear.some(picksColumns) ? 'columns' : 'none', cleared };
}

function starProjectionForm(step: ChainStep): string {
  const access = memberAccess(ts.skipOuterExpressions(step.call.expression));
  const star = step.call.arguments.map(starProjectionText).find((text) => text !== undefined) ?? '*';
  return `.${access?.name ?? 'select'}('${star}')`;
}

// `.select('*')`, `.columns('*')`, `.distinct('*')`, `.first('*')`: an explicit wildcard that survives
// to execution. A projection cleared and never narrowed runs `SELECT *` as well, but that is an implicit
// wildcard with its own finding on the executed chain top, so it is checked in `checkKnexImplicitStar`.
function checkKnexStarProjection(call: CallExpression, context: PerformanceRuleContext): boolean {
  const access = memberAccess(ts.skipOuterExpressions(call.expression));
  if (!access || !KNEX_PROJECTION_STEPS.has(access.name)) return false;
  const chain = builderChain(
    call,
    (expression) => isKnexClient(expression, context),
    (expression) => isKnexBuilderType(expression, context),
    context.checker,
  );
  if (!chain || isNestedQuery(chain.top, context.checker) || isDeadBuilder(chain.top, context.checker)) return false;
  if (chain.steps.some((step) => KNEX_NON_ROW_STEPS.has(step.name) || isUnknownKnexClear(step, context.checker)))
    return false;
  if (
    hasDownstreamStep(
      chain.top,
      context.checker,
      (name, nextCall) =>
        KNEX_NON_ROW_STEPS.has(name) ||
        isKnexClearSelect({ call: nextCall, name }, context.checker) ||
        isUnknownKnexClear({ call: nextCall, name }, context.checker),
    )
  ) {
    return false;
  }
  const projection = knexProjection(chain.steps, context.checker);
  // Report once, at the step that names the wildcard, so a visit to every other projection step of the
  // chain does not duplicate the finding.
  if (projection.kind !== 'star' || projection.star?.call !== call) return false;
  context.report(
    calledName(call.expression),
    RULE_ID,
    `Knex query selects every column with \`${starProjectionForm(projection.star)}\`, ${SELECT_STAR_COST}`,
    singleRowReason(chain.steps),
  );
  return true;
}

function isAwaited(node: Expression): boolean {
  return ts.isAwaitExpression(outermostExpression(node).parent);
}

// An async function adopts a returned thenable, so `return db('orders')` runs the read.
function isReturnedFromAsync(expression: Expression): boolean {
  const outer = outermostExpression(expression);
  const parent = outer.parent;
  if (ts.isArrowFunction(parent) && parent.body === outer) return isAsyncFunction(parent);
  if (!ts.isReturnStatement(parent) || parent.expression !== outer) return false;
  const owner = ts.findAncestor(parent, ts.isFunctionLike);
  return owner !== undefined && isAsyncFunction(owner);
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

// `await knex('users').where(...)`, `knex.from('users').then(...)`, or a chain whose cleared projection
// was never narrowed: a read that runs with no column list, so Knex sends `SELECT *`.
// The steps that may still run are the filters, joins, ordering and paging of a row read plus the
// projection steps themselves; a write, aggregate or unknown step means the chain is not such a read.
function checkKnexImplicitStar(call: CallExpression, context: PerformanceRuleContext): void {
  if (chainTop(call) !== call) return;
  const access = memberAccess(ts.skipOuterExpressions(call.expression));
  const endsInPromiseStep = access !== undefined && PROMISE_STEPS.has(access.name);
  if (
    !endsInPromiseStep &&
    !isAwaited(call) &&
    !isReturnedFromAsync(call) &&
    !isDeferredKnexExecution(call, context.checker)
  )
    return;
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
  const start = first?.name === 'queryBuilder' && first.call.arguments.length === 0 ? 1 : 0;
  let effectiveSteps = querySteps;
  if (!chain.tableCall) {
    const tableIndex = querySteps.findIndex((step, index) => index >= start && KNEX_TABLE_ENTRY_STEPS.has(step.name));
    if (tableIndex < 0) return;
    const beforeTable = querySteps.slice(start, tableIndex);
    if (
      beforeTable.some(
        (step) =>
          !KNEX_PROJECTION_STEPS.has(step.name) &&
          !isKnexClearSelect(step, context.checker) &&
          !clearsKnexNonProjectionClause(step),
      )
    ) {
      return;
    }
    effectiveSteps = [...beforeTable, ...querySteps.slice(tableIndex + 1)];
  }
  if (
    effectiveSteps.some(
      (step) =>
        !KNEX_ROW_READ_STEPS.has(step.name) &&
        !KNEX_PROJECTION_STEPS.has(step.name) &&
        !isKnexClearSelect(step, context.checker) &&
        !clearsKnexNonProjectionClause(step),
    )
  ) {
    return;
  }
  const projection = knexProjection(effectiveSteps, context.checker);
  if (projection.kind !== 'none') return;
  context.report(
    chain.top,
    RULE_ID,
    projection.cleared
      ? `Knex query clears its column list and runs \`SELECT *\`, ${SELECT_STAR_COST}`
      : `Knex query is read without \`.select(...)\`, so it runs \`SELECT *\`, ${SELECT_STAR_COST}`,
    singleRowReason(querySteps),
  );
}

// `$if`/`$call` hand the builder to their callback and continue with what it returns, so their effect on
// the projection is decided by `callbackClearsOrReplacesProjection`.
function isKyselyClearingOrTransformStep(name: string, call: CallExpression, checker: CheckerAdapter): boolean {
  if (name === 'clearSelect') return true;
  return (name === '$call' || name === '$if') && callbackClearsOrReplacesProjection(call, checker);
}

// Kysely builders are immutable. Compiling or narrowing a second use cannot undo a direct execution.
function executesStoredKyselyQuery(top: CallExpression, checker: CheckerAdapter): boolean {
  const outer = outermostExpression(top);
  const declaration = outer.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== outer || !ts.isIdentifier(declaration.name))
    return false;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || !hasBitFlag(list.flags, ts.NodeFlags.Const)) return false;
  // A nested function can capture the query without ever running.
  const owner = enclosingFunction(declaration);
  return bindingUses(declaration, checker).some(
    (use) => enclosingFunction(use) === owner && nextChainStep(use)?.name === 'execute',
  );
}

// `db.selectFrom('users').selectAll()` or `.selectAll('users')`.
function checkKyselySelectAll(call: CallExpression, context: PerformanceRuleContext): void {
  const access = memberAccess(ts.skipOuterExpressions(call.expression));
  if (!access || access.name !== 'selectAll') return;
  const chain = builderChain(
    call,
    (expression) => isKyselyClient(expression, context),
    (expression) => isKyselyBuilderType(expression, context),
    context.checker,
  );
  if (
    !chain ||
    chain.tableCall ||
    (!chain.fromBuilderType &&
      chain.steps.find((step) => step.name !== 'with' && step.name !== 'withRecursive')?.name !== 'selectFrom') ||
    isNestedQuery(chain.top, context.checker) ||
    isDeadBuilder(chain.top, context.checker)
  )
    return;
  const callIndex = chain.steps.findIndex((step) => step.call === call);
  const laterSteps = callIndex === -1 ? chain.steps : chain.steps.slice(callIndex + 1);
  if (
    chain.steps.some((step) => KYSELY_NON_ROW_STEPS.has(step.name) && step.name !== 'clearSelect') ||
    laterSteps.some((step) => isKyselyClearingOrTransformStep(step.name, step.call, context.checker)) ||
    (hasDownstreamStep(
      chain.top,
      context.checker,
      (name, nextCall) =>
        KYSELY_NON_ROW_STEPS.has(name) || isKyselyClearingOrTransformStep(name, nextCall, context.checker),
    ) &&
      !executesStoredKyselyQuery(chain.top, context.checker))
  ) {
    return;
  }
  context.report(
    calledName(call.expression),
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
