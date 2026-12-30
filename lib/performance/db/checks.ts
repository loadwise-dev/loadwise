import { quoteIdent } from './pg-catalog.js';
import type {
  DbFinding,
  ForeignKeyModel,
  IndexKey,
  IndexModel,
  MysqlCatalogRows,
  MysqlFindingInputs,
  MysqlRedundantIndexRow,
  MysqlUnusedIndexRow,
  PgIndexRow,
  PgTableRow,
  PostgresCatalogRows,
  SchemaModel,
  TableModel,
} from '../types/db-model.js';

// Below this many rows a scan is cheap, so size-dependent findings become contextual. Named for
// design 2.4 and 4.4.
const sizeGateRows = 10_000;
const minimumStatsAgeDays = 7;
// A table read in full at least this many times over is scanned as a habit, not by one maintenance
// job.
const heavyScanMultiple = 10;
const maxIdentifierLength = 63;
const bytesPerKilobyte = 1024;

function formatCount(value: number) {
  return Math.round(value).toLocaleString('en-US');
}

function formatBytes(bytes: number) {
  const units = ['bytes', 'kB', 'MB', 'GB', 'TB'];
  let value = bytes;
  let unit = 0;
  while (value >= bytesPerKilobyte && unit < units.length - 1) {
    value /= bytesPerKilobyte;
    unit += 1;
  }
  return `${unit === 0 ? value : value.toFixed(1)} ${units[unit]}`;
}

function formatDays(days: number) {
  return days < 1 ? 'less than a day' : `${formatCount(Math.floor(days))} day${Math.floor(days) === 1 ? '' : 's'}`;
}

// "in the 12 days since statistics were reset", "since statistics were reset less than a day ago".
function sinceEvent(days: number | undefined, event: string) {
  if (days === undefined) return `since ${event}`;
  if (days < 1) return `since ${event} less than a day ago`;
  return `in the ${formatDays(days)} since ${event}`;
}

function toNumber(value: unknown): number | undefined {
  if (value === null || value === undefined) return undefined;
  const number = Number(value);
  return Number.isFinite(number) ? number : undefined;
}

function tableKey(schema: string, name: string) {
  return `${schema}.${name}`;
}

