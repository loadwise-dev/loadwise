import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { lint, withProgram } from '../helpers.js';
import { assertRowFindings } from './row-materialization-fixtures.js';
import { assertLinearTime } from '../../shared/linear-time.js';
import { drizzle, sequelize } from '../fixtures/schema/orm-stubs.js';

test('TypeORM list reads used for one row, one field or the top rows, and counts used as existence', () => {
  const findings = assertRowFindings(`import { Repository, PrimaryGeneratedColumn, Column } from 'typeorm';
    class User {
      @PrimaryGeneratedColumn() key!: number;
      @Column({ unique: true }) email!: string;
      @Column() status!: string;
      @Column() score!: number;
      @Column() scoreText!: string;
      get label() { return this.status; }
    }
    declare const users: Repository<User>, where: object;
    export async function reads(status: string) {
      const first = (await users.find({ where: { status: 'active' }, order: { score: 'DESC' }, select: { status: true }, relations: { profile: true } }))[0]; // first
      const [newest] = await users.findBy({ status }); // first
      const byKey = (await users.find({ where: { key: 1 } }))[0];
      const byId = (await users.findBy({ id: 1 }))[0];
      const byEmail = (await users.findBy({ email: 'a' }))[0];
      const unreadable = (await users.find({ where }))[0];
      const paged = (await users.find({ take: 5 }))[0];
      const [one, two] = await users.findBy({ status });
      const active = (await users.find({ where: [{ score: 10 }, { score: 20 }] })).filter((user) => user.status === 'active'); // filter
      const again = (await users.find({ where: { status: 'active' } })).filter((user) => user.status === 'active');
      const top = (await users.find({ order: { key: 'ASC' } })).sort((a, b) => b.score - a.score).slice(0, 3); // top-k
      const lowest = (await users.find()).sort((a, b) => a.score - b.score)[0]; // top-k
      const lexical = (await users.find()).sort((a, b) => b.scoreText - a.scoreText).slice(0, 3);
      const labelled = (await users.find()).filter((user) => user.label === 'x');
      const selected = (await users.find({ select: { status: true } })).filter((user) => user.status === 'a');
      if ((await users.count({ where: { status } })) > 0) return; // exists
      if ((await users.countBy({ status })) === 0) return; // exists
      if (0 < (await users.countBy({ status }))) return; // exists
      if (1 > (await users.countBy({ status }))) return; // exists
      if ((await users.count({ where: { status }, take: 1 })) > 0) return;
      return (await users.count()) > 5;
    }`);
  assert.match(findings[0].message, /take: 1.*existing options/);
  assert.match(findings[1].message, /findOneBy\(where\)/);
  assert.doesNotMatch(findings[1].message, /order/);
  assert.match(findings[2].message, /every OR alternative/);
  assert.match(findings[2].message, /And\(\)/);
  assert.doesNotMatch(findings[2].message, /\.\.\.where/);
  assert.match(findings[3].message, /score: 'DESC'/);
  assert.match(findings[3].message, /existing query order as tie.break keys/i);
  assert.match(findings[4].message, /score: 'ASC'/);
  assert.match(findings[5].message, /Repository\.exists\(\)/);
  assert.match(findings[5].message, /when a match exists/);
  assert.match(findings[6].message, /when no match exists/);
  assert.match(findings[7].message, /when a match exists/);
  assert.match(findings[8].message, /when no match exists/);
});

test('TypeORM undecorated, select: false and transformed properties stay quiet for client-side filter and top-k', () => {
  assertRowFindings(`import { Column, Entity, PrimaryGeneratedColumn, Repository } from 'typeorm';
    @Entity()
    class User {
      @PrimaryGeneratedColumn() id!: number;
      @Column() status!: string;
      @Column() score!: number;
      @Column({ select: false }) secretRank!: number;
      @Column({ select: false }) secretTag!: string;
      @Column({ ...{ select: false } }) spreadSecretScore!: number;
      @Column({ transformer: { to: (n: number) => -n, from: (n: number) => -n } }) transformedScore!: number;
      displayStatus = 'PAID';
      computedScore = 10;
    }
    declare const users: Repository<User>;
    export async function reads() {
      const a = (await users.find()).filter((u) => u.status === 'paid'); // filter
      const b = (await users.find()).sort((x, y) => x.score - y.score)[0]; // top-k
      const c = (await users.find()).filter((u) => u.displayStatus === 'PAID');
      const d = (await users.find()).sort((x, y) => x.computedScore - y.computedScore)[0];
      const e = (await users.find()).filter((u) => u.secretTag === 'vip');
      const f = (await users.find()).sort((x, y) => x.secretRank - y.secretRank)[0];
      const g = (await users.find()).sort((x, y) => x.transformedScore - y.transformedScore)[0];
      const h = (await users.find()).filter((u) => u.spreadSecretScore === 10);
      return { a, b, c, d, e, f, g, h };
    }`);
});

test('first-row advice keeps TypeORM find calls valid without a where option', () => {
  const findings = assertRowFindings(`import type { Repository } from 'typeorm';
    declare const users: Repository<{ name: string }>;
    export async function reads() {
      const first = (await users.find())[0]; // first
      const [named] = await users.find({ select: { name: true } }); // first
      return first ?? named;
    }`);
  for (const finding of findings) {
    assert.match(finding.message, /find\(\).*take: 1/);
    assert.match(finding.message, /SQL Server requires an order/);
    assert.doesNotMatch(finding.message, /findOne/);
  }
});

