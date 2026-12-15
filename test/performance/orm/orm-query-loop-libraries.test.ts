import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const packages = {
  'node_modules/sequelize/index.d.ts': `export class Model {
    static create(values: object): Promise<Model>;
    static update(values: object, options: object): Promise<[number]>;
    static destroy(options: object): Promise<number>;
    static findAll(options: object): Promise<Model[]>;
    save(): Promise<this>;
  }
  export declare const Op: { readonly or: unique symbol };`,
  'node_modules/mongoose/index.d.ts': `export class Query<T> implements PromiseLike<T> {
    exec(): Promise<T>;
    session(value: object): this;
    then: Promise<T>['then'];
  }
  export class Document { save(): Promise<this>; }
  export interface Model<T> {
    create(doc: object): Promise<T>;
    updateOne(filter: object, update: object): Query<object>;
    updateMany(filter: object, update: object): Query<object>;
    find(filter: object): Query<object[]>;
    countDocuments(filter: object): Query<number>;
  }`,
  'node_modules/@mikro-orm/core/index.d.ts': `export class EntityManager {
    nativeUpdate(entity: string, where: object, data: object): Promise<number>;
    persist(entity: object): this;
    flush(): Promise<void>;
  }
  export class EntityRepository {
    nativeUpdate(where: object, data: object): Promise<number>;
    nativeDelete(where: object): Promise<number>;
  }`,
  'node_modules/kysely/index.d.ts': `export class Kysely {
    insertInto(table: string): InsertQueryBuilder;
    updateTable(table: string): UpdateQueryBuilder;
  }
  export class InsertQueryBuilder {
    values(values: object | readonly object[]): InsertQueryBuilder;
    execute(): Promise<object[]>;
  }
  export class UpdateQueryBuilder {
    set(values: object): UpdateQueryBuilder;
    where(column: string, operator: string, value: unknown): UpdateQueryBuilder;
    execute(): Promise<object[]>;
  }`,
  'node_modules/objection/index.d.ts': `export class QueryBuilder<R> extends Promise<R> {
    findById(id: number): QueryBuilder<R>;
    findByIds(ids: number[]): QueryBuilder<R>;
    insert(values: object | object[]): QueryBuilder<R>;
  }
  export class Model { static query(): QueryBuilder<Model[]>; }`,
  'node_modules/mysql2/promise.d.ts': `export interface Pool {
    query(sql: string, values?: unknown): Promise<[unknown, unknown]>;
    execute(sql: string, values?: unknown): Promise<[unknown, unknown]>;
  }`,
  'node_modules/mongodb/index.d.ts': `export class FindCursor<T> { sort(order: object): FindCursor<T>; toArray(): Promise<T[]>; }
  export class Collection<T> {
    findOne(filter: object): Promise<T | null>;
    find(filter: object): FindCursor<T>;
    updateMany(filter: object, update: object): Promise<object>;
    insertOne(doc: object): Promise<object>;
    countDocuments(filter: object): Promise<number>;
    aggregate(pipeline: object[]): FindCursor<object>;
  }`,
  'node_modules/postgres/index.d.ts': `export interface Sql {
    (template: TemplateStringsArray, ...parameters: unknown[]): Promise<object[]>;
    (rows: readonly object[]): unknown;
  }`,
};
const header = `import { Model, Op } from 'sequelize';
import type { Document, Model as MongooseModel } from 'mongoose';
import type { EntityManager, EntityRepository } from '@mikro-orm/core';
import type { Kysely } from 'kysely';
import { Model as ObjectionModel } from 'objection';
import type { Pool } from 'mysql2/promise';
import type { Collection } from 'mongodb';
import type { Sql } from 'postgres';
class User extends Model {}
class Person extends ObjectionModel {}
declare const users: MongooseModel<object>, documents: Document[], em: EntityManager, db: Kysely;
declare const repository: EntityRepository;
declare const pool: Pool, collection: Collection<object>, sql: Sql, people: User[];
declare const rows: { id: number }[], ids: number[], chunks: number[][], statements: string[];
`;

function loopFindings(body: string): Finding[] {
  return lint(`${header}async function run() {\n${body}\n}`, packages).filter(
    (finding: Finding) => finding.ruleId === 'orm-query-in-loop',
  );
}

function assertLoopLines(body: string): Finding[] {
  const findings = loopFindings(body);
  const offset = header.split('\n').length;
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    body.split('\n').flatMap((line, index) => (line.endsWith('// loop') ? [offset + index + 1] : [])),
  );
  return findings;
}

