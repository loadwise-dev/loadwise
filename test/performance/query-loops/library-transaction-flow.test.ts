import assert from 'node:assert/strict';
import { test } from 'node:test';
import ts from 'typescript';
import { hasFunctionBody } from '../../../lib/performance/analysis/function-kinds.js';
import { isWriteSql } from '../../../lib/performance/query-loops/transaction-flow.js';
import { transactionSpans } from '../../../lib/performance/query-loops/transaction-spans.js';
import { lint, withProgram } from '../helpers.js';
import { libraryTransactionFiles } from './library-transaction-fixtures.js';
import type { Finding } from '../../../lib/shared/types.js';

// Lines with a trailing `// report` marker must be the only findings of the rule.
function assertRuleReports(ruleId: string, source: string, files: Record<string, string> = {}): void {
  const expected = source
    .split('\n')
    .flatMap((line, index) => (line.trimEnd().endsWith('// report') ? [index + 1] : []));
  const findings = lint(source, { ...libraryTransactionFiles, ...files }).filter(
    (finding: Finding) => finding.ruleId === ruleId,
  );
  assert.deepEqual(
    findings.map((finding) => finding.line),
    expected,
  );
}

const assertEscapes = (source: string, files?: Record<string, string>) =>
  assertRuleReports('orm-transaction-client-escape', source, files);
const assertExternalCalls = (source: string) => assertRuleReports('external-call-in-transaction', source);

test('ends a pg range at ROLLBACK on one branch but not at ROLLBACK TO SAVEPOINT', () => {
  assertEscapes(`import { Pool } from 'pg';
    const pool = new Pool();
    export async function run(invalid: boolean, partial: boolean) {
      const client = await pool.connect();
      await client.query('BEGIN');
      if (invalid) {
        await client.query('ROLLBACK');
        await pool.query('INSERT INTO audit VALUES (1)');
        return;
      }
      if (partial) await client.query('ROLLBACK TO SAVEPOINT before_audit');
      await pool.query('INSERT INTO audit VALUES (2)'); // report
      await client.query('COMMIT');
    }`);
});

test('reads quoted and computed binding keys and reports empty bindings', () => {
  assertEscapes(
    `import { Sequelize, Transaction } from 'sequelize';
    import { connection, model } from 'mongoose';
    import { Order } from './models';
    declare const sequelize: Sequelize;
    const Audit = model('Audit');
    export async function run(row: object, context: { current: Transaction }, key: string) {
      await sequelize.transaction(async (t) => {
        await Order.create(row, { 'transaction': context.current });
        await Order.create(row, { ['transaction']: context.current });
        await Order.create(row, { [key]: context.current });
        await Order.create(row, { transaction: undefined }); // report
        await Order.create(row, { 'transaction': null }); // report
        await Order.create(row, { transaction: t });
      });
      await connection.transaction(async (session) => {
        await Audit.updateOne({ id: 1 }, row).session(null); // report
        await Audit.updateOne({ id: 1 }, row).session(session);
      });
    }`,
    { 'models.ts': `import { Model } from 'sequelize'; export class Order extends Model {}` },
  );
});

test('reports CTE, REPLACE and commented writes but not a read-only CTE', () => {
  assertEscapes(`import { Pool } from 'pg';
    import { Pool as MysqlPool } from 'mysql2/promise';
    import postgres from 'postgres';
    const pool = new Pool();
    declare const mysqlPool: MysqlPool;
    const sql = postgres();
    export async function run(id: number) {
      const client = await pool.connect();
      await client.query('BEGIN');
      await pool.query('WITH moved AS (DELETE FROM queue RETURNING *) INSERT INTO audit SELECT * FROM moved'); // report
      await pool.query('WITH recent AS (SELECT 1) SELECT * FROM recent');
      await pool.query("WITH notes AS (SELECT 'insert into' AS text) SELECT * FROM notes");
      await pool.query('-- keep an audit row\\nINSERT INTO audit VALUES (1)'); // report
      await client.query('COMMIT');
      const conn = await mysqlPool.getConnection();
      await conn.beginTransaction();
      await mysqlPool.query('REPLACE INTO audit VALUES (1)'); // report
      await conn.commit();
      await sql.begin(async (tx) => {
        await tx\`update orders set paid = true where id = \${id}\`;
        await sql\`with target as (select \${id} as id) update audit set seen = true from target\`; // report
      });
    }`);
});