test('Sequelize, Mongoose and MikroORM reads follow the same shapes', () => {
  const findings = assertRowFindings(`import { Model } from 'sequelize';
    import type { Model as MongooseModel } from 'mongoose';
    import { EntityManager, EntityRepository, PrimaryKey, Property } from '@mikro-orm/core';
    class Post extends Model { declare status: string; declare score: number; }
    class Book { @PrimaryKey() uuid!: string; @Property() title!: string; @Property() rating!: number; }
    declare const Order: MongooseModel<{ status: string; total: number; author: string }>;
    declare const em: EntityManager, books: EntityRepository<Book>, id: string;
    declare function fn(name: string, column: string): unknown;
    export async function reads(status: string, title: string) {
      const post = (await Post.findAll({ where: { status: 'draft' }, order: [['score', 'DESC']] }))[0]; // first
      const grouped = (await Post.findAll({ where: { status }, group: ['status'] }))[0];
      const [stats] = await Post.findAll({ attributes: [[fn('COUNT', 'id'), 'count']] });
      const drafts = (await Post.findAll()).filter((row) => row.status === 'draft'); // filter
      if ((await Post.count({ where: { status } })) > 0) return; // exists
      const order = (await Order.find({ status: 'paid' }).sort({ total: -1 }).lean())[0]; // first
      const byId = (await Order.find({ _id: id }))[0];
      const limited = (await Order.find({ status }).limit(5))[0];
      const paid = (await Order.find()).filter((row) => row.status === 'paid'); // filter
      const populated = (await Order.find().populate('author')).filter((row) => row.author === 'a');
      const projected = (await Order.find({}, { status: 1 })).filter((row) => row.status === 'paid');
      if ((await Order.countDocuments({ status })) > 0) return; // exists
      const book = (await em.find(Book, { title: 'x' }, { orderBy: { rating: 'desc' } }))[0]; // first
      const byKey = (await em.find(Book, { uuid: 'a' }))[0];
      const total = (await books.find({ title })).length; // count
      const titles = (await books.find({ title }, { fields: ['title'] })).length; // count
      const allTitles = (await books.findAll({ where: { title }, fields: ['title'] })).length; // count
      const populated = (await books.find({ title }, { fields: ['title'], populate: ['author'] })).length;
      const best = (await em.find(Book, {})).sort((a, b) => b.rating - a.rating)[0]; // top-k
      if ((await em.count(Book, { title })) > 0) return; // exists
      if ((await books.count({ title })) !== 0) return; // exists
      if ((await em.count(Book)) === 0) return; // exists
      const args = [Book, { title }] as const;
      if ((await em.count(...args)) > 0) return;
      if ((await em.count()) > 0) return;
    }`);
  const messages = findings.map((finding) => finding.message);
  assert.match(messages[0], /attributes and include/);
  assert.match(messages[3], /projection and population/);
  assert.match(messages[1], /\[Op\.and\]: \[where, \{ status: value \}\]/);
  // `Order.find()` has no filter to combine, so the advice is the direct document.
  assert.match(messages[4], /\{ status: value \}/);
  assert.doesNotMatch(messages[4], /\$and/);
  assert.match(messages[6], /limit: 1/);
  assert.match(messages.at(-3) ?? '', /find\(Entity, where, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(messages.at(-2) ?? '', /find\(\)` with the same filter, `limit: 1`/);
  assert.match(messages.at(-1) ?? '', /findAll\(Entity, \{ limit: 1, fields: \[primaryKey\] \}\)/);
});

test('MikroORM source-only manager counts retain the entity and filter in the advice', () => {
  const findings = lint(`import type { SqlEntityManager as Manager } from '@mikro-orm/postgresql';
    class Book {}
    type LocalManager = Manager;
    declare const em: LocalManager;
    export async function reads(title: string, optionalFilter?: { title: string }) {
      if ((await em.count(Book, { title })) > 0) return;
      if ((await em.count(Book)) === 0) return;
      if ((await em.count(Book, undefined)) === 0) return;
      if ((await em.count(Book, optionalFilter)) === 0) return;
    }`).filter((finding) => finding.ruleId === 'orm-count-for-existence');
  assert.equal(findings.length, 4);
  assert.match(findings[0].message, /find\(Entity, where, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(findings[1].message, /findAll\(Entity, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(findings[2].message, /findAll\(Entity, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(findings[3].message, /find\(Entity, where \?\? \{\}, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(findings[3].message, /use the count's filter as `where`/);
});

test('MikroORM manager existence advice reads only inline fixed tuple spreads', () => {
  const findings = assertRowFindings(`import type { EntityManager, EntityRepository } from '@mikro-orm/core';
    class Book {}
    declare const em: EntityManager, books: EntityRepository<Book>;
    export async function reads(where: { title: string } | undefined, filters: [{ title: string }]) {
      const knownAlias = [Book, where] as const;
      if ((await em.count(...[Book] as const)) === 0) return; // exists
      if ((await em.count(...([Book, where] as const))) > 0) return; // exists
      if ((await em.count(Book, ...[undefined] as const)) > 0) return; // exists
      if ((await em.count(...[] as const, Book)) === 0) return; // exists
      if ((await em.count(Book, ...[] as const, where)) > 0) return; // exists
      if ((await em.count(Book, where, ...[] as const)) > 0) return; // exists
      if ((await em.count(...[Book, where, { schema: 'catalog' }] as const)) > 0) return;
      if ((await em.count(Book, ...[where] as const, { schema: 'catalog' })) > 0) return;
      if ((await em.count(...knownAlias)) > 0) return;
      if ((await em.count(Book, ...filters)) > 0) return;
      if ((await em.count(...[Book, ...filters] as const)) > 0) return;
      if ((await em.count(...[] as const)) > 0) return;
      if ((await books.count(...[{ title: 'Example' }] as const)) > 0) return;
    }`);
  assert.match(findings[0].message, /findAll\(Entity, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(findings[1].message, /find\(Entity, where \?\? \{\}, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(findings[2].message, /findAll\(Entity, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(findings[3].message, /findAll\(Entity, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(findings[4].message, /find\(Entity, where \?\? \{\}, \{ limit: 1, fields: \[primaryKey\] \}\)/);
  assert.match(findings[5].message, /find\(Entity, where \?\? \{\}, \{ limit: 1, fields: \[primaryKey\] \}\)/);
});

test('first-row advice preserves Sequelize raw output and top-k requires a subtraction comparator', () => {
  const findings = assertRowFindings(`import { Model } from 'sequelize';
    class Post extends Model { declare score: number; }
    export async function reads() {
      const raw = (await Post.findAll({ raw: true, order: [['score', 'DESC']] }))[0]; // first
      const top = (await Post.findAll()).sort((a, b) => b.score - a.score).slice(0, 2); // top-k
      const arbitrary = (await Post.findAll()).sort((a, b) => a.score + b.score).slice(0, 2);
    }`);
  assert.match(findings[0].message, /raw: true/);
  assert.match(findings[1].message, /'DESC'/);
});

test('first-row advice recognizes plain Sequelize column selections', () => {
  assertRowFindings(`import { Model } from 'sequelize';
    class Post extends Model { declare status: string; }
    declare function fn(name: string, column: string): unknown;
    export async function reads() {
      const plain = (await Post.findAll({ attributes: ['status'] }))[0]; // first
      const aggregate = (await Post.findAll({ attributes: [[fn('COUNT', 'id'), 'total']] }))[0];
      const selected = (await Post.findAll({ attributes: ['status'] })).filter((row) => row.status === 'ready');
    }`);
});

test('MikroORM findAll handles manager and repository options without assuming an empty filter', () => {
  const findings =
    assertRowFindings(`import { EntityManager, EntityRepository, PrimaryKey, Property } from '@mikro-orm/core';
    class Book { @PrimaryKey() uuid!: string; @Property() title!: string; @Property() rating!: number; }
    declare const em: EntityManager, books: EntityRepository<Book>, options: object;
    export async function reads() {
      const first = (await books.findAll())[0]; // first
      const [book] = await em.findAll(Book, { where: { title: 'a' }, orderBy: { rating: 'asc' } }); // first
      const count = (await books.findAll({ where: { title: 'a' } })).length; // count
      const top = (await em.findAll(Book)).sort((a, b) => b.rating - a.rating)[0]; // top-k
      const filtered = (await books.findAll()).filter((book) => book.title === 'a'); // filter
      const pinned = (await books.findAll({ where: { uuid: 'a' } }))[0];
      const limited = (await em.findAll(Book, { limit: 5 }))[0];
      const unreadable = (await books.findAll(options))[0];
      const populated = (await books.findAll({ populate: ['pages'] })).length;
      const selected = (await books.findAll({ fields: ['title'] })).filter((book) => book.title === 'a');
    }`);
  assert.match(findings[0].message, /`findAll\(\)` options/);
  assert.match(findings[1].message, /limit: 1/);
});

test('Knex, Kysely, Drizzle and Objection builder chains', () => {
  const findings = assertRowFindings(`import type { Knex } from 'knex';
    import type { Kysely } from 'kysely';
    import type { Database } from 'drizzle-orm/pg-core/db';
    import { Model } from 'objection';
    declare function eq(column: unknown, value: unknown): unknown;
    declare function count(): unknown;
    declare const knex: Knex, kysely: Kysely, db: Database, users: { id: unknown; status: unknown }, id: number;
    class Person extends Model { firstName!: string; age!: number; }
    export async function reads() {
      const user = (await knex('users').where({ status: 'active' }).orderBy('created_at'))[0]; // first
      const byId = (await knex('users').where('id', id))[0];
      const limited = (await knex('users').where('status', 'active').limit(1))[0];
      const fromSelect = (await knex.select('*').from('users').where('status', '=', 'a'))[0]; // first
      const active = (await knex('users')).filter((row) => row.status === 'active'); // filter
      const named = (await knex('users').select('name')).filter((row) => row.status === 'active');
      const person = (await kysely.selectFrom('person').selectAll().where('first_name', '=', 'Jen').execute())[0]; // first
      const byKey = (await kysely.selectFrom('person').selectAll().where('id', '=', id).execute())[0];
      const oldest = (await kysely.selectFrom('person').selectAll().execute()).sort((a, b) => b.age - a.age).slice(0, 5); // top-k
      const row = (await db.select().from(users).where(eq(users.status, 'a')))[0]; // first
      const rowById = (await db.select().from(users).where(eq(users.id, id)))[0];
      const rowLimited = (await db.select().from(users).where(eq(users.status, 'a')).limit(1))[0];
      const rows = (await db.select().from(users)).length; // count
      const totals = (await db.select({ total: count() }).from(users)).length;
      const [summary] = await db.select({ total: count() }).from(users);
      const [selectedRow] = await knex('users').select('status'); // first
      const [aggregate] = await knex.select('count(*) as total').from('users');
      const ids = (await db.select({ id: users.id }).from(users)).filter((entry) => entry.id === 1);
      const jen = (await Person.query().where('firstName', 'Jen'))[0]; // first
      const people = (await Person.query().where({ lastName: 'x' })).length; // count
      const personById = (await Person.query().where('id', 1))[0];
      const personLimited = (await Person.query().limit(1))[0];
    }`);
  assert.match(findings[3].message, /\.limit\(1\)` and use `executeTakeFirst\(\)`/);
  assert.match(findings.at(-2)?.message ?? '', /useLimitInFirst/);
});

test('MongoDB driver and better-sqlite3 reads', () => {
  assertRowFindings(`import type { Collection } from 'mongodb';
    import type { Database, Statement } from 'better-sqlite3';
    declare const orders: Collection<{ status: string; total: number }>, sqlite: Database, statement: Statement;
    const unbounded = sqlite.prepare('select * from users where status = ?');
    const limitedStatement = sqlite.prepare('select * from users where status = ? limit 1');
    declare const id: string;
    export async function reads() {
      const order = (await orders.find({ status: 'paid' }).sort({ total: -1 }).toArray())[0]; // first
      const total = (await orders.find({ status: 'paid' }).toArray()).length; // count
      const statuses = (await orders.find({ status: 'paid' }).project({ status: 1 }).toArray()).length; // count
      const oneStatus = (await orders.find({ status: 'paid' }).project({ status: 1 }).limit(1).toArray()).length;
      const limited = (await orders.find({}).limit(5).toArray())[0];
      const byId = (await orders.find({ _id: id }).toArray())[0];
      const paid = (await orders.find().toArray()).filter((row) => row.status === 'paid'); // filter
      if ((await orders.countDocuments({ status: 'paid' })) > 0) return; // exists
      if ((await orders.countDocuments({ status: 'paid' }, { limit: 1 })) > 0) return;
      const user = sqlite.prepare('select * from users where status = ?').all('a')[0]; // first
      const byKey = sqlite.prepare('select * from users where id = ?').all(1)[0]; // first
      const commented = sqlite.prepare('select * from users /* limit 1 */ order by id').all()[0]; // first
      const trailingComment = sqlite.prepare('select * from users /* limit 1').all()[0]; // first
      const nestedLimit = sqlite.prepare('select * from users where team in (select id from teams limit 1)').all()[0]; // first
      const quoted = sqlite.prepare("select 'limit' as note, id from users order by id").all()[0]; // first
      const either = sqlite.prepare('select * from users where id = ? or status = ?').all(1, 'active')[0]; // first
      const nestedKey = sqlite.prepare('select * from users where exists (select id from teams where id = ?)').all(1)[0]; // first
      const pinned = sqlite.prepare('select * from users where id = ? and (status = ? or status is null)').all(1, 'active')[0]; // first
      const groupedKey = sqlite.prepare('select * from users where (status = ? and id = ?)').all('active', 1)[0]; // first
      const caseFilter = sqlite.prepare('select * from users where id = ? and case when status = ? or status is null then 1 else 0 end').all(1, 'active')[0]; // first
      const groupedEither = sqlite.prepare('select * from users where ((id = ?) or status = ?)').all(1, 'active')[0]; // first
      const negatedKey = sqlite.prepare('select * from users where not (id = ?)').all(1)[0]; // first
      const nestedBetween = sqlite.prepare('select * from users where score between 0 and id = id').all()[0]; // first
      const reversedComparison = sqlite.prepare('select * from users where id = ? is false').all(1)[0]; // first
      const matchingColumns = sqlite.prepare('select * from users where id = id').all()[0]; // first
      const unboundedLimit = sqlite.prepare('select * from users limit -1').all()[0]; // first
      const unknownLimit = sqlite.prepare('select * from users limit ?').all(id)[0]; // first
      const unboundedOffset = sqlite.prepare('select * from users limit 10, -1').all()[0]; // first
      const limitedOffset = sqlite.prepare('select * from users limit 10, 5').all()[0];
      const cappedOffset = sqlite.prepare('select * from users limit 6 offset ?').all(10)[0];
      const keyedNegative = sqlite.prepare('select * from users where id = ? limit -1').all(1)[0]; // first
      const keyedDouble = sqlite.prepare('select * from users where id == ?').all(1)[0]; // first
      const keyedFraction = sqlite.prepare('select * from users where id = 1.5').all()[0]; // first
      const quotedKey = sqlite.prepare('select * from users where "id" = ?').all(1)[0]; // first
      const blobKey = sqlite.prepare("select * from users where id = X'AB'").all()[0]; // first
      const hexLimited = sqlite.prepare('select * from users limit 0x10').all()[0];
      const hexUnlimited = sqlite.prepare('select * from users limit 0xffffffffffffffff').all()[0]; // first
      const parenthesizedLimit = sqlite.prepare('select * from users limit (2.0)').all()[0];
      const unaryLimit = sqlite.prepare('select * from users limit +(2)').all()[0];
      const disabledLimit = sqlite.prepare('select * from users limit -(2)').all()[0]; // first
      const trueLimit = sqlite.prepare('select * from users limit TRUE').all()[0];
      const falseLimit = sqlite.prepare('select * from users limit FALSE').all()[0];
      const textLimit = sqlite.prepare("select * from users limit ' 1 '").all()[0];
      const negativeTextLimit = sqlite.prepare("select * from users limit '-1'").all()[0]; // first
      const negativeExpression = sqlite.prepare('select * from users limit 2 - 4').all()[0]; // first
      const queryPlan = sqlite.prepare('explain query plan select * from users').all()[0];
      const instructions = sqlite.prepare('explain select * from users').all()[0];
      const outerLimit = sqlite.prepare('select * from users where team in (select id from teams) limit 1').all()[0];
      const scalarAggregate = sqlite.prepare('select count(*) from users where id = ?').all(1)[0];
      const wrappedAggregate = sqlite.prepare('select coalesce(count(*), 0) from users').all()[0];
      const mixedAggregate = sqlite.prepare('select id, count(*) from users').all()[0];
      const singleArgMin = sqlite.prepare('select min(id) from users').all()[0];
      const multiArgMin = sqlite.prepare('select min(id, score) from users').all()[0]; // first
      const multiArgMax = sqlite.prepare('select max(id, score) from users').all()[0]; // first
      const jsonArrayAggregate = sqlite.prepare('select json_group_array(id) from users').all()[0];
      const jsonObjectAggregate = sqlite.prepare('select json_group_object(id, status) from users').all()[0];
      const windowAggregate = sqlite.prepare('select count(*) over () from users').all()[0]; // first
      const wrappedWindowAggregate = sqlite.prepare('select coalesce(count(*) over (), 0) from users').all()[0]; // first
      const subqueryAggregate = sqlite.prepare('select (select count(*) from teams) from users').all()[0]; // first
      const literalSelect = sqlite.prepare('select 1').all()[0];
      const compoundLiteral = sqlite.prepare('select 1 union all select 2').all()[0]; // first
      const groupedAggregate = sqlite.prepare('select count(*) from users group by status').all()[0]; // first
      const [first] = unbounded.all('a'); // first
      const [one] = limitedStatement.all('a');
      const [unseen] = statement.all();
      const count = statement.all().length;
    }`);
});

test('MongoDB counts skip operators unsupported by countDocuments', () => {
  assertRowFindings(`import type { Collection } from 'mongodb';
    declare const orders: Collection<{ status: string; total: number }>;
    declare const filter: object;
    declare const nearFilter: object;
    const inlineNear = { $near: [1, 2] };
    const safeStatus = 'paid';
    const statusPattern = /^paid/;
    const mutatedFilter: Record<string, unknown> = {};
    mutatedFilter.$where = 'true';
    const mutatedList: unknown[] = ['paid'];
    mutatedList.push({ $where: 'true' });
    export async function reads() {
      const near = (await orders.find({ place: { $near: [1, 2] } }).project({ status: 1 }).toArray()).length;
      const nested = (await orders.find({ $or: [{ place: { ['$nearSphere']: [1, 2] } }] }).project({ status: 1 }).toArray()).length;
      const scripted = (await orders.find({ $where: 'true' }).project({ status: 1 }).toArray()).length;
      const unprojected = (await orders.find({ place: { $near: [1, 2] } }).toArray()).length;
      const unknown = (await orders.find(filter).project({ status: 1 }).toArray()).length;
      const spread = (await orders.find({ ...filter }).project({ status: 1 }).toArray()).length;
      const accessor = (await orders.find({ get place() { return { $near: [1, 2] }; } }).project({ status: 1 }).toArray()).length;
      const nestedOpaque = (await orders.find({ place: nearFilter }).project({ status: 1 }).toArray()).length;
      const nestedConst = (await orders.find({ place: inlineNear }).project({ status: 1 }).toArray()).length;
      const unprojectedAlias = (await orders.find(inlineNear).toArray()).length;
      const unprojectedSpread = (await orders.find({ ...inlineNear }).toArray()).length;
      const unprojectedArraySpread = (await orders.find({ $or: [...[inlineNear]] }).toArray()).length;
      const mutatedConst = (await orders.find(mutatedFilter, { projection: { status: 1 } }).toArray()).length;
      const mutatedArray = (await orders.find({ status: { $in: mutatedList } }).project({ status: 1 }).toArray()).length;
      const safeConst = (await orders.find({ status: safeStatus }).project({ status: 1 }).toArray()).length; // count
      const safeRegex = (await orders.find({ status: statusPattern }).project({ status: 1 }).toArray()).length; // count
      const globalUndefined = (await orders.find({ status: undefined }).project({ status: 1 }).toArray()).length; // count
      const word = (await orders.find({ status: '$near' }).toArray()).length; // count
    }
    export async function shadowedUndefined() {
      const undefined = { $near: [1, 2] };
      const shadowed = (await orders.find({ place: undefined }).project({ status: 1 }).toArray()).length;
    }`);
});

test('MongoDB find options support only projections for row counts', () => {
  assertRowFindings(`import type { Collection } from 'mongodb';
    declare const orders: Collection<{ status: string; total: number }>;
    export async function reads() {
      const included = (await orders.find({ status: 'paid' }, { projection: { status: 1, _id: 0 } }).toArray()).length; // count
      const excluded = (await orders.find({}, { projection: { total: 0 } }).toArray()).length; // count
      const appended = (await orders.find({}, { projection: { total: 0 } }).limit(1).toArray()).length;
      const unsupported = (await orders.find({ place: { $near: [1, 2] } }, { projection: { status: 1 } }).toArray()).length;
      const paged = (await orders.find({}, { projection: { status: 1 }, skip: 2 }).toArray()).length;
      const collated = (await orders.find({}, { projection: { status: 1 }, collation: { locale: 'fr' } }).toArray()).length;
      const mixed = (await orders.find({}, { projection: { status: 1, total: 0 } }).toArray()).length;
      const mixedId = (await orders.find({}, { projection: { _id: 1, status: 0 } }).toArray()).length; // count
      const emptyProjection = (await orders.find({}, { projection: {} }).toArray()).length; // count
      const first = (await orders.find({}, { projection: { status: 1 } }).toArray())[0];
      const filtered = (await orders.find({}, { projection: { status: 1 } }).toArray()).filter((row) => row.status === 'paid');
      const top = (await orders.find({}, { projection: { total: 1 } }).toArray()).sort((left, right) => right.total - left.total).slice(0, 3);
    }`);
});

test('MongoDB first-row advice distinguishes key equality from multi-result operators', () => {
  assertRowFindings(`import type { Collection } from 'mongodb';
    import type { Model } from 'mongoose';
    declare const raw: Collection<{ status: string }>, documents: Model<{ status: string }>;
    const ids = ['a', 'b'];
    const single = ['a'];
    declare const dynamicIds: string[];
    const pattern = /^archive/;
    export async function reads(id: string, secondId: string) {
      const several = (await raw.find({_id: {$in: ids}}).toArray())[0]; // first
      const severalWithSibling = (await raw.find({_id: {$in: ['a', 'b'], $exists: true}}).toArray())[0]; // first
      const narrowedByExclusion = (await raw.find({_id: {$in: ['a', 'b'], $ne: 'b'}}).toArray())[0];
      const larger = (await documents.find({_id: {$gte: id}}))[0]; // first
      const byPattern = (await raw.find({_id: /^archive/}).toArray())[0]; // first
      const byPatternBinding = (await raw.find({_id: pattern}).toArray())[0]; // first
      const byPatternCtor = (await raw.find({_id: new RegExp('^archive')}).toArray())[0]; // first
      const byPatternIn = (await raw.find({_id: {$in: [pattern]}}).toArray())[0]; // first
      const ordinaryField = (await raw.find({id}).toArray())[0]; // first
      const one = (await raw.find({_id: id}).toArray())[0];
      const explicit = (await documents.find({_id: {$eq: id}}))[0];
      const singleton = (await raw.find({_id: {$in: [id]}}).toArray())[0];
      const singletonSibling = (await raw.find({_id: {$in: [id], $exists: true}}).toArray())[0];
      const singletonAlias = (await raw.find({_id: {$in: single}}).toArray())[0];
      const singletonMongoose = (await documents.find({_id: {$in: single}}))[0];
      const duplicateLiteral = (await raw.find({_id: {$in: ['a', 'a']}}).toArray())[0];
      const duplicateLiteralMongoose = (await documents.find({_id: {$in: ['a', 'a']}}))[0];
      const sameHexObjectIdMongoose = (await documents.find({
        _id: {$in: ['507f1f77bcf86cd799439011', '507F1F77BCF86CD799439011']},
      }))[0];
      const unknownDynamicPair = (await raw.find({_id: {$in: [id, secondId]}}).toArray())[0];
      const distinctLiterals = (await raw.find({_id: {$in: ['a', 'b']}}).toArray())[0]; // first
      const distinctLiteralsWithDynamic = (await raw.find({_id: {$in: ['a', 'b', id]}}).toArray())[0]; // first
      const distinctLiteralsMongoose = (await documents.find({_id: {$in: ['a', 'b']}}))[0]; // first
      const caseVariants = (await raw.find({_id: {$in: ['a', 'A']}}).toArray())[0];
      const caseVariantsMongoose = (await documents.find({_id: {$in: ['a', 'A']}}))[0];
      const accentVariants = (await raw.find({_id: {$in: ['café', 'cafe']}}).toArray())[0];
      const objectIds = ['507f1f77bcf86cd799439011', '507f1f77bcf86cd799439012'];
      const distinctAcrossCase = (await raw.find({_id: {$in: ['a', 'B']}}).toArray())[0]; // first
      const distinctNumbers = (await raw.find({_id: {$in: [1, 2]}}).toArray())[0]; // first
      const distinctObjectIds = (await documents.find({_id: {$in: objectIds}}))[0]; // first
      const unreadable = (await raw.find({_id: {$in: dynamicIds}}).toArray())[0];
      const spread = (await raw.find({_id: {$in: [...dynamicIds]}}).toArray())[0];
      const mutatedIds = ['a', 'b'];
      mutatedIds.pop();
      const afterPop = (await raw.find({_id: {$in: mutatedIds}}).toArray())[0];
      const afterPopMongoose = (await documents.find({_id: {$in: mutatedIds}}))[0];
      const compoundValue = (await raw.find({_id: {tenant: 'local', record: id}}).toArray())[0];
    }`);
});

test('unknown receivers and look-alike methods stay quiet', () => {
  assertRowFindings(`declare const other: {
      find(options?: object): Promise<{ status: string }[]>;
      findAll(options?: object): Promise<{ status: string }[]>;
      count(options?: object): Promise<number>;
      all(): { status: string }[];
    };
    export async function reads() {
      const first = (await other.find({ where: { status: 'a' } }))[0];
      const all = (await other.findAll()).filter((row) => row.status === 'a');
      const [row] = other.all();
      if ((await other.count({ where: {} })) > 0) return;
    }`);
});

test('null predicates remain visible as alternate branches but do not imply equality', () => {
  assertRowFindings(`import type { Knex } from 'knex';
    import { Model } from 'objection';
    declare const knex: Knex;
    class User extends Model { id!: number; status!: string; archivedAt!: string | null; }
    export async function reads(id: number) {
      const knexFirst = (await knex('users').whereNull('archivedAt').orWhere('id', id))[0]; // first
      const knexOther = (await knex('users').whereNotNull('archivedAt').orWhere('status', 'pending')).filter((user) => user.status === 'active'); // filter
      const knexSameField = (await knex('users').whereNotNull('status').orWhere('status', 'active')).filter((user) => user.status === 'active'); // filter
      const objectionFirst = (await User.query().whereNotNull('archivedAt').orWhere('id', id))[0]; // first
      const objectionOther = (await User.query().whereNull('archivedAt').orWhere('status', 'pending')).filter((user) => user.status === 'pending'); // filter
      const leftPinned = (await User.query().where('id', id).whereNull('archivedAt'))[0];
      const rightPinned = (await knex('users').where('id', id).orWhere('id', id).whereNull('archivedAt'))[0];
    }`);
});

test('row materialization keeps alternate builder groups separate', () => {
  assertRowFindings(`import type { Knex } from 'knex';
    import { Model } from 'objection';
    declare const knex: Knex;
    class User extends Model { status!: string; }
    export async function reads(id: number) {
      const knexFirst = (await knex('users').where('id', id).orWhere({status: 'active'}))[0]; // first
      const objection = (await User.query().where('id', id).orWhere('status', 'pending'))[0]; // first
      const active = (await User.query().where('status', 'active').orWhere('id', id)).filter((user) => user.status === 'active'); // filter
      const repeated = (await knex('users').where('id', id).orWhere('id', id))[0];
      const pinnedAcrossGroups = (await User.query().where('id', id).orWhere('status', 'pending').where('id', id))[0];
      const knexPrecedence = (await knex('users').where('status', 'active').orWhere('id', id).andWhere('id', id))[0]; // first
      const objectionPrecedence = (await User.query().where('status', 'active').orWhere('id', id).andWhere('id', id))[0]; // first
      const emptyOr = (await knex('users').where('id', id).orWhere({}))[0];
      const emptyWhereBeforeOr = (await knex('users').where({}).orWhere('id', id))[0];
      const emptyWhereOnly = (await knex('users').where({}))[0]; // first
      const lhsOpaque = (await knex('users').where('id', id).orWhere((query: any) => query.where('status', 'active')))[0];
    `);
});

test('TypeORM checks every declared key field before suppressing first-row advice', () => {
  assertRowFindings(`import { Repository, Entity, PrimaryColumn, Column, Unique, Index } from 'typeorm';
    @Entity()
    @Unique(['tenant', 'email'])
    @Index(['alias'], { unique: true, where: 'active' })
    class Account {
      @PrimaryColumn() tenant!: string;
      @PrimaryColumn() key!: number;
      @Column() id!: number;
      @Column() email!: string;
      @Column() alias!: string;
    }
    declare const accounts: Repository<Account>;
    export async function reads(tenant: string) {
      const partition = (await accounts.findBy({ tenant }))[0]; // first
      const sharedId = (await accounts.findBy({ id: 7 }))[0]; // first
      const unscopedAlias = (await accounts.findBy({ alias: 'a' }))[0]; // first
      const composite = (await accounts.findBy({ tenant, key: 7 }))[0];
      const natural = (await accounts.find({ where: { tenant, email: 'a' } }))[0];
      const missingKey = (await accounts.findBy({ tenant, key: undefined }))[0]; // first
      const unknownFilter = (await accounts.findBy({ tenant, key: { value: 7 } }))[0];
    }`);
});

test('TypeORM accepts enum, branded, Date and OneToOne keys and stays inconclusive on incomplete tables', () => {
  assertRowFindings(`import { Repository, Entity, PrimaryColumn, Column, Unique, OneToOne, JoinColumn } from 'typeorm';
    enum Status { Active = 'active', Inactive = 'inactive' }
    type TenantId = string & { __brand: 'TenantId' };
    class Profile { @PrimaryColumn() id!: number; }
    @Entity()
    class Session {
      @PrimaryColumn() status!: Status;
      @PrimaryColumn() tenantId!: TenantId;
      @PrimaryColumn() issuedAt!: Date;
      @OneToOne(() => Profile)
      @JoinColumn({ name: 'profile_id' })
      profile!: Profile;
    }
    declare const dynamicCols: string[];
    @Entity()
    @Unique(dynamicCols)
    class IncompleteEntity {
      @PrimaryColumn() tenant!: string;
      @PrimaryColumn() key!: number;
      @Column() id!: number;
    }
    class Base6 { @PrimaryColumn() id!: string; }
    class Base5 extends Base6 {}
    class Base4 extends Base5 {}
    class Base3 extends Base4 {}
    class Base2 extends Base3 {}
    class Base1 extends Base2 {}
    @Entity()
    class DeepEntity extends Base1 {
      @Column() name!: string;
    }
    declare const sessions: Repository<Session>, incomplete: Repository<IncompleteEntity>, deep: Repository<DeepEntity>;
    export async function reads(tenantId: TenantId, issuedAt: Date, profileId: number, profile: Profile, id: string) {
      const byEnumAndBrandAndDate = (await sessions.findBy({ status: Status.Active, tenantId, issuedAt }))[0];
      const byOneToOneScalar = (await sessions.findBy({ profile: profileId }))[0];
      const byOneToOneObject = (await sessions.findBy({ profile }))[0];
      const knownComposite = (await incomplete.findBy({ tenant: 'a', key: 1 }))[0];
      const incompletePartial = (await incomplete.findBy({ tenant: 'a' }))[0];
      const incompleteId = (await incomplete.findBy({ id: 7 }))[0];
      const deepInherited = (await deep.findBy({ id }))[0];
    }`);
});

test('TypeORM handles ChildEntity inheritance, composite JoinColumn, and non-standard Date', () => {
  assertRowFindings(`import { Repository, Entity, ChildEntity, PrimaryColumn, Column, OneToOne, JoinColumn } from 'typeorm';
    class Date { constructor(public readonly raw: string) {} }
    class Profile { @PrimaryColumn() tenantId!: string; @PrimaryColumn() id!: number; }
    @Entity()
    class Content {
      @PrimaryColumn() key!: number;
      @Column() id!: number;
    }
    @ChildEntity()
    class Photo extends Content {
      @Column() url!: string;
    }
    @Entity()
    class CompositeLink {
      @PrimaryColumn() id!: number;
      @OneToOne(() => Profile)
      @JoinColumn([
        { name: 'tenant_id', referencedColumnName: 'tenantId' },
        { name: 'profile_id', referencedColumnName: 'id' },
      ])
      profile!: Profile;
    }
    @Entity()
    class CustomDateEntity {
      @PrimaryColumn() issuedAt!: Date;
    }
    declare const photos: Repository<Photo>, links: Repository<CompositeLink>, customDates: Repository<CustomDateEntity>;
    export async function reads(profileId: number, issuedAt: Date) {
      const childById = (await photos.findBy({ id: 7 }))[0]; // first
      const childByKey = (await photos.findBy({ key: 7 }))[0];
      const compositeRelationScalar = (await links.findBy({ profile: profileId }))[0]; // first
      const appDateKey = (await customDates.findBy({ issuedAt }))[0];
    `);
});

test('TypeORM materialization stays quiet when an existing filter or stored fields cannot be verified', () => {
  assertRowFindings(`import type { Repository } from 'typeorm';
    class User { declare status: string; declare priority: any; }
    declare const users: Repository<User>, untypedUsers: Repository<any>, existing: { status: 'paid' };
    export async function reads() {
      const alreadyFiltered = (await users.find({ where: existing })).filter((row) => row.status === 'paid');
      const unknownField = (await untypedUsers.find()).filter((row) => row.computedStatus === 'paid');
      const storedButUntyped = (await users.find()).sort((left, right) => left.priority - right.priority)[0];
      const unknownSort = (await untypedUsers.find()).sort((left, right) => left.computedScore - right.computedScore)[0];
    }`);
});

test('review fixes: composite keys, class @Unique, non-unique id, multi-value/OR predicates, dynamic top-k, and SQLite joins/OR', () => {
  const findings =
    assertRowFindings(`import { Column, Entity, PrimaryColumn, PrimaryGeneratedColumn, Repository, Unique } from 'typeorm';
    import type { Knex } from 'knex';
    import type { Database } from 'better-sqlite3';
    const hiddenOpts = { select: false };
    @Entity()
    @Unique(['email'])
    class Account {
      @PrimaryGeneratedColumn() key!: number;
      @Column() id!: number;
      @Column() email!: string;
      @Column() status!: string;
      @Column() score!: number;
      @Column(hiddenOpts) hiddenScore!: number;
    }
    @Entity()
    class Membership {
      @PrimaryColumn() tenantId!: string;
      @PrimaryColumn() userId!: string;
      @Column() role!: string;
    }
    declare const accounts: Repository<Account>, memberships: Repository<Membership>, knex: Knex, sqlite: Database;
    declare function In(values: number[]): unknown;
    declare function getKey(): number;
    export async function reads() {
      const limit = 3;
      const byUnique = (await accounts.find({ where: { email: 'a@b.com' } }))[0];
      const byScalarCall = (await accounts.findBy({ key: getKey() }))[0];
      const byNonUniqueId = (await accounts.find({ where: { id: 1 } }))[0]; // first
      const byIn = (await accounts.find({ where: { key: In([1, 2]) } }))[0]; // first
      const byOrKey = (await accounts.find({ where: [{ key: 1 }, { status: 'active' }] }))[0]; // first
      const byTwoKeys = (await accounts.find({ where: [{ key: 1 }, { key: 2 }] }))[0]; // first
      const partialComposite = (await memberships.find({ where: { tenantId: 't1' } }))[0]; // first
      const fullComposite = (await memberships.find({ where: { tenantId: 't1', userId: 'u1' } }))[0];
      const partialOrFilter = (await accounts.find({ where: [{ status: 'active' }, { score: 1 }] })).filter((a) => a.status === 'active'); // filter
      const mismatchFilter = (await accounts.find({ where: { status: 'pending' } })).filter((a) => a.status === 'active'); // filter
      const bothOrFilter = (await accounts.find({ where: [{ status: 'active' }, { status: 'active', score: 1 }] })).filter((a) => a.status === 'active');
      const nonEqKnex = (await knex('accounts').where('status', '!=', 'active')).filter((a) => a.status === 'active'); // filter
      const dynamicTopK = (await accounts.find()).sort((a, b) => b.score - a.score).slice(0, limit); // top-k
      const unreadableCol = (await accounts.find()).filter((a) => a.hiddenScore === 1);
      const sqliteOr = sqlite.prepare('select * from users where id = ? or status = ?').all(1, 'a')[0]; // first
      const sqliteJoin = sqlite.prepare('select * from users join orders on orders.user_id = users.id where users.id = ?').all(1)[0]; // first
      const sqliteQuotedOr = sqlite.prepare("select * from users where id = ? and status = 'or'").all(1)[0]; // first
      const sqliteQuotedJoin = sqlite.prepare("select * from users where id = ? and status = 'join'").all(1)[0]; // first
      const sqliteScalarAggregate = sqlite.prepare('select count(*) as total from users where id = ? or status = ?').all(1, 'active')[0];
      return { byUnique, byScalarCall, byNonUniqueId, byIn, byOrKey, byTwoKeys, partialComposite, fullComposite, partialOrFilter, mismatchFilter, bothOrFilter, nonEqKnex, dynamicTopK, unreadableCol, sqliteOr, sqliteJoin, sqliteQuotedOr, sqliteQuotedJoin, sqliteScalarAggregate };
    }`);
  assert.equal(findings.length, 13);
});

test('sourcery review fixes: comparator validation, transient/virtual fields, nested SQL, filter value matching, projections', () => {
  const findings =
    assertRowFindings(`import { Column, Entity, PrimaryColumn, PrimaryGeneratedColumn, Repository } from 'typeorm';
    import { Model } from 'sequelize';
    import { EntityManager, PrimaryKey, Property } from '@mikro-orm/core';
    import type { Knex } from 'knex';
    import type { Collection } from 'mongodb';
    import type { Database as SqliteDb } from 'better-sqlite3';
    declare const DataTypes: { VIRTUAL: unknown; STRING: unknown; INTEGER: unknown };
    @Entity()
    class CompositeIdRow {
      @PrimaryColumn() id!: number;
      @PrimaryColumn() tenantId!: string;
      @Column() score!: number;
    }
    @Entity()
    class Item {
      @PrimaryGeneratedColumn() id!: number;
      @Column() status!: string;
      @Column() score!: number;
      @Column() other!: number;
    }
    class SeqPost extends Model {
      declare status: string;
      declare virtualLabel: string;
    }
    SeqPost.init({ status: DataTypes.STRING, virtualLabel: DataTypes.VIRTUAL }, {});
    class MikroBook {
      @PrimaryKey() id!: number;
      @Property() title!: string;
      computedScore = 10;
    }
    declare const compositeRows: Repository<CompositeIdRow>, items: Repository<Item>;
    declare const em: EntityManager, knex: Knex, sqlite: SqliteDb;
    declare const docs: Collection<{ id: string; status: string }>;
    declare const maybeId: number | undefined, op: { kind: 'in' };
    export async function reads(dynamicStatus: string) {
      const badSort1 = (await items.find()).sort((a, b) => a.score - a.score).slice(0, 3);
      const badSort2 = (await items.find()).sort((a, b) => a.score - b.other).slice(0, 3);
      const badSort3 = (await items.find()).sort((a, b) => a.score - 10).slice(0, 3);
      const mikroComputed = (await em.find(MikroBook, {})).sort((a, b) => a.computedScore - b.computedScore).slice(0, 3);
      const seqVirtual = (await SeqPost.findAll()).filter((p) => p.virtualLabel === 'x');
      const seqStored = (await SeqPost.findAll()).filter((p) => p.status === 'draft'); // filter
      const seqProjectedFirst = (await SeqPost.findAll({ attributes: ['status'] }))[0]; // first
      const compositePartial = (await compositeRows.find({ where: { id: 1 } }))[0]; // first
      const mongoNonUniqueId = (await docs.find({ id: '1' }).toArray())[0]; // first
      const mongoProjectedCount = (await docs.find({ status: 'paid' }).project({ status: 1 }).toArray()).length; // count
      const maybeKey = (await items.find({ where: { id: maybeId } }))[0]; // first
      const opKey = (await items.find({ where: { id: op } }))[0]; // first
      const varFilter = (await items.find({ where: { status: dynamicStatus } })).filter((i) => i.status === 'active'); // filter
      const knexMismatch = (await knex('users').where('status', 'pending')).filter((u) => u.status === 'active'); // filter
      const sqliteSubLimit = sqlite.prepare('select * from users where org_id in (select id from orgs limit 1)').all()[0]; // first
      const sqliteSubId = sqlite.prepare('select * from users where org_id in (select id from orgs where id = 1)').all()[0]; // first
      return {
        badSort1, badSort2, badSort3, mikroComputed, seqVirtual, seqStored, seqProjectedFirst,
        compositePartial, mongoNonUniqueId, mongoProjectedCount, maybeKey, opKey, varFilter,
        knexMismatch, sqliteSubLimit, sqliteSubId,
      };
    }`);
  assert.equal(findings.length, 11);
});

test('coderabbit r2 fixes: ObjectId unique keys, Sequelize custom getters, and Drizzle aggregate projection identifiers', () => {
  const findings = assertRowFindings(`import type { Collection } from 'mongodb';
    import { Model, Sequelize } from 'sequelize';
    import { Column, PrimaryKey, Table } from 'sequelize-typescript';
    import { count } from 'drizzle-orm';
    import type { Database } from 'drizzle-orm/pg-core/db';
    declare class ObjectId { toHexString(): string; }
    declare const DataTypes: { STRING: unknown; INTEGER: unknown };
    class Post extends Model {
      declare status: string;
      declare plain: string;
      declare rank: number;
    }
    Post.init({
      status: { type: DataTypes.STRING, get() { return 'visible'; } },
      plain: DataTypes.STRING,
      rank: { type: DataTypes.INTEGER, get: () => 1 },
    }, {});
    @Table
    class DecoratedPost extends Model {
      @PrimaryKey() key!: number;
      @Column({ type: DataTypes.STRING, get() { return 'visible'; } }) status!: string;
      @Column({ type: DataTypes.INTEGER, get: () => 1 }) rank!: number;
      @Column(DataTypes.STRING) plain!: string;
    }
    declare const sequelize: Sequelize;
    const DefinedPost = sequelize.define('DefinedPost', {
      status: { type: DataTypes.STRING, get: () => 'visible' },
      plain: DataTypes.STRING,
    }, {});
    declare const docs: Collection<{ _id: ObjectId; status: string }>;
    declare const objectId: ObjectId, objectIds: ObjectId[];
    declare const db: Database, users: { id: unknown; status: unknown };
    declare const spreadOptions: object;
    class SpreadPost extends Model {
      declare status: string;
    }
    SpreadPost.init({
      status: { type: DataTypes.STRING, ...spreadOptions },
    }, {});
    export async function reads() {
      const byObjectId = (await docs.find({ _id: objectId }).toArray())[0];
      const byObjectIdIn = (await docs.find({ _id: { $in: [objectId] } }).toArray())[0];
      const byObjectIdArray = (await docs.find({ _id: objectIds }).toArray())[0]; // first
      const seqGetterFilter = (await Post.findAll()).filter((p) => p.status === 'visible');
      const seqGetterTopK = (await Post.findAll()).sort((a, b) => a.rank - b.rank).slice(0, 5);
      const seqRawGetterFilter = (await Post.findAll({ raw: true })).filter((p) => p.status === 'visible'); // filter
      const seqPlainFilter = (await Post.findAll()).filter((p) => p.plain === 'ok'); // filter
      const decoratedGetterFilter = (await DecoratedPost.findAll()).filter((p) => p.status === 'visible');
      const decoratedGetterTopK = (await DecoratedPost.findAll()).sort((a, b) => a.rank - b.rank).slice(0, 5);
      const decoratedPlainFilter = (await DecoratedPost.findAll()).filter((p) => p.plain === 'ok'); // filter
      const definedGetterFilter = (await DefinedPost.findAll()).filter((p) => p.status === 'visible');
      const definedPlainFilter = (await DefinedPost.findAll()).filter((p) => p.plain === 'ok'); // filter
      const spreadGetterFilter = (await SpreadPost.findAll()).filter((p) => p.status === 'visible');
      const inlineAgg = (await db.select({ total: count() }).from(users)).length;
      const total = count();
      const drizzleAliasAgg = (await db.select({ total: total }).from(users)).length;
      const drizzleShorthandAgg = (await db.select({ total }).from(users)).length;
      const drizzleColCount = (await db.select({ id: users.id }).from(users)).length; // count
      return {
        byObjectId, byObjectIdIn, byObjectIdArray,
        seqGetterFilter, seqGetterTopK, seqRawGetterFilter, seqPlainFilter,
        decoratedGetterFilter, decoratedGetterTopK, decoratedPlainFilter,
        definedGetterFilter, definedPlainFilter, spreadGetterFilter, inlineAgg,
        drizzleAliasAgg, drizzleShorthandAgg, drizzleColCount,
      };
    }`);
  assert.equal(findings.length, 6);
});

test('document equality advice needs a field that cannot hold an array', () => {
  const findings = assertRowFindings(`import type { Collection } from 'mongodb';
    import { Model } from 'mongoose';
    declare const docs: Collection<{ _id: string; region: string; tags: string[]; kind: string | string[] }>;
    interface Post { status: string; tags: string[] }
    declare const posts: Model<Post>;
    export async function reads() {
      const arrayField = (await docs.find({ _id: 'x' }).toArray()).filter((row) => row.tags === 'a');
      const unionField = (await docs.find({ _id: 'x' }).toArray()).filter((row) => row.kind === 'a');
      const scalarField = (await docs.find({ _id: 'x' }).toArray()).filter((row) => row.region === 'us'); // filter
      const mongooseArray = (await posts.find({}).lean()).filter((row) => row.tags === 'a');
      const mongooseScalar = (await posts.find({}).lean()).filter((row) => row.status === 'a'); // filter
      return { arrayField, unionField, scalarField, mongooseArray, mongooseScalar };
    }`);
  assert.equal(findings.length, 2);
  // An existing filter is preserved with `$and`; both reads above pass one.
  assert.match(findings[0].message, /\$and: \[filter, \{ region: value \}\]/);
  assert.match(findings[1].message, /\$and: \[filter, \{ status: value \}\]/);
});

test('SQLite single-row detection trusts only a real bounded LIMIT and a plain scalar aggregate', () => {
  assertRowFindings(`import type { Database } from 'better-sqlite3';
    declare const sqlite: Database;
    export function reads() {
      const quotedLimit = sqlite.prepare('select "limit" from users').all()[0]; // first
      const bracketedLimit = sqlite.prepare('select [limit] from users').all()[0]; // first
      const unlimited = sqlite.prepare('select * from users limit -1').all()[0]; // first
      const commaUnlimited = sqlite.prepare('select * from users limit 5, -1').all()[0]; // first
      const bounded = sqlite.prepare('select * from users limit 1').all()[0];
      const parenthesized = sqlite.prepare('select * from users limit (1)').all()[0];
      const unaryPlus = sqlite.prepare('select * from users limit +1').all()[0];
      const expression = sqlite.prepare('select * from users limit abs(1)').all()[0]; // first
      const offset = sqlite.prepare('select * from users limit 1 offset 5').all()[0];
      const parameterized = sqlite.prepare('select * from users limit ?').all(5)[0]; // first
      const compound = sqlite.prepare('select count(*) from users union all select id from users').all()[0]; // first
      const windowed = sqlite.prepare('select count(*) over () from users').all()[0]; // first
      const scalar = sqlite.prepare('select count(*) from users').all()[0];
      return { quotedLimit, bracketedLimit, unlimited, commaUnlimited, bounded, parenthesized, unaryPlus, expression, offset, parameterized, compound, windowed, scalar };
    }`);
});

test('decorator option values wrapped in `as const` keep their boolean meaning', () => {
  let findings = assertRowFindings(`import { Column, Entity, PrimaryGeneratedColumn, Repository } from 'typeorm';
    @Entity()
    class User {
      @PrimaryGeneratedColumn() id!: number;
      @Column({ select: false as const }) secretRank!: number;
      @Column({ select: true as const }) visibleRank!: number;
      @Column({ select: (true) }) parenthesizedRank!: number;
    }
    declare const users: Repository<User>;
    export async function reads() {
      const hidden = (await users.find()).filter((u) => u.secretRank === 10);
      const visible = (await users.find()).filter((u) => u.visibleRank === 10); // filter
      const folded = (await users.find()).sort((a, b) => a.parenthesizedRank - b.parenthesizedRank)[0]; // top-k
      return { hidden, visible, folded };
    }`);
  assert.equal(findings.length, 2);
  findings = assertRowFindings(`import { EntityManager, Property } from '@mikro-orm/core';
    class Book {
      id!: number;
      @Property({ persist: false as const }) computedRank!: number;
      @Property({ persist: (false) }) foldedRank!: number;
      @Property() title!: string;
    }
    declare const em: EntityManager;
    export async function reads() {
      const wrapped = (await em.find(Book, {})).filter((b) => b.computedRank === 10);
      const folded = (await em.find(Book, {})).filter((b) => b.foldedRank === 10);
      const stored = (await em.find(Book, {})).filter((b) => b.title === 'x'); // filter
      return { wrapped, folded, stored };
    }`);
  assert.equal(findings.length, 1);
});

test('plain-column array, alias tuple, object mapping, qualified and quoted projections keep first-row advice', () => {
  assertRowFindings(`import type { Knex } from 'knex';
    import { Model, type Sequelize } from 'sequelize';
    declare const knex: Knex, sequelize: Sequelize;
    class User extends Model { declare name: string; }
    export async function reads() {
      const a = (await knex('users').select(['id', 'name']))[0]; // first
      const b = (await knex('users').select({ displayName: 'name' }))[0]; // first
      const c = (await knex('users').select('schema.users.status'))[0]; // first
      const d = (await knex('users').select('"users"."name"'))[0]; // first
      const e = (await User.findAll({ attributes: ['id', ['full_name', 'name']] }))[0]; // first
      const aggObj = (await knex('users').select({ total: knex.raw('count(*)') }))[0];
      const aggSeq = (await User.findAll({ attributes: [[sequelize.fn('COUNT', '*'), 'total']] }))[0];
    }`);
});

test('MongoDB count filters validate a repeated alias once', () => {
  // `f(n) = { $and: [f(n-1), f(n-1)] }` names one initializer twice per level, so re-validating every
  // reference doubles the work per declaration. Completed results are cached, keeping the check linear.
  const chain = (depth: number) => {
    const declarations = ["const f0 = { status: 'open' };"];
    for (let index = 1; index <= depth; index += 1) {
      declarations.push(`const f${index} = { $and: [f${index - 1}, f${index - 1}] };`);
    }
    return `import type { Collection } from 'mongodb';
    ${declarations.join('\n    ')}
    declare const orders: Collection<{ status: string; total: number }>;
    export async function reads() {
      const rows = (await orders.find(f${depth}).toArray()).length; // count
    }`;
  };
  assertLinearTime((scale) => assertRowFindings(chain(Math.round(20 * scale))), 'MongoDB alias validation');
});

test('MongoDB count filters stop at a self-referential alias', () => {
  assertRowFindings(`import type { Collection } from 'mongodb';
    declare const orders: Collection<{ status: string; total: number }>;
    const plain = { status: 'open', next: tagged };
    const tagged = { status: 'paid', next: plain };
    const unsafe = { status: 'open', next: tagged, near: { $near: [1, 2] } };
    export async function reads() {
      const looped = (await orders.find(plain).toArray()).length; // count
      const rejected = (await orders.find(unsafe).toArray()).length;
    }`);
});

test('MongoDB count filters cache shared branches inside cyclic graphs', () => {
  const chain = (depth: number) => {
    const declarations = ["const f0 = { status: 'open' };"];
    for (let index = 1; index <= depth; index += 1) {
      declarations.push(`const f${index} = { $and: [f${index - 1}, f${index - 1}] };`);
    }
    return `import type { Collection } from 'mongodb';
    ${declarations.join('\n    ')}
    const cyclicHead = { $and: [cyclicTail, f${depth}] };
    const cyclicTail = { $and: [cyclicHead, f${depth}] };
    const root = { $and: [cyclicHead, cyclicHead] };
    declare const orders: Collection<{ status: string; total: number }>;
    export async function reads() {
      const rows = (await orders.find(root).toArray()).length; // count
    }`;
  };
  assertLinearTime((scale) => assertRowFindings(chain(Math.round(20 * scale))), 'MongoDB cyclic alias caching');
});
test('does not treat a null id equality as pinning a unique row in Knex', () => {
  const findings = assertRowFindings(`
    import type { Knex } from 'knex';
    interface Book { id: number | null; title: string; }
    declare const knex: Knex;
    export async function load() {
      return (await knex<Book>('books').where('id', null))[0]; // first
    }`);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].ruleId, 'orm-first-materialization');
});

