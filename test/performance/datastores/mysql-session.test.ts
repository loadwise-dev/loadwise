import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from '../helpers.js';

const files = {
  'node_modules/mysql2/promise.d.ts': [
    'export interface PoolConnection { query(sql: string | { sql: string }): Promise<unknown>; release(): void }',
    'export interface Pool { query(sql: string | { sql: string }): Promise<unknown>; execute(sql: string): Promise<unknown>; getConnection(): Promise<PoolConnection> }',
  ].join('\n'),
  'node_modules/@types/mysql/index.d.ts': 'export interface Pool { query(sql: string, callback?: () => void): void }',
};

function sessionLines(...body: string[]): number[] {
  const header = [
    "import type { Pool, PoolConnection } from 'mysql2/promise';",
    "import type { Pool as LegacyPool } from 'mysql';",
    'declare const pool: Pool, connection: PoolConnection, legacy: LegacyPool;',
  ];
  return lint([...header, ...body].join('\n'), files)
    .filter(({ ruleId }) => ruleId === 'mysql-session-on-pool')
    .map(({ line }) => Number(line) - header.length);
}

test('reports transaction control, named locks and table locks sent through a mysql pool', () => {
  assert.deepEqual(
    sessionLines(
      "pool.query('START TRANSACTION');",
      "pool.query('COMMIT;');",
      "pool.execute('SET autocommit = 0');",
      "pool.query({ sql: 'SELECT GET_LOCK(\\'jobs\\', 10)' });",
      "pool.query('LOCK TABLES orders WRITE');",
      "legacy.query('BEGIN', () => {});",
    ),
    [1, 2, 3, 4, 5, 6],
  );
});

test('a checked-out connection, a whole batch or ordinary statements stay quiet', () => {
  assert.deepEqual(
    sessionLines(
      "connection.query('START TRANSACTION');",
      "connection.query('SELECT GET_LOCK(\\'jobs\\', 10)');",
      "pool.query('BEGIN; UPDATE orders SET paid = 1; COMMIT');",
      "pool.query('SELECT * FROM transactions');",
      "pool.query('SELECT IS_FREE_LOCK(\\'jobs\\')');",
    ),
    [],
  );
});

test('recognizes the effective static sql option', () => {
  assert.deepEqual(
    sessionLines(
      "pool.query({ 'sql': 'START TRANSACTION' });",
      "pool.query({ sql: 'START TRANSACTION', ...{ sql: 'SELECT 1' } });",
      "pool.query({ sql: 'START TRANSACTION', ...{ timeout: 1000 } });",
      "pool.query({ sql: 'SELECT 1', ...{ sql: 'START TRANSACTION' } });",
      "pool.query({ sql: 'START TRANSACTION', ...JSON.parse('{}') });",
      "pool.query({ ...JSON.parse('{}'), sql: 'START TRANSACTION' });",
    ),
    [1, 3, 4, 6],
  );
});
test('recognizes session autocommit assignments with either operator', () => {
  assert.deepEqual(
    sessionLines(
      "pool.execute('SET SESSION autocommit := 0');",
      "pool.execute('SET @@local.autocommit = ON');",
      "pool.execute('SET GLOBAL autocommit = 0');",
      "pool.execute('SET @autocommit = 0');",
    ),
    [1, 2],
  );
});

test('recognizes one session statement with quotes and comments', () => {
  assert.deepEqual(
    sessionLines(
      'pool.query("SELECT GET_LOCK(\'report; archive\', 10)");',
      "pool.query(\"SELECT 'label -- note', GET_LOCK('report', 10);\");",
      "pool.query(\"SELECT 'label # note', GET_LOCK('report', 10)\");",
      "pool.query(\"SELECT GET_LOCK('report''s archive; old', 10) /* note */;\");",
      "pool.query('LOCK TABLES `audit; archive` WRITE');",
      "pool.query('/* start */ START TRANSACTION; # trailing');",
      'pool.query("SELECT \'GET_LOCK(\' AS label");',
      'pool.query("SELECT \'label; archive\'; SELECT 1");',
    ),
    [1, 2, 3, 4, 5, 6],
  );
});