function quoteDottedPart(name: string) {
  return /[."]/.test(name) ? quoteIdent(name) : name;
}

// Keep ordinary catalog keys stable. Quote a component when it could otherwise be read as
// multiple components or be mistaken for an already quoted name.
function postgresTableKey(schema: string, name: string) {
  return `${quoteDottedPart(schema)}.${quoteDottedPart(name)}`;
}
function qualified(schema: string, name: string) {
  return `${quoteIdent(schema)}.${quoteIdent(name)}`;
}

// PostgreSQL index names are unique per schema, so a suggestion must avoid every existing one.
function indexNamesInSchema(model: SchemaModel, schema: string) {
  const names = new Set<string>();
  for (const table of model.values()) {
    if (table.schema !== schema) continue;
    for (const index of table.indexes) names.add(index.name);
  }
  return names;
}

function identifierPrefix(value: string, byteLimit: number) {
  let prefix = '';
  for (const character of value) {
    byteLimit -= Buffer.byteLength(character);
    if (byteLimit < 0) break;
    prefix += character;
  }
  return prefix;
}

// `<table>_<columns>_idx` is PostgreSQL's own default, so a partial or invalid index that does not
// serve the lookup may already hold it; a numeric suffix follows PostgreSQL's own convention.
function generatedIndexName(table: string, columns: readonly string[], takenNames: ReadonlySet<string>) {
  const base = `${table}_${columns.join('_')}_idx`;
  let name = identifierPrefix(base, maxIdentifierLength);
  for (let suffix = 1; takenNames.has(name); suffix += 1) {
    name = identifierPrefix(base, maxIdentifierLength - String(suffix).length) + suffix;
  }
  return name;
}

// PostgreSQL refuses CONCURRENTLY on a partitioned parent; a plain build there covers every partition.
function createIndexSql(
  table: Pick<TableModel, 'schema' | 'name' | 'partitioned'>,
  columns: readonly string[],
  takenNames: Set<string> = new Set(),
) {
  const indexName = generatedIndexName(table.name, columns, takenNames);
  takenNames.add(indexName);
  const name = quoteIdent(indexName);
  const create = table.partitioned ? 'CREATE INDEX' : 'CREATE INDEX CONCURRENTLY';
  return `${create} ${name} ON ${qualified(table.schema, table.name)} (${columns.map(quoteIdent).join(', ')});`;
}

const partitionedBuildNote =
  ' The table is partitioned, so the index cannot be built concurrently: this statement builds it on every ' +
  'partition and blocks writes until it finishes. To avoid that, create it ON ONLY the parent, build each ' +
  "partition's index concurrently and attach it with ALTER INDEX ... ATTACH PARTITION.";

function normalizeIndex(row: PgIndexRow): IndexModel {
  const keys = row.key_definitions.map((definition, position): IndexKey => {
    const column = row.key_columns[position];
    const key: IndexKey = column ? { column } : { expression: definition };
    if (row.key_opclasses?.[position]) key.opclass = row.key_opclasses[position];
    if (row.key_descending?.[position]) key.direction = 'desc';
    if (row.key_semantics?.[position]) key.semantics = row.key_semantics[position];
    return key;
  });
  const index: IndexModel = {
    name: row.index_name,
    keys,
    unique: Boolean(row.is_unique),
    primary: Boolean(row.is_primary),
    method: row.method,
    backsConstraint: Boolean(row.backs_constraint),
    protected: Boolean(row.is_protected),
    usable: row.is_usable !== false,
    duplicateComparable: row.duplicate_comparable !== false,
    scans: toNumber(row.idx_scan),
    sizeBytes: toNumber(row.size_bytes),
  };
  if (row.predicate) index.predicate = row.predicate;
  return index;
}

// pg_class.reltuples is -1 until the first ANALYZE; the live-tuple counter is the fallback
// estimate.
function rowEstimateOf(row: PgTableRow) {
  const reltuples = toNumber(row.row_estimate);
  if (reltuples !== undefined && reltuples >= 0) return reltuples;
  return toNumber(row.n_live_tup);
}

function buildPostgresModel({
  tables = [],
  columns = [],
  indexes = [],
  foreignKeys = [],
}: PostgresCatalogRows): SchemaModel {
  const model: SchemaModel = new Map();
  for (const row of tables) {
    model.set(postgresTableKey(row.schema_name, row.table_name), {
      schema: row.schema_name,
      name: row.table_name,
      rowEstimate: rowEstimateOf(row),
      sizeBytes: toNumber(row.size_bytes),
      seqScan: toNumber(row.seq_scan),
      seqTupRead: toNumber(row.seq_tup_read),
      idxScan: toNumber(row.idx_scan),
      liveTuples: toNumber(row.n_live_tup),
      ...(row.is_partitioned && { partitioned: true }),
      columns: [],
      indexes: [],
      foreignKeys: [],
    });
  }
  const tableOf = (row: { schema_name: string; table_name: string }) =>
    model.get(postgresTableKey(row.schema_name, row.table_name));
  for (const row of columns) tableOf(row)?.columns.push(row.column_name);
  for (const row of indexes) tableOf(row)?.indexes.push(normalizeIndex(row));
  for (const row of foreignKeys) {
    tableOf(row)?.foreignKeys.push({
      name: row.constraint_name,
      columns: row.columns,
      references: {
        table: postgresTableKey(row.referenced_schema, row.referenced_table),
        columns: row.referenced_columns,
      },
    });
  }
  return model;
}

function sizeNote(table: TableModel) {
  if (table.rowEstimate === undefined) return 'Table size is unknown (not yet analyzed).';
  return `Table has about ${formatCount(table.rowEstimate)} rows (estimated from planner statistics).`;
}

// Small tables keep the finding visible under --include-contextual without failing the run.
function sizeGate(table: TableModel): Pick<DbFinding, 'contextualReason'> {
  if (table.rowEstimate === undefined || table.rowEstimate >= sizeGateRows) return {};
  return {
    contextualReason: `Table has about ${formatCount(table.rowEstimate)} rows (estimated), below the ${formatCount(sizeGateRows)}-row threshold.`,
  };
}

function leadingColumns(index: IndexModel, count: number) {
  return index.keys.slice(0, count).map((key) => key.column);
}

function servesLookupsOn(index: IndexModel, columns: readonly string[]) {
  if (index.usable === false || index.predicate || index.method !== 'btree' || index.keys.length < columns.length)
    return false;
  const leading = new Set(leadingColumns(index, columns.length));
  return columns.every((column) => leading.has(column));
}

function unindexedForeignKeys(model: SchemaModel) {
  const reserved = new Map<string, Set<string>>();
  for (const table of model.values()) {
    const names = reserved.get(table.schema) ?? new Set<string>();
    names.add(table.name);
    for (const index of table.indexes) names.add(index.name);
    reserved.set(table.schema, names);
  }
  const findings: DbFinding[] = [];
  for (const table of model.values()) {
    for (const foreignKey of table.foreignKeys) {
      if (table.indexes.some((index) => servesLookupsOn(index, foreignKey.columns))) continue;
      const names = reserved.get(table.schema) ?? new Set<string>();
      const fix = createIndexSql(table, foreignKey.columns, names);
      const columnList = foreignKey.columns.map((column) => `\`${column}\``).join(', ');
      findings.push({
        target: postgresTableKey(table.schema, table.name),
        ruleId: 'db-unindexed-foreign-key',
        message:
          `Foreign key \`${foreignKey.name}\` (${columnList}) references \`${foreignKey.references.table}\` and no ` +
          `index starts with it, so joins on it scan \`${table.name}\` and every delete or key update on the ` +
          `referenced table scans it too. Add \`${fix}\` ${sizeNote(table)}` +
          (table.partitioned ? partitionedBuildNote : ''),
        suggestion: fix,
        ...sizeGate(table),
      });
    }
  }
  return findings;
}

function isRemovable(index: IndexModel) {
  return index.usable !== false && !index.protected && !index.unique && !index.primary && !index.backsConstraint;
}

function dropIndexSql(table: TableModel, index: IndexModel) {
  return `DROP INDEX CONCURRENTLY ${qualified(table.schema, index.name)};`;
}

function unusedIndexes(model: SchemaModel, statsAgeDays: number | undefined) {
  const findings: DbFinding[] = [];
  for (const table of model.values()) {
    for (const index of table.indexes) {
      if (index.scans !== 0 || !isRemovable(index)) continue;
      const fix = dropIndexSql(table, index);
      const size = index.sizeBytes === undefined ? '' : ` It takes ${formatBytes(index.sizeBytes)} (measured) and`;
      const age = sinceEvent(statsAgeDays, 'statistics were reset');
      const finding: DbFinding = {
        target: postgresTableKey(table.schema, table.name),
        ruleId: 'db-unused-index',
        message:
          `Index \`${index.name}\` on \`${table.name}\` was scanned 0 times (measured) ${age} on this server; ` +
          `replicas keep their own counters and are not counted.${size || ' It'} slows every write to the table. ` +
          `If no replica uses it, drop it: \`${fix}\``,
        suggestion: fix,
      };
      if (statsAgeDays === undefined || statsAgeDays < minimumStatsAgeDays) {
        finding.contextualReason = `Statistics cover ${statsAgeDays === undefined ? 'an unknown period' : formatDays(statsAgeDays)}, less than ${minimumStatsAgeDays} days; weekly or monthly jobs may still use this index.`;
      }
      findings.push(finding);
    }
  }
  return findings;
}

function sameIndexKey(left: IndexKey, right: IndexKey) {
  return (
    (left.column ?? null) === (right.column ?? null) &&
    (left.expression ?? null) === (right.expression ?? null) &&
    (left.opclass ?? null) === (right.opclass ?? null) &&
    (left.direction ?? 'asc') === (right.direction ?? 'asc') &&
    (left.semantics ?? null) === (right.semantics ?? null)
  );
}

function isPrefix(shorter: IndexModel, longer: IndexModel) {
  return shorter.keys.every((key, position) => sameIndexKey(key, longer.keys[position]));
}

function describeKeys(index: IndexModel) {
  return index.keys.map((key) => `\`${key.column ?? key.expression}\``).join(', ');
}

// Returns [redundant, kept] or undefined. Identical indexes keep the one a constraint depends on.
function redundantPair(first: IndexModel, second: IndexModel): [IndexModel, IndexModel] | undefined {
  if ([first, second].some((index) => index.duplicateComparable === false || index.usable === false)) return;
  if (first.method !== second.method || (first.predicate ?? '') !== (second.predicate ?? '')) return;
  if (first.keys.length === second.keys.length) {
    if (!isPrefix(first, second)) return;
    if (isRemovable(second)) return [second, first];
    if (isRemovable(first)) return [first, second];
    return;
  }
  // Only btree serves lookups on a leading prefix.
  if (first.method !== 'btree') return;
  const [shorter, longer] = first.keys.length < second.keys.length ? [first, second] : [second, first];
  if (isRemovable(shorter) && isPrefix(shorter, longer)) return [shorter, longer];
}

function tableDuplicateIndexes(table: TableModel) {
  const findings: DbFinding[] = [];
  const reported = new Set<string>();
  for (const [position, first] of table.indexes.entries()) {
    for (let next = position + 1; next < table.indexes.length; next++) {
      const pair = redundantPair(first, table.indexes[next]);
      if (!pair || reported.has(pair[0].name)) continue;
      const [redundant, kept] = pair;
      reported.add(redundant.name);
      const fix = dropIndexSql(table, redundant);
      const relation = redundant.keys.length === kept.keys.length ? 'has the same keys as' : 'is a leading prefix of';
      findings.push({
        target: postgresTableKey(table.schema, table.name),
        ruleId: 'db-duplicate-index',
        message:
          `Index \`${redundant.name}\` (${describeKeys(redundant)}) ${relation} \`${kept.name}\` ` +
          `(${describeKeys(kept)}), which serves the same lookups, so it only slows writes. Drop it: \`${fix}\``,
        suggestion: fix,
      });
    }
  }
  return findings;
}

function duplicateIndexes(model: SchemaModel) {
  return Array.from(model.values()).flatMap(tableDuplicateIndexes);
}

function seqScanHeavyTables(model: SchemaModel, statsAgeDays: number | undefined) {
  const findings: DbFinding[] = [];
  for (const table of model.values()) {
    const { seqScan, seqTupRead, idxScan, liveTuples } = table;
    if (seqScan === undefined || seqTupRead === undefined || liveTuples === undefined) continue;
    if (liveTuples < sizeGateRows || seqScan <= (idxScan ?? 0)) continue;
    if (seqTupRead < heavyScanMultiple * liveTuples) continue;
    const period = sinceEvent(statsAgeDays, 'statistics were reset');
    findings.push({
      target: postgresTableKey(table.schema, table.name),
      ruleId: 'db-seq-scan-heavy-table',
      message:
        `\`${table.name}\` had ${formatCount(seqScan)} sequential scans reading ${formatCount(seqTupRead)} rows ` +
        `against ${formatCount(idxScan ?? 0)} index scans ${period} (measured counters), and holds about ` +
        `${formatCount(liveTuples)} live rows (estimated). Index the columns its frequent queries filter on; ` +
        'enable pg_stat_statements or pass `--queries` so `db` can name them.',
    });
  }
  return findings;
}

function postgresCatalogFindings(model: SchemaModel, { statsAgeDays }: { statsAgeDays?: number } = {}) {
  return [
    ...unindexedForeignKeys(model),
    ...unusedIndexes(model, statsAgeDays),
    ...duplicateIndexes(model),
    ...seqScanHeavyTables(model, statsAgeDays),
  ];
}

function buildMysqlModel({ tables = [], indexes = [], foreignKeys = [] }: MysqlCatalogRows): SchemaModel {
  const model: SchemaModel = new Map();
  for (const row of tables) {
    model.set(tableKey(row.schema_name, row.table_name), {
      schema: row.schema_name,
      name: row.table_name,
      rowEstimate: toNumber(row.row_estimate),
      sizeBytes: toNumber(row.size_bytes),
      columns: [],
      indexes: [],
      foreignKeys: [],
    });
  }
  for (const row of indexes) {
    const table = model.get(tableKey(row.schema_name, row.table_name));
    if (!table) continue;
    let index: IndexModel | undefined = table.indexes.find((candidate) => candidate.name === row.index_name);
    if (!index) {
      index = {
        name: row.index_name,
        keys: [],
        unique: Number(row.non_unique) === 0,
        primary: row.index_name === 'PRIMARY',
        method: String(row.index_type).toLowerCase(),
      };
      table.indexes.push(index);
    }
    const key: IndexKey = row.column_name ? { column: row.column_name } : { expression: row.expression ?? undefined };
    if (row.collation === 'D') key.direction = 'desc';
    index.keys.push(key);
  }
  // KEY_COLUMN_USAGE has one row per column, ordered by constraint and position.
  for (const row of foreignKeys) {
    const table = model.get(tableKey(row.schema_name, row.table_name));
    if (!table) continue;
    let foreignKey: ForeignKeyModel | undefined = table.foreignKeys.find(
      (candidate) => candidate.name === row.constraint_name,
    );
    if (!foreignKey) {
      foreignKey = {
        name: row.constraint_name,
        columns: [],
        references: { table: tableKey(row.referenced_schema, row.referenced_table), columns: [] },
      };
      table.foreignKeys.push(foreignKey);
    }
    foreignKey.columns.push(row.column_name);
    foreignKey.references.columns.push(row.referenced_column);
  }
  return model;
}

function mysqlQuote(identifier: string) {
  return '`' + String(identifier).replaceAll('`', '``') + '`';
}

function mysqlDropIndexSql(table: TableModel, indexName: string) {
  return `ALTER TABLE ${mysqlQuote(table.name)} DROP INDEX ${mysqlQuote(indexName)}, ALGORITHM=INPLACE, LOCK=NONE;`;
}

function removableMysqlIndex(model: SchemaModel, schema: string, tableName: string, indexName: string) {
  const table = model.get(tableKey(schema, tableName));
  const index = table?.indexes.find((candidate) => candidate.name === indexName);
  return table && index && !index.unique && !index.primary ? { table, index } : undefined;
}

// InnoDB needs an index that starts with a foreign key's columns, and its key checks are not
// counted as reads, so the only such index looks unused yet cannot be dropped (error 1553).
function backsForeignKeyAlone(table: TableModel, index: IndexModel) {
  const supports = (candidate: IndexModel, columns: readonly string[]) =>
    servesLookupsOn(candidate, columns) &&
    columns.every((column, position) => candidate.keys[position].column === column);
  return table.foreignKeys.some(
    (foreignKey) =>
      supports(index, foreignKey.columns) &&
      !table.indexes.some((other) => other !== index && supports(other, foreignKey.columns)),
  );
}

function mysqlUnusedIndexes(model: SchemaModel, rows: MysqlUnusedIndexRow[], uptimeDays: number | undefined) {
  const findings: DbFinding[] = [];
  for (const row of rows) {
    const found = removableMysqlIndex(model, row.schema_name, row.table_name, row.index_name);
    if (!found || backsForeignKeyAlone(found.table, found.index)) continue;
    const fix = mysqlDropIndexSql(found.table, found.index.name);
    const age = sinceEvent(uptimeDays, 'the server started');
    const finding: DbFinding = {
      target: tableKey(found.table.schema, found.table.name),
      ruleId: 'db-unused-index',
      message:
        `Index \`${found.index.name}\` on \`${found.table.name}\` had 0 reads (measured by performance_schema) ` +
        `${age}; replicas keep their own counters and are not counted. It slows every write to the table. ` +
        `If no replica uses it, drop it: \`${fix}\``,
      suggestion: fix,
    };
    if (uptimeDays === undefined || uptimeDays < minimumStatsAgeDays) {
      const period = uptimeDays === undefined ? 'an unknown period' : formatDays(uptimeDays);
      finding.contextualReason = `The server has run for ${period}, less than ${minimumStatsAgeDays} days; weekly or monthly jobs may still use this index.`;
    }
    findings.push(finding);
  }
  return findings;
}

function mysqlRedundantIndexes(model: SchemaModel, rows: MysqlRedundantIndexRow[]) {
  const findings: DbFinding[] = [];
  for (const row of rows) {
    const found = removableMysqlIndex(model, row.schema_name, row.table_name, row.redundant_index_name);
    if (!found || backsForeignKeyAlone(found.table, found.index)) continue;
    const fix = mysqlDropIndexSql(found.table, found.index.name);
    findings.push({
      target: tableKey(found.table.schema, found.table.name),
      ruleId: 'db-duplicate-index',
      message:
        `Index \`${row.redundant_index_name}\` (${row.redundant_index_columns}) is covered by ` +
        `\`${row.dominant_index_name}\` (${row.dominant_index_columns}), which serves the same lookups, so it ` +
        `only slows writes. Drop it: \`${fix}\``,
      suggestion: fix,
    });
  }
  return findings;
}

// InnoDB indexes foreign keys itself, so MySQL has no unindexed-FK check.
function mysqlCatalogFindings(
  model: SchemaModel,
  { unusedIndexes: unusedRows = [], redundantIndexes = [], uptimeDays }: MysqlFindingInputs = {},
) {
  return [...mysqlUnusedIndexes(model, unusedRows, uptimeDays), ...mysqlRedundantIndexes(model, redundantIndexes)];
}

export {
  buildMysqlModel,
  mysqlCatalogFindings,
  sizeGateRows,
  minimumStatsAgeDays,
  formatCount,
  sinceEvent,
  tableKey,
  postgresTableKey,
  createIndexSql,
  indexNamesInSchema,
  buildPostgresModel,
  postgresCatalogFindings,
};