test('advises grouping OR branches before chaining where in Knex filter advice', () => {
  const findings = assertRowFindings(`
    import type { Knex } from 'knex';
    interface Book { id: number; status: string; title: string; }
    declare const knex: Knex;
    export async function load() {
      return (await knex<Book>('books').where('id', 1).orWhere('id', 2)).filter((b) => b.status === 'active'); // filter
    }`);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].ruleId, 'orm-filter-materialization');
  assert.match(
    findings[0].message,
    /group the existing `orWhere` branches before chaining `\.where\('status', value\)`/,
  );
});

test('row filters require the same literal equality before suppressing filter advice', () => {
  assertRowFindings(`import type { Knex } from 'knex';
    import type { Kysely } from 'kysely';
    import type { Repository } from 'typeorm';
    import type { Collection } from 'mongodb';
    declare const knex: Knex;
    declare const kysely: Kysely;
    declare const users: Repository<{ status: string }>;
    declare const orders: Collection<{ status: string; tags: string | string[]; meta: unknown }>;
    export async function reads() {
      const range = (await knex('scores').where('status', '>', 'a')).filter((row) => row.status === 'active'); // filter
      const exact = (await knex('scores').where('status', '=', 'active')).filter((row) => row.status === 'active');
      const sqliteGt = (await kysely.selectFrom('scores').selectAll().where('age', '>', 10).execute()).filter((row) => row.age === 20); // filter
      const sqliteEq = (await kysely.selectFrom('scores').selectAll().where('age', '==', 20).execute()).filter((row) => row.age === 20);
      const other = (await users.find({ where: { status: 'pending' } })).filter((row) => row.status === 'active'); // filter
      const repeat = (await users.find({ where: { status: 'active' } })).filter((row) => 'active' === row.status);
      const includes = (await orders.find({status: {$in: ['active', 'pending']}}).toArray()).filter((row) => row.status === 'active'); // filter
      const mongoEq = (await orders.find({ status: { $eq: 'active' } }).toArray()).filter((row) => row.status === 'active');
      const mongoCombinedEq = (await orders.find({ status: { $eq: 'active', $ne: 'deleted' } }).toArray()).filter((row) => row.status === 'active');
      const mongoArray = (await orders.find({ tags: 'active' }).toArray()).filter((row) => row.tags === 'active');
      const mongoArrayEq = (await orders.find({ tags: { $eq: 'active' } }).toArray()).filter((row) => row.tags === 'active');
      const mongoUnknown = (await orders.find({ meta: 'active' }).toArray()).filter((row) => row.meta === 'active');
      const allBranches = (await knex('scores').where('status', 'active').orWhere('status', 'active')).filter((row) => row.status === 'active');
      const oneBranch = (await knex('scores').where('status', 'active').orWhere('status', '>', 'a')).filter((row) => row.status === 'active'); // filter
      const trailingMatchesAll = (await knex('scores').where('status', 'active').orWhere('status', 'pending').where('status', 'active')).filter((row) => row.status === 'active');
    }`);
});