test('Sequelize writes in a loop are reported unless the where clause already names the batch', () => {
  const [created, saved] = assertLoopLines(`  for (const row of rows) await User.create(row); // loop
  for (const user of people) await user.save(); // loop
  for (const chunk of chunks) await User.update({ seen: true }, { where: { id: chunk } });
  for (const chunk of chunks) await User.destroy({ where: { id: chunk } });
  for (const id of ids) await User.findAll({ where: { ownerId: id } }); // loop
  for (const chunk of chunks) await User.findAll({ where: { id: chunk } });
  for (const id of ids) await User.findAll({ where: { [Op.or]: [{ id }, { ownerId: id }] } }); // loop`);
  assert.match(
    created.message,
    /^Sequelize\.create\(\) runs one write per item.*`bulkCreate\(rows, \{ individualHooks: true \}\)`/,
  );
  assert.match(saved.message, /^Sequelize\.save\(\) runs one write per item/);
});

test('Mongoose query execution keeps the original write operation and Many filter', () => {
  const [updated, many] =
    assertLoopLines(`  for (const row of rows) await users.updateOne({ _id: row.id }, { seen: true }).session({}).exec(); // loop
  for (const row of rows) await users.updateMany({ owner: row.id }, { seen: true }).session({}); // loop
  for (const chunk of chunks) await users.updateMany({ _id: { $in: chunk } }, { seen: true }).exec();
  for (const row of rows) users.updateOne({ _id: row.id }, { seen: true }).session({});`);
  assert.match(updated.message, /^Mongoose Model\.updateOne\(\) runs one write per item.*bulkWrite/);
  assert.match(many.message, /^Mongoose Model\.updateMany\(\) runs one write per item/);
});

test('Mongoose writes in a loop are reported, with save middleware left to review', () => {
  const [updated, saved] =
    assertLoopLines(`  for (const row of rows) await users.updateOne({ _id: row.id }, { seen: true }); // loop
  for (const document of documents) await document.save(); // loop
  for (const row of rows) users.updateOne({ _id: row.id }, { seen: true });
  for (const chunk of chunks) await users.updateMany({ _id: { $in: chunk } }, { seen: true });
  for (const id of ids) await users.find({ owner: id }); // loop
  for (const chunk of chunks) await users.find({ _id: { $in: chunk } });
  for (const chunk of chunks) await users.countDocuments({ _id: { $in: chunk } }).exec();
  for (const chunk of chunks) await users.updateOne({ _id: { $in: chunk } }, { seen: true }); // loop`);
  assert.match(updated.message, /^Mongoose Model\.updateOne\(\) runs one write per item.*`bulkWrite\(operations\)`/);
  assert.doesNotMatch(updated.message, /insertMany/);
  assert.equal(updated.contextualReason, undefined);
  assert.match(saved.contextualReason ?? '', /save middleware/);
});

test('MikroORM native writes and per-item flushes are reported unless the filter names the batch', () => {
  assertLoopLines(`  for (const row of rows) await em.nativeUpdate('User', { id: row.id }, { seen: true }); // loop
  for (const row of rows) {
    em.persist(row);
    await em.flush(); // loop
  }
  for (const chunk of chunks) await em.nativeUpdate('User', { id: chunk }, { seen: true });
  for (const chunk of chunks) await em.nativeUpdate('User', { $and: [{ id: chunk }] }, { seen: true });
  for (const row of rows) await em.nativeUpdate('User', { $or: [{ id: row.id }, { ownerId: row.id }] }, { seen: true }); // loop
  for (const row of rows) await repository.nativeUpdate({ id: row.id }, { seen: true }); // loop
  for (const chunk of chunks) await repository.nativeUpdate({ id: chunk }, { seen: true });
  for (const row of rows) await repository.nativeDelete({ id: row.id }); // loop
  for (const chunk of chunks) await repository.nativeDelete({ id: chunk });
  for (const row of rows) em.persist(row);
  await em.flush();`);
});

test('Kysely insert and update builders executed per item are reported, list values and in-filters are not', () => {
  const [inserted] =
    assertLoopLines(`  for (const row of rows) await db.insertInto('users').values(row).execute(); // loop
  for (const row of rows) await db.updateTable('users').set({ seen: true }).where('id', '=', row.id).execute(); // loop
  for (const chunk of chunks) await db.insertInto('users').values(chunk.map((id) => ({ id }))).execute();
  for (const chunk of chunks) await db.updateTable('users').set({ seen: true }).where('id', 'in', chunk).execute();`);
  assert.match(inserted.message, /^Kysely\.execute\(\) runs one write per item/);
});