test('follows writes joined into Promise.all, returned from the callback or awaited through a const', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object, rows: object[]) {
      await knex.transaction(async (trx) => {
        await Promise.all([
          trx('orders').insert(row),
          knex('audit').insert(row), // report
        ]);
        await Promise.all(rows.map((item) => knex('audit').insert(item))); // report
        const pending = knex('audit').insert(row); // report
        await pending;
        const later = () => knex('audit').insert(row);
        return knex('audit').insert(row); // report
      });
    }`);
});

test('follows a named callback and a root-handle write inside a nested savepoint', () => {
  assertEscapes(`import { knex as connect, Knex } from 'knex';
    const knex = connect({});
    declare const row: object;
    async function work(trx: Knex.Transaction) {
      await trx('orders').insert(row);
      await knex('audit').insert(row); // report
    }
    export async function run() {
      await knex.transaction(work);
      await knex.transaction(async (trx) => {
        await trx.transaction(async (savepoint) => {
          await savepoint('orders').insert(row);
          await trx('orders').insert(row);
          await knex('audit').insert(row); // report
        });
      });
      let started: Knex.Transaction;
      started = await knex.transaction();
      await knex('audit').insert(row); // report
      await started.commit();
    }`);
});

test('keeps a write in a catch block before the rollback quiet', () => {
  assertEscapes(`import { Pool } from 'pg';
    const pool = new Pool();
    export async function run() {
      const client = await pool.connect();
      try {
        await client.query('BEGIN');
        await client.query('INSERT INTO orders VALUES (1)');
        await client.query('COMMIT');
      } catch (error) {
        await pool.query('INSERT INTO failures VALUES (1)');
        await client.query('ROLLBACK');
      }
    }`);
});

test('treats only a real CLS or transactionAsyncLocalStorage setting as routing', () => {
  assertEscapes(
    `import { Sequelize } from 'sequelize';
    import { connection, model, set } from 'mongoose';
    import { Order } from './models';
    declare const sequelize: Sequelize;
    const Audit = model('Audit');
    set('transactionAsyncLocalStorage', false);
    export async function run(row: object) {
      await sequelize.transaction(async () => {
        await Order.create(row); // report
      });
      await connection.transaction(async () => {
        await Audit.create(row); // report
      });
    }`,
    {
      'models.ts': `import { Model } from 'sequelize';
        // Sequelize.useCLS(namespace) is not enabled here.
        const setup = 'useCLS(ns)';
        export class Order extends Model {}`,
    },
  );
});

test('reports an HTTP call in a catch block before the rollback, not after it', () => {
  assertExternalCalls(`import got from 'got';
    import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run() {
      const conn = await pool.getConnection();
      try {
        await conn.beginTransaction();
        await conn.execute('INSERT INTO orders VALUES (1)');
        await conn.commit();
      } catch (error) {
        await got.post('https://alert.test'); // report
        await conn.rollback();
        await got.post('https://after.test');
      }
    }`);
});

test('keeps the main path inside the transaction after an unbraced conditional commit', () => {
  assertExternalCalls(`import got from 'got';
    import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run(done: boolean) {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      if (done) await conn.commit();
      await got.post('https://inside.test'); // report
      await conn.commit();
    }`);
});

test('follows external calls joined, returned or in a named callback, not a function returned through a local', () => {
  assertExternalCalls(`import got from 'got';
    import postgres from 'postgres';
    const sql = postgres();
    const work = async () => {
      await got.post('https://named.test'); // report
    };
    export async function run() {
      await sql.begin(work);
      await sql.begin(async () => {
        await Promise.all([got.post('https://joined.test')]); // report
        return got.post('https://returned.test'); // report
      });
      const send = await sql.begin(async () => {
        const later = async () => {
          await got.post('https://after.test');
        };
        return later;
      });
      await send();
    }`);
});

test('ignores named transactions inside unused local functions and keeps called helpers', () => {
  assertExternalCalls(`import got from 'got';
    import postgres from 'postgres';
    const sql = postgres();
    export async function run() {
      const work = async () => { await got.post('https://outside.test'); };
      const inside = async () => { await got.post('https://inside.test'); }; // report
      async function unused() { return sql.begin(work); }
      const used = async () => sql.begin(inside);
      await work();
      await used();
    }`);
});

test('does not classify SQL comments and quoted CTE text as writes', () => {
  assertEscapes(`import { Pool } from 'pg';
    const pool = new Pool();
    export async function run() {
      const client = await pool.connect();
      await client.query('BEGIN');
      await pool.query('WITH notes AS (SELECT /* DELETE FROM audit */ 1) SELECT * FROM notes');
      await pool.query('WITH "delete from" AS (SELECT 1) SELECT * FROM "delete from"');
      await pool.query('WITH notes AS (SELECT $tag$ DELETE FROM audit $tag$) SELECT * FROM notes');
      await pool.query('WITH notes AS (SELECT 1) UPDATE "audit log" SET seen = true'); // report
      await client.query('ROLLBACK /* keep outer transaction */ TO SAVEPOINT before_audit');
      await pool.query('INSERT INTO audit VALUES (1)'); // report
      await client.query('COMMIT');
    }`);
});

test('recognizes MySQL writes after a hash comment', () => {
  assertEscapes(`import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run() {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      await pool.query('# record audit\\nINSERT INTO audit VALUES (1)'); // report
      await conn.commit();
    }`);
});

test('disambiguates returned closure bindings and finds named overload implementations', () => {
  assertExternalCalls(`import got from 'got';
    import postgres from 'postgres';
    const sql = postgres();
    function work(tx: postgres.TransactionSql): Promise<void>;
    async function work(tx: postgres.TransactionSql) {
      await got.post('https://overload.test'); // report
    }
    export async function run() {
      await sql.begin(work);
      return sql.begin(async () => {
        const notify = async () => {
          await got.post('https://inside.test'); // report
        };
        await notify(); // report
        {
          const notify = async () => {
            await got.post('https://deferred.test');
          };
          return notify;
        }
      });
    }`);
});

test('reports returned aggregates and identifies the escaped write among bound writes', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      return knex.transaction(async (trx) => Promise.all([
        trx('orders').insert(row),
        knex('audit').insert(row), // report
      ]));
    }`);
  assertExternalCalls(`import got from 'got';
    import postgres from 'postgres';
    const sql = postgres();
    export async function run() {
      return sql.begin(async () => Promise.allSettled([
        got.post('https://aggregate.test'), // report
      ]));
    }`);
});

