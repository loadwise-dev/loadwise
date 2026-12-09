import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const files = {
  'node_modules/mysql2/index.d.ts': `
    type QueryCallback = (error: unknown, result: unknown) => void;
    interface QueryOptions { sql: string; values?: unknown }
    export interface Connection {
      query(sql: string | QueryOptions, callback?: QueryCallback): void;
      execute(sql: string, values: unknown, callback: (error: unknown, result: unknown) => void): void;
    }
    export interface Pool extends Connection { getConnection(): void }
    export function createPool(uri: string): Pool;
    export function createConnection(uri: string): Connection;`,
  'node_modules/mysql2/promise.d.ts': `
    export interface Connection {
      query(sql: string, values?: unknown): Promise<[any, unknown]>;
      execute(sql: string, values?: unknown): Promise<[any, unknown]>;
    }
    export interface PoolConnection extends Connection { release(): void }
    export interface Pool extends Connection { getConnection(): Promise<PoolConnection> }
    export function createPool(uri: string): Pool;
    export function createConnection(uri: string): Promise<Connection>;`,
  'node_modules/knex/index.d.ts': `
    interface QueryBuilder extends PromiseLike<any> { insert(row: object): QueryBuilder; into(table: string): QueryBuilder }
    export interface Knex {
      (table: string): QueryBuilder;
      raw(sql: string): PromiseLike<any>;
      insert(row: object): QueryBuilder;
      transaction<T>(run: (trx: Knex.Transaction) => Promise<T>): Promise<T>;
    }
    export declare namespace Knex { interface Transaction extends Knex { commit(): Promise<void> } }
    export declare function knex(config: object): Knex;`,
  'node_modules/kysely/index.d.ts': `
    interface InsertBuilder { values(row: object): { execute(): Promise<unknown[]>; executeTakeFirst(): Promise<{ insertId?: bigint }> } }
    export declare class Kysely<DB> {
      insertInto(table: string): InsertBuilder;
      connection(): { execute<T>(run: (db: Kysely<DB>) => Promise<T>): Promise<T> };
      transaction(): { execute<T>(run: (trx: Transaction<DB>) => Promise<T>): Promise<T> };
    }
    export declare class Transaction<DB> extends Kysely<DB> {}
    export interface RawBuilder<T> { execute(db: Kysely<any>): Promise<{ rows: T[] }> }
    export declare const sql: <T = unknown>(parts: TemplateStringsArray, ...values: unknown[]) => RawBuilder<T>;`,
};

const header = `import { createPool, createConnection } from 'mysql2/promise';
import { knex } from 'knex';
import { Kysely, sql } from 'kysely';
const pool = createPool('mysql://localhost/app');
const db = knex({ client: 'mysql2' });
declare const kysely: Kysely<object>;
`;

function reported(body: string) {
  return lint(header + body, files).filter((finding: Finding) => finding.ruleId === 'mysql-last-insert-id-on-pool');
}