test('first-row advice distinguishes alternate branches pinning different integer keys', () => {
  assertRowFindings(`import type { Knex } from 'knex';
    import { Model } from 'objection';
    declare const knex: Knex, column: string;
    class User extends Model { id!: number; }
    export async function reads(currentId: number) {
      const knexDistinct = (await knex('users').where('id', 1).orWhere('id', 2))[0]; // first
      const knexObjectDistinct = (await knex('users').where({ id: 1 }).orWhere({ id: 2 }))[0]; // first
      const objectionDistinct = (await User.query().where('id', '=', 1).orWhere('id', 1).orWhere('id', 2))[0]; // first
      const objectionObjectDistinct = (await User.query().where({ id: 1 }).orWhere({ id: 2 }))[0]; // first
      const repeat = (await User.query().where('id', 1).orWhere('id', 1))[0];
      const objectRepeat = (await knex('users').where({ id: 1 }).orWhere({ id: 1 }))[0];
      const opaque = (await knex('users').where('id', 1).orWhere('id', currentId))[0];
      const contradictory = (await knex('users').where('id', 1).where('id', 2).orWhere('id', 3))[0];
      const differentKeys = (await knex('users').where('id', 1).orWhere('_id', 2))[0];
      const collationDependent = (await knex('users').where('id', 'Active').orWhere('id', 'active'))[0];
      const fractional = (await knex('users').where('id', 1.25).orWhere('id', 1.75))[0];
      const joined = (await knex('users').join('posts', 'users.id', 'posts.userId').where('users.id', 1).orWhere('posts.id', 2))[0];
      const omittedNullKey = (await knex('users').where('id', 1).whereNull('id').orWhere('id', 2))[0];
      const omittedNotNullKey = (await knex('users').where('id', 1).whereNotNull('id').orWhere('id', 2))[0]; // first
      const omittedOtherColumn = (await knex('users').where('id', 1).orWhere('id', 2).whereNull('deleted_at'))[0]; // first
      const omittedOtherNotNull = (await knex('users').where('id', 1).orWhere('id', 2).whereNotNull('email'))[0]; // first
      const omittedQualifiedOther = (await knex('users').where('users.id', 1).orWhere('users.id', 2).whereNull('users.deleted_at'))[0]; // first
      const omittedUnknownColumn = (await knex('users').where('id', 1).orWhere('id', 2).whereNull(column))[0];
      const omittedNullBranch = (await knex('users').whereNull('email').orWhere('email', 1).orWhere('email', 2))[0]; // first
      const omittedNullKeyBranch = (await knex('users').whereNull('id').orWhere('id', 1).orWhere('id', 2))[0]; // first
      const objectionNullKey = (await User.query().where('id', 1).whereNull('id').orWhere('id', 2))[0];
      const objectionNotNullKey = (await User.query().where('id', 1).whereNotNull('id').orWhere('id', 2))[0]; // first
      const negativeDistinct = (await knex('users').where('id', -1).orWhere('id', -2))[0]; // first
      const positiveDistinct = (await knex('users').where('id', +1).orWhere('id', +(2)))[0]; // first
      const bigintDistinct = (await knex('users').where('id', 1n).orWhere('id', 2n))[0]; // first
      const bigintNegative = (await knex('users').where('id', -1n).orWhere('id', -2n))[0]; // first
      const bigintParenUnary = (await knex('users').where('id', -(1n)).orWhere('id', +(2n)))[0]; // first
      const bigintPositiveRepeat = (await knex('users').where('id', +1n).orWhere('id', +(1n)))[0];
      const bigintObjectDistinct = (await knex('users').where({ id: 1n }).orWhere({ id: 2n }))[0]; // first
      const bigintRepeat = (await knex('users').where('id', 1n).orWhere('id', 1n))[0];
      const numberMatchesBigint = (await knex('users').where('id', 1).orWhere('id', 1n))[0];
      const nullOnly = (await knex('users').whereNull('email'))[0]; // first
    }`);
});