test('a local undefined binding still supplies a transaction', () => {
  assertEscapes(
    `import { Sequelize } from 'sequelize';
    import { Order } from './models';
    declare const sequelize: Sequelize;
    export async function run(row: object) {
      await sequelize.transaction(async (t) => {
        const undefined = t;
        await Order.create(row, { transaction: undefined });
      });
    }`,
    { 'models.ts': `import { Model } from 'sequelize'; export class Order extends Model {}` },
  );
});

test('reports a pg pool write before a handler commits the transaction', () => {
  assertEscapes(`import { Pool } from 'pg';
    const pool = new Pool();
    export async function run() {
      const client = await pool.connect();
      try {
        await client.query('BEGIN');
      } finally {
        await pool.query('INSERT INTO audit VALUES (1)'); // report
        await client.query('COMMIT');
      }
    }`);
});

test('finds the root handle beyond four nested savepoints', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      await knex.transaction(async (root) => {
        await root.transaction(async (first) => {
          await first.transaction(async (second) => {
            await second.transaction(async (third) => {
              await third.transaction(async (fourth) => {
                await fourth.transaction(async (fifth) => {
                  await fifth('orders').insert(row);
                  await knex('audit').insert(row); // report
                });
              });
            });
          });
        });
      });
    }`);
});

test('pairs assigned unmanaged starts and ends across shadowing by their bindings', () => {
  assertEscapes(`import { knex as connect, Knex } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      let trx: Knex.Transaction;
      trx = await knex.transaction();
      await knex('audit').insert(row); // report
      {
        const trx = await knex.transaction();
        await trx('orders').insert(row);
        await trx.commit();
      }
      await knex('audit').insert(row); // report
      await trx.commit();
      await knex('audit').insert(row);
    }`);
});

test('keeps work in a separate switch case inside an unmanaged transaction', () => {
  assertExternalCalls(`import got from 'got';
    import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run(mode: string) {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      switch (mode) {
        case 'finish':
          await conn.commit();
          await got.post('https://after-commit.test');
          break;
        default:
          await got.post('https://before-commit.test'); // report
          await conn.commit();
      }
    }`);
});

test('follows an outer-handle write stored in a promise returned by the transaction callback', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      await knex.transaction(async () => {
        const pending = knex('audit').insert(row); // report
        return pending;
      });
    }`);
});

