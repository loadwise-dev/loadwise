// The MySQL inspection of `loadwise perf db`: catalog reads, top statements and full-scan findings.
import * as checks from './checks.js';
import * as planEstimates from './plan-estimates.js';
import * as snapshot from './snapshot.js';
import { formatMs, roundTripInUnit } from './cli-format.js';
import { isMysqlSelect } from './mysql-catalog.js';
import { prepareMysqlChecks } from './sql-reading.js';
import { DbUsageError } from './drivers.js';
import { describeError } from './redact.js';
import type { RelationalGateway } from '../types/db-connection.js';
import type { MysqlRedundantIndexRow, MysqlUnusedIndexRow, DbFinding, SchemaModel } from '../types/db-model.js';
import type { PlanDocument } from '../types/db-plan.js';
import type { MysqlFullScan, SourceLocation } from '../types/db-plan-findings.js';
import type { InspectContext, InspectionWithoutNotes, ServerInfoRow } from '../types/db-cli.js';

interface MysqlTopStatementRow {
  digest_text: string | null;
  sample_text: string | null;
  calls: number | string;
  mean_ms: number | string;
}

interface MysqlScanRequest {
  sql: string;
  subject: string;
  location?: SourceLocation;
  model: SchemaModel;
}

interface OptionalRead {
  id: string;
  // Receives the redacted error and returns the note to print.
  note: (reason: string) => string;
  params?: readonly unknown[];
}

// MySQL 8.0.13 added information_schema.STATISTICS.EXPRESSION, which the mandatory index read selects.
const minimumMysqlVersion = [8, 0, 13];

function addNote(notes: string[], note: string) {
  if (!notes.includes(note)) notes.push(note);
}

async function readOptional<Row>(
  gateway: RelationalGateway,
  context: InspectContext,
  { id, note, params }: OptionalRead,
): Promise<Row[]> {
  try {
    return await gateway.catalog<Row>(id, params);
  } catch (error) {
    addNote(context.notes, note(describeError(error, context.redact)));
    return [];
  }
}

function performanceSchemaNote(reason: string) {
  return `performance_schema or the sys schema could not be read (${reason}), so index usage is not reported.`;
}

function topStatementsNote(reason: string) {
  return `performance_schema statement digests could not be read (${reason}), so slow statements are not listed.`;
}

function isOlderThanMinimum(version: readonly number[]) {
  for (const [position, minimum] of minimumMysqlVersion.entries()) {
    if (version[position] !== minimum) return version[position] < minimum;
  }
  return false;
}

// MariaDB reports its own numbering (10.11.6-MariaDB) and has no STATISTICS.EXPRESSION column.
function isUnsupportedServer(version: string) {
  if (/mariadb/i.test(version)) return true;
  const parts = /^(\d+)\.(\d+)\.(\d+)/.exec(version);
  return parts !== null && isOlderThanMinimum(parts.slice(1).map(Number));
}

function unsupportedServerReason(version: string) {
  if (!isUnsupportedServer(version)) return;
  return `perf db needs MySQL ${minimumMysqlVersion.join('.')} or newer; this server reports version ${version}.`;
}

function mysqlScanFinding({
  subject,
  location,
  scan,
  queryCost,
}: {
  subject: string;
  location?: SourceLocation;
  scan: MysqlFullScan;
  queryCost?: number;
}): DbFinding {
  const rows = scan.rowsPerScan ?? scan.table.rowEstimate;
  const cost = queryCost === undefined ? '' : `; query cost ${checks.formatCount(queryCost)}, estimated`;
  return {
    ...(location ?? { target: checks.tableKey(scan.table.schema, scan.table.name) }),
    ruleId: 'db-slow-query-plan',
    message:
      `${subject} reads \`${scan.table.name}\` with a full table scan (about ${checks.formatCount(rows)} rows per ` +
      `scan, estimated${cost}). Index the columns in its WHERE clause with ` +
      '`ALTER TABLE ... ADD INDEX ..., ALGORITHM=INPLACE, LOCK=NONE`. MySQL has no transactional DDL, so `db` ' +
      'cannot measure the gain before you add it.',
  };
}

