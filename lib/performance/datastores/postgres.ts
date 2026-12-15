import { ts } from '../../shared/analysis/compiler.js';
import { isBatchCollection, shouldReportLoopQuery } from '../query-loops/query-loops.js';
import { findRepeatOwner, UNTYPED_COLLECTION_REASON, untypedIterationCallback } from '../collections/repeated.js';
import { isSequentialByDesign } from '../query-loops/sequential-loops.js';
import {
  awaitedResult,
  clientSideQuery,
  firstElementRead,
  isDiscardedValue,
  outsideWrappers,
} from '../query-loops/query-results.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { RepeatOwner } from '../types/repeat-owner.js';
import { PG_PACKAGES } from './package-declarations.js';

const PG_RECEIVERS = ['Pool', 'Client', 'ClientBase', 'PoolClient'];

// A deliberately small SQL grammar excludes LIMIT, locks, arbitrary functions and multiple statements.
const identifier = '[a-z_][a-z0-9_$]*';
const qualifiedName = `${identifier}(?:\\.${identifier})?`;
const projection = `(?:\\*|${qualifiedName}(?:\\s*,\\s*${qualifiedName})*)`;
const parameter = '\\$[1-9]\\d*';
const parameterFilter = `${qualifiedName}\\s*(?:(?:=|<>|!=|<=|>=|<|>)\\s*${parameter}|=\\s*any\\s*\\(\\s*${parameter}\\s*\\))`;
const filterList = `${parameterFilter}(?:\\s+(?:and|or)\\s+${parameterFilter})*`;
const selectFrom =
  `^\\s*select\\s+(?<projection>${projection})\\s+from\\s+${qualifiedName}` +
  `(?:\\s+where\\s+(?:${filterList}|\\(\\s*${filterList}\\s*\\)))?`;
const statementEnd = '\\s*(?:;\\s*)?$';
const sortColumn = `${qualifiedName}(?:\\s+(?:asc|desc))?(?:\\s+nulls\\s+(?:first|last))?`;
const orderBy = `(?:\\s+order\\s+by\\s+${sortColumn}(?:\\s*,\\s*${sortColumn})*)?`;
const countRead = new RegExp(selectFrom + statementEnd, 'i');
const firstRead = new RegExp(selectFrom + orderBy + statementEnd, 'i');
const nonBatchableCommand =
  /^\s*(?:set|reset|begin|start|commit|end|abort|rollback|savepoint|release|create|drop|alter|truncate|explain|listen|unlisten|notify)\b/i;
const rowObjectOptions = new Set(['text', 'values', 'name']);

function queryMember(call: CallExpression) {
  const access = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(access) && access.name.text === 'query') return access;
  if (!ts.isElementAccessExpression(access)) return;
  const key = ts.skipOuterExpressions(access.argumentExpression);
  if (ts.isStringLiteralLike(key) && key.text === 'query') return access;
}

function literalQueryText(argument: Expression) {
  if (ts.isStringLiteralLike(argument)) return argument.text;
  if (!ts.isObjectLiteralExpression(argument)) return undefined;

  let queryText: string | undefined;
  for (const property of argument.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return undefined;
    if (ts.isComputedPropertyName(property.name)) return undefined;
    // A custom Query object submits its own work and can return its own result shape.
    if (property.name.text === 'submit' || property.name.text === '__proto__') return undefined;
    if (property.name.text !== 'text') continue;
    if (!ts.isPropertyAssignment(property) || !ts.isStringLiteralLike(property.initializer)) return undefined;
    queryText = property.initializer.text;
  }
  return queryText;
}

// Session, transaction and schema commands carry no per-item data, so there is nothing to fold into
// one query.
function leadingQueryText(argument: Expression) {
  let leading = ts.skipOuterExpressions(argument);
  while (ts.isBinaryExpression(leading) && leading.operatorToken.kind === ts.SyntaxKind.PlusToken)
    leading = ts.skipOuterExpressions(leading.left);
  if (ts.isTemplateExpression(leading)) return leading.head.text;
  return ts.isStringLiteralLike(leading) ? leading.text : literalQueryText(argument);
}

function runsNonBatchableCommand(argument: Expression) {
  const text = leadingQueryText(argument);
  return text !== undefined && nonBatchableCommand.test(text);
}