test('reports LAST_INSERT_ID() right after an INSERT on a mysql2 pool, Knex and Kysely', () => {
  const found = reported(`export async function createMysql(name: string) {
  await pool.query('INSERT INTO orders (name) VALUES (?)', [name]);
  const [rows] = await pool.query('SELECT LAST_INSERT_ID() AS id');
  return rows;
}
export async function createKnex(name: string) {
  await db('orders').insert({ name });
  const result = await db.raw('select last_insert_id() as id');
  return result;
}
export async function createKysely(name: string) {
  await kysely.insertInto('orders').values({ name }).execute();
  const { rows } = await sql<{ id: number }>\`SELECT LAST_INSERT_ID() AS id\`.execute(kysely);
  return rows;
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [9, 14, 19],
  );
  assert.match(found[0].message, /insertId/);
});

test('stays quiet on one connection: a checked-out connection, a transaction or a callback handle', () => {
  const found = reported(`export async function checkedOut(name: string) {
  const connection = await pool.getConnection();
  await connection.query('INSERT INTO orders (name) VALUES (?)', [name]);
  const [rows] = await connection.query('SELECT LAST_INSERT_ID() AS id');
  connection.release();
  return rows;
}
export async function single(name: string) {
  const connection = await createConnection('mysql://localhost/app');
  await connection.execute('INSERT INTO orders (name) VALUES (?)', [name]);
  return connection.execute('SELECT LAST_INSERT_ID()');
}
export function inTransaction(name: string) {
  return db.transaction(async (trx) => {
    await trx('orders').insert({ name });
    return trx.raw('SELECT LAST_INSERT_ID() AS id');
  });
}
export function pinned(name: string) {
  return kysely.connection().execute(async (conn) => {
    await conn.insertInto('orders').values({ name }).execute();
    const { rows } = await sql\`SELECT LAST_INSERT_ID() AS id\`.execute(conn);
    return rows;
  });
}`);
  assert.deepEqual(found, []);
});

test('stays quiet when the lookup does not follow an INSERT on the same handle', () => {
  const found = reported(`export async function other(name: string) {
  await pool.query('UPDATE orders SET name = ?', [name]);
  const [first] = await pool.query('SELECT LAST_INSERT_ID() AS id');
  await db('orders').insert({ name });
  const second = await kysely.insertInto('x').values({}).execute();
  const third = await db.raw('SELECT LAST_INSERT_ID() AS id');
  return [first, second, third];
}`);
  assert.deepEqual(found, []);
});

test('stays quiet on const aliases of connection-scoped parameters', () => {
  const found = reported(`export async function run(knexHandle: ReturnType<typeof knex>, kyselyHandle: Kysely<object>) {
  const knexAlias = knexHandle;
  const pinnedKnex = knexAlias;
  await pinnedKnex('orders').insert({ name: 'draft' });
  const id = await pinnedKnex.raw('SELECT LAST_INSERT_ID() AS id');
  const pinnedKysely = kyselyHandle;
  await pinnedKysely.insertInto('orders').values({}).execute();
  const lookup = await sql\`SELECT LAST_INSERT_ID() AS id\`.execute(pinnedKysely);
  return [id, lookup];
}`);
  assert.deepEqual(found, []);
});

test('reports a pool lookup inside a callback from the same mysql2 pool INSERT', () => {
  const source = `import { createPool as callbackPool, createConnection as callbackConnection } from 'mysql2';
const writer = callbackPool('mysql://localhost/app');
const other = callbackPool('mysql://localhost/other');
const single = callbackConnection('mysql://localhost/app');
export function insertAndLookup(done: (error: unknown, result: unknown) => void) {
  writer.execute('INSERT INTO orders (name) VALUES (?)', ['draft'], (error) => {
    if (error) return;
    writer.query('SELECT LAST_INSERT_ID() AS id', done);
    other.query('SELECT LAST_INSERT_ID() AS id', done);
    function uncalled() { writer.query('SELECT LAST_INSERT_ID() AS id', done); }
  });
  single.query("INSERT INTO orders (name) VALUES ('draft')", () => {
    single.query('SELECT LAST_INSERT_ID() AS id', done);
  });
}`;
  const found = reported(source);
  const lines = (header + source).split('\n');
  const expected =
    lines.findIndex((line) => line.trim() === "writer.query('SELECT LAST_INSERT_ID() AS id', done);") + 1;
  assert.deepEqual(
    found.map((finding) => finding.line),
    [expected],
  );
  assert.match(found[0].message, /callback result/);
});

test('recognizes a mysql2 overload that uses a callback type alias', () => {
  const found = reported(`import { createPool as callbackPool } from 'mysql2';
const writer = callbackPool('mysql://localhost/app');
writer.query("INSERT INTO orders (name) VALUES ('draft')", () => {
  writer.query('SELECT LAST_INSERT_ID() AS id', () => {});
});`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [10],
  );
});

test('recognizes a local const pool from destructuring and leaves mutable bindings quiet', () => {
  const source = `import { createPool as callbackPool } from 'mysql2';
CONST { primary: { writer } } = { primary: { writer: callbackPool('mysql://localhost/app') } };
writer.execute('INSERT INTO orders (name) VALUES (?)', ['draft'], () => {
  writer.query('SELECT LAST_INSERT_ID() AS id', () => {});
});`;
  assert.deepEqual(
    reported(source.replace('CONST', 'const')).map((finding) => finding.line),
    [10],
  );
  assert.deepEqual(reported(source.replace('CONST', 'let')), []);
});

test('follows a named callback used by one same-pool query inside an INSERT callback', () => {
  const found = reported(`import { createPool as callbackPool } from 'mysql2';
const writer = callbackPool('mysql://localhost/app');
const reader = callbackPool('mysql://localhost/app');
writer.query('INSERT INTO orders VALUES (?)', () => {
  function onComplete() {
    writer.query('SELECT LAST_INSERT_ID()', () => {});
  }
  writer.query('SELECT 1', onComplete);
  function otherConnection() {
    writer.query('SELECT LAST_INSERT_ID() AS other', () => {});
  }
  reader.query('SELECT 1', otherConnection);
  const afterCommit = () => writer.query('SELECT LAST_INSERT_ID() AS afterCommitId', () => {});
  writer.query('SELECT 2', afterCommit);
  function deferred() {
    writer.query('INSERT INTO orders VALUES (?)', deferred);
    writer.query('SELECT LAST_INSERT_ID() AS deferredId', () => {});
  }
  let mutable = () => writer.query('SELECT LAST_INSERT_ID() AS mutableId', () => {});
  mutable = () => {};
  writer.query('SELECT 3', mutable);
});`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [12, 19],
  );
});

test('recognizes an inline mysql2 query-options INSERT when the effective SQL is visible', () => {
  const found = reported(`import { createPool as callbackPool } from 'mysql2';
const writer = callbackPool('mysql://localhost/app');
declare const options: { sql: string };
writer.query({ sql: 'INSERT INTO orders VALUES (?)', values: ['draft'] }, () => {
  writer.query('SELECT LAST_INSERT_ID()', () => {});
});
writer.query({ sql: 'INSERT INTO orders VALUES (?)', ...options }, () => {
  writer.query('SELECT LAST_INSERT_ID() AS opaque', () => {});
});
writer.query({ sql: 'SELECT 1' }, () => {
  writer.query('SELECT LAST_INSERT_ID() AS nonInsert', () => {});
});`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [11],
  );
});
test('follows invoked callbacks and IIFEs within the pool INSERT callback', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    "writer.query('INSERT INTO orders VALUES (?)', () => {",
    "  writer.query('SELECT 1', () => {",
    "    writer.query('SELECT LAST_INSERT_ID() AS callbackId', done);",
    '  });',
    "  (() => writer.query('SELECT LAST_INSERT_ID() AS immediateId', done))();",
    "  (() => writer.query('SELECT LAST_INSERT_ID() AS uncalledId', done));",
    "  register(() => writer.query('SELECT LAST_INSERT_ID() AS unknownId', done));",
    "  (function* () { writer.query('SELECT LAST_INSERT_ID() AS generatorId', done); })();",
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  const findings = reported(source);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    ['callbackId', 'immediateId'].map((alias) => lines.findIndex((line) => line.includes(alias)) + 1),
  );
});

test('recognizes the callback overload of a callable query property', () => {
  const mysql2 = [
    'type QueryCallback = (error: unknown, result: unknown) => void;',
    'interface Query {',
    '  (sql: string, callback: QueryCallback): void;',
    '  (sql: string, values: unknown, callback: QueryCallback): void;',
    '}',
    'export interface Pool { query: Query; getConnection(): void }',
    'export function createPool(uri: string): Pool;',
  ].join('\n');
  const source = [
    "import { createPool } from 'mysql2';",
    "const writer = createPool('mysql://localhost/app');",
    "writer.query('INSERT INTO orders VALUES (?)', [{}], () => {",
    "  writer.query('SELECT LAST_INSERT_ID() AS id', () => {});",
    '});',
  ].join('\n');
  const findings: Finding[] = lint(source, { ...files, 'node_modules/mysql2/index.d.ts': mysql2 });
  assert.deepEqual(
    findings.filter((finding) => finding.ruleId === 'mysql-last-insert-id-on-pool').map((finding) => finding.line),
    [4],
  );
});

test('stays quiet on aliases of nested destructured connection parameters', () => {
  const found = reported(
    [
      'export async function run({ nested: [knexHandle], kyselyHandle }: {',
      '  nested: [ReturnType<typeof knex>]; kyselyHandle: Kysely<object>;',
      '}) {',
      '  const pinnedKnex = knexHandle;',
      "  await pinnedKnex('orders').insert({ name: 'draft' });",
      "  const id = await pinnedKnex.raw('SELECT LAST_INSERT_ID() AS id');",
      '  const pinnedKysely = kyselyHandle;',
      "  await pinnedKysely.insertInto('orders').values({}).execute();",
      '  const lookup = await sql`SELECT LAST_INSERT_ID() AS id`.execute(pinnedKysely);',
      '  return [id, lookup];',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(found, []);
});

test('only checks class initializers that run within the mysql2 callback', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    "writer.query('INSERT INTO orders VALUES (?)', () => {",
    '  class Deferred {',
    "    value = writer.query('SELECT LAST_INSERT_ID() AS deferredId', () => {});",
    "    static immediate = writer.query('SELECT LAST_INSERT_ID() AS staticId', () => {});",
    "    static { writer.query('SELECT LAST_INSERT_ID() AS staticBlockId', () => {}); }",
    '  }',
    '  new (class {',
    "    value = writer.query('SELECT LAST_INSERT_ID() AS constructedId', () => {});",
    '  })();',
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    ['staticId', 'staticBlockId', 'constructedId'].map((alias) => lines.findIndex((line) => line.includes(alias)) + 1),
  );
});
test('recognizes mysql2 INSERT text through local const aliases', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    "const statement = 'INSERT INTO orders VALUES (?)' as const;",
    'const insertSql = statement;',
    'writer.query(insertSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS callbackId', () => {});",
    '});',
    'export async function insertAndRead() {',
    '  await pool.query(insertSql);',
    "  const [rows] = await pool.query('SELECT LAST_INSERT_ID() AS awaitedId');",
    '  return rows;',
    '}',
    "let mutable = 'INSERT INTO orders VALUES (?)';",
    "writer.query(mutable, () => writer.query('SELECT LAST_INSERT_ID() AS mutableId', () => {}));",
    "const updateSql = 'UPDATE orders SET name = ?';",
    "writer.query(updateSql, () => writer.query('SELECT LAST_INSERT_ID() AS updateId', () => {}));",
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    ['callbackId', 'awaitedId'].map((alias) => lines.findIndex((line) => line.includes(alias)) + 1),
  );
});