test('allows a fixed statement that closes only with MySQL no-backslash escapes', () => {
  const query = (sql: string) => 'pool.query(' + JSON.stringify(sql) + ');';
  assert.deepEqual(
    sessionLines(
      query("SELECT GET_LOCK('report" + String.fromCharCode(92) + "', 10)"),
      query("SELECT GET_LOCK('report" + String.fromCharCode(92) + "', 10); SELECT 1"),
      query("SELECT GET_LOCK('report" + String.fromCharCode(92) + "'s archive', 10)"),
      query("SELECT 'label" + String.fromCharCode(92) + "', GET_LOCK('x" + String.fromCharCode(92) + "', 10)"),
    ),
    [1, 3, 4],
  );
});

test('recognizes quoted ON and OFF session autocommit values', () => {
  assert.deepEqual(
    sessionLines(
      'pool.query("SET SESSION autocommit = \'OFF\'");',
      'pool.query("SET @@local.autocommit := \'on\'");',
      'pool.query("SET autocommit = \'0\'");',
      'pool.query("SET GLOBAL autocommit = \'off\'");',
    ),
    [1, 2],
  );
});

test('distinguishes adjacent literals, quoted enums and quote-mode-dependent batches', () => {
  const query = (sql: string) => 'pool.query(' + JSON.stringify(sql) + ');';
  assert.deepEqual(
    sessionLines(
      query("SELECT'row', GET_LOCK('report', 10)"),
      query('SET autocommit = "OFF"'),
      query('SET autocommit = "0"'),
      query("SET autocommit = _utf8mb4'OFF'"),
      query("SET autocommit = N'ON'"),
      query("SET autocommit = _utf8mb4'0'"),
      query("SELECT GET_LOCK('report" + String.fromCharCode(92) + "', 10); SELECT 1 -- ', 10)"),
    ),
    [1, 2, 4, 5],
  );
});

test('recognizes standalone executable comments and adjacent autocommit strings', () => {
  const query = (sql: string) => 'pool.query(' + JSON.stringify(sql) + ');';
  assert.deepEqual(
    sessionLines(
      query('/*! START TRANSACTION */'),
      query('/*M!100100 LOCK TABLES invoice WRITE */;'),
      query('/* START TRANSACTION */'),
      query('/*! START TRANSACTION */; SELECT 1'),
      query("SET autocommit = 'O' 'FF'"),
      query("SET autocommit = 'O' 'N'"),
      query("SET autocommit = 'OFF' 'unexpected'"),
      query("SET autocommit = 'O' /* between fragments */ 'FF'"),
      query('/* before */ /*! START TRANSACTION */; /* after */'),
      query('/* before */ /*! START TRANSACTION */; SELECT 1'),
      query("SET autocommit = 'O\\F\\F'"),
      query("SET autocommit = 'O\\N'"),
      query("SET autocommit = 'O\\n'"),
      query("SET autocommit = 'O\\\\N'"),
    ),
    [1, 2, 5, 6, 8, 9, 11, 12],
  );
});

test('recognizes an unqualified quoted lock call and keeps identifier references quiet', () => {
  const query = (sql: string) => 'pool.query(' + JSON.stringify(sql) + ');';
  assert.deepEqual(
    sessionLines(
      query("SELECT `GET_LOCK`('report', 10)"),
      query('SELECT `GET_LOCK` FROM lock_labels'),
      query("SELECT custom.`GET_LOCK`('report', 10)"),
      query("SELECT custom . GET_LOCK('report', 10)"),
      query("SET autocommit = 'O' _utf8mb4'FF'"),
    ),
    [1],
  );
});