test('ORM top-k recognizes a variable whose possible limits are positive safe integers', () => {
  assertRowFindings(`import type { Repository } from 'typeorm';
    declare const rows: Repository<{ score: number }>;
    declare function schedule(callback: () => void): void;
    const defaultLimit = 3;
    export async function reads(
      limit: 2 | 5,
      maybeZero: 0 | 4,
      unvalidated: number,
      mutated: number,
      opts: { limit: number },
    ) {
      const defaultTop = (await rows.find()).sort((left, right) => right.score - left.score).slice(0, defaultLimit); // top-k
      const valid = (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit); // top-k
      const possiblyEmpty = (await rows.find()).sort((left, right) => right.score - left.score).slice(0, maybeZero);
      const unchecked = (await rows.find()).sort((left, right) => right.score - left.score).slice(0, unvalidated);
      schedule(() => {
        mutated = -1;
      });
      if (mutated === 4 && opts.limit === 4) {
        const mutatedTop = (await rows.find()).sort((left, right) => right.score - left.score).slice(0, mutated);
        const propTop = (await rows.find()).sort((left, right) => right.score - left.score).slice(0, opts.limit);
      }
      if (unvalidated !== 4 && unvalidated !== 8) return;
      return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, unvalidated); // top-k
    }`);
});

