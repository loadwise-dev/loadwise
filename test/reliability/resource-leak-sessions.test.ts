import assert from 'node:assert/strict';
import test from 'node:test';
import { checkResourceLeaks } from '../../lib/reliability/resource-leaks.js';
import { withProgram } from '../performance/helpers.js';

const packages = {
  'node_modules/knex/index.d.ts': [
    'export interface Transaction { (table: string): { insert(row: object): Promise<void> }; commit(): Promise<void>; rollback(): Promise<void> }',
    'export interface Knex { (table: string): { transacting(trx: Transaction): Promise<void> }; transaction(config?: object): Promise<Transaction>; transaction<T>(scope: (trx: Transaction) => Promise<T>): Promise<T> }',
  ].join('\n'),
  'node_modules/sequelize/index.d.ts': [
    'export declare class Transaction { commit(): Promise<void>; rollback(): Promise<void> }',
    'export declare class Sequelize { transaction(options?: object): Promise<Transaction>; query(sql: string, options?: object): Promise<unknown> }',
  ].join('\n'),
  'node_modules/kysely/index.d.ts': [
    'export interface Executable<T> { execute(): Promise<T> }',
    'export interface ControlledTransaction { commit(): Executable<void>; rollback(): Executable<void>; selectFrom(table: string): Executable<unknown[]> }',
    'export declare class Kysely { startTransaction(): Executable<ControlledTransaction> }',
  ].join('\n'),
  'node_modules/postgres/index.d.ts': [
    'export interface ReservedSql { (strings: TemplateStringsArray, ...values: unknown[]): Promise<unknown>; release(): void }',
    'export interface Sql { reserve(): Promise<ReservedSql> }',
  ].join('\n'),
  'node_modules/mongodb/index.d.ts': [
    'export declare class ClientSession { endSession(): Promise<void>; withTransaction(work: () => Promise<void>): Promise<void> }',
    'export declare class Collection { insertOne(doc: object, options?: object): Promise<void> }',
    'export declare class MongoClient { startSession(): ClientSession }',
  ].join('\n'),
  'node_modules/mongoose/index.d.ts': [
    "import type { ClientSession } from 'mongodb';",
    'export declare function startSession(): Promise<ClientSession>;',
  ].join('\n'),
  'node_modules/mysql2/index.d.ts': [
    'export interface PoolConnection { query(sql: string, callback: () => void): void; release(): void }',
    'export interface Pool { getConnection(callback: (error: Error | null, connection: PoolConnection) => void): void }',
  ].join('\n'),
};

const header = [
  "import type { Knex } from 'knex';",
  "import type { Sequelize } from 'sequelize';",
  "import type { Kysely } from 'kysely';",
  "import type { Sql } from 'postgres';",
  "import type { MongoClient, Collection } from 'mongodb';",
  "import { startSession } from 'mongoose';",
  "import type { Pool } from 'mysql2';",
  'declare const knex: Knex, sequelize: Sequelize, db: Kysely, sql: Sql, client: MongoClient, orders: Collection, pool: Pool;',
];

function leakLines(...body: string[]): number[] {
  return withProgram([...header, ...body].join('\n'), packages, (program, sourceFile) =>
    checkResourceLeaks(sourceFile, 'main.ts', program.getTypeChecker()),
  )
    .filter(({ ruleId }) => ruleId === 'db-pool-client-not-released')
    .map(({ line }) => Number(line) - header.length);
}

test('callback checkout guards and method reads do not release a connection', () => {
  const checkout = (body: string) => `pool.getConnection((err, conn) => { ${body} });`;
  assert.deepEqual(
    leakLines(
      checkout('if (err || !conn) return; conn.query("SELECT 1", () => {});'),
      checkout('if (conn == null) return; void conn.release;'),
      checkout('if (conn) conn["destroy"];'),
      checkout('conn && conn.release;'),
      checkout('if (conn) conn["release"]();'),
      checkout('if (err || !conn) return; conn.query("SELECT 1", () => conn.release());'),
      checkout('if (conn) transfer(conn);'),
    ),
    [1, 2, 3, 4],
  );
});

