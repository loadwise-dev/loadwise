import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'list-count-per-request';
const files = {
  'node_modules/@mikro-orm/core/index.d.ts': `export declare class Collection<T extends object> { count(): number; }
    export declare class EntityManager {
      find<T extends object>(entity: new () => T, where: object, options?: object): Promise<T[]>;
      findAndCount<T extends object>(entity: new () => T, where: object, options?: object): Promise<[T[], number]>;
      count<T extends object>(entity: new () => T, where?: object): Promise<number>;
    }
    export declare class EntityRepository<T extends object> {
      find(where: object, options?: object): Promise<T[]>;
      count(where?: object): Promise<number>;
    }`,
  'node_modules/mongodb/index.d.ts': `export declare class FindCursor<T> { limit(size: number): this; toArray(): Promise<T[]>; }
    export declare class Collection<T> {
      find(filter: object): FindCursor<T>;
      countDocuments(filter?: object): Promise<number>;
    }`,
  'node_modules/objection/index.d.ts': `export interface Page<M> { total: number; results: M[]; }
    export declare class QueryBuilder<M> extends Promise<M[]> {
      where(column: string, value: unknown): this;
      page(page: number, pageSize: number): Promise<Page<M>>;
      resultSize(): Promise<number>;
      limit(size: number): this;
    }
    export declare class Model {
      static query<M>(this: new () => M): QueryBuilder<M>;
    }`,
  'node_modules/knex/index.d.ts': `export interface QueryBuilder extends PromiseLike<any[]> {
      where(filter: object): QueryBuilder;
      first(...columns: string[]): PromiseLike<any>;
      count(column?: string): QueryBuilder;
      select(...columns: string[]): QueryBuilder;
      groupBy(column: string): QueryBuilder;
      limit(size: number): QueryBuilder;
    }
    export interface Knex { (table: string): QueryBuilder; }`,
  'node_modules/kysely/index.d.ts': `export interface AliasedExpression { readonly alias: string; }
    export interface CountExpression { as(alias: string): AliasedExpression; }
    export interface FunctionModule { countAll(): CountExpression; count(column: string): CountExpression; }
    export interface ExpressionBuilder { fn: FunctionModule; selectFrom(table: string): SelectQueryBuilder; }
    export interface SelectQueryBuilder {
      select(selection: ((builder: ExpressionBuilder) => unknown) | string): SelectQueryBuilder;
      selectAll(): SelectQueryBuilder;
      clearSelect(): SelectQueryBuilder;
      limit(size: number): SelectQueryBuilder;
      groupBy(column: string): SelectQueryBuilder;
      as(alias: string): AliasedExpression;
      execute(): Promise<any[]>;
      executeTakeFirstOrThrow(): Promise<any>;
    }
    export declare class Kysely<Database> { selectFrom(table: string): SelectQueryBuilder; }`,
  'node_modules/mysql2/promise.d.ts': `export interface Pool {
      query(sql: string, values?: unknown[]): Promise<[any, unknown]>;
      execute(sql: string, values?: unknown[]): Promise<[any, unknown]>;
    }`,
};
const header = `import { Collection as MikroCollection, EntityManager } from '@mikro-orm/core';
import { Collection } from 'mongodb';
import { Model } from 'objection';
import type { Knex } from 'knex';
import { Kysely } from 'kysely';
import type { Pool } from 'mysql2/promise';
class Invoice { id!: number; }
class Person extends Model { id!: number; }
declare const em: EntityManager, orders: Collection<{ id: number }>, knex: Knex, db: Kysely<object>, pool: Pool;
declare const response: { json(value: unknown): void };
type Request = { query: { withTotal?: string } };
`;