// `for (const statement of statements) client.query(statement)`: the SQL text is the item itself,
// so there is no per-item value to fold into a parameter array.
function runsLoopItemAsSql(call: CallExpression, checker: CheckerAdapter) {
  const argument = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isIdentifier(argument)) return false;
  const declaration = checker.getSymbolAtLocation(argument)?.valueDeclaration;
  return (
    !!declaration &&
    ts.isVariableDeclaration(declaration) &&
    ts.isVariableDeclarationList(declaration.parent) &&
    ts.isForOfStatement(declaration.parent.parent) &&
    declaration.getSourceFile() === call.getSourceFile() &&
    declaration.parent.parent.statement.pos <= call.pos &&
    call.end <= declaration.parent.parent.statement.end
  );
}

// A loop that applies raw SQL items in order (a migration runner) also writes its ledger row in
// that order. Each analysis context memoizes its own results because they depend on type information.
const orderedStatementOwners = new WeakMap<PerformanceRuleContext, WeakMap<RepeatOwner, boolean>>();

function appliesOrderedStatements(owner: RepeatOwner, context: PerformanceRuleContext) {
  let owners = orderedStatementOwners.get(context);
  if (!owners) {
    owners = new WeakMap();
    orderedStatementOwners.set(context, owners);
  }
  let result = owners.get(owner);
  if (result === undefined) {
    result = scansOrderedStatements(owner, context);
    owners.set(owner, result);
  }
  return result;
}

function scansOrderedStatements(owner: RepeatOwner, context: PerformanceRuleContext) {
  const scope = ts.isFunctionLike(owner) ? owner.body : owner.statement;
  if (!scope) return false;
  return !!(function visit(node: Node): boolean | undefined {
    if (ts.isFunctionLike(node)) return false;
    if (ts.isCallExpression(node) && node.arguments.length) {
      const method = queryMember(node);
      // Preserve the existing dot-call heuristic and require pg type evidence for new call shapes.
      if (
        method &&
        runsLoopItemAsSql(node, context.checker) &&
        ((method === node.expression && ts.isPropertyAccessExpression(method)) ||
          context.isPackageType(method.expression, PG_PACKAGES, PG_RECEIVERS))
      )
        return true;
    }
    return ts.forEachChild(node, visit);
  })(scope);
}

function accessedProperty(receiver: Expression, name: string): PropertyAccessExpression | undefined {
  const expression = outsideWrappers(receiver);
  const access = expression.parent;
  if (ts.isPropertyAccessExpression(access) && access.expression === expression && access.name.text === name)
    return access;
}

function directRowCount(rows: Expression): PropertyAccessExpression | undefined {
  const length = accessedProperty(rows, 'length');
  if (!length) return undefined;

  const countUsage = outsideWrappers(length);
  if (ts.isAssignmentTarget(countUsage) || isDiscardedValue(countUsage)) return undefined;
  const parent = countUsage.parent;
  if (
    ts.isReturnStatement(parent) ||
    ts.isArrowFunction(parent) ||
    ts.isVariableDeclaration(parent) ||
    ts.isPropertyAssignment(parent) ||
    (ts.isCallExpression(parent) && parent.arguments.includes(countUsage))
  )
    return length;
  if (
    ts.isBinaryExpression(parent) &&
    (parent.right === countUsage || parent.operatorToken.kind !== ts.SyntaxKind.CommaToken)
  )
    return length;
  return undefined;
}

function readsProjectedField(queryArgument: Expression | undefined, projectionText: string, field: string): boolean {
  if (
    queryArgument &&
    ts.isObjectLiteralExpression(queryArgument) &&
    !queryArgument.properties.every(
      (property) =>
        property.name !== undefined &&
        !ts.isComputedPropertyName(property.name) &&
        rowObjectOptions.has(property.name.text),
    )
  )
    return false;
  if (!/^[a-z_][a-z0-9_$]*$/.test(field)) return false;
  return (
    projectionText === '*' ||
    projectionText.split(',').some((column) => column.trim().split('.').at(-1)?.toLowerCase() === field)
  );
}

interface RowReads {
  count?: PropertyAccessExpression;
  /** The node a first-row finding is reported at. */
  first?: Node;
  clientSide?: ReturnType<typeof clientSideQuery>;
}