test('follows external work spread into an awaited promise aggregate', () => {
  assertExternalCalls(`import got from 'got';
    import postgres from 'postgres';
    const sql = postgres();
    export async function run(paths: string[]) {
      await sql.begin(async () => {
        await Promise.allSettled([...paths.map((path) => got.post(path))]); // report
      });
    }`);
});

test('distinguishes shadowed payloads from the transaction bindings', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      await knex.transaction(async (trx) => {
        async function saveAudit(trx: object) {
          await knex('audit').insert({ trx }); // report
        }
        await saveAudit(row);
        await trx.transaction(async (savepoint) => {
          const trx = row;
          await knex('audit').insert(trx); // report
          await savepoint('orders').insert(trx);
        });
      });
    }`);
});

test('keeps external work in a nested handler inside the outer rollback range', () => {
  assertExternalCalls(`import got from 'got';
    import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run() {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      try {
        await conn.commit();
      } catch {
        try {
          await conn.query('select 1');
        } catch {
          await got.post('https://before-rollback.test'); // report
        }
        await conn.rollback();
        await got.post('https://after-rollback.test');
      }
    }`);
});

test('reports a local helper awaited inside the transaction even when its function is returned', () => {
  assertExternalCalls(`import got from 'got';
    import postgres from 'postgres';
    const sql = postgres();
    export async function run() {
      await sql.begin(async () => {
        const helper = async () => {
          await got.post('https://awaited-helper.test');
        };
        await helper(); // report
        return helper;
      });
    }`);
});

test('follows native promise aggregate chains to an awaited or returned result', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      await knex.transaction(async () => {
        Promise.all([knex('audit').insert(row)]).then(() => {});
        await Promise.all([knex('audit').insert(row)]).then(() => {}).catch(() => {}); // report
        return Promise.allSettled([knex('audit').insert(row)]).finally(() => {}); // report
      });
    }`);
});

test('recognizes ambient globalThis.Promise aggregates but not a local facade', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      await knex.transaction(async () => {
        await globalThis.Promise.all([knex('audit').insert(row)]); // report
        return globalThis.Promise.allSettled([knex('audit').insert(row)]); // report
      });
    }
    export async function local(row: object, globalThis: { Promise: typeof Promise }) {
      await knex.transaction(async () => {
        await globalThis.Promise.all([knex('audit').insert(row)]);
      });
    }`);
});

test('ends a committed range at its actual conditional branch, past plain nested blocks', () => {
  assertExternalCalls(`import got from 'got';
    import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run(done: boolean) {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      if (done) {
        {
          await conn.commit();
        }
        await got.post('https://after-commit.test');
      } else {
        await got.post('https://before-commit.test'); // report
        await conn.commit();
      }
    }`);
});

test('follows built-in array map into Promise aggregates, not custom map methods', () => {
  assertExternalCalls(`import got from 'got';
    import { knex as connect } from 'knex';
    const knex = connect({});
    const ignored = { map: (_fn: () => unknown) => [] as unknown[] };
    export async function run(urls: string[]) {
      await knex.transaction(async () => {
        await Promise.allSettled(ignored.map(() => got.post('https://custom-map.test')));
        await Promise.allSettled(urls.map((url) => got.post(url))); // report
      });
    }`);
});

test('checks unmanaged transaction window at the consuming await or aggregate', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function afterCommit(row: object) {
      const trx = await knex.transaction();
      const pending = knex('audit').insert(row);
      await trx.commit();
      await pending;
    }
    export async function afterCommitAggregate(row: object) {
      const trx = await knex.transaction();
      const pending = knex('audit').insert(row);
      await trx.commit();
      await Promise.all([pending]);
    }
    export async function acrossTransactions(row: object) {
      const trx1 = await knex.transaction();
      const pending = knex('audit').insert(row);
      await trx1.commit();
      const trx2 = await knex.transaction();
      await pending;
      await trx2.commit();
    }
    export async function beforeCommit(row: object) {
      const trx = await knex.transaction();
      const pending = knex('audit').insert(row); // report
      await pending;
      await trx.commit();
    }`);
});