function mysqlPlanFindings(plan: PlanDocument, { sql, subject, location, model }: MysqlScanRequest): DbFinding[] {
  const { scans, operators, queryCost } = planEstimates.mysqlFullScans(plan, model, sql);
  return [
    ...scans.map((scan) => mysqlScanFinding({ subject, location, scan, queryCost })),
    ...operators.map(({ kind, estimatedRows, cost }) => {
      const costNote = cost === undefined ? '' : ` (planner sort cost ${checks.formatCount(cost)})`;
      return {
        ...(location ?? { target: 'mysql-explain' }),
        ruleId: 'db-slow-query-plan',
        message: `${subject} plans a MySQL ${kind} for an input estimated at up to ${checks.formatCount(estimatedRows)} rows${costNote}. Review the filtering and ordering or grouping keys, then compare EXPLAIN plans before changing indexes.`,
      };
    }),
  ];
}

export async function inspectMysql(
  gateway: RelationalGateway,
  context: InspectContext,
): Promise<InspectionWithoutNotes> {
  const { options, notes } = context;
  if (options.analyze) notes.push('--analyze is ignored on MySQL: EXPLAIN ANALYZE executes the statement.');
  const [info] = await gateway.catalog<ServerInfoRow>('serverInfo');
  const unsupported = unsupportedServerReason(String(info?.version ?? ''));
  if (unsupported) throw new DbUsageError(unsupported);
  await gateway.open();
  const [uptime] = await readOptional<{ uptime_seconds: number | string }>(gateway, context, {
    id: 'uptime',
    note: performanceSchemaNote,
  });
  const uptimeDays = uptime ? Number(uptime.uptime_seconds) / 86_400 : undefined;
  const model = checks.buildMysqlModel({
    tables: await gateway.catalog('tables'),
    // loadwise-reviewed serial-awaits-in-literal -- These gateway reads share one connection and its transaction guard, so they must run one after another.
    indexes: await gateway.catalog('indexes'),
    foreignKeys: await gateway.catalog('foreignKeys'),
  });
  const findings = checks.mysqlCatalogFindings(model, {
    uptimeDays,
    unusedIndexes: await readOptional<MysqlUnusedIndexRow>(gateway, context, {
      id: 'unusedIndexes',
      note: performanceSchemaNote,
    }),
    // loadwise-reviewed serial-awaits-in-literal -- These gateway reads share one connection and its transaction guard, so they must run one after another.
    redundantIndexes: await readOptional<MysqlRedundantIndexRow>(gateway, context, {
      id: 'redundantIndexes',
      note: performanceSchemaNote,
    }),
  });
  const top = await readOptional<MysqlTopStatementRow>(gateway, context, {
    id: 'topStatements',
    note: topStatementsNote,
    params: [options.top],
  });
  let unexplained = 0;
  prepareMysqlChecks(top.flatMap((row) => [row.digest_text ?? '', row.sample_text ?? '']));
  for (const row of top) {
    // Only the normalized digest is printed; the sample text may hold literals and is used for
    // EXPLAIN only.
    const digestText = row.digest_text ?? '';
    const sampleText = row.sample_text ?? '';
    if (!isMysqlSelect(digestText) || !isMysqlSelect(sampleText)) continue;
    const subject =
      `\`${planEstimates.describeQuery(digestText)}\` (${checks.formatCount(Number(row.calls))} calls, mean ` +
      `${formatMs(row.mean_ms)} ms measured by performance_schema)`;
    let plan: PlanDocument;
    try {
      plan = await gateway.explain(sampleText);
    } catch {
      // Sampled statements are expected to be refused or fail sometimes; only the count is printed,
      // because the sample text may hold literals.
      unexplained += 1;
      continue;
    }
    findings.push(...mysqlPlanFindings(plan, { sql: sampleText, subject, model }));
  }
  if (unexplained)
    notes.push(`${unexplained} statement(s) from performance_schema could not be explained and were skipped.`);
  for (const query of context.queries) {
    const location: SourceLocation = { file: query.file, line: query.line, column: query.column };
    let plan: PlanDocument;
    try {
      plan = await gateway.explain(query.sql);
    } catch (error) {
      notes.push(`${query.file}:${query.line} could not be explained (${describeError(error, context.redact)}).`);
      continue;
    }
    findings.push(...mysqlPlanFindings(plan, { sql: query.sql, subject: 'This query', location, model }));
  }
  return {
    serverVersion: info.version,
    statsAgeDays: uptimeDays,
    findings,
    tables: snapshot.snapshotTables(model),
    roundTrip: await roundTripInUnit(gateway),
  };
}
