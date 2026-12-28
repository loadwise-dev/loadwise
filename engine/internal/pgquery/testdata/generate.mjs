// Writes cases.json: queries with the result of npm libpg-query's parseSync, which parse_test.go compares against.
//
//   node engine/internal/pgquery/testdata/generate.mjs
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { loadModule, parseSync } = require('libpg-query');

const queries = [
  'SELECT 1',
  'SELECT * FROM users WHERE id = $1',
  "INSERT INTO t (a, b) VALUES (1, 'x') RETURNING *",
  'UPDATE t SET a = a + 1 WHERE b IN (SELECT b FROM u)',
  'DELETE FROM t USING u WHERE t.id = u.id',
  'CREATE TABLE "User" (id serial PRIMARY KEY, email text NOT NULL UNIQUE, created_at timestamptz DEFAULT now())',
  'CREATE INDEX CONCURRENTLY idx_a ON t USING btree (lower(email)) WHERE deleted_at IS NULL',
  "ALTER TABLE t ADD COLUMN c jsonb DEFAULT '{}'::jsonb",
  'WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x',
  'SELECT pg_advisory_lock(42)',
  'LISTEN channel_name',
  'SELECT a FROM t ORDER BY b DESC NULLS LAST LIMIT 10 OFFSET 5',
  'SELECT count(*) FILTER (WHERE x > 0) OVER (PARTITION BY y) FROM t',
  'CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; END',
  "DO $$ BEGIN RAISE NOTICE 'héllo'; END $$",
  "SELECT 'ünïcödé 😀' AS s, E'\\n' AS t",
  "CREATE TYPE mood AS ENUM ('sad', 'ok', 'happy')",
  'SELECT * FROM t FOR UPDATE SKIP LOCKED',
  "COMMENT ON TABLE t IS 'x'",
  'SELECT 1; SELECT 2',
  'SELECT 1.5e10, 12345678901234567890, -0.0, x\'1F\'',
  '-- only a comment',
  // Lone surrogates are sent as U+FFFD.
  "SELECT '\ud800'",
  // Failures: syntax errors (a longjmp inside the parser), with and without non-ASCII text before the cursor.
  'SELEC * FROM t',
  'SELECT * FROM t WHERE 😀 = 1 AND (',
  "SELECT 'unterminated",
  'CREATE TABLE t (a int,)',
  '',
  'SELECT 1\u0000',
  'SELECT ' + '('.repeat(200) + '1' + ')'.repeat(200),
];

await loadModule();
const cases = queries.map((query) => {
  try {
    return { query, tree: JSON.stringify(parseSync(query)) };
  } catch (error) {
    return { query, error: error.message, ...(error.sqlDetails ? { cursor: error.sqlDetails.cursorPosition } : {}) };
  }
});
fs.writeFileSync(path.join(import.meta.dirname, 'cases.json'), JSON.stringify(cases, null, 1) + '\n');
