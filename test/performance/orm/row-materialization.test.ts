import assert from 'node:assert/strict';
import test from 'node:test';
import { assertRowFindings } from './row-materialization-fixtures.js';
import { assertLinearTime } from '../../shared/linear-time.js';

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
      const titles = (await books.find({ title }, { fields: ['title'] })).length; // count
      const allTitles = (await books.findAll({ where: { title }, fields: ['title'] })).length; // count
      const populated = (await books.find({ title }, { fields: ['title'], populate: ['author'] })).length;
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
      const statuses = (await orders.find({ status: 'paid' }).project({ status: 1 }).toArray()).length; // count
      const oneStatus = (await orders.find({ status: 'paid' }).project({ status: 1 }).limit(1).toArray()).length;
      const limited = (await orders.find({}).limit(5).toArray())[0];
      const byId = (await orders.find({ _id: id }).toArray())[0];
      const paid = (await orders.find().toArray()).filter((row) => row.status === 'paid'); // filter
      if ((await orders.countDocuments({ status: 'paid' })) > 0) return; // exists
      if ((await orders.countDocuments({ status: 'paid' }, { limit: 1 })) > 0) return;
      const user = sqlite.prepare('select * from users where status = ?').all('a')[0]; // first
      const byKey = sqlite.prepare('select * from users where id = ?').all(1)[0];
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