test('ignores SELECT projections, repeated JOINs without SET, and generator map callbacks', () => {
  const joins = Array.from({ length: 30 }, (_, index) => `JOIN t${index} ON a.id=t${index}.id`).join(' ');
  assertEscapes(`import { Pool } from 'pg';
    import { knex as connect } from 'knex';
    const pool = new Pool();
    const knex = connect({});
    export async function run(rows: object[]) {
      const client = await pool.connect();
      await client.query('BEGIN');
      await pool.query('WITH c AS (SELECT 1) SELECT * FROM update a ${joins}');
      await pool.query('WITH c AS (SELECT 1) SELECT update foo, bar set FROM t');
      await pool.query('WITH c AS (SELECT 1) UPDATE t SET count = 1'); // report
      await client.query('COMMIT');
      await knex.transaction(async () => {
        await Promise.all(rows.map(function* (row) {
          return knex('audit').insert(row);
        }));
      });
    }`);
});

test('classifies every top-level statement and MySQL hash comments in any dialect', () => {
  // A read before the write does not hide it.
  assert.equal(isWriteSql('SELECT 1; UPDATE audit SET seen = true'), true);
  assert.equal(isWriteSql('BEGIN; DELETE FROM audit'), true);
  assert.equal(isWriteSql('SELECT 1; SELECT 2'), false);
  assert.equal(isWriteSql('WITH recent AS (SELECT 1) SELECT * FROM recent; UPDATE audit SET seen = true'), true);
  // A `#` line comment cannot start a statement in either dialect, so it never hides a later write.
  assert.equal(isWriteSql('# audit\nREPLACE INTO audit VALUES (1)'), true);
  assert.equal(isWriteSql('SELECT 1; # audit\nUPDATE audit SET seen = true'), true);
  assert.equal(isWriteSql('SELECT 1 /* ; DELETE FROM audit */'), false);
});

test('reports a write in a later statement of raw SQL', () => {
  assertEscapes(`import { Pool } from 'pg';
    const pool = new Pool();
    export async function run() {
      const client = await pool.connect();
      await client.query('BEGIN');
      await pool.query('SELECT 1; UPDATE audit SET seen = true'); // report
      await pool.query('SELECT 1; SELECT 2');
      await client.query('COMMIT');
    }`);
});

test('bounds SQL nesting so a deeply nested CTE cannot exhaust the stack', () => {
  const nested = (depth: number, body = 'SELECT 1'): string =>
    `WITH c AS ${'('.repeat(depth)}${body}${')'.repeat(depth)}`;
  // A read-only statement stays classified as a read at any depth instead of overflowing the stack.
  assert.equal(isWriteSql(nested(20_000)), false);
  // Past the traversal budget the statement is left unclassified rather than reported as a write.
  assert.equal(isWriteSql(nested(20_000, 'DELETE FROM audit')), false);
  // Shallow CTE writes stay detectable.
  assert.equal(isWriteSql(nested(4, 'DELETE FROM audit')), true);
  assert.equal(isWriteSql('WITH c AS (SELECT 1) UPDATE audit SET seen = true'), true);
});

test('analyzes a file whose transaction holds a deeply nested read-only CTE', () => {
  const sql = `WITH c AS ${'('.repeat(8000)}SELECT 1${')'.repeat(8000)}`;
  assertEscapes(`import { Pool } from 'pg';
    const pool = new Pool();
    export async function run() {
      const client = await pool.connect();
      await client.query('BEGIN');
      await pool.query('${sql}');
      await client.query('COMMIT');
    }`);
});

// Trimmed TypeORM shapes for the transaction-boundary and raw-SQL tests below.
const typeormFiles = {
  'node_modules/typeorm/index.d.ts': `
    export class EntityManager {
      query(sql: string): Promise<unknown>;
      transaction<T>(run: (manager: EntityManager) => Promise<T>): Promise<T>;
    }
    export class DataSource extends EntityManager {}
    export class QueryRunner {
      manager: EntityManager;
      startTransaction(): Promise<void>;
      commitTransaction(): Promise<void>;
      rollbackTransaction(): Promise<void>;
    }
  `,
};

test('classifies writes after non-empty quoted CTE names in every dialect', () => {
  // The masked text keeps a quoted CTE name as an empty quoted identifier, so the following
  // statement is still found in both the MySQL and the other dialect masking paths.
  for (const mysql of [false, true]) {
    assert.equal(isWriteSql('WITH "cte one" AS (INSERT INTO audit VALUES (1)) SELECT 1', mysql), true);
    assert.equal(isWriteSql('WITH `cte one` AS (DELETE FROM audit) SELECT 1', mysql), true);
    assert.equal(isWriteSql('WITH "cte one" AS (SELECT 1) SELECT * FROM "cte one"', mysql), false);
  }
});