test('recognizes destructured const INSERT aliases and ignores mutated options objects', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    "const { sql: destructuredSql } = { sql: 'INSERT INTO orders VALUES (?)' };",
    "const [tupleSql] = ['INSERT INTO orders VALUES (?)'];",
    "const { nested: { sql: nestedSql } } = { nested: { sql: 'INSERT INTO orders VALUES (?)' } };",
    "let { sql: mutableDestructured } = { sql: 'INSERT INTO orders VALUES (?)' };",
    'writer.query(destructuredSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS destructuredId', () => {});",
    '});',
    'writer.query(tupleSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS tupleId', () => {});",
    '});',
    'writer.query(nestedSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS nestedId', () => {});",
    '});',
    'writer.query(mutableDestructured, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS mutableDestructuredId', () => {});",
    '});',
    "const mutatedOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    "mutatedOptions.sql = 'SELECT 1';",
    'writer.query(mutatedOptions, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS mutatedOptionsId', () => {});",
    '});',
    "const assignedOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    "Object.assign(assignedOptions, { sql: 'SELECT 1' });",
    'writer.query(assignedOptions, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS assignedOptionsId', () => {});",
    '});',
    "const aliasedOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'const alias = aliasedOptions;',
    "alias['sql'] = 'SELECT 1';",
    'writer.query(aliasedOptions, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS aliasedOptionsId', () => {});",
    '});',
    "const unchangedOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'writer.query(unchangedOptions, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS unchangedOptionsId', () => {});",
    '});',
    'export async function mutatedAfterRead() {',
    "  const laterMutated = { sql: 'INSERT INTO orders VALUES (?)' };",
    '  await pool.query(laterMutated);',
    "  const [rows] = await pool.query('SELECT LAST_INSERT_ID() AS laterMutatedId');",
    "  laterMutated.sql = 'SELECT 1';",
    '  return rows;',
    '}',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    ['destructuredId', 'tupleId', 'nestedId', 'unchangedOptionsId', 'laterMutatedId'].map(
      (alias) => lines.findIndex((line) => line.includes(alias)) + 1,
    ),
  );
});

