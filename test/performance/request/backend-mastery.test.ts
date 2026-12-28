import assert from 'node:assert/strict';
import test from 'node:test';
import { locations, scanProject } from '../cli/scan-project.js';

const starred = [
  'SELECT DISTINCT ON (lower(name), id) * FROM users',
  'SELECT TOP 25 * FROM users',
  'SELECT TOP (5) PERCENT WITH TIES [u].* FROM users u',
  'WITH users AS MATERIALIZED (SELECT id FROM people) SELECT "u".* FROM users u',
  'WITH users AS NOT MATERIALIZED (SELECT id FROM people) SELECT * FROM users',
  'SELECT `u`.* FROM users u',
];
const explicit = [
  'SELECT DISTINCT ON (id) count(*) FROM users',
  'WITH users AS MATERIALIZED (SELECT * FROM people) SELECT id FROM users',
  'SELECT TOP 3 amount * price FROM orders',
  'SELECT "u.*" FROM users',
];

test('SELECT star recognizes dialect modifiers, quoted aliases and materialized CTEs', (context) => {
  // Line 3 onwards holds one statement each.
  const source = [
    "import { Pool } from 'pg';",
    'export async function load(pool: Pool) {',
    ...[...starred, ...explicit].map((sql) => `  await pool.query(${JSON.stringify(sql)});`),
    '}',
  ].join('\n');
  const { findings } = scanProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', types: [] }, include: ['main.ts'] }),
    'node_modules/pg/index.d.ts': 'export class Pool { query(text: string): Promise<{ rows: unknown[] }> }',
    'main.ts': source,
  });
  assert.deepEqual(
    locations(findings, 'sql-select-star-in-query'),
    starred.map((_, index) => `main.ts:${index + 3}`),
  );
});
