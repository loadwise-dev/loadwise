import fs from 'node:fs';
import { parseArgs } from 'node:util';
import * as drivers from './drivers.js';
import { describeError, createRedactor } from './redact.js';
import { createGateway, GatewayRefusal } from './gateway.js';
import * as checks from './checks.js';
import * as planEstimates from './plan-estimates.js';
import * as hypopg from './hypopg.js';
import * as measure from './measure.js';
import * as snapshot from './snapshot.js';
import { inspectSqlite, SqliteReadError } from './sqlite-plan.js';
import { formatImpact } from '../../shared/reporting/impact-text.js';
import { assignLineFindingIds } from '../../shared/reporting/finding-ids.js';
import { findingLabel } from '../../shared/reporting/finding-text.js';
import { engineBinary } from '../../shared/system/go-binary.js';
import { terminalPrinter, terminalSafe } from '../../shared/system/terminal-safe.js';
import type { Finding } from '../../shared/types.js';
import type {
  DbAdapter,
  DbConnection,
  DbEngine,
  MongoAdapter,
  Redactor,
  RelationalGateway,
  SignalSource,
} from '../types/db-connection.js';
import type { DbFinding, ExtensionRow, SchemaModel } from '../types/db-model.js';
import type { PlanDocument } from '../types/db-plan.js';
import type { HypotheticalResult, Measurement, SeqScanCandidate, SourceLocation } from '../types/db-plan-findings.js';
import type { RoundTrip } from '../types/db-snapshot.js';
import * as parser from '../sql/pg-parser.js';
import { hiddenFindingsLine, printFindingSections } from '../../shared/reporting/needs-review.js';
import { parseMysqlStatements } from '../sql/mysql-tokens.js';
import { isMysqlSelect } from './mysql-catalog.js';
import { minimumGenericPlanVersion } from './pg-catalog.js';
import { inspectPlan } from '../evidence/plans.js';
import { createMongoGateway, inspectMongo } from './mongo.js';
import { dmlStart, formatMs, roundTripInUnit } from './cli-format.js';
import { inspectMysql } from './cli-mysql.js';
import type {
  DbOptions,
  DbQuery,
  Inspection,
  InspectContext,
  InspectionWithoutNotes,
  ServerInfoRow,
} from '../types/db-cli.js';

const usage = `Usage: loadwise perf db [options]

Database inspection is read-only by default. For a server connection, set DATABASE_URL (or the variable named
by --url-env) or provide DB_HOST, DB_PORT, DB_USER|DB_USERNAME, DB_PASSWORD and DB_NAME|DB_DATABASE.
Loadwise uses the project's own pg, mysql2 or mongodb package. For MySQL without TLS,
DB_ALLOW_PUBLIC_KEY_RETRIEVAL=1 lets mysql2 fetch the server's public key (a man-in-the-middle can then read the
password); prefer TLS.

Options:
  --url-env NAME              Variable holding the connection URL (default DATABASE_URL)
  --env-file FILE             Read the variables from FILE only, without loading it into the environment
  --engine postgres|mysql|mongo|sqlite
                              Needed with DB_HOST-style variables when DB_PORT is not the engine default
  --schema-snapshot FILE      Write a version 1 schema snapshot for --schema
  --top N                     Slowest statements to explain (default 20)
  --queries FILE              Concrete SELECT statements to explain
  --sqlite-file FILE          Existing local database for --engine sqlite and --queries (query plans only)
  --analyze                   PostgreSQL only. Run EXPLAIN ANALYZE on --queries SELECTs in read-only transactions
                              and roll each one back.
  --measure --i-understand-this-locks-tables
                              Use only on PostgreSQL staging. Build each suggested index in a read-write transaction
                              and time the queries. Writes to the table are blocked until rollback.
  --runs N                    EXPLAIN ANALYZE runs per side for --measure (default 5)
  --all-findings              Show lower-confidence findings held back by default (alias: --include-contextual)
  --ignore RULE               Skip a rule (repeatable)
  --json                      Print JSON`;

const engines = new Set(['postgres', 'mysql', 'mongo']);
const defaultTop = 20;
const defaultRuns = 5;
const maxTop = 1000;
const maxRuns = 50;

class CliUsageError extends Error {}

interface QueryLoad {
  queries: DbQuery[];
  notes: string[];
}