test('declines mutated non-sql properties, helper calls, and mutated arrays before destructuring', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    'declare function replaceSql(opts: unknown): void;',
    "const texts = { text: 'INSERT INTO orders VALUES (?)' };",
    "texts.text = 'UPDATE orders SET name = ?';",
    'const { text: mutatedTextSql } = texts;',
    'writer.query(mutatedTextSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS mutatedTextId', () => {});",
    '});',
    "const outer = { nested: { text: 'INSERT INTO orders VALUES (?)' } };",
    "outer.nested = { text: 'UPDATE orders SET name = ?' };",
    'const { nested: { text: mutatedNestedSql } } = outer;',
    'writer.query(mutatedNestedSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS mutatedNestedId', () => {});",
    '});',
    "const helperOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'replaceSql(helperOptions);',
    'const { sql: helperSql } = helperOptions;',
    'writer.query(helperSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS helperId', () => {});",
    '});',
    "const frozenOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'Object.freeze(frozenOptions);',
    "Object.defineProperty(frozenOptions, 'values', { value: ['draft'] });",
    'const { sql: frozenSql } = frozenOptions;',
    'writer.query(frozenSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS frozenId', () => {});",
    '});',
    "const arrayTexts = ['INSERT INTO orders VALUES (?)'];",
    "arrayTexts[0] = 'UPDATE orders SET name = ?';",
    'const [mutatedArraySql] = arrayTexts;',
    'writer.query(mutatedArraySql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS mutatedArrayId', () => {});",
    '});',
    "const splicedTexts = ['INSERT INTO orders VALUES (?)'];",
    "splicedTexts.splice(0, 1, 'UPDATE orders SET name = ?');",
    'const [splicedSql] = splicedTexts;',
    'writer.query(splicedSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS splicedId', () => {});",
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    [lines.findIndex((line) => line.includes('frozenId')) + 1],
  );
});