function findings(body: string) {
  return lint(header + body, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

test('reports per-request totals for MikroORM, MongoDB, Objection, Knex, Kysely and mysql2', () => {
  const found = findings(`
export async function mikroTuple(req: Request, res: typeof response) {
  const [rows, total] = await em.findAndCount(Invoice, {}, { limit: 20 });
  res.json({ rows, total });
}
export async function mikroCount(req: Request, res: typeof response) {
  const [rows, total] = await Promise.all([em.find(Invoice, {}, { limit: 20 }), em.count(Invoice, {})]);
  res.json({ rows, total });
}
export async function mongo(req: Request, res: typeof response) {
  const [rows, total] = await Promise.all([orders.find({}).limit(20).toArray(), orders.countDocuments({})]);
  res.json({ rows, total });
}
export async function objectionPage(req: Request, res: typeof response) {
  const page = await Person.query().page(0, 20);
  res.json(page);
}
export async function knexCount(req: Request, res: typeof response) {
  const [{ total }] = await knex('users').count('* as total').where({ active: true });
  const rows = await knex('users').where({ active: true }).limit(20);
  res.json({ rows, total });
}
export async function kyselyCount(req: Request, res: typeof response) {
  const { total } = await db.selectFrom('users').select((eb) => eb.fn.countAll().as('total')).executeTakeFirstOrThrow();
  const rows = await db.selectFrom('users').selectAll().limit(20).execute();
  res.json({ rows, total });
}
export async function mysqlCount(req: Request, res: typeof response) {
  const [rows] = await pool.query('SELECT id FROM users LIMIT 20');
  const [[{ total }]] = await pool.query('SELECT COUNT(*) AS total FROM users');
  res.json({ rows, total });
}`);
  // One finding per handler.
  assert.equal(new Set(found.map((finding: Finding) => finding.line)).size, 7);
  assert.equal(found.length, 7);
});

test('optional, unused, grouped, subquery and statistics-only counts stay quiet', () => {
  assert.deepEqual(
    findings(`
export async function mikroUnused(req: Request, res: typeof response) {
  const [rows] = await em.findAndCount(Invoice, {}, { limit: 20 });
  res.json({ rows });
}
export async function mongoOptional(req: Request, res: typeof response) {
  const rows = await orders.find({}).limit(20).toArray();
  const total = req.query.withTotal ? await orders.countDocuments({}) : undefined;
  res.json({ rows, total });
}
export async function objectionResults(req: Request, res: typeof response) {
  const { results } = await Person.query().page(0, 20);
  res.json(results);
}
export async function knexGrouped(req: Request, res: typeof response) {
  const counts = await knex('users').count('* as total').groupBy('role');
  const rows = await knex('users').limit(20);
  res.json({ rows, counts });
}
export async function kyselySubquery(req: Request, res: typeof response) {
  const rows = await db
    .selectFrom('users')
    .select((eb) => eb.selectFrom('pets').select((inner) => inner.fn.countAll().as('pets')).as('petCount'))
    .limit(20)
    .execute();
  res.json({ rows });
}
export async function mysqlStatistics(req: Request, res: typeof response) {
  const [[{ total }]] = await pool.query('SELECT COUNT(*) AS total FROM users');
  res.json({ total });
}`),
    [],
  );
});

test('in-memory counts, replaced results and extra selected columns stay quiet', () => {
  assert.deepEqual(
    findings(`
declare const loaded: MikroCollection<Invoice>;
export async function mikroCollection(req: Request, res: typeof response) {
  const rows = await em.find(Invoice, {}, { limit: 20 });
  res.json({ rows, total: loaded.count() });
}
export async function knexThen(req: Request, res: typeof response) {
  const status = await knex('users').count('* as total').then(() => 0);
  const rows = await knex('users').limit(20);
  res.json({ rows, status });
}
export async function knexColumns(req: Request, res: typeof response) {
  const [{ role }] = await knex('users').select('role').count('* as total');
  const rows = await knex('users').limit(20);
  res.json({ rows, role });
}
export async function kyselyColumns(req: Request, res: typeof response) {
  const { name } = await db.selectFrom('users').select((eb) => [eb.fn.countAll().as('total'), 'name']).executeTakeFirstOrThrow();
  const rows = await db.selectFrom('users').selectAll().limit(20).execute();
  res.json({ rows, name });
}
export async function mysqlMarker(req: Request, res: typeof response) {
  const [rows] = await pool.query('SELECT id FROM users LIMIT 20');
  const [[{ marker }]] = await pool.query('SELECT COUNT(*) AS total, 1 AS marker FROM users');
  res.json({ rows, marker });
}
export async function mysqlLimitedCount(req: Request, res: typeof response) {
  const [[{ total }]] = await pool.query('SELECT COUNT(*) AS total FROM users LIMIT 1');
  res.json({ total });
}`),
    [],
  );
});

test('only follows the actual selected count alias through a result row', () => {
  const find = (knexField: string, sqlField: string, kyselyField: string) =>
    findings(`
export async function knexAlias(req: Request, res: typeof response) {
  const [{ ${knexField}: result }] = await knex('users').count('* as total');
  const rows = await knex('users').limit(20);
  res.json({ rows, result });
}
export async function kyselyAlias(req: Request, res: typeof response) {
  const { ${kyselyField}: result } = await db.selectFrom('users').select((eb) => eb.fn.countAll().as('total')).executeTakeFirstOrThrow();
  const rows = await db.selectFrom('users').selectAll().limit(20).execute();
  res.json({ rows, result });
}
export async function sqlAlias(req: Request, res: typeof response) {
  const [rows] = await pool.query('SELECT id FROM users LIMIT 20');
  const [[{ ${sqlField}: result }]] = await pool.query('SELECT COUNT(*) AS total FROM users');
  res.json({ rows, result });
}`);
  assert.deepEqual(find('other', 'other', 'other'), []);
  assert.equal(find('total', 'total', 'total').length, 3);
});

test('does not classify Kysely counts with an additional accumulated projection as count-only', () => {
  const found = findings(`
export async function after(req: Request, res: typeof response) {
  const { total } = await db.selectFrom('users').select((eb) => eb.fn.countAll().as('total')).selectAll().executeTakeFirstOrThrow();
  const rows = await db.selectFrom('users').selectAll().limit(20).execute();
  res.json({ rows, total });
}
export async function before(req: Request, res: typeof response) {
  const { total } = await db.selectFrom('users').selectAll().select((eb) => eb.fn.countAll().as('total')).executeTakeFirstOrThrow();
  const rows = await db.selectFrom('users').selectAll().limit(20).execute();
  res.json({ rows, total });
}`);
  assert.deepEqual(found, []);
});

test('follows a Knex first-row count and Kysely singleton selection', () => {
  const found = findings(`
export async function first(req: Request, res: typeof response) {
  const { total } = await knex('users').count('* as total').first();
  const rows = await knex('users').limit(20);
  res.json({ rows, total });
}
export async function extraColumns(req: Request, res: typeof response) {
  const { total } = await knex('users').count('* as total').first('name');
  const rows = await knex('users').limit(20);
  res.json({ rows, total });
}
export async function singleton(req: Request, res: typeof response) {
  const { total } = await db.selectFrom('users').select((eb) => [eb.fn.countAll().as('total')]).executeTakeFirstOrThrow();
  const rows = await db.selectFrom('users').selectAll().limit(20).execute();
  res.json({ rows, total });
}`);
  assert.deepEqual(
    found.map(({ line }) => line),
    [14, 24],
  );
});

test('requires list evidence separate from a library count', () => {
  assert.deepEqual(
    findings(`
export async function deferredMysql(req: Request, res: typeof response) {
  const onlyDeclared = () => pool.query('SELECT id FROM users LIMIT 20');
  const [[{ total }]] = await pool.query('SELECT COUNT(*) AS total FROM users');
  res.json({ total, onlyDeclared });
}
export async function unrelatedMysql(req: Request, res: typeof response) {
  await pool.query('SELECT id FROM audit LIMIT 20');
  const [[{ total }]] = await pool.query('SELECT COUNT(*) AS total FROM users');
  res.json({ total });
}
export async function inMemoryMongo(req: Request, res: typeof response) {
  const featured = [1, 2].find((value) => value > 1);
  const total = await orders.countDocuments({});
  res.json({ total, featured });
}
export async function limitedCount(req: Request, res: typeof response) {
  const [{ total }] = await knex('users').count('* as total').limit(20);
  res.json({ total });
}`),
    [],
  );
});

test('unrelated array searches and application limits are not library paging evidence', () => {
  assert.deepEqual(
    findings(`
declare const cache: { limit(size: number): number[] };
export async function stats(req: Request, res: typeof response) {
  const [{ total }] = await knex('users').count('* as total');
  const selected = [1, 2].find((item) => item > 1);
  res.json({ total, selected, sample: cache.limit(20) });
}`),
    [],
  );
});

test('pairs mysql2 page and count calls inside native Promise.all', () => {
  const found = findings(`
export async function parallel(req: Request, res: typeof response) {
  const [[rows], [[{ total }]]] = await Promise.all([
    pool.query('SELECT id FROM users LIMIT 20'),
    pool.query('SELECT COUNT(*) AS total FROM users'),
  ]);
  res.json({ rows, total });
}`);
  assert.equal(found.length, 1);
});

test('a Knex list from another known table does not establish list evidence for a count', () => {
  assert.deepEqual(
    findings(`
export async function audit(req: Request, res: typeof response) {
  const [{ total }] = await knex('users').count('* as total');
  const rows = await knex('audit_log').limit(20);
  res.json({ rows, total });
}`),
    [],
  );
});

test('Mongo list evidence follows a stable cursor binding to a later read', () => {
  const found = findings(`
declare function retain(cursor: unknown): void;
export async function stored(req: Request, res: typeof response) {
  const query = orders.find({}).limit(20);
  const cursor = query;
  const rows = await cursor.toArray();
  const total = await orders.countDocuments({});
  res.json({ rows, total });
}
export async function escaped(req: Request, res: typeof response) {
  const cursor = orders.find({}).limit(20);
  retain(cursor);
  const readLater = () => cursor.toArray();
  const total = await orders.countDocuments({});
  res.json({ total, readLater });
}`);
  assert.deepEqual(
    found.map(({ line }) => line),
    [18],
  );
});

test('pairs a separate total only with an executed list builder for that model', () => {
  const found = findings(`
class Receipt { id!: number; }
class Record extends Model { id!: number; }
export async function unusedKnex(req: Request, res: typeof response) {
  const [{ total }] = await knex('users').count('* as total');
  const unused = knex('users').limit(20);
  res.json({ total });
}
export async function unusedKysely(req: Request, res: typeof response) {
  const { total } = await db.selectFrom('users').select((builder) => builder.fn.countAll().as('total')).executeTakeFirstOrThrow();
  await db.selectFrom('users').selectAll().limit(20);
  res.json({ total });
}
export async function otherEntity(req: Request, res: typeof response) {
  const [rows, total] = await Promise.all([em.find(Receipt, {}, { limit: 20 }), em.count(Invoice, {})]);
  res.json({ rows, total });
}
export async function otherModel(req: Request, res: typeof response) {
  const [rows, total] = await Promise.all([Record.query().limit(20), Person.query().resultSize()]);
  res.json({ rows, total });
}
export async function served(req: Request, res: typeof response) {
  const [rows, total] = await Promise.all([Person.query().limit(20), Person.query().resultSize()]);
  res.json({ rows, total });
}`);
  assert.deepEqual(
    found.map(({ line }) => line),
    [34],
  );
});

test('handles object-aliased Knex counts, parent filters, repository filter variables, stored Mongo cursors, and excludes count-chain limits', () => {
  const found = findings(`
import { EntityRepository } from '@mikro-orm/core';
declare const invoiceRepo: EntityRepository<Invoice>;
export async function objectAliasedAndFiltered(req: Request, res: typeof response) {
  const [{ total }] = await knex('users').where('org_id', req.params.orgId).count({ total: '*' });
  const rows = await knex('users').limit(20);
  res.json({ rows, total });
}
export async function ownChainLimit(req: Request, res: typeof response) {
  const [{ total }] = await knex('users').limit(20).count('* as total');
  res.json({ total });
}
export async function repoFilterVar(req: Request, res: typeof response) {
  const whereVar = { orgId: req.params.orgId };
  const [rows, total] = await Promise.all([invoiceRepo.find(whereVar, { limit: 20 }), invoiceRepo.count(whereVar)]);
  res.json({ rows, total });
}
export async function storedMongoCursor(req: Request, res: typeof response) {
  const cursor = orders.find({}).limit(20);
  const rows = await cursor.toArray();
  const total = await orders.countDocuments({});
  res.json({ rows, total });
}
export async function filteredMysql(req: Request, res: typeof response) {
  const [rows] = await pool.query('SELECT id FROM users WHERE org_id = ? LIMIT 20');
  const [[{ total }]] = await pool.query('SELECT COUNT(*) AS total FROM users WHERE org_id = ?');
  res.json({ rows, total });
}`);
  assert.deepEqual(
    found.map(({ line, contextualReason }) => ({ line, hasContext: Boolean(contextualReason) })),
    [
      { line: 16, hasContext: true },
      { line: 26, hasContext: true },
      { line: 32, hasContext: false },
      { line: 37, hasContext: true },
    ],
  );
});

test('handles nested SQL counts, default Knex counts, aliased Kysely builders, unbounded lists, and guards against false positives', () => {
  const found = findings(`
export async function nestedMysql(req: Request, res: typeof response) {
  const [rows] = await pool.query('SELECT id FROM users');
  const [[{ total }]] = await pool.query('SELECT COUNT(COALESCE(id, 0)) AS total FROM users');
  res.json({ rows, total });
}
export async function defaultKnex(req: Request, res: typeof response) {
  const [{ count }] = await knex('users').count('*');
  const rows = await knex('users').select('id');
  res.json({ rows, count });
}
export async function aliasedKysely(req: Request, res: typeof response) {
  const q = db.selectFrom('users').select((eb) => eb.fn.countAll().as('total'));
  const { total } = await q.executeTakeFirstOrThrow();
  const rows = await db.selectFrom('users').selectAll().execute();
  res.json({ rows, total });
}
export async function lazyUnawaitedKnex(req: Request, res: typeof response) {
  const q = knex('users').count('* as total');
  const rows = await knex('users').limit(20);
  res.json({ rows, pending: q !== undefined });
}
export async function pageResultsOnly(req: Request, res: typeof response) {
  const page = await Person.query().page(0, 20);
  res.json(page.results);
}
export async function limitedAggregateNotList(req: Request, res: typeof response) {
  const [{ total }] = await knex('users').count('* as total');
  const [{ other }] = await knex('users').count('* as other').limit(20);
  res.json({ total, other });
}
export async function sqlFromLiteralMismatch(req: Request, res: typeof response) {
  const [rows] = await pool.query("SELECT ' from users ' AS label FROM audit LIMIT 20");
  const [[{ total }]] = await pool.query('SELECT COUNT(*) AS total FROM users');
  res.json({ rows, total });
}`);
  assert.equal(found.length, 3);
});

test('skips modified Kysely projections, uncalled MongoDB cursors, inline Objection results, and pg count pairs', () => {
  const found = findings(`
export async function kyselyClearedSelect(req: Request, res: typeof response) {
  const q = db.selectFrom('users').select((eb) => eb.fn.countAll().as('total'));
  const { total } = await q.clearSelect().select('id as total').executeTakeFirstOrThrow();
  const rows = await db.selectFrom('users').selectAll().execute();
  res.json({ rows, total });
}
export async function mongoUncalledCursorRead(req: Request, res: typeof response) {
  const cursor = orders.find({});
  const load = () => cursor.toArray();
  const total = await orders.countDocuments({});
  res.json({ total, hasLoader: Boolean(load) });
}
export async function mongoCalledCursorRead(req: Request, res: typeof response) {
  const cursor = orders.find({});
  const load = () => cursor.toArray();
  const rows = await load();
  const total = await orders.countDocuments({});
  res.json({ rows, total });
}
export async function mongoUncalledCountCallback(req: Request, res: typeof response) {
  const rows = await orders.find({}).toArray();
  const load = async () => {
    const total = await orders.countDocuments({});
    res.json({ total });
  };
  res.json({ rows, hasLoader: Boolean(load) });
}
export async function mongoCalledCountCallback(req: Request, res: typeof response) {
  const rows = await orders.find({}).toArray();
  const load = async () => {
    const total = await orders.countDocuments({});
    res.json({ rows, total });
  };
  await load();
}
export async function inlinePageResultsOnly(req: Request, res: typeof response) {
  res.json((await Person.query().page(0, 20)).results);
}
export async function inlinePageTotal(req: Request, res: typeof response) {
  res.json((await Person.query().page(0, 20)).total);
}`);
  assert.equal(found.length, 3);

  const pgFound = lint(
    `import { Pool } from 'pg';
declare const pgPool: Pool;
declare const response: { json(value: unknown): void };
export async function pgTwoCounts(req: unknown, res: typeof response) {
  const users = await pgPool.query('SELECT COUNT(*) FROM users');
  const ordersCount = await pgPool.query('SELECT COUNT(*) FROM orders');
  res.json({ users, ordersCount });
}
export async function pgRowAndCount(req: unknown, res: typeof response) {
  const rows = await pgPool.query('SELECT id FROM users LIMIT 20');
  const count = await pgPool.query('SELECT COUNT(*) FROM users');
  res.json({ rows, count });
}`,
    {
      ...files,
      'node_modules/pg/index.d.ts': `export declare class Pool { query(sql: string, values?: unknown[]): Promise<{ rows: any[] }>; }`,
    },
  ).filter((finding: Finding) => finding.ruleId === RULE_ID);
  assert.equal(pgFound.length, 1);
});

test('Mongo list evidence tracks configured and multi-declared cursors', () => {
  const found = findings(`
export async function configuredCursor(req: Request, res: typeof response) {
  const cursor = orders.find({});
  cursor.limit(20);
  const rows = await cursor.toArray();
  const total = await orders.countDocuments({});
  res.json({ rows, total });
}
export async function multiDeclaredCursor(req: Request, res: typeof response) {
  const label = 'orders', cursor = orders.find({}).limit(20);
  const rows = await cursor.toArray();
  const total = await orders.countDocuments({});
  res.json({ label, rows, total });
}`);
  assert.deepEqual(
    found.map(({ line }) => line),
    [17, 23],
  );
});