interface PostgresContext extends InspectContext {
  model: SchemaModel;
  extensions: ExtensionRow[];
  versionNum: number;
  hasHypopg: boolean;
}

interface PgTopStatementRow {
  query: string | null;
  calls: number | string;
  mean_exec_time: number | string;
}

interface DbResult {
  engine: DbEngine | 'sqlite';
  serverVersion: string;
  roundTrip?: RoundTrip;
  statsAgeDays?: number;
  findings: Finding[];
  contextualCount: number;
  notes: string[];
}

interface DbDependencies {
  env: Record<string, string | undefined>;
  cwd: string;
  stdout: (line: string) => unknown;
  stderr: (line: string) => unknown;
  loadDriver: typeof drivers.loadDriver;
  connect: typeof drivers.connect;
  signals: SignalSource;
  exit: (code: number) => unknown;
}

interface PlanRequest {
  query: DbQuery;
  candidate: SeqScanCandidate;
}

function readArguments(argv: string[]) {
  try {
    return parseArgs({
      args: argv,
      allowPositionals: true,
      strict: true,
      options: {
        'url-env': { type: 'string' },
        'env-file': { type: 'string' },
        engine: { type: 'string' },
        'sqlite-file': { type: 'string' },
        'schema-snapshot': { type: 'string' },
        top: { type: 'string' },
        queries: { type: 'string' },
        analyze: { type: 'boolean' },
        measure: { type: 'boolean' },
        'i-understand-this-locks-tables': { type: 'boolean' },
        runs: { type: 'string' },
        'include-contextual': { type: 'boolean' },
        ignore: { type: 'string', multiple: true },
        json: { type: 'boolean' },
        help: { type: 'boolean', short: 'h' },
      },
    });
  } catch {
    // The parser's message can quote the argument, which might be a pasted URL.
    throw new CliUsageError('Unknown or incomplete option for db. Run `loadwise perf db --help`.');
  }
}

function isDbEngine(value: string): value is DbEngine {
  return engines.has(value);
}

