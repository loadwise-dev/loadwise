import { test } from 'node:test';
import assert from 'node:assert/strict';
import * as helpers from '../helpers.js';
import { ensureLoaded } from '../../../lib/performance/sql/pg-parser.js';
import type { Finding } from '../../../lib/shared/types.js';

// These fixtures use `SELECT *` freely; sql-select-star-in-query has its own tests, so the
// expectations here stay exact for the pg rules.
const lint = (...args: Parameters<typeof helpers.lint>) =>
  helpers.lint(...args).filter((finding: Finding) => finding.ruleId !== 'sql-select-star-in-query');

const declarations = `type Input = string | {text: string, values?: unknown[]};
export class Pool {
  query(statement: Input, values?: unknown[]): Promise<unknown>;
  connect(): Promise<PoolClient>;
}
export class Client {query(statement: Input, values?: unknown[]): Promise<unknown>}
export interface PoolClient extends Client {release(destroy?: boolean | Error): void}`;
const files = { 'node_modules/@types/pg/index.d.ts': declarations };

test('literal session ownership is reported on a verified PostgreSQL pool', async () => {
  await ensureLoaded();
  const findings = lint(
    [
      "import type {Pool} from 'pg';",
      'declare const pool: Pool, other: { query(statement: string): Promise<unknown> };',
      "pool.query('SELECT pg_advisory_lock($1)', [4]);",
      "pool.query({text: 'SELECT pg_catalog.pg_try_advisory_lock(5)'});",
      "pool.query('/* set up worker */ LISTEN job_ready;');",
      "pool['query']('LISTEN \"job.ready\"');",
      "pool.query('NOTIFY job_ready');",
      "pool.query('SELECT pg_advisory_xact_lock(5)');",
      `pool.query("SELECT 'LISTEN task'; -- SELECT pg_advisory_lock(4)");`,
      "pool.query('SELECT 1 /* LISTEN task; SELECT pg_advisory_lock(4) */');",
      "pool.query('LISTEN job_ready; UNLISTEN job_ready;');",
      "pool.query('SELECT pg_advisory_lock(4); SELECT pg_advisory_unlock(4);');",
      "pool.query('BEGIN; LISTEN job_ready; ROLLBACK;');",
      "pool.query('SELECT pg_advisory_lock(4); SELECT pg_advisory_unlock(99);');",
      "other.query('LISTEN job_ready');",
      "other.query('SELECT pg_advisory_lock(4)');",
      "pool.query('SELECT pg_advisory_lock(4); SELECT pg_advisory_unlock(4)::boolean;');",
      "pool.query('BEGIN; SAVEPOINT step; LISTEN jobs; ROLLBACK TO step; COMMIT;');",
      "pool.query('SELECT pg_advisory_lock(4) WHERE false');",
      "pool.query('SELECT pg_advisory_lock(4) LIMIT 0');",
      "pool.query('BEGIN; SAVEPOINT step; LISTEN jobs; RELEASE step; COMMIT;');",
    ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [
      ['pg-advisory-lock-session', 3],
      ['pg-advisory-lock-session', 4],
      ['pg-listen-session', 5],
      ['pg-listen-session', 6],
      ['pg-advisory-lock-session', 14],
      ['pg-listen-session', 21],
    ],
  );
  assert.ok(findings.every((finding) => finding.fix === undefined));
});

test('ordinary release follows the successful path through a catch and finally', async () => {
  await ensureLoaded();
  const findings = lint(
    `import type { Pool } from 'pg';
    export async function run(pool: Pool) {
      const client = await pool.connect();
      try { await client.query('LISTEN jobs'); }
      catch (error) { await client.query('ROLLBACK'); throw error; }
      finally { client.release(); }
    }`,
    files,
  );
  assert.deepEqual(
    findings.map((finding) => finding.ruleId),
    ['pg-listen-session'],
  );
});

test('ordinary release reports an uncleared same-client PostgreSQL lock or subscription', async () => {
  await ensureLoaded();
  const findings = lint(
    [
      "import type {Pool} from 'pg';",
      'declare const pool: Pool;',
      "async function lockLeak() { const client = await pool.connect(); await client.query('SELECT pg_advisory_lock(4)'); client.release(); }",
      "async function listenLeak() { const client = await pool.connect(); await client.query('LISTEN job_ready'); client.release(false); }",
      "async function safeLock() { const client = await pool.connect(); await client.query('SELECT pg_advisory_lock($1)', [4]); await client.query('SELECT pg_advisory_unlock($1)', [4]); client.release(); }",
      "async function safeListen() { const client = await pool.connect(); try { await client.query('LISTEN job_ready'); } finally { await client.query('UNLISTEN job_ready'); client.release(); } }",
      "async function sameSession() { const client = await pool.connect(); try { await client.query('BEGIN'); await client.query('SELECT pg_advisory_xact_lock(4)'); await client.query('COMMIT'); } finally { client.release(); } }",
      "async function destroyed() { const client = await pool.connect(); await client.query('LISTEN job_ready'); client.release(true); }",
      "async function priorRelease() { const client = await pool.connect(); try { await client.query('LISTEN job_ready'); } finally { client.release(); } }",
      "async function captured() { const cleanup = () => client.query('UNLISTEN job_ready'); const client = await pool.connect(); await client.query('LISTEN job_ready'); await cleanup(); client.release(); }",
      "async function handlerSetup() { const client = await pool.connect(); await client.query('LISTEN job_ready'); client.on('notification', (await client.query('UNLISTEN job_ready'), onNotification)); client.release(); }",
      "async function closesBoth() { const client = await pool.connect(); await client.query('SELECT pg_advisory_lock($1)', [4]); await client.query('SELECT pg_advisory_lock(5)'); await client.query('SELECT pg_advisory_unlock($1)', [5]); await client.query('SELECT pg_advisory_unlock(4)'); client.release(); }",
      "async function listenerActive() { const client = await pool.connect(); await client.query('LISTEN job_ready'); client.on('notification', onNotification); client.release(); }",
      "async function someLockHeld() { const client = await pool.connect(); await client.query('SELECT pg_advisory_lock(4)'); await client.query('SELECT pg_advisory_lock(5)'); await client.query('SELECT pg_advisory_unlock($1)', [5]); client.release(); }",
    ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [
      ['pg-advisory-lock-session', 3],
      ['pg-listen-session', 4],
      ['pg-listen-session', 9],
      ['pg-listen-session', 13],
      ['pg-advisory-lock-session', 14],
    ],
  );
  assert.ok(findings.every((finding) => finding.fix === undefined));
});

test('standalone transaction commands require a checked-out PostgreSQL client', () => {
  const findings = lint(
    `import {Pool as DatabasePool, type Client} from 'pg';
async function work(pool: DatabasePool, client: Client) {
  await pool.query('BEGIN');
  await pool.query({text: 'start transaction READ ONLY, ISOLATION LEVEL SERIALIZABLE;'});
  await pool['query']('SAVEPOINT part_one');
  await pool.query('ROLLBACK TRANSACTION TO SAVEPOINT part_one');
  await pool.query({['text']: 'release savepoint part_one'});
  await pool.query('SET TRANSACTION READ WRITE');
  await pool.query('commit and no chain; -- final step');
  await pool.query('/* maintenance */ ROLLBACK;');
  const connection = await pool.connect();
  try {await connection.query('BEGIN'); await connection.query('COMMIT');} finally {connection.release();}
  await client.query('ROLLBACK');
  await pool.query("SELECT 'BEGIN' AS label");
  await pool.query('BEGIN; SELECT 1; COMMIT');
  await pool.query("COMMIT PREPARED 'task'");
  await pool.query('SELECT 1 -- COMMIT');
}`,
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [3, 4, 5, 6, 7, 8, 9, 10].map((line) => ['pg-transaction-on-pool', line]),
  );
});

test('a pool cannot own a transaction even when the complete command is assembled from constants', () => {
  const findings = lint(
    [
      "import type {Pool, Client} from 'pg';",
      "import {begin} from './commands';",
      'declare const pool: Pool, client: Client, input: string, flag: boolean;',
      "const suffix = '';",
      'pool.query(`${begin}`);',
      "pool.query('BE' + 'GIN');",
      'pool.query(`BEGIN${suffix}`);',
      'pool.query({text: begin});',
      'const join = (one: string, two: string) => one + two;',
      "pool.query(`${join('ROLL', 'BACK')}`);",
      'client.query(`${begin}`);',
      'pool.query(`${begin}; SELECT 1; COMMIT`);',
      'pool.query(`SELECT ${1 + 2}`);',
      "pool.query(`${flag ? 'BEGIN' : 'SELECT 1'}`);",
      'pool.query(`BEGIN ${input}`);',
      'declare const other: {query(sql: string): void};',
      'other.query(begin);',
    ].join('\n'),
    { ...files, 'commands.ts': "export const begin = 'BEGIN';" },
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [5, 6, 7, 8, 10].map((line) => ['pg-transaction-on-pool', line]),
  );
});

test('pg shorthand query text resolves the variable and respects later overrides', () => {
  const findings = lint(
    `import type { Pool } from 'pg';
async function run(pool: Pool) {
  const text = 'BEGIN';
  await pool.query({ text });
  await pool.query({ text, ['text']: 'SELECT 1' });
  await pool.query({ text, ...options });
}`,
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [['pg-transaction-on-pool', 4]],
  );
});

test('query configuration follows last-property precedence and custom query implementations stay clean', () => {
  const findings = lint(
    `import type {Pool} from 'pg';
async function run(pool: Pool, table: string, options: {text: string}, optionName: string, fake: {query(text:string): void}) {
  await pool.query({...options, text: 'BEGIN'});
  await pool.query({text: 'BEGIN', ...options});
  await pool.query({...options, text: 'SELECT id FROM ' + table});
  await pool.query({text: 'SELECT id FROM ' + table, [optionName]: 'SELECT 1'});
  await pool.query({text: 'BEGIN', ['text']: 'SELECT 1'});
  fake.query('BEGIN');
  fake.query(\`SELECT id FROM \${table}\`);
  await pool.query({text: 'BEGIN'});
  await pool.query({['text']: 'SELECT id FROM ' + table});
}`,
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [['pg-transaction-on-pool', 10]],
  );
});

test('custom Submittables, prototypes and opaque properties on either side of text are outside the pg text contract', () => {
  const findings = lint(
    `import type {Pool} from 'pg';
async function review(pool: Pool, table: string, key: string, submit: () => void) {
  const custom = {submit};
  await pool.query({text: 'BEGIN', submit});
  await pool.query({['submit']: submit, text: 'BEGIN'});
  await pool.query({text: 'SELECT id FROM ' + table, submit() {}});
  await pool.query({__proto__: custom, text: 'BEGIN'});
  await pool.query({text: 'BEGIN', __proto__: custom});
  await pool.query({...custom, text: 'BEGIN'});
  await pool.query({text: 'SELECT id FROM ' + table, ...custom});
  await pool.query({[key]: submit, text: 'BEGIN'});
  await pool.query({text: 'BEGIN', [key]: submit});
  await pool.query({name: 'scope-check', text: 'BEGIN', values: []});
}`,
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [['pg-transaction-on-pool', 13]],
  );
});

test('transaction control requires an overload declared by pg and skips an overriding subclass', () => {
  const findings = lint(
    `import {Pool as DriverPool} from 'pg';
declare module 'pg' { interface Pool { query(statement: 'BEGIN'): Promise<unknown> } }
class Pool extends DriverPool {
  override query(statement: string | {text: string}): Promise<unknown> {return Promise.resolve(statement);}
}
async function check(pool: DriverPool, overridden: Pool) {
  await pool.query('BEGIN');
  await overridden.query('COMMIT');
  await pool.query('COMMIT');
}`,
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [['pg-transaction-on-pool', 9]],
  );
});
