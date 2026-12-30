import { postgresTableKey, sizeGateRows } from './checks.js';
import { mysqlTableAliases } from './mysql-aliases.js';
import type { MysqlAliases } from './mysql-aliases.js';
import type { DbFinding, DbImpact, SchemaModel, TableModel } from '../types/db-model.js';
import type { JsonObject, JsonValue, MysqlTableAccess, PlanDocument, PlanNode } from '../types/db-plan.js';
import type {
  HypotheticalResult,
  MysqlFullScan,
  MysqlPlanOperator,
  SeqScanCandidate,
  SizedTable,
  SourceLocation,
} from '../types/db-plan-findings.js';

interface PlanFindingInput {
  subject: string;
  location?: SourceLocation;
  candidate: SeqScanCandidate;
  fix: string;
  hypothetical?: HypotheticalResult;
  measured?: DbImpact;
}

// Estimate-only pass over EXPLAIN without ANALYZE: lib/performance/evidence/plans.ts needs actual
// row counts, which a generic plan lacks.
const maxQueryTextLength = 300;
const maxCandidateEqualityColumns = 3;

function planRoot(document: PlanDocument): PlanNode | undefined {
  const root = Array.isArray(document) ? document[0] : document;
  return root?.Plan;
}

function* walk(node: PlanNode | undefined): Generator<PlanNode> {
  if (!node || typeof node !== 'object') return;
  yield node;
  for (const child of node.Plans ?? []) yield* walk(child);
}

function totalCost(document: PlanDocument) {
  const cost = planRoot(document)?.['Total Cost'];
  return typeof cost === 'number' ? cost : undefined;
}

function unquote(identifier: string) {
  return identifier.startsWith('"') ? identifier.slice(1, -1).replaceAll('""', '"') : identifier;
}

const disjunction = ' OR ';

// End of the quoted literal or identifier opening at `start`; doubled quotes stay inside it.
function quotedEnd(text: string, start: number) {
  const quote = text[start];
  let cursor = start + 1;
  while (cursor < text.length) {
    if (text[cursor] !== quote) cursor += 1;
    else if (text[cursor + 1] === quote) cursor += 2;
    else return cursor + 1;
  }
  return text.length;
}

// Blanks every parenthesized group (or the whole filter) whose own level joins terms with OR: one
// composite index cannot serve a disjunction, so its columns are not index candidates.
function withoutDisjunctions(text: string) {
  const groups: { start: number; disjunctive: boolean }[] = [{ start: 0, disjunctive: false }];
  const blanked: [number, number][] = [];
  let cursor = 0;
  while (cursor < text.length) {
    const character = text[cursor];
    if (character === "'" || character === '"') {
      cursor = quotedEnd(text, cursor);
      continue;
    }
    if (character === '(') groups.push({ start: cursor, disjunctive: false });
    else if (character === ')' && groups.length > 1) {
      const group = groups.pop();
      if (group?.disjunctive) blanked.push([group.start, cursor + 1]);
    } else if (character === ' ' && text.slice(cursor, cursor + disjunction.length).toUpperCase() === disjunction) {
      groups[groups.length - 1].disjunctive = true;
    }
    cursor += 1;
  }
  // Groups still open here are unbalanced text; any OR among them leaves nothing safe to index.
  if (groups.some((group) => group.disjunctive)) return '';
  let result = text;
  for (const [start, end] of blanked) result = result.slice(0, start) + ' '.repeat(end - start) + result.slice(end);
  return result;
}

// Columns compared directly in a plan Filter, equality first. Columns wrapped in a function call
// are skipped: a plain index would not serve them.
function filterColumns(filter: string | undefined) {
  const equality: string[] = [];
  const range: string[] = [];
  const text = withoutDisjunctions(String(filter ?? ''));
  // Read each identifier once, then check for a cast and comparison at its end.
  const identifier = /'|::[A-Za-z_][A-Za-z0-9_.]*|"(?:[^"]|"")+"|[A-Za-z_][A-Za-z0-9_$]*/g;
  const cast = /::[A-Za-z_][A-Za-z0-9_. ]*(?:\([0-9, ]+\))?(?:\[\])?/y;
  const comparison = /\s*(=|<=|>=|<|>)\s/y;
  let match: RegExpExecArray | null;
  while ((match = identifier.exec(text))) {
    if (match[0] === "'") {
      identifier.lastIndex = quotedEnd(text, match.index);
      continue;
    }
    if (match[0].startsWith('::')) continue;
    cast.lastIndex = identifier.lastIndex + (text[identifier.lastIndex] === ')' ? 1 : 0);
    const end = cast.lastIndex;
    comparison.lastIndex = cast.test(text) ? cast.lastIndex : end;
    const operator = comparison.exec(text);
    if (!operator) continue;
    identifier.lastIndex = comparison.lastIndex;
    // `lower(email)`: a name directly before the parenthesis is a function call.
    let start = match.index;
    while (text[start - 1] === '(') start--;
    if (start && /\w/.test(text[start - 1])) continue;
    const column = unquote(match[0]);
    const target = operator[1] === '=' ? equality : range;
    if (!equality.includes(column) && !range.includes(column)) target.push(column);
  }
  return { equality, range };
}