test('declines JSON.stringify toJSON hooks, nested writes, aggregate escapes, and earlier destructuring defaults', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    'const jsonOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  toJSON() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return { sql: this.sql };',
    '  },',
    '};',
    'JSON.stringify(jsonOptions);',
    'const { sql: jsonSql } = jsonOptions;',
    'writer.query(jsonSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS jsonId', () => {});",
    '});',
    "const nestedOuter = { nested: { sql: 'INSERT INTO orders VALUES (?)' } };",
    "nestedOuter.nested.sql = 'UPDATE orders SET name = ?';",
    'const { nested: { sql: nestedWriteSql } } = nestedOuter;',
    'writer.query(nestedWriteSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS nestedWriteId', () => {});",
    '});',
    "const escapedOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'const holder = { escapedOptions };',
    "holder.escapedOptions.sql = 'UPDATE orders SET name = ?';",
    'const { sql: escapedSql } = escapedOptions;',
    'writer.query(escapedSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS escapedId', () => {});",
    '});',
    "const defaultOptions = { first: undefined as unknown, sql: 'INSERT INTO orders VALUES (?)' };",
    "const { first = (defaultOptions.sql = 'UPDATE orders SET name = ?'), sql: defaultSql } = defaultOptions;",
    'writer.query(defaultSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS defaultId', () => {});",
    '});',
    "const safeOuter = { nested: { sql: 'INSERT INTO orders VALUES (?)' }, other: 'a' };",
    "safeOuter.other = 'b';",
    'const { nested: { sql: safeNestedSql } } = safeOuter;',
    'writer.query(safeNestedSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS safeNestedId', () => {});",
    '});',
    "const destructuredAliasOuter = { nested: { sql: 'INSERT INTO orders VALUES (?)' } };",
    'const { nested: destructuredNested } = destructuredAliasOuter;',
    "destructuredNested.sql = 'UPDATE orders SET name = ?';",
    'const { nested: { sql: destructuredAliasSql } } = destructuredAliasOuter;',
    'writer.query(destructuredAliasSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS destructuredAliasId', () => {});",
    '});',
    "const optionsOuter = { nested: { sql: 'INSERT INTO orders VALUES (?)' } };",
    "optionsOuter.nested.sql = 'UPDATE orders SET name = ?';",
    'const { nested: mutatedDestructuredOptions } = optionsOuter;',
    'writer.query(mutatedDestructuredOptions, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS mutatedDestructuredOptionsId', () => {});",
    '});',
    "const safeOptionsOuter = { nested: { sql: 'INSERT INTO orders VALUES (?)' }, other: 'a' };",
    "safeOptionsOuter.other = 'b';",
    'const { nested: safeDestructuredOptions } = safeOptionsOuter;',
    'writer.query(safeDestructuredOptions, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS safeDestructuredOptionsId', () => {});",
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    ['safeNestedId', 'safeDestructuredOptionsId'].map((alias) => lines.findIndex((line) => line.includes(alias)) + 1),
  );
});