test(
  'ORM top-k rejects limits mutated through mapped arguments in sloppy mode',
  { skip: process.env.PERF_CHECK_TEST_NATIVE === '1' && 'the native fixture compiles every file as a module' },
  () => {
    const options = {
      module: ts.ModuleKind.CommonJS,
      moduleResolution: ts.ModuleResolutionKind.Node10,
      moduleDetection: ts.ModuleDetectionKind.Auto,
    };
    const topKLines = (source: string): number[] =>
      withProgram(
        source,
        { 'node_modules/typeorm/index.d.ts': 'export class Repository<T> { find(options?: object): Promise<T[]>; }' },
        (program, sourceFile) => analyzeFile(program, sourceFile),
        options,
      )
        .filter((finding) => finding.ruleId === 'orm-top-k-materialization')
        .flatMap((finding) => (finding.line === undefined ? [] : [finding.line]));

    const sloppyMapped = `declare const rows: import('typeorm').Repository<{ score: number }>;
declare function schedule(callback: () => void): void;
async function mappedWrite(limit: number) {
  schedule(() => {
    arguments[0] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit);
}
async function canonicalStringWrite(limit: number) {
  schedule(() => {
    arguments['0'] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit);
}
async function nonCanonicalStringWrite(limit: number) {
  schedule(() => {
    arguments['00'] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit); // line 22
}
async function otherIndex(limit: number, other: number) {
  schedule(() => {
    arguments[1] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit); // line 29
}
async function nestedFunctionArguments(limit: number) {
  schedule(function () {
    arguments[0] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit); // line 36
}
async function erasedThis(this: object, limit: number) {
  schedule(() => {
    arguments[0] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit);
}
async function erasedThisOtherSlot(this: object, limit: number, other: number) {
  schedule(() => {
    arguments[1] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit); // line 50
}
async function argumentsAlias(limit: number) {
  const args = arguments;
  schedule(() => {
    args[0] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit);
}
async function argumentsLength(limit: number) {
  if (arguments.length > 2) return;
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit); // line 63
}
async function strictDirectiveFunction(limit: number) {
  'use strict';
  schedule(() => {
    arguments[0] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit); // line 71
}
[mappedWrite, canonicalStringWrite, nonCanonicalStringWrite, otherIndex, nestedFunctionArguments, erasedThis, erasedThisOtherSlot, argumentsAlias, argumentsLength, strictDirectiveFunction];`;
    assert.deepEqual(topKLines(sloppyMapped), [22, 29, 36, 50, 63, 71]);

    const strictScript = `'use strict';
declare const rows: import('typeorm').Repository<{ score: number }>;
declare function schedule(callback: () => void): void;
async function strictFileFunction(limit: number) {
  schedule(() => {
    arguments[0] = -1;
  });
  if (limit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit);
}
strictFileFunction;`;
    assert.deepEqual(topKLines(strictScript), [9]);
  },
);

