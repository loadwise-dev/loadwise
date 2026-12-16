import test from 'node:test';
import assert from 'node:assert/strict';
import { lint, requireContextualReason, withProgram } from '../helpers.js';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import type { Finding } from '../../../lib/shared/types.js';
import { tempProject } from '../../shared/temp-project.js';

const ruleId = 'orm-unfiltered-write';
const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');

function reportedLines(source: string, files: Record<string, string>): number[] {
  return lint(source, files)
    .filter((finding) => finding.ruleId === ruleId)
    .map(({ line }) => line ?? 0);
}

const prismaFiles = {
  'node_modules/.prisma/client/index.d.ts': `export interface UserDelegate {
  updateMany(args: { where?: object; data: object }): Promise<{ count: number }>;
  deleteMany(args?: { where?: object }): Promise<{ count: number }>;
}
export declare class PrismaClient { user: UserDelegate }`,
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
};

test('Prisma updateMany and deleteMany without a where are reported', () => {
  const source = `import { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
declare const filter: object;
export async function run(id: number) {
  await prisma.user.deleteMany();
  await prisma.user.deleteMany({});
  await prisma.user.updateMany({ data: { active: false } });
  await prisma.user.updateMany({ where: {}, data: { active: false } });
  await prisma.user.deleteMany({ where: { id } });
  await prisma.user.updateMany({ where: { id }, data: { active: false } });
  await prisma.user.deleteMany({ ...filter });
  await prisma.user.deleteMany(filter);
}`;
  assert.deepEqual(reportedLines(source, prismaFiles), [5, 6, 7, 8]);
});

const mongoFiles = {
  'node_modules/mongodb/index.d.ts': `export declare class Collection {
  updateMany(filter: object, update: object): Promise<unknown>;
  deleteMany(filter?: object): Promise<unknown>;
}
export declare class Db { collection(name: string): Collection }`,
  'node_modules/mongoose/index.d.ts': `export declare class Query<T> extends Promise<T> {
  where(path: string, value: unknown): this;
  exec(): Promise<T>;
  updateMany(filter?: object, update?: object): this;
  deleteMany(filter?: object): this;
}
export interface Model<T> {
  updateMany(filter: object, update: object): Query<unknown>;
  deleteMany(filter?: object): Query<unknown>;
}
export declare function model<T>(name: string): Model<T>;`,
};

test('MongoDB and Mongoose writes with an empty filter are reported', () => {
  const source = `import { Db } from 'mongodb';
import { model } from 'mongoose';
declare const db: Db;
const User = model<object>('User');
export async function run(id: string) {
  await db.collection('users').deleteMany({});
  await db.collection('users').updateMany({}, { $set: { active: false } });
  await User.deleteMany({});
  await User.updateMany({}, { $set: { active: false } }).exec();
  await db.collection('users').deleteMany({ _id: id });
  await User.deleteMany({ _id: id });
  await User.deleteMany().where('tenant', id);
  await User.updateMany({ active: true }, { $set: { active: false } });
}`;
  assert.deepEqual(reportedLines(source, mongoFiles), [6, 7, 8, 9]);
});

const mikroFiles = {
  'node_modules/@mikro-orm/core/index.d.ts': `export declare class EntityManager {
  nativeDelete<T>(entityName: new () => T, where: object): Promise<number>;
  nativeUpdate<T>(entityName: new () => T, where: object, data: object): Promise<number>;
}
export declare class EntityRepository<T> {
  nativeDelete(where: object): Promise<number>;
  nativeUpdate(where: object, data: object): Promise<number>;
}`,
};

test('MikroORM native writes with an empty filter are reported', () => {
  const source = `import { EntityManager, EntityRepository } from '@mikro-orm/core';
class User { id = 0 }
declare const em: EntityManager;
declare const users: EntityRepository<User>;
export async function run(id: number) {
  await em.nativeDelete(User, {});
  await em.nativeUpdate(User, {}, { active: false });
  await users.nativeDelete({});
  await em.nativeDelete(User, { id });
  await users.nativeUpdate({ id }, { active: false });
}`;
  assert.deepEqual(reportedLines(source, mikroFiles), [6, 7, 8]);
});

const knexFiles = {
  'node_modules/knex/index.d.ts': `export interface QueryBuilder extends Promise<number> {
  where(...args: unknown[]): QueryBuilder;
  whereIn(column: string, values: unknown[]): QueryBuilder;
  update(data: object): QueryBuilder;
  del(): QueryBuilder;
  delete(): QueryBuilder;
  returning(column: string): QueryBuilder;
  toQuery(): string;
}
export interface Knex {
  (table: string): QueryBuilder;
  table(name: string): QueryBuilder;
  where(...args: unknown[]): QueryBuilder;
}`,
};