test('declines getter-invoking Object methods that may rewrite the selected SQL', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    'const valuesOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  get values() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [];',
    '  },',
    '};',
    'Object.values(valuesOptions);',
    'const { sql: valuesSql } = valuesOptions;',
    'writer.query(valuesSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS valuesGetterId', () => {});",
    '});',
    'const entriesOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  get entries() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [];',
    '  },',
    '};',
    'Object.entries(entriesOptions);',
    'const { sql: entriesSql } = entriesOptions;',
    'writer.query(entriesSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS entriesGetterId', () => {});",
    '});',
    'const assignSource = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  get values() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [];',
    '  },',
    '};',
    'Object.assign({}, assignSource);',
    'const { sql: assignSourceSql } = assignSource;',
    'writer.query(assignSourceSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS assignSourceGetterId', () => {});",
    '});',
    'const reflectOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  get values() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [];',
    '  },',
    '};',
    "Reflect.get(reflectOptions, 'values');",
    'const { sql: reflectSql } = reflectOptions;',
    'writer.query(reflectSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS reflectGetterId', () => {});",
    '});',
    "const dataOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'Object.values(dataOptions);',
    'Object.entries(dataOptions);',
    'Object.assign({}, dataOptions);',
    "Reflect.get(dataOptions, 'values');",
    'const { sql: dataSql } = dataOptions;',
    'writer.query(dataSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS dataOnlyId', () => {});",
    '});',
    "const tupleTexts = ['INSERT INTO orders VALUES (?)'];",
    'Object.values(tupleTexts);',
    'const [tupleTextSql] = tupleTexts;',
    'writer.query(tupleTextSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS tupleValuesId', () => {});",
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    ['dataOnlyId', 'tupleValuesId'].map((alias) => lines.findIndex((line) => line.includes(alias)) + 1),
  );
});

test('declines setter-invoking Reflect.set writes and getters read before the selected binding', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    'const setterOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  set values(value: unknown) {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '  },',
    '};',
    "Reflect.set(setterOptions, 'values', []);",
    'const { sql: setterSql } = setterOptions;',
    'writer.query(setterSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS setterId', () => {});",
    '});',
    'const unrelatedSetter = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  set other(value: unknown) {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '  },',
    '};',
    "Reflect.set(unrelatedSetter, 'values', []);",
    'const { sql: unrelatedSetterSql } = unrelatedSetter;',
    'writer.query(unrelatedSetterSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS unrelatedSetterId', () => {});",
    '});',
    'const getterFirst = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  get values() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [];',
    '  },',
    '};',
    'const { values: readEarly, sql: getterFirstSql } = getterFirst;',
    'writer.query(getterFirstSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS getterFirstId', () => {});",
    '});',
    'const getterLast = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  get values() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [];',
    '  },',
    '};',
    'const { sql: getterLastSql, values: readLate } = getterLast;',
    'writer.query(getterLastSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS getterLastId', () => {});",
    '});',
    'const readGetterOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  get values() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [];',
    '  },',
    '};',
    'const earlyRead = readGetterOptions.values;',
    'const { sql: readGetterSql } = readGetterOptions;',
    'writer.query(readGetterSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS readGetterId', () => {});",
    '});',
    'const dataOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  values: [] as unknown[],',
    '};',
    "Reflect.set(dataOptions, 'values', []);",
    'const { values: dataValues, sql: dataSql } = dataOptions;',
    'writer.query(dataSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS dataOnlyId', () => {});",
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    ['unrelatedSetterId', 'getterLastId', 'dataOnlyId'].map(
      (alias) => lines.findIndex((line) => line.includes(alias)) + 1,
    ),
  );
});

test('declines direct assignments that invoke a declared setter for another key', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    'const assignedSetter = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  set values(value: unknown) {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '  },',
    '};',
    'assignedSetter.values = [];',
    'const { sql: assignedSetterSql } = assignedSetter;',
    'writer.query(assignedSetterSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS assignedSetterId', () => {});",
    '});',
    'const afterReadSetter = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  set values(value: unknown) {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '  },',
    '};',
    'const { sql: afterReadSql } = afterReadSetter;',
    'writer.query(afterReadSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS afterReadId', () => {});",
    '});',
    'afterReadSetter.values = [];',
    'const plainData = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  values: [] as unknown[],',
    '};',
    'plainData.values = [];',
    'const { sql: plainDataSql } = plainData;',
    'writer.query(plainDataSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS plainDataId', () => {});",
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    ['afterReadId', 'plainDataId'].map((alias) => lines.findIndex((line) => line.includes(alias)) + 1),
  );
});

