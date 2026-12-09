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
  assert.match(findings[0].message, /findOne\(\).*existing filter, order, selected columns and relations/);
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
      const byKey = sqlite.prepare('select * from users where id = ?').all(1)[0];
      const [first] = unbounded.all('a'); // first
      const [one] = limitedStatement.all('a');
      const [unseen] = statement.all();
      const count = statement.all().length;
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
    }`);
});