test('reports unmanaged transactions, reservations and sessions that are not ended on every path', () => {
  assert.deepEqual(
    leakLines(
      'export async function a() {',
      '  const trx = await knex.transaction();',
      "  await trx('orders').insert({});",
      '  await trx.commit();',
      '}',
      'export async function b() {',
      '  const t = await sequelize.transaction();',
      "  await sequelize.query('UPDATE orders SET paid = true', { transaction: t });",
      '  await t.commit();',
      '}',
      'export async function c() {',
      '  const trx = await db.startTransaction().execute();',
      "  await trx.selectFrom('orders').execute();",
      '}',
      'export async function d() {',
      '  const reserved = await sql.reserve();',
      '  await reserved`select 1`;',
      '}',
      'export async function e() {',
      '  const session = client.startSession();',
      '  await orders.insertOne({}, { session });',
      '}',
      'export async function f() {',
      '  const session = await startSession();',
      '  await session.withTransaction(async () => { await orders.insertOne({}, { session }); });',
      '}',
      'pool.getConnection((error, connection) => {',
      "  connection.query('SELECT 1', () => {});",
      '});',
    ),
    [2, 7, 12, 16, 20, 24, 27],
  );
});

test('transactions, reservations and sessions ended on every path or handed on stay quiet', () => {
  assert.deepEqual(
    leakLines(
      'export async function a() {',
      '  const trx = await knex.transaction();',
      "  try { await knex('orders').transacting(trx); await trx.commit(); }",
      '  catch (error) { await trx.rollback(); throw error; }',
      '}',
      'export async function b() {',
      '  const t = await sequelize.transaction();',
      "  try { await sequelize.query('UPDATE orders SET paid = true', { transaction: t }); await t.commit(); }",
      '  catch (error) { await t.rollback(); throw error; }',
      '}',
      'export async function c() {',
      '  const trx = await db.startTransaction().execute();',
      '  return trx;',
      '}',
      'export async function d() {',
      '  const reserved = await sql.reserve();',
      '  try { await reserved`select 1`; } finally { reserved.release(); }',
      '}',
      'export async function e() {',
      '  const session = client.startSession();',
      '  try { await orders.insertOne({}, { session }); } finally { await session.endSession(); }',
      '}',
      'export async function f() {',
      '  await knex.transaction(async (trx) => { await trx.commit(); });',
      '}',
      'pool.getConnection((error, connection) => {',
      "  connection.query('SELECT 1', () => connection.release());",
      '});',
    ),
    [],
  );
});

test('a Kysely commit or rollback that is never executed does not end the transaction', () => {
  assert.deepEqual(
    leakLines(
      'export async function a() {',
      '  const trx = await db.startTransaction().execute();',
      '  await trx.commit();',
      '}',
      'export async function b() {',
      '  const trx = await db.startTransaction().execute();',
      "  try { await trx.selectFrom('orders').execute(); await trx.commit().execute(); }",
      '  catch (error) { await trx.rollback().execute(); throw error; }',
      '}',
    ),
    [2],
  );
});

test('Kysely finally branches release only when the command is executed', () => {
  assert.deepEqual(
    leakLines(
      'export async function commit(ok: boolean) {',
      '  const trx = await db.startTransaction().execute();',
      '  try {} finally { if (ok) return trx.commit().execute(); await trx.rollback().execute(); }',
      '}',
      'export async function rollback(ok: boolean) {',
      '  const trx = await db.startTransaction().execute();',
      '  try {} finally { if (ok) await trx.commit().execute(); if (!ok) await trx.rollback().execute(); }',
      '}',
      'export async function missing(ok: boolean) {',
      '  const trx = await db.startTransaction().execute();',
      '  try {} finally { if (ok) return trx.commit(); await trx.rollback().execute(); }',
      '}',
    ),
    [10],
  );
});

test('options on ownership helpers still hand the database resource off', () => {
  assert.deepEqual(
    leakLines(
      "import type { Transaction } from 'sequelize';",
      "import type { ClientSession } from 'mongodb';",
      'const owner = {',
      '  async commit({ transaction }: { transaction: Transaction }) { await transaction.commit(); },',
      '  async end({ session }: { session: ClientSession }) { await session.endSession(); },',
      '};',
      'export async function saveOrder() {',
      '  const transaction = await sequelize.transaction();',
      '  await owner.commit({ transaction });',
      '}',
      'export async function closeSession() {',
      '  const session = client.startSession();',
      '  await owner.end({ session });',
      '}',
    ),
    [],
  );
});