function resolveTable(model: SchemaModel, node: PlanNode): TableModel | undefined {
  const name = node['Relation Name'];
  if (!name) return;
  if (node.Schema) return model.get(postgresTableKey(node.Schema, name));
  // An unqualified plan does not identify which schema the session's search path selected.
  let match: TableModel | undefined;
  for (const table of model.values()) {
    if (table.name !== name) continue;
    if (match) return;
    match = table;
  }
  return match;
}

function coversFilter(table: TableModel, equality: readonly string[], range: string | undefined) {
  return table.indexes.some((index) => {
    if (index.usable === false || index.method !== 'btree' || index.predicate) return false;
    const leading = index.keys.slice(0, equality.length).map((key) => key.column);
    return (
      equality.every((column) => leading.includes(column)) &&
      (range === undefined || index.keys[equality.length]?.column === range)
    );
  });
}

// Equality columns, then one range column: the composite order design 2.3 prescribes.
function candidateColumns(table: TableModel, filter: string) {
  const known = (column: string) => table.columns.includes(column);
  const { equality, range } = filterColumns(filter);
  const equalityColumns = equality.filter(known).slice(0, maxCandidateEqualityColumns);
  const rangeColumn = range.find(known);
  const columns = rangeColumn ? [...equalityColumns, rangeColumn] : equalityColumns;
  if (columns.length === 0 || coversFilter(table, equalityColumns, rangeColumn)) return [];
  return columns;
}

/** Sequential scans of tables at or above the size gate whose filter names indexable columns. */
function seqScanCandidates(document: PlanDocument, model: SchemaModel) {
  const candidates: SeqScanCandidate[] = [];
  for (const node of walk(planRoot(document))) {
    if (node['Node Type'] !== 'Seq Scan' || !node.Filter) continue;
    const table = resolveTable(model, node);
    if (!table || !hasRowEstimate(table) || table.rowEstimate < sizeGateRows) continue;
    const columns = candidateColumns(table, node.Filter);
    if (columns.length === 0) continue;
    candidates.push({ table, columns, planRows: node['Plan Rows'] });
  }
  return candidates;
}

function planUsesIndex(document: PlanDocument, indexName: string) {
  for (const node of walk(planRoot(document))) {
    if (node['Index Name'] === indexName) return true;
  }
  return false;
}

function describeQuery(text: string) {
  const collapsed = String(text).replaceAll(/\s+/g, ' ').trim();
  return collapsed.length > maxQueryTextLength ? collapsed.slice(0, maxQueryTextLength - 3) + '...' : collapsed;
}

function formatCost(cost: number | undefined) {
  return (cost ?? Number.NaN).toLocaleString('en-US', { maximumFractionDigits: 0 });
}

function hypotheticalImpact(hypothetical: HypotheticalResult): DbImpact {
  return {
    kind: 'estimated',
    before: Math.round(hypothetical.before ?? Number.NaN),
    after: Math.round(hypothetical.after ?? Number.NaN),
    unit: 'planner cost',
    method: 'HypoPG hypothetical index, planner cost estimate',
  };
}

/**
 * One finding per scanned table of a statement. `subject` already names the statement and how it
 * was observed;
 * `hypothetical` is the HypoPG result and `measured` the --measure impact, either of which may be
 * absent.
 */
function planFinding({ subject, location, candidate, fix, hypothetical, measured }: PlanFindingInput): DbFinding {
  const { table } = candidate;
  const columns = candidate.columns.map((column) => `\`${column}\``).join(', ');
  const scan =
    `${subject} plans a sequential scan of \`${postgresTableKey(table.schema, table.name)}\` (about ` +
    `${Math.round(table.rowEstimate).toLocaleString('en-US')} rows, estimated) filtering on ${columns}.`;
  const site = location ?? { target: postgresTableKey(table.schema, table.name) };
  if (measured && measured.after >= measured.before) {
    return {
      ...site,
      ruleId: 'db-slow-query-plan',
      message: scan + ' Building the index in a rolled-back transaction did not reduce the median execution time.',
      impact: measured,
    };
  }
  const validated = Boolean(measured) || Boolean(hypothetical?.used);
  let advice: string;
  if (measured) {
    advice = ` Building the index inside a rolled-back transaction on this database confirmed the gain. Add it: \`${fix}\``;
  } else if (hypothetical?.used) {
    advice =
      ` With a hypothetical \`${fix}\` the planner switches to it (cost ${formatCost(hypothetical.before)} -> ` +
      `${formatCost(hypothetical.after)}, estimated by HypoPG). Add it.`;
  } else if (hypothetical) {
    advice = ` A hypothetical \`${fix}\` did not change the plan (HypoPG), so the filter is not selective enough for it; narrow the query or index a more selective column.`;
  } else {
    advice = ` Add \`${fix}\`, then confirm the plan change with HypoPG or \`--measure\` on staging.`;
  }
  const finding: DbFinding = {
    ...site,
    ruleId: validated ? 'db-missing-index' : 'db-slow-query-plan',
    message: scan + advice,
    suggestion: fix,
  };
  if (measured) finding.impact = measured;
  else if (hypothetical?.used) finding.impact = hypotheticalImpact(hypothetical);
  return finding;
}