test('follows a local promise through a catch or finally chain', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      await knex.transaction(async () => {
        const pending = knex('audit').insert(row); // report
        await pending.catch(() => {});
        const settled = knex('audit').insert(row); // report
        await settled.finally(() => {});
      });
    }`);
});

test('searches a shared promise tree once per node when resolving const consumers', () => {
  // Each promise joins its predecessor twice; without a visited set the consumer search doubles at
  // every level (over a million lookups at this depth) instead of walking each node once.
  const declarations = Array.from(
    { length: 20 },
    (_, index) => `        const p${index + 1} = Promise.all([p${index}, p${index}]);`,
  );
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      await knex.transaction(async () => {
        const p0 = knex('audit').insert(row);
${declarations.join('\n')}
        void p20;
      });
    }`);
});

test('ends a reassigned transaction handle at its own commit and keeps the first one open', () => {
  assertEscapes(`import { knex as connect, Knex } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      let trx: Knex.Transaction;
      trx = await knex.transaction();
      const first = trx;
      trx = await knex.transaction();
      await trx.commit();
      await knex('audit').insert(row); // report
      await first.commit();
    }`);
});

test('pairs a commit through an alias with the transaction that alias captured', () => {
  // `first` captured `trx` while it held the transaction opened on `knexA`. Committing `first` ends
  // that transaction, not the one later assigned to `trx` from `knexB`, so the root-handle write
  // after the commit runs outside the captured transaction.
  const before = `import { knex as connect, Knex } from 'knex';
    const knexA = connect({});
    const knexB = connect({});
    export async function run(row: object) {
      let trx: Knex.Transaction;
      trx = await knexA.transaction();
      const first = trx;
      trx = await knexB.transaction();
`;
  // `knexA`'s transaction ended at `first.commit()`, so the write runs outside it.
  assertEscapes(`${before}      await first.commit();
      await knexA('audit').insert(row);
      await trx.commit();
    }`);
  // Committing the assigned handle first leaves `knexA`'s transaction open, so the write still
  // escapes it: the alias did not capture the later transaction.
  assertEscapes(`${before}      await trx.commit();
      await knexA('audit').insert(row); // report
      await first.commit();
    }`);
});

test('a script-global alias captured in another file cannot commit the current transaction by offset', () => {
  const source = `import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run() {
      trx = await knex.transaction();
      await previous.commit();
      await trx.commit();
    }`;
  withProgram(
    source,
    {
      ...libraryTransactionFiles,
      'earlier.ts': "declare let trx: import('knex').Knex.Transaction; const previous = trx;",
    },
    (program, file) => {
      const owner = file.statements.find(ts.isFunctionDeclaration);
      assert.ok(owner && hasFunctionBody(owner));
      const spans = transactionSpans(owner, program.getTypeChecker());
      assert.deepEqual(
        spans.map(({ end }) => end),
        [source.indexOf('trx.commit()')],
      );
    },
    { moduleDetection: ts.ModuleDetectionKind.Legacy },
  );
});

test('pairs a later transaction on a persistent client with the alias that names it', () => {
  // `alias` names the same pg client, so the second BEGIN on `client` is the transaction `alias`
  // commits: the call between the two transactions runs outside both.
  assertExternalCalls(`import { Pool } from 'pg';
    import got from 'got';
    declare const pool: Pool;
    export async function run() {
      const client = await pool.connect();
      await client.query('BEGIN');
      const alias = client;
      try {
        await client.query('COMMIT');
      } finally {}
      await got.post('https://between.test');
      await client.query('BEGIN');
      await alias.query('COMMIT');
    }`);
  // A mysql2 connection is one persistent handle the same way.
  assertExternalCalls(`import { Pool } from 'mysql2/promise';
    import got from 'got';
    declare const pool: Pool;
    export async function run() {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      const alias = conn;
      await conn.commit();
      await got.post('https://between.test');
      await conn.beginTransaction();
      await alias.commit();
    }`);
});