function parseOptions(argv: string[]): DbOptions {
  const { values, positionals } = readArguments(argv);
  if (positionals.length) {
    const looksLikeUrl = positionals.some((value) => /^[a-z][a-z0-9+.-]*:\/\//i.test(value) || value.includes('@'));
    throw new CliUsageError(
      looksLikeUrl
        ? 'db never takes a connection URL as an argument; pass the variable name: --url-env NAME.'
        : 'db takes no positional arguments. Run `loadwise perf db --help`.',
    );
  }
  if (values.engine !== undefined && values.engine !== 'sqlite' && !isDbEngine(values.engine)) {
    throw new CliUsageError('--engine must be postgres, mysql, mongo or sqlite.');
  }
  if (values['sqlite-file'] !== undefined && values.engine !== 'sqlite')
    throw new CliUsageError('--sqlite-file requires --engine sqlite.');
  if (values.measure && !values.queries) throw new CliUsageError('--measure needs --queries with concrete SELECTs.');
  if (values.analyze && !values.queries) throw new CliUsageError('--analyze needs --queries with concrete SELECTs.');
  return {
    ...values,
    engine: values.engine,
    top: positiveInteger(values.top, defaultTop, maxTop, '--top'),
    runs: positiveInteger(values.runs, defaultRuns, maxRuns, '--runs'),
    ignore: new Set(values.ignore ?? []),
  };
}

function positiveInteger(text: string | undefined, fallback: number, maximum: number, flag: string) {
  if (text === undefined) return fallback;
  const value = Number(text);
  if (!Number.isSafeInteger(value) || value < 1 || value > maximum) {
    throw new CliUsageError(`${flag} must be a whole number from 1 to ${maximum}.`);
  }
  return value;
}

async function readQueries(filename: string, engine: DbEngine): Promise<QueryLoad> {
  let text: string;
  try {
    text = await fs.promises.readFile(filename, 'utf8');
  } catch {
    throw new CliUsageError('Could not read the --queries file.');
  }
  const notes: string[] = [];
  const queries: DbQuery[] = [];
  if (engine === 'mongo') throw new CliUsageError('--queries supports PostgreSQL and MySQL.');
  if (engine === 'postgres') {
    await parser.ensureLoaded();
    for (const statement of parser.parseStatements(text)) {
      if (statement.error) notes.push(`${filename}:${statement.line} does not parse and was skipped.`);
      else if (statement.kind !== 'SelectStmt')
        notes.push(`${filename}:${statement.line} is not a SELECT and was skipped.`);
      else queries.push({ sql: statement.text, file: filename, line: statement.line, column: statement.column });
    }
  } else {
    for (const statement of parseMysqlStatements(text)) {
      if (isMysqlSelect(statement.text)) {
        queries.push({ sql: statement.text, file: filename, line: statement.line, column: statement.column });
      } else notes.push(`${filename}:${statement.line} is not a SELECT and was skipped.`);
    }
  }
  return { queries, notes };
}

function dedupe(findings: DbFinding[]) {
  const seen = new Set<string>();
  return findings.filter((finding) => {
    const key = [
      finding.target ?? `${finding.file}:${finding.line}:${finding.column}`,
      finding.ruleId,
      finding.suggestion ?? finding.message,
    ].join('\0');
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

// A HypoPG failure (privileges, an old version) downgrades to an unvalidated suggestion with one
// note.
async function tryHypothetical(
  gateway: RelationalGateway,
  context: PostgresContext,
  request: { sql: string; generic: boolean; candidate: SeqScanCandidate },
): Promise<HypotheticalResult | undefined> {
  if (!context.hasHypopg) return;
  try {
    return await hypopg.evaluateHypotheticalIndex(gateway, request);
  } catch (error) {
    context.hasHypopg = false;
    context.notes.push(
      `HypoPG could not be used (${describeError(error, context.redact)}); suggestions are not validated.`,
    );
  }
}

async function topStatementFindings(gateway: RelationalGateway, context: PostgresContext) {
  const { model, extensions, versionNum, options, notes } = context;
  if (!extensions.some((row) => row.name === 'pg_stat_statements')) {
    notes.push(
      'pg_stat_statements is not installed in this database, so slow statements are not listed. On staging, add it ' +
        'to shared_preload_libraries and run `CREATE EXTENSION pg_stat_statements;`.',
    );
    return [];
  }
  if (versionNum < minimumGenericPlanVersion) {
    notes.push('Slow statements are not explained: EXPLAIN (GENERIC_PLAN) needs PostgreSQL 16 or newer.');
    return [];
  }
  let rows: PgTopStatementRow[];
  try {
    rows = await gateway.catalog<PgTopStatementRow>('topStatements', [options.top]);
  } catch (error) {
    notes.push(`pg_stat_statements could not be read (${describeError(error, context.redact)}).`);
    return [];
  }
  const findings: DbFinding[] = [];
  let unexplained = 0;
  for (const row of rows) {
    // Utility statements (ALTER USER ...) are never explained or printed.
    if (!row.query || !dmlStart.test(row.query)) continue;
    let plan: PlanDocument;
    try {
      plan = await gateway.explain(row.query, { generic: true });
    } catch {
      unexplained += 1;
      continue;
    }
    const subject =
      `\`${planEstimates.describeQuery(row.query)}\` (${checks.formatCount(Number(row.calls))} calls, mean ` +
      `${formatMs(row.mean_exec_time)} ms measured by pg_stat_statements)`;
    for (const candidate of planEstimates.seqScanCandidates(plan, model)) {
      const taken = checks.indexNamesInSchema(model, candidate.table.schema);
      const fix = checks.createIndexSql(candidate.table, candidate.columns, taken);
      const hypothetical = await tryHypothetical(gateway, context, { sql: row.query, generic: true, candidate });
      findings.push(planEstimates.planFinding({ subject, candidate, fix, hypothetical }));
    }
  }
  if (unexplained)
    notes.push(`${unexplained} statement(s) from pg_stat_statements could not be explained and were skipped.`);
  return findings;
}

async function measureQuery(
  gateway: RelationalGateway,
  context: InspectContext,
  { query, candidate }: PlanRequest,
): Promise<Measurement | undefined> {
  const refusal = measure.tableRefusal(candidate.table);
  if (refusal) {
    context.notes.push(refusal);
    return;
  }
  context.stderr(measure.lockWarning(candidate.table));
  const indexName = context.nextIndexName();
  context.measuredIndexNames.push(indexName);
  return measure.measureCandidate(gateway, { sql: query.sql, candidate, runs: context.options.runs, indexName });
}

// A failed measurement, such as a lock timeout, costs the measurements only: the findings are kept.
function noteStoppedMeasuring(error: unknown, query: DbQuery, context: InspectContext): void {
  if (error instanceof GatewayRefusal) throw error;
  context.notes.push(
    `Measuring stopped at ${query.file}:${query.line} (${describeError(error, context.redact)}); ` +
      'the remaining findings are not measured.',
  );
}

function analyzeFindings(query: DbQuery, plan: PlanDocument): DbFinding[] {
  return inspectPlan(plan).findings.map((finding) => ({
    file: query.file,
    line: query.line,
    column: query.column,
    ruleId: finding.ruleId,
    message: finding.message + ' (EXPLAIN ANALYZE, measured, rolled back)',
  }));
}

async function postgresQueryFindings(gateway: RelationalGateway, context: PostgresContext, queries: DbQuery[]) {
  const { model, options, notes } = context;
  const findings: DbFinding[] = [];
  let measuring = options.measure;
  for (const query of queries) {
    const location: SourceLocation = { file: query.file, line: query.line, column: query.column };
    let plan: PlanDocument;
    try {
      if (options.analyze || options.measure) {
        findings.push(...analyzeFindings(query, await gateway.explain(query.sql, { analyze: true })));
      }
      plan = await gateway.explain(query.sql);
    } catch (error) {
      if (error instanceof GatewayRefusal) throw error;
      notes.push(`${query.file}:${query.line} could not be explained (${describeError(error, context.redact)}).`);
      continue;
    }
    for (const candidate of planEstimates.seqScanCandidates(plan, model)) {
      const taken = checks.indexNamesInSchema(model, candidate.table.schema);
      const fix = checks.createIndexSql(candidate.table, candidate.columns, taken);
      const hypothetical = await tryHypothetical(gateway, context, { sql: query.sql, generic: false, candidate });
      let measured: Measurement | undefined;
      try {
        if (measuring) measured = await measureQuery(gateway, context, { query, candidate });
      } catch (error) {
        noteStoppedMeasuring(error, query, context);
        measuring = false;
      }
      const finding = planEstimates.planFinding({
        subject: 'This query',
        location,
        candidate,
        fix,
        hypothetical,
        measured: measured?.impact,
      });
      if (measured) finding.measurement = measure.describeMeasurement(measured);
      findings.push(finding);
    }
  }
  return findings;
}

async function inspectPostgres(gateway: RelationalGateway, context: InspectContext): Promise<InspectionWithoutNotes> {
  const { options, notes } = context;
  await gateway.open();
  const [info] = await gateway.catalog<ServerInfoRow>('serverInfo');
  if (options.measure) {
    const reasons = measure.serverRefusals({ databaseName: info.database_name, inRecovery: info.in_recovery });
    if (reasons.length) throw new measure.MeasureRefusal(reasons.join(' '));
  }
  const extensions = await gateway.catalog<ExtensionRow>('extensions');
  const [age] = await gateway.catalog<{ stats_age_days: number | string }>('statsAge');
  const statsAgeDays = age ? Number(age.stats_age_days) : undefined;
  const model = checks.buildPostgresModel({
    tables: await gateway.catalog('tables'),
    // loadwise-reviewed serial-awaits-in-literal -- gateway.catalog runs each read in its own transaction on one shared connection, so overlapping them would interleave those transactions.
    columns: await gateway.catalog('columns'),
    indexes: await gateway.catalog('indexes'),
    foreignKeys: await gateway.catalog('foreignKeys'),
  });
  const hasHypopg = hypopg.hypopgAvailable(extensions);
  if (!hasHypopg) notes.push(hypopg.missingNote);
  const shared: PostgresContext = { ...context, model, extensions, versionNum: Number(info.version_num), hasHypopg };
  const findings = [
    ...checks.postgresCatalogFindings(model, { statsAgeDays }),
    ...(await topStatementFindings(gateway, shared)),
    ...(await postgresQueryFindings(gateway, shared, context.queries)),
  ];
  await measure.assertNoIndexesLeft(gateway, context.measuredIndexNames);
  return {
    serverVersion: info.version,
    statsAgeDays,
    findings,
    tables: snapshot.snapshotTables(model),
    roundTrip: await roundTripInUnit(gateway),
  };
}

async function inspectMongoEngine(adapter: MongoAdapter): Promise<Inspection> {
  const gateway = createMongoGateway(adapter);
  const result = await inspectMongo(gateway);
  const roundTrip = await snapshot.measureRoundTrip(() => gateway.command<unknown>({ ping: 1 }));
  return { ...result, roundTrip };
}

function findingLocation(finding: Finding) {
  return finding.target ? `db:${finding.target}` : `${finding.file}:${finding.line}:${finding.column}`;
}

function redactFinding(finding: Finding, redact: Redactor): Finding {
  const safe: Finding = { ...finding, message: redact(finding.message) };
  for (const field of ['target', 'file', 'suggestion', 'measurement', 'contextualReason'] as const) {
    if (typeof finding[field] === 'string') safe[field] = redact(finding[field]);
  }
  return safe;
}

function printText(write: (line: string) => unknown, result: DbResult, options: DbOptions) {
  printFindingSections(
    result.findings,
    options['include-contextual'],
    (shown) => {
      for (const finding of shown) {
        const reason = finding.contextualReason ? ` (${finding.contextualReason})` : '';
        write(`${findingLocation(finding)} ${findingLabel(finding)} ${finding.message}${reason}`);
        const impact = formatImpact(finding.impact);
        if (impact) write('  ' + impact);
        if (finding.measurement) write(`  Measured: ${finding.measurement}.`);
      }
    },
    write,
  );
  for (const note of result.notes) write('Note: ' + note);
  const roundTrip = result.roundTrip
    ? ` Round trip ${formatMs(result.roundTrip.medianMs)} ms measured from this host (median of ` +
      `${result.roundTrip.runs}); the app server's latency can differ.`
    : '';
  write(`${result.engine} ${result.serverVersion}: ${result.findings.length} finding(s).${roundTrip}`);
  if (result.contextualCount && !options['include-contextual']) {
    write(hiddenFindingsLine(result.contextualCount, { triage: false }));
  }
}

function defaultDependencies(): DbDependencies {
  return {
    env: process.env,
    cwd: process.cwd(),
    stdout: (line: string) => process.stdout.write(line + '\n'),
    stderr: (line: string) => process.stderr.write(line + '\n'),
    loadDriver: drivers.loadDriver,
    connect: drivers.connect,
    signals: process,
    exit: process.exit,
  };
}

async function inspect(
  adapter: DbAdapter,
  connection: DbConnection,
  options: DbOptions,
  dependencies: DbDependencies,
  queries: DbQuery[],
): Promise<Inspection> {
  const context: InspectContext = {
    options,
    queries,
    notes: [],
    redact: connection.redact,
    stderr: (line: string) => dependencies.stderr(terminalSafe(connection.redact(line))),
    measuredIndexNames: [],
    nextIndexName: measure.createIndexNamer(),
  };
  if (adapter.engine === 'mongo') return inspectMongoEngine(adapter);
  const gateway = createGateway(adapter, {
    allowAnalyze: Boolean(options.analyze || options.measure),
    allowMeasure: Boolean(options.measure),
    signals: dependencies.signals,
    exit: dependencies.exit,
  });
  const inspected = await (connection.engine === 'postgres' ? inspectPostgres : inspectMysql)(gateway, context);
  return { ...inspected, notes: context.notes };
}

async function executeSqlite(options: DbOptions, dependencies: DbDependencies): Promise<number> {
  if (!options['sqlite-file'] || !options.queries)
    throw new CliUsageError('--engine sqlite needs --sqlite-file and --queries.');
  if (options.analyze || options.measure || options['schema-snapshot'] || options['url-env'] || options['env-file'])
    throw new CliUsageError('SQLite only supports read-only query plans from a local database file.');
  const inspected = await inspectSqlite(dependencies.cwd, options['sqlite-file'], options.queries);
  const result = {
    ...inspected,
    engine: 'sqlite' as const,
    contextualCount: 0,
    findings: assignLineFindingIds(dedupe(inspected.findings), dependencies.cwd).filter(
      (finding) => !options.ignore.has(finding.ruleId),
    ),
  };
  if (options.json) dependencies.stdout(JSON.stringify(result, null, 2));
  else {
    const write = terminalPrinter(dependencies.stdout);
    for (const plan of result.plans)
      for (const detail of plan.details) write(`${options.queries}:${plan.line} ${detail}`);
    printText(write, result, options);
  }
  return result.findings.length ? 1 : 0;
}

async function execute(argv: string[], dependencies: DbDependencies): Promise<number> {
  const options = parseOptions(argv);
  if (options.help) {
    dependencies.stdout(usage);
    return 0;
  }
  if (options.engine === 'sqlite') return executeSqlite(options, dependencies);
  const connection = drivers.resolveConnection({
    env: dependencies.env,
    urlEnv: options['url-env'],
    envFile: options['env-file'],
    engine: options.engine,
  });
  try {
    return await executeWithConnection(options, connection, dependencies);
  } catch (error) {
    const failure: object = Object(error);
    if (Object.isExtensible(failure)) throw Object.assign(failure, { redact: connection.redact });
    const wrapped = new Error(error instanceof Error ? error.message : String(error), { cause: error });
    throw Object.assign(wrapped, { redact: connection.redact });
  }
}

async function executeWithConnection(
  options: DbOptions,
  connection: DbConnection,
  dependencies: DbDependencies,
): Promise<number> {
  if (options.measure) {
    const reasons = measure.preconnectRefusals({
      engine: connection.engine,
      confirmed: options['i-understand-this-locks-tables'],
      envVarNames: connection.envVarNames,
      databaseName: connection.databaseName,
    });
    if (reasons.length) throw new measure.MeasureRefusal(reasons.join(' '));
  }
  const loaded: QueryLoad = options.queries
    ? await readQueries(options.queries, connection.engine)
    : { queries: [], notes: [] };
  // Fail before loading a project driver or opening a connection.
  engineBinary();
  const driver = dependencies.loadDriver(connection.engine, drivers.findProjectRoot(dependencies.cwd));
  const adapter = await dependencies.connect(driver, connection);
  let inspected: Inspection;
  try {
    inspected = await inspect(adapter, connection, options, dependencies, loaded.queries);
  } catch (error) {
    await adapter.destroy().catch(() => {});
    throw error;
  }
  try {
    await adapter.close();
  } catch {
    // Keep the completed inspection but never include untrusted driver diagnostics in the report.
    await adapter.destroy().catch(() => {});
    inspected.notes.push('The inspection finished, but the database driver could not confirm connection closure.');
  }
  if (options['schema-snapshot']) {
    snapshot.writeSnapshot(
      options['schema-snapshot'],
      snapshot.buildSnapshot({ dialect: connection.engine, ...inspected }),
    );
  }
  // Table findings hash their target; findings from --queries hash their file and line text.
  const identified = assignLineFindingIds(dedupe(inspected.findings), drivers.findProjectRoot(dependencies.cwd));
  const all = identified.filter((finding: Finding) => !options.ignore.has(finding.ruleId));
  const shown = options['include-contextual'] ? all : all.filter((finding: Finding) => !finding.contextualReason);
  const result: DbResult = {
    engine: connection.engine,
    serverVersion: connection.redact(inspected.serverVersion),
    roundTrip: inspected.roundTrip,
    statsAgeDays: inspected.statsAgeDays,
    findings: shown.map((finding) => redactFinding(finding, connection.redact)),
    contextualCount: all.length - all.filter((finding: Finding) => !finding.contextualReason).length,
    notes: [...loaded.notes, ...inspected.notes].map(connection.redact),
  };
  if (options.json) dependencies.stdout(JSON.stringify(result, null, 2));
  else printText(terminalPrinter(dependencies.stdout), result, options);
  return shown.some((finding: Finding) => !finding.contextualReason) ? 1 : 0;
}

function hasRedactor(error: unknown): error is { redact: Redactor } {
  return typeof error === 'object' && error !== null && 'redact' in error && typeof error.redact === 'function';
}

function isKnownFailure(error: unknown): error is Error {
  return (
    error instanceof CliUsageError ||
    error instanceof drivers.DbUsageError ||
    error instanceof GatewayRefusal ||
    error instanceof SqliteReadError ||
    error instanceof measure.MeasureRefusal
  );
}

/**
 * Entry point for `loadwise perf db`. Resolves to 0 (clean), 1 (findings) or 2 (usage or connection
 * error).
 */
async function run(argv: string[], overrides: Partial<DbDependencies> = {}): Promise<number> {
  const dependencies = { ...defaultDependencies(), ...overrides };
  try {
    return await execute(argv, dependencies);
  } catch (error) {
    const redact = hasRedactor(error) ? error.redact : createRedactor();
    dependencies.stderr(
      terminalSafe(redact(isKnownFailure(error) ? error.message : `db failed: ${describeError(error, redact)}`)),
    );
    return 2;
  }
}

export { run };
