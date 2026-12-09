import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { withProgram } from '../helpers.js';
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
      const lhsOpaque = (await knex('users').where('id', id).orWhere((query: any) => query.where('status', 'active')))[0];
    }`);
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
      const range = (await knex('scores').where('score', '>', 10)).filter((row) => row.score === 20); // filter
      const exact = (await knex('scores').where('score', '=', 20)).filter((row) => row.score === 20);
      const sqliteEq = (await kysely.selectFrom('scores').selectAll().where('score', '==', 20).execute()).filter((row) => row.score === 20);
      const other = (await users.find({ where: { status: 'pending' } })).filter((row) => row.status === 'active'); // filter
      const repeat = (await users.find({ where: { status: 'active' } })).filter((row) => 'active' === row.status);
      const includes = (await orders.find({status: {$in: ['active', 'pending']}}).toArray()).filter((row) => row.status === 'active'); // filter
      const mongoEq = (await orders.find({ status: { $eq: 'active' } }).toArray()).filter((row) => row.status === 'active');
      const mongoCombinedEq = (await orders.find({ status: { $eq: 'active', $ne: 'deleted' } }).toArray()).filter((row) => row.status === 'active');
      const mongoArray = (await orders.find({ tags: 'active' }).toArray()).filter((row) => row.tags === 'active'); // filter
      const mongoArrayEq = (await orders.find({ tags: { $eq: 'active' } }).toArray()).filter((row) => row.tags === 'active'); // filter
      const mongoUnknown = (await orders.find({ meta: 'active' }).toArray()).filter((row) => row.meta === 'active'); // filter
      const allBranches = (await knex('scores').where('score', 20).orWhere('score', 20)).filter((row) => row.score === 20);
      const oneBranch = (await knex('scores').where('score', 20).orWhere('score', '>', 10)).filter((row) => row.score === 20); // filter
      const trailingMatchesAll = (await knex('scores').where('score', 20).orWhere('status', 'pending').where('score', 20)).filter((row) => row.score === 20);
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