test('keeps the outer QueryRunner window open after an inner savepoint rollback', () => {
  assertRuleReports(
    'external-call-in-transaction',
    `import got from 'got';
    import { QueryRunner } from 'typeorm';
    declare const runner: QueryRunner;
    export async function run() {
      await runner.startTransaction();
      await runner.startTransaction();
      await runner.rollbackTransaction();
      await got.post('https://inside-outer.test'); // report
      await runner.commitTransaction();
    }`,
    typeormFiles,
  );
});

test('ignores generator callback bodies that the transaction libraries never run', () => {
  assertExternalCalls(`import got from 'got';
    import postgres from 'postgres';
    const sql = postgres();
    async function* namedWork() {
      await got.post('https://named-generator.test');
    }
    export async function run() {
      await sql.begin(namedWork);
      await sql.begin(function* () {
        await got.post('https://inline-generator.test');
      });
      await sql.begin(async () => {
        await got.post('https://real-callback.test'); // report
      });
    }`);
});

test('does not attribute work when only an uncalled helper passes it to the transaction', () => {
  assertExternalCalls(`import got from 'got';
    import postgres from 'postgres';
    const sql = postgres();
    export async function run() {
      const work = async () => {
        await got.post('https://outside.test');
      };
      function start() {
        return sql.begin(work);
      }
      function dead() {
        return start;
      }
      await work();
    }`);
});

test('reports a write in a helper the callback awaits and also returns', () => {
  assertEscapes(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      await knex.transaction(async () => {
        const helper = async () => {
          await knex('audit').insert(row); // report
        };
        await helper();
        return helper;
      });
    }`);
});

test('resolves literal template interpolations in raw TypeORM SQL', () => {
  assertRuleReports(
    'typeorm-transaction-client-escape',
    `import { DataSource } from 'typeorm';
    declare const dataSource: DataSource;
    export async function run() {
      await dataSource.transaction(async () => {
        await dataSource.query(\`SELECT 1 \${'--'}; UPDATE audit SET seen = true\`);
        await dataSource.query(\`DELETE FROM audit WHERE id = \${1}\`); // report
      });
    }`,
    typeormFiles,
  );
});

test('checks the write against every plausible SQL dialect when drivers are mixed', () => {
  const mysqlSource = {
    'mysql-data-source.ts': `import { DataSource } from 'typeorm';
      export const mysqlDataSource = new DataSource({ type: 'mysql' });`,
  };
  const source = (sql: string, extra = '', marker = '') => `import { DataSource } from 'typeorm';
    import { mysqlDataSource } from './mysql-data-source';
    declare const dataSource: DataSource;
    ${extra}
    export async function run() {
      await dataSource.transaction(async () => {
        await mysqlDataSource.query(${JSON.stringify(sql)});${marker}
      });
    }`;
  // MySQL reads `#` to the end of the line; the other dialect reads an operator, so the write only
  // exists under one reading and is not reported.
  assertRuleReports(
    'typeorm-transaction-client-escape',
    source(
      'SELECT 1 # note; UPDATE audit SET seen = true',
      "export const postgresDataSource = new DataSource({ type: 'postgres' });",
    ),
    { ...typeormFiles, ...mysqlSource },
  );
  // A write both readings agree on is still reported.
  assertRuleReports(
    'typeorm-transaction-client-escape',
    source(
      'DELETE FROM audit',
      "export const postgresDataSource = new DataSource({ type: 'postgres' });",
      ' // report',
    ),
    { ...typeormFiles, ...mysqlSource },
  );
  // A proven MySQL driver masks the hash comment instead of reporting a write only MySQL would not run.
  assertRuleReports('typeorm-transaction-client-escape', source('SELECT 1 # note; UPDATE audit SET seen = true'), {
    ...typeormFiles,
    ...mysqlSource,
  });
});

test('keeps work after a braced conditional commit on the transaction-open path', () => {
  assertExternalCalls(`import got from 'got';
    import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run(done: boolean) {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      if (done) {
        await conn.commit();
      }
      await got.post('https://maybe-inside.test'); // report
      await conn.commit();
    }`);
});

test('reports work in a switch case that can be entered with the transaction open', () => {
  // The next case is reached directly without running the previous case's commit, so its call runs
  // inside the transaction on that path even though fallthrough also reaches it after the commit.
  assertExternalCalls(`import got from 'got';
    import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run(mode: string) {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      switch (mode) {
        case 'finish':
          await conn.commit();
        case 'next':
          if (mode === 'finish') {
            await got.post('https://after-commit.test'); // report
          }
          break;
        default:
          await conn.commit();
      }
    }`);
});