test('Knex update and delete chains without a where are reported', () => {
  const source = `import type { Knex } from 'knex';
declare const knex: Knex;
export async function run(id: number) {
  await knex('users').del();
  await knex.table('users').update({ active: false }).returning('id');
  await knex('users').where('id', id).del();
  await knex('users').update({ active: false }).where('id', id);
  await knex('users').whereIn('id', [id]).delete();
  await knex.where('id', id).del();
  const pending = knex('users').del();
  return knex('users').del().toQuery();
}`;
  assert.deepEqual(reportedLines(source, knexFiles), [4, 5]);
});

const objectionFiles = {
  'node_modules/objection/index.d.ts': `export interface QueryBuilder extends Promise<number> {
  where(...args: unknown[]): QueryBuilder;
  findById(id: unknown): QueryBuilder;
  patch(data: object): QueryBuilder;
  update(data: object): QueryBuilder;
  delete(): QueryBuilder;
}
export declare class Model {
  static query(): QueryBuilder;
  $query(): QueryBuilder;
  $relatedQuery(name: string): QueryBuilder;
}`,
};

test('Objection static queries that patch or delete without a where are reported', () => {
  const source = `import { Model } from 'objection';
class Person extends Model {}
declare const person: Person;
export async function run(id: number) {
  await Person.query().patch({ active: false });
  await Person.query().delete();
  await Person.query().findById(id).patch({ active: false });
  await Person.query().delete().where('id', id);
  await person.$query().patch({ active: false });
  await person.$relatedQuery('pets').delete();
}`;
  assert.deepEqual(reportedLines(source, objectionFiles), [5, 6]);
});

const kyselyFiles = {
  'node_modules/kysely/index.d.ts': `export interface UpdateQueryBuilder {
  set(values: object): UpdateQueryBuilder;
  where(...args: unknown[]): UpdateQueryBuilder;
  execute(): Promise<unknown[]>;
}
export interface DeleteQueryBuilder {
  where(...args: unknown[]): DeleteQueryBuilder;
  returningAll(): DeleteQueryBuilder;
  execute(): Promise<unknown[]>;
  compile(): unknown;
}
export declare class Kysely<DB> {
  updateTable(table: string): UpdateQueryBuilder;
  deleteFrom(table: string): DeleteQueryBuilder;
}`,
};

test('Kysely updateTable and deleteFrom executed without a where are reported', () => {
  const source = `import { Kysely } from 'kysely';
declare const db: Kysely<object>;
export async function run(id: number) {
  await db.updateTable('users').set({ active: false }).execute();
  await db.deleteFrom('sessions').returningAll().execute();
  await db.updateTable('users').set({ active: false }).where('id', '=', id).execute();
  await db.deleteFrom('sessions').where('id', '=', id).execute();
  db.deleteFrom('sessions').compile();
}`;
  assert.deepEqual(reportedLines(source, kyselyFiles), [4, 5]);
});

const typeormFiles = {
  'node_modules/typeorm/index.d.ts': `export declare class WriteQueryBuilder {
  set(values: object): WriteQueryBuilder;
  from(entity: unknown): WriteQueryBuilder;
  where(condition: string, parameters?: object): WriteQueryBuilder;
  execute(): Promise<unknown>;
}
export declare class SelectQueryBuilder {
  update(entity?: unknown): WriteQueryBuilder;
  delete(): WriteQueryBuilder;
}
export declare class DataSource {
  createQueryBuilder(): SelectQueryBuilder;
}`,
};

test('TypeORM query builder writes executed without a where are reported', () => {
  const source = `import { DataSource } from 'typeorm';
declare const dataSource: DataSource;
class User {}
export async function run(id: number) {
  await dataSource.createQueryBuilder().update(User).set({ active: false }).execute();
  await dataSource.createQueryBuilder().delete().from(User).execute();
  await dataSource.createQueryBuilder().update(User).set({ active: false }).where('id = :id', { id }).execute();
  await dataSource.createQueryBuilder().delete().from(User).where('id = :id', { id }).execute();
}`;
  assert.deepEqual(reportedLines(source, typeormFiles), [5, 6]);
});

