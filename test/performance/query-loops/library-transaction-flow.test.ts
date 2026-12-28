import { test } from 'node:test';
import assert from 'node:assert/strict';
import { locations, scanProject } from '../cli/scan-project.js';

const rule = 'orm-transaction-client-escape';

const pgWrites = [
  "import { Pool } from 'pg';",
  'const pool = new Pool();',
  'export async function run() {',
  '  const client = await pool.connect();',
  "  await client.query('BEGIN');",
  '  await pool.query(\'WITH "cte one" AS (INSERT INTO audit VALUES (1)) SELECT 1\'); // report',
  "  await pool.query('WITH `cte one` AS (DELETE FROM audit) SELECT 1'); // report",
  '  await pool.query(\'WITH "cte one" AS (SELECT 1) SELECT * FROM "cte one"\');',
  "  await client.query('COMMIT');",
  '}',
];

// `previous` captured the script-global `trx` in another file, so committing it does not end this transaction.
const aliasedCommit = [
  "import { knex as connect } from 'knex';",
  'const knex = connect({});',
  'export async function run(row: object) {',
  '  trx = await knex.transaction();',
  '  await previous.commit();',
  "  await knex('audit').insert(row); // report",
  '  await trx.commit();',
  '}',
];

test('quoted CTE writes and an alias captured in another file do not hide a write outside the transaction', (context) => {
  const sources: Record<string, readonly string[]> = { 'writes.ts': pgWrites, 'alias.ts': aliasedCommit };
  const { findings } = scanProject(
    context,
    {
      'tsconfig.json': JSON.stringify({
        compilerOptions: { target: 'ES2022', moduleDetection: 'legacy', types: [] },
        include: ['*.ts'],
      }),
      'earlier.ts': "declare let trx: import('knex').Knex.Transaction; const previous = trx;",
      'node_modules/pg/index.d.ts': `
      export class PoolClient { query(text: string): Promise<unknown>; release(): void }
      export class Pool { query(text: string): Promise<unknown>; connect(): Promise<PoolClient> }`,
      'node_modules/knex/index.d.ts': `export interface Knex {
      (table: string): { insert(row: object): Promise<unknown> };
      transaction(): Promise<Knex.Transaction>;
    }
    export namespace Knex { interface Transaction extends Knex { commit(): Promise<void> } }
    export declare function knex(config: object): Knex;`,
      'writes.ts': pgWrites.join('\n'),
      'alias.ts': aliasedCommit.join('\n'),
    },
    'rel',
  );
  const marked = Object.entries(sources).flatMap(([file, lines]) =>
    lines.flatMap((line, index) => (line.endsWith('// report') ? [`${file}:${index + 1}`] : [])),
  );
  assert.deepEqual(
    locations(findings, rule),
    marked.sort((left, right) => left.localeCompare(right, 'en', { numeric: true })),
  );
});
