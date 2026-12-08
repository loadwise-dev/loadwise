import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import { libraryTransactionFiles } from './library-transaction-fixtures.js';
import type { Finding } from '../../../lib/shared/types.js';

// Lines with a trailing `// report` marker must be the only external-call findings.
function assertExternalCalls(source: string): void {
  const expected = source
    .split('\n')
    .flatMap((line, index) => (line.trimEnd().endsWith('// report') ? [index + 1] : []));
  const findings = lint(source, libraryTransactionFiles).filter(
    (finding: Finding) => finding.ruleId === 'external-call-in-transaction',
  );
  assert.deepEqual(
    findings.map((finding) => finding.line),
    expected,
  );
}

test('reports an HTTP call inside Kysely, Objection, postgres.js and Mongoose transaction callbacks', () => {
  assertExternalCalls(`import got from 'got';
    import { Kysely } from 'kysely';
    import { Model } from 'objection';
    import postgres from 'postgres';
    import { connection } from 'mongoose';
    declare const db: Kysely<unknown>;
    const sql = postgres();
    class Person extends Model {}
    export async function run() {
      await db.transaction().execute(async () => {
        await got.post('https://kysely.test'); // report
      });
      await Person.transaction(async () => {
        await got.post('https://objection.test'); // report
      });
      await sql.begin('isolation level serializable', async () => {
        await got.post('https://postgres.test'); // report
      });
      await connection.transaction(async () => {
        await got.post('https://mongoose.test'); // report
      });
      await db.insertInto('orders').values({}).execute();
      await got.post('https://outside.test');
    }`);
});

test('reports an HTTP call inside unmanaged mysql2, Sequelize and Knex transactions only before commit', () => {
  assertExternalCalls(`import got from 'got';
    import { Pool } from 'mysql2/promise';
    import { Sequelize } from 'sequelize';
    import { knex as connect } from 'knex';
    declare const pool: Pool;
    declare const sequelize: Sequelize;
    const knex = connect({});
    export async function mysql() {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      await got.post('https://mysql.test'); // report
      await conn.commit();
      await got.post('https://after.test');
    }
    export async function sequelizeTransaction() {
      const t = await sequelize.transaction();
      await got.post('https://sequelize.test'); // report
      await t.commit();
      await got.post('https://after.test');
    }
    export async function knexTransaction() {
      const trx = await knex.transaction();
      await got.post('https://knex.test'); // report
      await trx.commit();
      await got.post('https://after.test');
    }`);
});

test('ignores an HTTP call after an early commit on another branch', () => {
  assertExternalCalls(`import got from 'got';
    import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run(id: number, skipWrite: boolean) {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      if (skipWrite) {
        await conn.commit();
        await got.post('https://after.test');
        return;
      }
      await got.post('https://inside.test'); // report
      await conn.execute('INSERT INTO orders VALUES (?)', [id]);
      await conn.commit();
    }`);
});

test('ignores an HTTP call after an early rollback of an unmanaged transaction', () => {
  assertExternalCalls(`import got from 'got';
    import { Sequelize } from 'sequelize';
    declare const sequelize: Sequelize;
    export async function run(invalid: boolean) {
      const t = await sequelize.transaction();
      if (invalid) {
        await t.rollback();
        await got.post('https://after.test');
        return;
      }
      await got.post('https://inside.test'); // report
      await t.commit();
    }`);
});

test('ignores an HTTP call in a function the transaction callback returns', () => {
  assertExternalCalls(`import got from 'got';
    import postgres from 'postgres';
    const sql = postgres();
    export async function run() {
      const send = await sql.begin(async () => {
        await got.post('https://inside.test'); // report
        return async () => {
          await got.post('https://after.test');
        };
      });
      await send();
    }`);
});