const driverFiles = {
  'node_modules/pg/index.d.ts': `export declare class Pool {
  query(text: string | { text: string; values?: unknown[] }, values?: unknown[]): Promise<unknown>;
}`,
  'node_modules/mysql2/promise.d.ts': `export interface Connection {
  execute(sql: string, values?: unknown[]): Promise<unknown>;
  query(sql: string, values?: unknown[]): Promise<unknown>;
}`,
  'node_modules/better-sqlite3/index.d.ts': `declare namespace Database {
  interface Statement { run(...params: unknown[]): unknown }
  interface Database { prepare(sql: string): Statement; exec(sql: string): Database }
}
declare const Database: { new (file: string): Database.Database };
export = Database;`,
  'node_modules/postgres/index.d.ts': `declare namespace postgres {
  interface Sql { (strings: TemplateStringsArray, ...values: unknown[]): Promise<unknown[]> }
}
declare function postgres(url?: string): postgres.Sql;
export = postgres;`,
};

test('Raw DELETE and UPDATE statements without a WHERE are reported for pg, mysql2, better-sqlite3 and postgres.js', () => {
  const source = `import { Pool } from 'pg';
import type { Connection } from 'mysql2/promise';
import Database from 'better-sqlite3';
import postgres from 'postgres';
declare const pool: Pool;
declare const connection: Connection;
const sqlite = new Database('app.db');
const sql = postgres();
export async function run(id: number, active: boolean, filter: unknown) {
  await pool.query('DELETE FROM sessions');
  await connection.execute('UPDATE users SET active = ?', [active]);
  sqlite.prepare('delete from sessions').run();
  await sql\`update users set active = \${active}\`;
  await pool.query('DELETE FROM sessions WHERE user_id = $1', [id]);
  await connection.query('UPDATE users SET active = ? WHERE id = ?', [active, id]);
  sqlite.exec('DELETE FROM sessions WHERE expires_at < 0');
  await sql\`delete from sessions \${filter}\`;
  await pool.query('SELECT id FROM users');
}`;
  assert.deepEqual(reportedLines(source, driverFiles), [10, 11, 12, 13]);
});

test('Receivers without library evidence stay quiet', () => {
  const source = `declare const store: { deleteMany(filter?: object): Promise<void>; query(text: string): Promise<void> };
declare const knex: (table: string) => { del(): Promise<number> };
export async function run() {
  await store.deleteMany({});
  await store.query('DELETE FROM sessions');
  await knex('users').del();
}`;
  assert.deepEqual(reportedLines(source, {}), []);
});

test('Unfiltered writes in a seed source are reported as contextual', () => {
  const seed = `import { Pool } from 'pg';
declare const pool: Pool;
export async function reset() {
  await pool.query('DELETE FROM sessions');
}`;
  const findings = withProgram('export {};', { ...driverFiles, 'seeds/reset.ts': seed }, (program) => {
    const seedFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith('seeds/reset.ts'));
    assert.ok(seedFile);
    return analyzeFile(program, seedFile);
  }).filter((finding) => finding.ruleId === ruleId);
  assert.equal(findings.length, 1);
  assert.match(requireContextualReason(findings[0]), /seed or migration/);
});

test('Prisma options with a computed name stay quiet', () => {
  const source = `import { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
export async function run(id: number) {
  await prisma.user.deleteMany({ ['where']: { id } });
  await prisma.user.deleteMany({});
}`;
  assert.deepEqual(reportedLines(source, prismaFiles), [5]);
});

test('Prisma without a generated client needs a verified @prisma/client import, not a name and schema', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': JSON.stringify({ include: ['index.ts'] }),
    'prisma/schema.prisma': 'model User {\n  id String @id\n}\n',
    'index.ts': `import { PrismaClient } from '@prisma/client';
const client = new PrismaClient();
export async function wipe(prisma: any) {
  await prisma.user.deleteMany({});
  await client.user.deleteMany({});
}
`,
  });
  const result = spawnSync(process.execPath, [bin, 'rel', '--json', '--include-contextual'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_NO_CACHE: '1' },
  });
  // Exit code 1 means findings were reported.
  assert.ok(result.status === 0 || result.status === 1, result.stderr);
  const lines = JSON.parse(result.stdout)
    .findings.filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding: Finding) => finding.line);
  assert.deepEqual(lines, [5]);
});