test('ORM top-k allows unmapped arguments writes in modules and rejects direct eval in scope', () => {
  assertRowFindings(`import type { Repository } from 'typeorm';
    declare const rows: Repository<{ score: number }>;
    declare function schedule(callback: () => void): void;
    export async function moduleArgumentsWrite(limit: number) {
      schedule(() => {
        arguments[0] = -1;
      });
      if (limit !== 4) return;
      return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit); // top-k
    }
    export async function directEvalWrite(limit: number) {
      schedule(() => {
        eval('limit = -1');
      });
      if (limit !== 4) return;
      return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit);
    }
    export async function indirectEval(limit: number) {
      schedule(() => {
        (0, eval)('limit = -1');
      });
      if (limit !== 4) return;
      return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, limit); // top-k
    }`);
});

test(
  'ORM top-k leaves mutable script globals alone while const and function-local limits stay eligible',
  { skip: process.env.PERF_CHECK_TEST_NATIVE === '1' && 'the native fixture compiles every file as a module' },
  () => {
    const options = {
      module: ts.ModuleKind.CommonJS,
      moduleResolution: ts.ModuleResolutionKind.Node10,
      moduleDetection: ts.ModuleDetectionKind.Auto,
    };
    const topKLines = (source: string): number[] =>
      withProgram(
        source,
        { 'node_modules/typeorm/index.d.ts': 'export class Repository<T> { find(options?: object): Promise<T[]>; }' },
        (program, sourceFile) => analyzeFile(program, sourceFile),
        options,
      )
        .filter((finding) => finding.ruleId === 'orm-top-k-materialization')
        .flatMap((finding) => (finding.line === undefined ? [] : [finding.line]));
    // A script's top-level mutable binding is a global that another script can assign while the
    // query awaits, which a scan of the declaring file alone cannot see.
    const script = `declare const rows: import('typeorm').Repository<{ score: number }>;
let scriptLimit = 4;
const scriptDefault = 3;
async function scriptReads() {
  if (scriptLimit !== 4) return;
  const globalTop = (await rows.find()).sort((left, right) => right.score - left.score).slice(0, scriptLimit);
  const constTop = (await rows.find()).sort((left, right) => right.score - left.score).slice(0, scriptDefault);
  let localLimit = 4;
  if (localLimit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, localLimit);
}
scriptReads;`;
    assert.deepEqual(topKLines(script), [7, 10]);
    // A module's top-level binding cannot be written from another file, so it stays eligible.
    const module = `import type { Repository } from 'typeorm';
declare const rows: Repository<{ score: number }>;
let moduleLimit = 4;
export async function moduleReads() {
  if (moduleLimit !== 4) return;
  return (await rows.find()).sort((left, right) => right.score - left.score).slice(0, moduleLimit);
}`;
    assert.deepEqual(topKLines(module), [6]);
  },
);