test('awaited Objection query builders are reported once per chain, batch reads and built queries are not', () => {
  const [read, inserted] = assertLoopLines(`  for (const id of ids) await Person.query().findById(id); // loop
  for (const row of rows) await Person.query().insert(row); // loop
  for (const id of ids) Person.query().findById(id);
  for (const chunk of chunks) await Person.query().findByIds(chunk);`);
  assert.match(read.message, /^Objection\.findById\(\) can run one database operation per item.*`findByIds\(ids\)`/);
  assert.match(inserted.message, /^Objection\.insert\(\) runs one write per item/);
});

test('mysql2 queries per item are reported unless the statement binds the list or is the item itself', () => {
  const [read, written] =
    assertLoopLines(`  for (const id of ids) await pool.query('SELECT * FROM users WHERE id = ?', [id]); // loop
  for (const row of rows) await pool.execute('UPDATE users SET seen = 1 WHERE id = ?', [row.id]); // loop
  for (const chunk of chunks) await pool.query('SELECT * FROM users WHERE id IN (?)', [chunk]);
  for (const chunk of chunks) await pool.query('INSERT INTO users (id) VALUES ?', [chunk.map((id) => [id])]);
  for (const statement of statements) await pool.query(statement);
  for (const id of ids) await pool.query('BEGIN');
  for (const id of ids) await pool.execute('SELECT * FROM users WHERE id IN (?)', [id]); // loop
  for (const id of ids) await pool.query('CALL refresh_user(?)', [id]); // loop
  let cursor = 0;
  while (cursor >= 0) cursor = Number(await pool.query('SELECT id FROM users WHERE id > ? LIMIT 100', [cursor]));`);
  assert.match(read.message, /^mysql2\.query\(\) can run one database operation per item.*`WHERE id IN \(\?\)`/);
  assert.match(written.message, /^mysql2\.execute\(\) runs one write per item.*one placeholder per id/);
  assert.doesNotMatch(written.message, /VALUES \?/);
});

test('MongoDB driver reads and writes per item are reported, $in filters are not', () => {
  assertLoopLines(`  for (const id of ids) await collection.findOne({ _id: id }); // loop
  for (const id of ids) await collection.find({ owner: id }).toArray(); // loop
  for (const row of rows) await collection.insertOne(row); // loop
  for (const chunk of chunks) await collection.find({ _id: { $in: chunk } }).toArray();
  for (const chunk of chunks) await collection.find({ _id: { $in: chunk } }).sort({ _id: 1 }).toArray();
  for (const chunk of chunks) await collection.updateMany({ _id: { $in: chunk } }, { $set: { seen: true } });
  for (const chunk of chunks) await collection.countDocuments({ _id: { $in: chunk } });
  for (const chunk of chunks) await collection.find({ $and: [{ _id: { $in: chunk } }] }).toArray();
  for (const chunk of chunks) await collection.aggregate([{ $match: { _id: { $in: chunk } } }]).toArray();
  for (const id of ids) await collection.aggregate([{ $match: { owner: id } }]).toArray(); // loop
  for (const id of ids) collection.find({ owner: id });`);
});

test('awaited postgres.js tagged templates per item are reported, list parameters and fragments are not', () => {
  const [read, written, cte] =
    assertLoopLines(`  for (const id of ids) await sql\`select * from users where id = \${id}\`; // loop
  for (const row of rows) await sql\`update users set seen = true where id = \${row.id}\`; // loop
  for (const chunk of chunks) await sql\`select * from users where id = any(\${chunk})\`;
  for (const chunk of chunks) await sql\`insert into users \${sql(chunk.map((id) => ({ id })))}\`;
  for (const id of ids) void sql\`select * from users where id = \${id}\`;
  for (const id of ids) await sql\`begin\`;
  for (const id of ids) await sql\`with target as (select \${id} as id) update users set seen = true from target\`; // loop
  for (const chunk of chunks) await sql\`insert into posts (tags) values (\${JSON.stringify(chunk)})\`; // loop
  for (const row of rows) await sql\`insert into posts (tags) values (\${ids})\`; // loop`);
  assert.match(read.message, /^This postgres\.js query can run one database operation per item/);
  assert.match(written.message, /^This postgres\.js query runs one write per item/);
  assert.match(cte.message, /^This postgres\.js query runs one write per item/);
});
