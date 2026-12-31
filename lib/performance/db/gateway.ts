import { ensureLoaded, parseExplainCandidate } from '../sql/pg-parser.js';
import * as pgCatalog from './pg-catalog.js';
import * as mysqlCatalogModule from './mysql-catalog.js';
import type {
  DbRow,
  ExplainOptions,
  IndexDefinitionParts,
  MeasureTransaction,
  RelationalAdapter,
  RelationalGateway,
  SignalSource,
} from '../types/db-connection.js';
import type { PlanDocument, PlanRow } from '../types/db-plan.js';

// The statements and transaction control of one engine's catalog module.
interface CatalogModule {
  statements: Readonly<Record<string, string>>;
  control: { readonly begin: string; readonly rollback: string };
  sessionSetup: readonly string[];
  unitSetup: readonly string[];
}

interface MysqlCatalogModule extends CatalogModule {
  validateExplain(sql: string): void;
  explainPrefix: string;
}

interface GatewayOptions {
  allowAnalyze?: boolean;
  allowMeasure?: boolean;
  signals?: SignalSource;
  exit?: (code: number) => unknown;
}

const explainableKinds = new Set(['SelectStmt', 'InsertStmt', 'UpdateStmt', 'DeleteStmt']);
const interruptExitCode = 130;
const interruptGraceMs = 500;

// The gateway refused to send something. Messages never quote the refused SQL.
class GatewayRefusal extends Error {}

function stripTerminator(sql: string) {
  return sql.trim().replace(/;\s*$/, '');
}

async function validatePostgresExplain(sql: string, { analyze }: Pick<ExplainOptions, 'analyze'>) {
  if (typeof sql !== 'string' || sql.trim() === '') throw new GatewayRefusal('EXPLAIN needs a statement.');
  await ensureLoaded();
  const candidate = parseExplainCandidate(sql);
  if ('error' in candidate) throw new GatewayRefusal(`The statement does not parse: ${candidate.error.message}`);
  if (!explainableKinds.has(candidate.kind ?? '')) {
    throw new GatewayRefusal('Only SELECT, INSERT, UPDATE and DELETE statements can be explained.');
  }
  if (!analyze) return;
  // EXPLAIN ANALYZE executes the statement, so only a plain SELECT may reach it.
  if (candidate.kind !== 'SelectStmt' || candidate.hasInto || candidate.hasLockingClause) {
    throw new GatewayRefusal('EXPLAIN ANALYZE runs only plain SELECT statements (no INTO, FOR UPDATE or writes).');
  }
  if (candidate.hasDataModifyingCte) {
    throw new GatewayRefusal('EXPLAIN ANALYZE refuses a SELECT whose WITH clause modifies data.');
  }
}

function postgresExplainPrefix({ generic, analyze }: ExplainOptions) {
  if (analyze) return 'EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) ';
  return generic ? 'EXPLAIN (GENERIC_PLAN, FORMAT JSON) ' : 'EXPLAIN (FORMAT JSON) ';
}

function firstPlanDocument(rows: PlanRow[]): PlanDocument {
  const value = rows?.[0]?.['QUERY PLAN'] ?? rows?.[0]?.EXPLAIN;
  if (typeof value !== 'string') return value;
  try {
    return JSON.parse(value);
  } catch {
    throw new GatewayRefusal('The database returned invalid JSON for EXPLAIN.');
  }
}

/**
 * The only code that talks to the driver. It exposes catalog(id), explain(validated SQL) and
 * unit(); nothing that takes free SQL. `allowAnalyze` is set only by --analyze or --measure,
 * `allowMeasure` only by --measure.
 */
