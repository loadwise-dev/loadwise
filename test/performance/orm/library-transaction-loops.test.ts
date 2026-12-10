import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import { libraryTransactionFiles } from '../query-loops/library-transaction-fixtures.js';
import type { Finding } from '../../../lib/shared/types.js';

const files = {
  ...libraryTransactionFiles,
  'node_modules/@prisma/client/index.d.ts': `
    export class PrismaClient { $transaction<T>(fn: (tx: PrismaClient) => Promise<T>): Promise<T>; $transaction<T>(queries: Promise<T>[]): Promise<T[]> }
  `,
  'node_modules/@mikro-orm/core/index.d.ts': `
    export class EntityManager { transactional<T>(run: (em: EntityManager) => Promise<T>): Promise<T> }
  `,
};

function loopFindings(source: string): Finding[] {
  return lint(source, files).filter((finding: Finding) =>
    /transaction-in-loop|service-query-in-loop/.test(finding.ruleId),
  );
}

// Lines with a trailing `// report` marker must be the only findings, all from orm-transaction-in-loop.
function assertLoopReports(source: string): Finding[] {
  const expected = source
    .split('\n')
    .flatMap((line, index) => (line.trimEnd().endsWith('// report') ? [index + 1] : []));
  const findings = loopFindings(source);
  assert.deepEqual(
    findings.map((finding) => `${finding.ruleId}:${finding.line}`),
    expected.map((line) => `orm-transaction-in-loop:${line}`),
  );
  return findings;
}

test('reports a loop over private helpers that each open a library transaction', () => {
  const findings = assertLoopReports(`import { PrismaClient } from '@prisma/client';
    import { EntityManager } from '@mikro-orm/core';
    import { knex as connect } from 'knex';
    import { Kysely } from 'kysely';
    import { ClientSession } from 'mongodb';
    import postgres from 'postgres';
    declare const prisma: PrismaClient, em: EntityManager, db: Kysely<unknown>, session: ClientSession;
    const knex = connect({});
    const sql = postgres();
    class Importer {
      async run(rows: number[]) {
        for (const row of rows) await this.prismaRow(row); // report
        for (const row of rows) await this.prismaBatch(row); // report
        for (const row of rows) await this.mikroRow(row); // report
        for (const row of rows) await this.knexRow(row); // report
        for (const row of rows) await this.kyselyRow(row); // report
        for (const row of rows) await this.mongoRow(row); // report
        for (const row of rows) await this.postgresRow(row); // report
        for (const row of rows) { await this.knexRow(row); break; }
        await this.knexRow(0);
      }
      private async prismaRow(row: number) { await prisma.$transaction(async () => row); }
      private async prismaBatch(row: number) { await prisma.$transaction([Promise.resolve(row)]); }
      private async mikroRow(row: number) { await em.transactional(async () => row); }
      private async knexRow(row: number) { await knex.transaction(async () => row); }
      private async kyselyRow(row: number) { await db.transaction().execute(async () => row); }
      private async mongoRow(row: number) { await session.withTransaction(async () => row); }
      private async postgresRow(row: number) { await sql.begin(async () => row); }
    }`);
  assert.match(findings[0].message, /Prisma transaction/);
  assert.match(findings[3].message, /Knex transaction/);
});

test('reports a loop over a private helper that runs BEGIN and COMMIT on a pg client', () => {
  assertLoopReports(`import { Pool } from 'pg';
    import { Pool as MysqlPool } from 'mysql2/promise';
    declare const pool: Pool, mysqlPool: MysqlPool;
    class Importer {
      async run(rows: number[]) {
        for (const row of rows) await this.pgRow(row); // report
        for (const row of rows) await this.mysqlRow(row); // report
      }
      private async pgRow(row: number) {
        const client = await pool.connect();
        try {
          await client.query('BEGIN');
          await client.query('INSERT INTO orders VALUES ($1)', [row]);
          await client.query('COMMIT');
        } finally {
          client.release();
        }
      }
      private async mysqlRow(row: number) {
        const conn = await mysqlPool.getConnection();
        await conn.beginTransaction();
        await conn.execute('INSERT INTO orders VALUES (?)', [row]);
        await conn.commit();
        conn.release();
      }
    }`);
});

test('reports a loop over a helper that stores its transaction result before returning it', () => {
  assertLoopReports(`import { knex as connect } from 'knex';
    const knex = connect({});
    class Importer {
      async run(rows: object[]) {
        for (const row of rows) await this.importRow(row); // report
      }
      private async importRow(row: object) {
        const result = await knex.transaction(async (trx) => trx('orders').insert(row));
        return result;
      }
    }`);
});