function isTableAccess(value: JsonObject): value is JsonObject & MysqlTableAccess {
  return typeof value.access_type === 'string' && typeof value.table_name === 'string';
}

function* mysqlPlanNodes(value: JsonValue | undefined): Generator<JsonObject> {
  if (Array.isArray(value)) {
    for (const item of value) yield* mysqlPlanNodes(item);
    return;
  }
  if (!value || typeof value !== 'object') return;
  yield value;
  for (const child of Object.values(value)) yield* mysqlPlanNodes(child);
}

function mysqlOperatorRows(input: JsonValue | undefined): number | undefined {
  const table = jsonField(input, 'table');
  if (table !== undefined) return nonnegativeEstimate(jsonField(table, 'rows_produced_per_join'));
  const join = jsonField(input, 'nested_loop');
  if (Array.isArray(join)) return mysqlOperatorRows(join.at(-1));
  // Ordering preserves row count. Grouping and duplicate removal can change it without reporting their output size.
  const ordering = jsonField(input, 'ordering_operation');
  return ordering === undefined ? undefined : mysqlOperatorRows(ordering);
}

function nonnegativeEstimate(value: JsonValue | undefined): number | undefined {
  if (typeof value !== 'number' && (typeof value !== 'string' || !value.trim())) return undefined;
  const cost = Number(value);
  return Number.isFinite(cost) && cost >= 0 ? cost : undefined;
}

function mysqlExpensiveOperators(value: JsonObject): MysqlPlanOperator[] {
  if (value.using_filesort !== true && value.using_temporary_table !== true) return [];
  const estimatedRows = mysqlOperatorRows(value);
  if (estimatedRows === undefined || estimatedRows < sizeGateRows) return [];
  const operators: MysqlPlanOperator[] = [];
  if (value.using_filesort === true) {
    operators.push({
      kind: 'filesort',
      estimatedRows,
      cost: nonnegativeEstimate(jsonField(value.cost_info, 'sort_cost')),
    });
  }
  if (value.using_temporary_table === true) {
    operators.push({ kind: 'temporary table', estimatedRows, cost: undefined });
  }
  return operators;
}

function jsonField(value: JsonValue | undefined, key: string): JsonValue | undefined {
  return typeof value === 'object' && value !== null && !Array.isArray(value) ? value[key] : undefined;
}

function hasRowEstimate(table: TableModel): table is SizedTable {
  return table.rowEstimate !== undefined;
}

/**
 * Full table scans (access_type ALL) of tables at or above the size gate in MySQL EXPLAIN
 * FORMAT=JSON.
 */
function resolveMysqlTable(model: SchemaModel, planName: string, aliases: MysqlAliases) {
  const target = aliases.get(planName);
  if (target === null) return;
  const { schema, name } = target ?? { name: planName };
  return [...model.values()].find(
    (candidate) => candidate.name === name && (schema === undefined || candidate.schema === schema),
  );
}

/** `sql` is the explained statement; its table aliases resolve the names the plan prints. */
function mysqlFullScans(document: PlanDocument, model: SchemaModel, sql = '') {
  const queryBlock = Array.isArray(document) ? undefined : document?.query_block;
  const scans: MysqlFullScan[] = [];
  const operators: MysqlPlanOperator[] = [];
  const aliases = mysqlTableAliases(sql);
  for (const access of mysqlPlanNodes(queryBlock)) {
    operators.push(...mysqlExpensiveOperators(access));
    if (!isTableAccess(access)) continue;
    // A scan with no attached condition reads every row by design (COUNT(*), exports); no index
    // helps it.
    if (access.access_type !== 'ALL' || !access.attached_condition) continue;
    const table = resolveMysqlTable(model, access.table_name, aliases);
    if (!table || !hasRowEstimate(table) || table.rowEstimate < sizeGateRows) continue;
    scans.push({ table, rowsPerScan: Number(access.rows_examined_per_scan) || undefined });
  }
  const cost = Number(jsonField(jsonField(queryBlock, 'cost_info'), 'query_cost'));
  return { scans, operators, queryCost: Number.isFinite(cost) ? cost : undefined };
}

export {
  mysqlFullScans,
  planFinding,
  totalCost,
  filterColumns,
  seqScanCandidates,
  planUsesIndex,
  describeQuery,
  walk,
  planRoot,
};