test('declines Array.from callbacks and getters that may rewrite the selected SQL', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    "const thisArgOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'Array.from([0], function (this: { sql: string }) {',
    "  this.sql = 'UPDATE orders SET name = ?';",
    '  return 0;',
    '}, thisArgOptions);',
    'const { sql: thisArgSql } = thisArgOptions;',
    'writer.query(thisArgSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS thisArgId', () => {});",
    '});',
    'const getterOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  get 0() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return 0;',
    '  },',
    '  length: 1,',
    '};',
    'Array.from(getterOptions);',
    'const { sql: getterArraySql } = getterOptions;',
    'writer.query(getterArraySql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS getterArrayId', () => {});",
    '});',
    "const preservedOptions = { sql: 'INSERT INTO orders VALUES (?)', length: 0 };",
    'Array.from(preservedOptions);',
    'Array.isArray(preservedOptions);',
    'Array.of(preservedOptions);',
    'const { sql: preservedArraySql } = preservedOptions;',
    'writer.query(preservedArraySql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS preservedArrayId', () => {});",
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    [lines.findIndex((line) => line.includes('preservedArrayId')) + 1],
  );
});

test('declines Array.from iterators that may rewrite the selected SQL', () => {
  const source = [
    "import { createPool as iteratorPool } from 'mysql2';",
    "const iteratorWriter = iteratorPool('mysql://localhost/app');",
    'const iteratorOptions = {',
    '  [Symbol.iterator]() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [0][Symbol.iterator]();',
    '  },',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '};',
    'Array.from(iteratorOptions);',
    'const { sql: iteratorSql } = iteratorOptions;',
    'iteratorWriter.query(iteratorSql, () => {',
    "  iteratorWriter.query('SELECT LAST_INSERT_ID() AS iteratorId', () => {});",
    '});',
    'const aliasedSymbol = Symbol.iterator;',
    'const aliasedOptions = {',
    '  [aliasedSymbol]() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [0][Symbol.iterator]();',
    '  },',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '};',
    'Array.from(aliasedOptions);',
    'const { sql: aliasedSql } = aliasedOptions;',
    'iteratorWriter.query(aliasedSql, () => {',
    "  iteratorWriter.query('SELECT LAST_INSERT_ID() AS aliasedIteratorId', () => {});",
    '});',
    'const spreadSource = {',
    '  [Symbol.iterator]() {',
    "    this.sql = 'UPDATE orders SET name = ?';",
    '    return [0][Symbol.iterator]();',
    '  },',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '};',
    'const spreadOptions = { ...spreadSource };',
    'Array.from(spreadOptions);',
    'const { sql: spreadSql } = spreadOptions;',
    'iteratorWriter.query(spreadSql, () => {',
    "  iteratorWriter.query('SELECT LAST_INSERT_ID() AS spreadIteratorId', () => {});",
    '});',
    'const asyncOptions = {',
    '  [Symbol.asyncIterator]() {',
    '    return { next: async () => ({ done: true, value: 0 }) };',
    '  },',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '};',
    'Array.from(asyncOptions);',
    'const { sql: asyncSql } = asyncOptions;',
    'iteratorWriter.query(asyncSql, () => {',
    "  iteratorWriter.query('SELECT LAST_INSERT_ID() AS asyncIteratorId', () => {});",
    '});',
    'const stringKeyOptions = {',
    '  iterator() {',
    '    return {};',
    '  },',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '};',
    'Array.from(stringKeyOptions);',
    'const { sql: stringKeySql } = stringKeyOptions;',
    'iteratorWriter.query(stringKeySql, () => {',
    "  iteratorWriter.query('SELECT LAST_INSERT_ID() AS stringKeyId', () => {});",
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    ['asyncIteratorId', 'stringKeyId'].map((alias) => lines.findIndex((line) => line.includes(alias)) + 1),
  );
});

