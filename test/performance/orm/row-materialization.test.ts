import assert from 'node:assert/strict';
import test from 'node:test';
import { assertRowFindings } from './row-materialization-fixtures.js';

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
      const top = (await users.find()).sort((a, b) => b.score - a.score).slice(0, 3); // top-k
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
  assert.match(findings[0].message, /findOne\(\).*existing filter, order, selected columns and relations/);
  assert.match(findings[1].message, /findOneBy\(where\)/);
  assert.doesNotMatch(findings[1].message, /order/);
  assert.match(findings[2].message, /every OR alternative/);
  assert.match(findings[2].message, /And\(\)/);
  assert.doesNotMatch(findings[2].message, /\.\.\.where/);
  assert.match(findings[3].message, /score: 'DESC'/);
  assert.match(findings[4].message, /score: 'ASC'/);
  assert.match(findings[5].message, /Repository\.exists\(\)/);
  assert.match(findings[5].message, /when a match exists/);
  assert.match(findings[6].message, /when no match exists/);
  assert.match(findings[7].message, /when a match exists/);
  assert.match(findings[8].message, /when no match exists/);
});

test('Sequelize, Mongoose and MikroORM reads follow the same shapes', () => {
  const findings = assertRowFindings(`import { Model } from 'sequelize';
    import type { Model as MongooseModel } from 'mongoose';
    import { EntityManager, EntityRepository, PrimaryKey, Property } from '@mikro-orm/core';
    class Post extends Model { declare status: string; declare score: number; }
    class Book { @PrimaryKey() uuid!: string; @Property() title!: string; @Property() rating!: number; }
    declare const Order: MongooseModel<{ status: string; total: number }>;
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
      const projected = (await Order.find({}, { status: 1 })).filter((row) => row.status === 'paid');
      if ((await Order.countDocuments({ status })) > 0) return; // exists
      const book = (await em.find(Book, { title: 'x' }, { orderBy: { rating: 'desc' } }))[0]; // first
      const byKey = (await em.find(Book, { uuid: 'a' }))[0];
      const total = (await books.find({ title })).length; // count
      const best = (await em.find(Book, {})).sort((a, b) => b.rating - a.rating)[0]; // top-k
      if ((await em.count(Book, { title })) > 0) return; // exists
      if ((await books.count({ title })) !== 0) return; // exists
    }`);
  const messages = findings.map((finding) => finding.message);
  assert.match(messages[0], /attributes and include/);
  assert.match(messages[3], /projection and population/);
  assert.match(messages[1], /\[Op\.and\]: \[where, \{ status: value \}\]/);
  assert.match(messages[4], /\$and: \[filter, \{ status: value \}\]/);
  assert.match(messages[6], /limit: 1/);
  assert.match(messages.at(-1) ?? '', /find\(\)` with the same filter, `limit: 1`/);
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
      const [selectedRow] = await knex('users').select('status');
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