function checkPostgresCall(call: CallExpression, context: PerformanceRuleContext) {
  const method = queryMember(call);
  if (!method || !call.arguments.length) return;

  const repeated = context.isRepeated(call);
  // pg ships no types, so untyped JavaScript leaves `result.rows.map(...)` unrecognised as an array.
  const untypedOwner = repeated ? undefined : untypedIterationCallback(call, context.checker);
  const awaited = awaitedResult(call);
  const rows = awaited && accessedProperty(awaited, 'rows');
  const reads: RowReads = rows
    ? {
        count: directRowCount(rows),
        first: firstElementRead(rows)?.argumentExpression,
        clientSide: clientSideQuery(rows, context.checker),
      }
    : {};
  const readsRows = Boolean(reads.count || reads.first || reads.clientSide);
  if (!repeated && !untypedOwner && !readsRows) return;
  if (!context.isPackageType(method.expression, PG_PACKAGES, PG_RECEIVERS)) return;

  const owner = repeated ? findRepeatOwner(call, context.checker) : untypedOwner;
  if (owner && reportsLoopQuery(call, owner, context)) {
    context.report(
      ts.isPropertyAccessExpression(method) ? method.name : method.argumentExpression,
      'pg-query-in-loop',
      'This pg query can run once per iteration, adding a round trip per item. Batch independent reads into one query such as `WHERE id = ANY($1)` and map rows by key; keep scope predicates and the transaction client.',
      untypedOwner ? UNTYPED_COLLECTION_REASON : undefined,
    );
  }
  if (readsRows) reportRowMaterialization(call, reads, context);
}

function reportsLoopQuery(call: CallExpression, owner: RepeatOwner, context: PerformanceRuleContext) {
  const parameters = call.arguments[1] && ts.skipOuterExpressions(call.arguments[1]);
  if (
    parameters &&
    ts.isArrayLiteralExpression(parameters) &&
    parameters.elements.length === 1 &&
    /^\s*select\b[^;'"]*\bwhere\s+[\w.]+\s*=\s*any\s*\(\s*\$1\s*\)(?:\s*;)?$/i.test(
      literalQueryText(call.arguments[0])?.trimEnd() ?? '',
    ) &&
    isBatchCollection(parameters.elements[0], owner, context.checker)
  )
    return false;
  return (
    !runsNonBatchableCommand(call.arguments[0]) &&
    !runsLoopItemAsSql(call, context.checker) &&
    !appliesOrderedStatements(owner, context) &&
    !isSequentialByDesign(call, owner) &&
    shouldReportLoopQuery(call, context.checker, { owner })
  );
}

function reportRowMaterialization(call: CallExpression, reads: RowReads, context: PerformanceRuleContext) {
  const queryText = literalQueryText(call.arguments[0]);
  if (queryText) reportRowReads(queryText, call.arguments[0], reads, context);
}

// `queryArgument` is the pg query argument whose options decide whether rows are objects; postgres.js
// passes none.
function reportRowReads(
  queryText: string,
  queryArgument: Expression | undefined,
  reads: RowReads,
  context: PerformanceRuleContext,
) {
  if (reads.count && countRead.test(queryText)) {
    context.report(
      reads.count.name,
      'pg-count-materialization',
      'This SELECT transfers every matching row just to count them. Use `SELECT count(*) AS total ...` and convert the bigint string result with `Number()` or `BigInt()`.',
    );
  }
  if (reads.first && firstRead.test(queryText)) {
    context.report(
      reads.first,
      'pg-first-materialization',
      'This SELECT transfers every matching row but only the first is read. Add `LIMIT 1` to the query and keep a deterministic `ORDER BY` when the chosen row matters.',
    );
  }
  if (reads.clientSide) reportClientSideQuery(queryText, queryArgument, reads.clientSide, context);
}

function reportClientSideQuery(
  queryText: string,
  queryArgument: Expression | undefined,
  clientSide: NonNullable<RowReads['clientSide']>,
  context: PerformanceRuleContext,
) {
  const projectionText = firstRead.exec(queryText)?.groups?.projection;
  if (projectionText === undefined || !readsProjectedField(queryArgument, projectionText, clientSide.field)) return;
  if (clientSide.method.text === 'filter') {
    context.report(
      clientSide.method,
      'pg-filter-materialization',
      'This SELECT transfers rows that JavaScript then filters by one field. Move the test into SQL with `WHERE field = $1`; check type, NULL and collation semantics match the JavaScript comparison.',
    );
  } else {
    context.report(
      clientSide.method,
      'pg-top-k-materialization',
      'This SELECT transfers all rows that JavaScript then sorts and truncates. Use `ORDER BY column DESC, id ASC LIMIT $1` in SQL; keep numeric conversion, NULL ordering and tie-breaking.',
    );
  }
}

export { checkPostgresCall, directRowCount, reportRowReads };
export type { RowReads };