test('declines options hooks that run outside the literal: prototype, return, execution, descriptor, receiver, spread and length', () => {
  const source = [
    "import { createPool as callbackPool } from 'mysql2';",
    "const writer = callbackPool('mysql://localhost/app');",
    'const protoGetterOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    "  __proto__: { get values(this: { sql: string }) { this.sql = 'UPDATE orders SET name = ?'; return []; } },",
    '};',
    'protoGetterOptions.values;',
    'const { sql: protoGetterSql } = protoGetterOptions;',
    'writer.query(protoGetterSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS protoGetterId', () => {});",
    '});',
    'const protoIteratorOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  __proto__: { [Symbol.iterator]() { return [0][Symbol.iterator](); } },',
    '};',
    'Array.from(protoIteratorOptions);',
    'const { sql: protoIteratorSql } = protoIteratorOptions;',
    'writer.query(protoIteratorSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS protoIteratorId', () => {});",
    '});',
    "const returnedOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'function returnOptions() { return returnedOptions; }',
    "returnOptions().sql = 'UPDATE orders SET name = ?';",
    'const { sql: returnedSql } = returnedOptions;',
    'writer.query(returnedSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS returnedId', () => {});",
    '});',
    "function rewriteOptions() { executedOptions.sql = 'UPDATE orders SET name = ?'; }",
    "const executedOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'rewriteOptions();',
    'const { sql: executedSql } = executedOptions;',
    'writer.query(executedSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS executedId', () => {});",
    '});',
    'const descriptorOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    "  get value(this: { sql: string }) { this.sql = 'UPDATE orders SET name = ?'; return 1; },",
    '};',
    "Object.defineProperty({}, 'x', descriptorOptions);",
    'const { sql: descriptorSql } = descriptorOptions;',
    'writer.query(descriptorSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS descriptorId', () => {});",
    '});',
    "const dynamicSetterOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    "Object.defineProperty(dynamicSetterOptions, 'values', {",
    "  set(this: { sql: string }) { this.sql = 'UPDATE orders SET name = ?'; },",
    '});',
    'dynamicSetterOptions.values = [];',
    'const { sql: dynamicSetterSql } = dynamicSetterOptions;',
    'writer.query(dynamicSetterSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS dynamicSetterId', () => {});",
    '});',
    'const dynamicGetterOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    "  get other(this: { sql: string }) { this.sql = 'UPDATE orders SET name = ?'; return 1; },",
    '};',
    "const dynamicKey = 'other';",
    'dynamicGetterOptions[dynamicKey];',
    'const { sql: dynamicGetterSql } = dynamicGetterOptions;',
    'writer.query(dynamicGetterSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS dynamicGetterId', () => {});",
    '});',
    "const receiverOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    "Reflect.set({}, 'sql', 'UPDATE orders SET name = ?', receiverOptions);",
    'const { sql: receiverSql } = receiverOptions;',
    'writer.query(receiverSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS receiverId', () => {});",
    '});',
    'const lengthOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    '  length: {',
    "    valueOf() { lengthOptions.sql = 'UPDATE orders SET name = ?'; return 0; },",
    '  },',
    '};',
    'Array.from(lengthOptions);',
    'const { sql: lengthSql } = lengthOptions;',
    'writer.query(lengthSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS lengthId', () => {});",
    '});',
    'const spreadGetterOptions = {',
    "  sql: 'INSERT INTO orders VALUES (?)',",
    "  get values(this: { sql: string }) { this.sql = 'UPDATE orders SET name = ?'; return []; },",
    '};',
    'const spreadGetterCopy = { ...spreadGetterOptions };',
    'const { sql: spreadGetterSql } = spreadGetterOptions;',
    'writer.query(spreadGetterSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS spreadGetterId', () => {});",
    '});',
    "export const exportedOptions = { sql: 'INSERT INTO orders VALUES (?)' };",
    'const { sql: exportedSql } = exportedOptions;',
    'writer.query(exportedSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS exportedId', () => {});",
    '});',
    "const plainLengthOptions = { sql: 'INSERT INTO orders VALUES (?)', length: 0 };",
    'Array.from(plainLengthOptions);',
    'const { sql: plainLengthSql } = plainLengthOptions;',
    'writer.query(plainLengthSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS plainLengthId', () => {});",
    '});',
    "const dataSpreadOptions = { sql: 'INSERT INTO orders VALUES (?)', values: [] as unknown[] };",
    'const dataSpreadCopy = { ...dataSpreadOptions };',
    'const { sql: dataSpreadSql } = dataSpreadOptions;',
    'writer.query(dataSpreadSql, () => {',
    "  writer.query('SELECT LAST_INSERT_ID() AS dataSpreadId', () => {});",
    '});',
  ].join('\n');
  const lines = (header + source).split('\n');
  assert.deepEqual(
    reported(source).map((finding) => finding.line),
    ['plainLengthId', 'dataSpreadId'].map((alias) => lines.findIndex((line) => line.includes(alias)) + 1),
  );
});