function createGateway(adapter: RelationalAdapter, options: GatewayOptions = {}): RelationalGateway {
  const { allowAnalyze = false, allowMeasure = false, signals = process, exit = process.exit } = options;
  const engine = adapter.engine;
  const mysqlCatalog: MysqlCatalogModule | undefined = engine === 'mysql' ? mysqlCatalogModule : undefined;
  const catalog: CatalogModule = mysqlCatalog ?? pgCatalog;
  let depth = 0;
  let broken = false;
  let teardown: Promise<void> | undefined;

  async function send<Row = DbRow>(text: string, params?: readonly unknown[]) {
    if (broken) throw new GatewayRefusal('The connection was closed after an error.');
    return adapter.query<Row>(text, params);
  }

  async function destroy() {
    broken = true;
    // Keep queries disabled even when teardown fails. Only teardown can retry.
    teardown ??= adapter.destroy().catch((error: unknown) => {
      teardown = undefined;
      throw error;
    });
    return teardown;
  }

  async function rollbackOrDestroy(rollbackStatement: string) {
    try {
      await send(rollbackStatement);
    } catch {
      await destroy();
    }
  }

  // A busy socket can queue ROLLBACK behind a stalled query. Disconnecting also rolls back the session.
  async function withInterruptGuard<Result>(rollbackStatement: string, body: () => Promise<Result>) {
    let timer: NodeJS.Timeout | undefined;
    let exited = false;
    const finish = () => {
      if (exited) return;
      exited = true;
      clearTimeout(timer);
      exit(interruptExitCode);
    };
    // Rollback and teardown share one deadline. A second interrupt still forces immediate exit.
    const disconnect = () => {
      if (!exited) void destroy().then(finish, finish);
    };
    const forceExit = () => {
      if (!broken) disconnect();
      finish();
    };
    const onInterrupt = () => {
      if (timer) return forceExit();
      timer = setTimeout(forceExit, interruptGraceMs);
      void send(rollbackStatement).then(disconnect, disconnect);
    };
    signals.on('SIGINT', onInterrupt);
    try {
      return await body();
    } finally {
      signals.off('SIGINT', onInterrupt);
    }
  }

  async function open() {
    for (const statement of catalog.sessionSetup) await send(statement);
  }

  async function unit<Result>(body: () => Promise<Result> | Result) {
    if (depth > 0) return body();
    depth += 1;
    try {
      return await withInterruptGuard(catalog.control.rollback, async () => {
        await send(catalog.control.begin);
        try {
          for (const statement of catalog.unitSetup) {
            await send(statement);
          }
          return await body();
        } finally {
          await rollbackOrDestroy(catalog.control.rollback);
        }
      });
    } finally {
      depth -= 1;
    }
  }

  async function catalogQuery<Row = DbRow>(id: string, params?: readonly unknown[]) {
    if (!Object.hasOwn(catalog.statements, id)) throw new GatewayRefusal(`Unknown catalog statement ${id}.`);
    return unit(() => send<Row>(catalog.statements[id], params));
  }

  async function explain(sql: string, { generic = false, analyze = false }: ExplainOptions = {}) {
    if (analyze && !allowAnalyze) throw new GatewayRefusal('EXPLAIN ANALYZE needs --analyze or --measure.');
    if (mysqlCatalog) {
      if (analyze) throw new GatewayRefusal('EXPLAIN ANALYZE is never run on MySQL.');
      try {
        mysqlCatalog.validateExplain(sql);
      } catch (error) {
        throw new GatewayRefusal(error instanceof Error ? error.message : String(error));
      }
      return firstPlanDocument(await unit(() => send<PlanRow>(mysqlCatalog.explainPrefix + stripTerminator(sql))));
    }
    await validatePostgresExplain(sql, { analyze });
    const text = postgresExplainPrefix({ generic, analyze }) + stripTerminator(sql);
    return firstPlanDocument(await unit(() => send<PlanRow>(text)));
  }

  // --measure only: one read-write transaction that builds the index and is always rolled back.
  async function measureTransaction<Result>(body: (transaction: MeasureTransaction) => Promise<Result>) {
    if (!allowMeasure || engine !== 'postgres') throw new GatewayRefusal('Index measurement needs --measure.');
    if (depth > 0) throw new GatewayRefusal('A measurement cannot run inside another transaction.');
    const { measureControl } = pgCatalog;
    depth += 1;
    try {
      return await withInterruptGuard(measureControl.rollback, async () => {
        await send(measureControl.begin);
        // A failed statement (a lock timeout on CREATE INDEX, SET LOCAL or EXPLAIN ANALYZE) keeps the
        // session: a successful ROLLBACK drops the index and the SET LOCAL values and returns to the
        // session's read-only default. Only a failed ROLLBACK destroys the session.
        try {
          await send(measureControl.localLockTimeout);
          await send(measureControl.localStatementTimeout);
          return await body({
            createIndex: (index: IndexDefinitionParts) => send(pgCatalog.indexDefinition(index)),
            readOnly: () => send(measureControl.readOnly),
            explainAnalyze: async (sql: string) => {
              await validatePostgresExplain(sql, { analyze: true });
              return firstPlanDocument(
                await send<PlanRow>(postgresExplainPrefix({ analyze: true }) + stripTerminator(sql)),
              );
            },
          });
        } finally {
          await rollbackOrDestroy(measureControl.rollback);
        }
      });
    } finally {
      depth -= 1;
    }
  }

  return {
    engine,
    open,
    unit,
    catalog: catalogQuery,
    explain,
    measureTransaction,
    close: () => (broken ? destroy() : adapter.close()),
    destroy,
  };
}

export { createGateway, GatewayRefusal };