test('Mongoose queries filtered after option steps or kept in a variable stay quiet', () => {
  const source = `import { model } from 'mongoose';
const User = model<object>('User');
declare const session: unknown;
export async function run(tenantId: string) {
  await User.deleteMany({}).session(session).where('tenantId', tenantId);
  await User.deleteMany({}).setOptions({}).where('tenantId', tenantId).exec();
  const query = User.deleteMany({});
  query.where('tenantId', tenantId);
  await query.exec();
  await User.deleteMany({}).session(session);
  await User.deleteMany({}).session(session).exec();
}`;
  const files = {
    'node_modules/mongoose/index.d.ts': mongoFiles['node_modules/mongoose/index.d.ts'].replace(
      'exec(): Promise<T>;',
      'exec(): Promise<T>;\n  session(session: unknown): this;\n  setOptions(options: object): this;',
    ),
  };
  assert.deepEqual(reportedLines(source, files), [10, 11]);
});

test('whole-table copies between schema changes and database removal stay visible as contextual', () => {
  const source = `import type { Knex } from 'knex';
import type { Db } from 'mongodb';
declare const db: Db & {
  dropDatabase: () => Promise<void>;
  listCollections(): {toArray(): Promise<{name: string}[]>};
};
declare const other: Db;
declare const knex: Knex;
export async function migrate(table: string) {
  await knex.schema.alterTable(table, () => {});
  await knex(table).update('copy', knex.ref('original'));
  await knex.schema.alterTable(table, () => {});
  await knex(table).update('copy', knex.ref('original'));
  await db.collection('users').deleteMany({});
}
db.dropDatabase = async function() {
  const collections = await this.listCollections().toArray();
  await Promise.all(collections.map(async info => {
    const collection = this.collection(info.name);
    await collection.deleteMany({});
    await other.collection(info.name).deleteMany({});
    await this.collection('users').deleteMany({});
    await schedule(async () => { await collection.deleteMany({}); });
  }));
};`;
  const results = lint(source, { ...knexFiles, ...mongoFiles }).filter((finding) => finding.ruleId === ruleId);
  assert.deepEqual(
    results.map(({ contextualReason }) => !!contextualReason),
    [true, false, false, true, false, false, false],
  );
});

test('Knex chains started by a project factory stay quiet', () => {
  const source = `import type { Knex } from 'knex';
declare const knex: Knex;
function scoped(table: string) {
  return knex(table).where('tenantId', 1);
}
export async function run() {
  await scoped('users').del();
  await knex('users').del();
}`;
  assert.deepEqual(reportedLines(source, knexFiles), [8]);
});

test('Objection models that override query() stay quiet', () => {
  const source = `import { Model, type QueryBuilder } from 'objection';
declare const scope: QueryBuilder;
class Tenant extends Model {
  static query(): QueryBuilder {
    return scope;
  }
}
class Person extends Model {}
export async function run() {
  await Tenant.query().delete();
  await Person.query().delete();
}`;
  assert.deepEqual(reportedLines(source, objectionFiles), [11]);
});

test('SQL quoted text, comments, nested fragments and unexecuted postgres.js fragments stay quiet', () => {
  const source = `import { Pool } from 'pg';
import postgres from 'postgres';
declare const pool: Pool;
const sql = postgres();
export async function run(id: number) {
  await pool.query("UPDATE users SET note = ';' WHERE id = $1", [id]);
  await pool.query("UPDATE users SET note = 'where' -- WHERE id = 1");
  await sql\`UPDATE users SET active = \${sql\`false WHERE id = \${id}\`}\`;
  const removal = sql\`DELETE FROM sessions\`;
  await sql\`\${removal} WHERE user_id = \${id}\`;
  await pool.query('UPDATE users SET note = $1', ['x']);
}`;
  assert.deepEqual(reportedLines(source, driverFiles), [7, 11]);
});

test('A stored postgres.js fragment in a SET slot and a bare .then read stay quiet', () => {
  const source = `import postgres from 'postgres';
import type { Knex } from 'knex';
const sql = postgres();
declare const knex: Knex;
export async function run(id: number, active: boolean) {
  const condition = sql\`false WHERE id = \${id}\`;
  await sql\`UPDATE users SET active = \${condition}\`;
  const pending = knex('users').del().then;
  await sql\`UPDATE users SET active = \${active}\`;
  await knex('users').del().then(() => undefined);
}`;
  const files = {
    ...driverFiles,
    'node_modules/knex/index.d.ts': knexFiles['node_modules/knex/index.d.ts'],
  };
  assert.deepEqual(reportedLines(source, files), [9, 10]);
});

test('SQL with a backslash-escaped quote stays quiet', () => {
  const source = `import type { Connection } from 'mysql2/promise';
declare const connection: Connection;
export async function run(id: number) {
  await connection.query("UPDATE users SET note = 'it\\\\'s' WHERE id = ? AND tag = 'x'", [id]);
  await connection.query('UPDATE users SET note = NULL');
  await connection.query('DELETE FROM sessions # WHERE owner = 7');
  await connection.query('DELETE FROM \`WHERE\`');
}`;
  assert.deepEqual(reportedLines(source, driverFiles), [5, 6, 7]);
});