test('first-row reads by a unique key a Drizzle table or a Sequelize model declares are quiet', () => {
  const firstRowLines = (source: string, files: Readonly<Record<string, string>>) =>
    lint(source, files)
      .filter((finding) => finding.ruleId === 'orm-first-materialization')
      .map((finding) => finding.line);
  const drizzleFiles = {
    ...drizzle,
    'node_modules/drizzle-orm/pg-core/db.d.ts': `import { Query } from './query-builders/select';
    export class Database { select(fields?: object): { from(table: unknown): Query }; }`,
    'node_modules/drizzle-orm/pg-core/query-builders/select.d.ts': `export class Query extends Promise<any[]> {
      where(predicate: unknown): Query;
      innerJoin(table: unknown, on: unknown): Query;
    }`,
  };
  const drizzleSource = `import { pgTable, uuid, text } from 'drizzle-orm/pg-core';
import type { Database } from 'drizzle-orm/pg-core/db';
import { eq } from 'drizzle-orm';
const posts = pgTable('posts', { id: uuid().primaryKey(), title: text('title'), slug: text('slug').unique() });
declare const db: Database;
export async function reads(value: string) {
  const [byTitle] = await db.select().from(posts).where(eq(posts.title, value));
  const [bySlug] = await db.select().from(posts).where(eq(posts.slug, value));
  return [byTitle, bySlug];
}`;
  assert.deepEqual(firstRowLines(drizzleSource, drizzleFiles), [7]);
  const sequelizeSource = `import { Model, DataTypes, Sequelize } from 'sequelize';
declare const sequelize: Sequelize;
class Account extends Model {}
Account.init({ handle: { type: DataTypes.STRING, unique: true }, name: DataTypes.STRING }, { sequelize });
export async function reads(value: string) {
  const [byName] = await Account.findAll({ where: { name: value } });
  const [byHandle] = await Account.findAll({ where: { handle: value } });
  return [byName, byHandle];
}`;
  assert.deepEqual(firstRowLines(sequelizeSource, sequelize), [6]);
});
