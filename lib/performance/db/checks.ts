import { requestEngineScan } from '../../shared/system/engine-scan.js';
import { quoteIdent } from './pg-catalog.js';
import type {
  DbFinding,
  ForeignKeyModel,
  IndexKey,
  IndexModel,
  MysqlCatalogRows,
  MysqlFindingInputs,
  PgIndexRow,
  PgTableRow,
  PostgresCatalogRows,
  SchemaModel,
  TableModel,
} from '../types/db-model.js';

// Below this many rows a scan is cheap, so size-dependent findings become contextual. Named for
// design 2.4 and 4.4.
const sizeGateRows = 10_000;
const maxIdentifierLength = 63;

function formatCount(value: number) {
  return Math.round(value).toLocaleString('en-US');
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

// Send one ordered catalog per database, keeping live connection state in the driver.
export function inspectCatalog(document: object) {
  const answer = requestEngineScan<DbFinding[]>('evidence', 'catalog', { operation: 'catalog', document }, 'session');
  if ('error' in answer) throw new TypeError(answer.error);
  return answer.result;
}

function postgresCatalogFindings(model: SchemaModel, { statsAgeDays }: { statsAgeDays?: number } = {}) {
  return inspectCatalog({ engine: 'postgres', tables: Object.fromEntries(model), statsAgeDays });
}

function tableEntries<Entry>(tables: Map<TableModel, Map<string, Entry>>, table: TableModel) {
  let entries = tables.get(table);
  if (!entries) {
    entries = new Map<string, Entry>();
    tables.set(table, entries);
  }
  return entries;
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
  const indexesByTable = new Map<TableModel, Map<string, IndexModel>>();
  for (const row of indexes) {
    const table = model.get(tableKey(row.schema_name, row.table_name));
    if (!table) continue;
    const byName = tableEntries(indexesByTable, table);
    let index = byName.get(row.index_name);
    if (!index) {
      index = {
        name: row.index_name,
        keys: [],
        unique: Number(row.non_unique) === 0,
        primary: row.index_name === 'PRIMARY',
        method: String(row.index_type).toLowerCase(),
      };
      byName.set(row.index_name, index);
      table.indexes.push(index);
    }
    const key: IndexKey = row.column_name ? { column: row.column_name } : { expression: row.expression ?? undefined };
    if (row.collation === 'D') key.direction = 'desc';
    index.keys.push(key);
  }
  // KEY_COLUMN_USAGE has one row per column, ordered by constraint and position.
  const foreignKeysByTable = new Map<TableModel, Map<string, ForeignKeyModel>>();
  for (const row of foreignKeys) {
    const table = model.get(tableKey(row.schema_name, row.table_name));
    if (!table) continue;
    const byName = tableEntries(foreignKeysByTable, table);
    let foreignKey = byName.get(row.constraint_name);
    if (!foreignKey) {
      foreignKey = {
        name: row.constraint_name,
        columns: [],
        references: { table: tableKey(row.referenced_schema, row.referenced_table), columns: [] },
      };
      byName.set(row.constraint_name, foreignKey);
      table.foreignKeys.push(foreignKey);
    }
    foreignKey.columns.push(row.column_name);
    foreignKey.references.columns.push(row.referenced_column);
  }
  return model;
}

function mysqlCatalogFindings(
  model: SchemaModel,
  { unusedIndexes, redundantIndexes, uptimeDays }: MysqlFindingInputs = {},
) {
  return inspectCatalog({
    engine: 'mysql',
    tables: Object.fromEntries(model),
    unusedIndexes,
    redundantIndexes,
    uptimeDays,
  });
}

export {
  buildMysqlModel,
  mysqlCatalogFindings,
  sizeGateRows,
  formatCount,
  sinceEvent,
  tableKey,
  postgresTableKey,
  createIndexSql,
  indexNamesInSchema,
  buildPostgresModel,
  postgresCatalogFindings,
};