test('SQL comments, CTEs, UPDATE OR IGNORE, subquery filters, pg query configs and run(values) are read', () => {
  const source = `import { Pool } from 'pg';
import Database from 'better-sqlite3';
declare const pool: Pool;
const sqlite = new Database('app.db');
export async function run(id: number, active: boolean) {
  await pool.query('DELETE/* all */FROM sessions');
  await pool.query('WITH stale AS (SELECT id FROM users WHERE active) DELETE FROM sessions');
  sqlite.prepare('UPDATE OR IGNORE users SET active = 0').run();
  await pool.query('UPDATE users SET score = (SELECT max(score) FROM scores WHERE scores.user_id = users.id)');
  await pool.query({ text: 'DELETE FROM sessions' });
  sqlite.prepare('UPDATE users SET active = ?').run(active);
  await pool.query('WITH "Old sessions" AS (SELECT id FROM sessions WHERE archived) DELETE FROM sessions');
  const text = 'DELETE FROM sessions';
  await pool.query({ text });
  await pool.query('WITH stale AS (SELECT id FROM users) DELETE FROM sessions WHERE user_id IN (SELECT id FROM stale)');
  await pool.query('UPDATE users SET score = (SELECT 1) WHERE id = $1', [id]);
  await pool.query({ text: 'DELETE FROM sessions WHERE id = $1', values: [id] });
  sqlite.prepare('UPDATE OR IGNORE users SET active = 0 WHERE id = ?').run(id);
}`;
  assert.deepEqual(reportedLines(source, driverFiles), [6, 7, 8, 9, 10, 11, 12, 14]);
});

test('Prisma and MongoDB delete filters given as a literal undefined are reported', () => {
  const source = `import { PrismaClient } from '@prisma/client';
import { Db } from 'mongodb';
declare const prisma: PrismaClient;
declare const db: Db;
export async function run(id: number) {
  await prisma.user.deleteMany({ where: undefined });
  await prisma.user.updateMany({ where: undefined, data: { active: false } });
  await prisma.user.deleteMany(undefined);
  await db.collection('users').deleteMany(undefined);
  await db.collection('users').updateMany(undefined as never, { $set: { active: false } });
  await prisma.user.deleteMany({ where: { id } });
}
export async function filtered(undefined: { id: number }) {
  await db.collection('users').deleteMany(undefined);
  await prisma.user.deleteMany({ where: undefined });
}`;
  assert.deepEqual(reportedLines(source, { ...prismaFiles, ...mongoFiles }), [6, 7, 8, 9]);
});

test('A String.raw value in a postgres.js SET slot is a bound value, not a fragment', () => {
  const source = `import postgres from 'postgres';
const sql = postgres();
export async function run() {
  await sql\`UPDATE users SET note = \${String.raw\`a\\b\`}\`;
  const note = String.raw\`a\\b\`;
  await sql\`UPDATE users SET note = \${note}\`;
}`;
  assert.deepEqual(reportedLines(source, driverFiles), [4, 6]);
});

test('MySQL adjacent minus operators preserve a following WHERE', () => {
  const source = `import type { Connection } from 'mysql2/promise';
declare const connection: Connection;
export async function run(id: number) {
  await connection.query('UPDATE users SET score = score--1 WHERE id = ?', [id]);
  await connection.query('UPDATE users SET score = score -- WHERE id = ?', [id]);
}`;
  assert.deepEqual(reportedLines(source, driverFiles), [5]);
});

test('Prisma strictUndefinedChecks does not report explicit undefined where filters', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': JSON.stringify({ include: ['src/cleanup.ts'] }),
    'prisma/schema.prisma': `generator client {
  provider = "prisma-client-js"
  previewFeatures = ["strictUndefinedChecks"]
}
model User {
  id Int @id
}`,
    ...prismaFiles,
    'src/cleanup.ts': `import { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
export async function run() {
  await prisma.user.deleteMany({ where: undefined });
  await prisma.user.deleteMany({});
  await prisma.user.deleteMany();
}`,
  });
  const result = spawnSync(process.execPath, [bin, 'rel', '--json', '--include-contextual'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_NO_CACHE: '1' },
  });
  assert.ok(result.status === 0 || result.status === 1, result.stderr);
  const lines = JSON.parse(result.stdout)
    .findings.filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding: Finding) => finding.line);
  assert.deepEqual(lines, [5, 6]);
});
