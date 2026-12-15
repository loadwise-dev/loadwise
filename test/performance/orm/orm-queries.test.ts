import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import { paginationStubs } from '../fixtures/schema/pagination-stubs.js';
import type { Finding } from '../../../lib/shared/types.js';

const repository = `export class Repository<T> {
  find(options?: object): Promise<T[]>;
  findBy(filter: object): Promise<T[]>;
  findOneBy(filter: object): Promise<T | null>;
}`;
const sequelizeModel = `export class Model {
  static findAll(options?: object): Promise<Model[]>;
  static findByPk(id: number): Promise<Model | null>;
}`;
const mongoose = `export class Query<T> implements PromiseLike<T> {
  exec(): Promise<T>;
  then: Promise<T>['then'];
  lean(): Query<T>;
  limit(n: number): Query<T>;
}
export interface Model<T> { find(filter?: object): Query<T[]>; findById(id: number): Query<T | null>; }`;
const files = {
  'node_modules/typeorm/index.d.ts': repository,
  'node_modules/sequelize/index.d.ts': sequelizeModel,
  'node_modules/@sequelize/core/index.d.ts': `declare class ModelTypeScript { static findByPk(id: number): Promise<Model | null> }
    export class Model extends ModelTypeScript { static findAll(options?: object): Promise<Model[]> }`,
  'node_modules/mongoose/index.d.ts': mongoose,
  'node_modules/knex/index.d.ts': `export interface Knex { (table: string): QueryBuilder }
    interface QueryInterface {
      select(field: string): QueryBuilder; where(field: string, value: number): QueryBuilder;
      limit(n: number): QueryBuilder; toSQL(): object;
    }
    interface QueryBuilder extends QueryInterface, PromiseLike<object[]> {}`,
  'node_modules/kysely/index.d.ts': `export class QueryCreator { selectFrom(table: string): SelectQueryBuilder }
    export class Kysely extends QueryCreator {}
    interface SelectQueryBuilder {
      selectAll(): SelectQueryBuilder; where(name: string, op: string, value: number): SelectQueryBuilder;
      limit(n: number): SelectQueryBuilder; execute(): Promise<object[]>; executeTakeFirst(): Promise<object>; compile(): object;
    }`,
};

test('existence-only TypeORM reads require direct truthiness, compatible repository methods and equivalent options', () => {
  const source = `import { Repository } from 'typeorm';
    declare const repo: Repository<object>, enabled: boolean, scope: { id: number };
    async function check() {
      if (enabled && !(await repo.findOne({ where: { id: 1 } }))) return; // exists
      return !(await repo.findOneBy({ id: 1 })); // exists
    }
    async function skip() {
      if (await repo.findOne({ where: scope, lock: { mode: 'pessimistic_read' } })) return;
      if (await repo.findOne({ where: scope, select: { id: true } })) return;
      if (await repo.findOne({ where: undefined })) return;
      const entity = await repo.findOneBy({id: 2});
      return (await repo.findOneBy(scope)) || entity;
    }
    async function duplicate() {
      const found = await repo.findOne({where: {id: 5}}); // exists
      if (found) throw Error();
    }
    async function usesRow() {
      const found = await repo.findOneBy({id: 5});
      if (found) return found;
    }
    async function captured() {
      const found = await repo.findOneBy({id: 5});
      if (!found) return;
      return () => found;
    }
    async function asserted() {
      if ((await repo.findOneBy({id:1})) as object) return;
      if (await (repo.findOneBy({id:1}) as Promise<object>)) return;
    }`;
  const declarations = `export class Repository<T> {
    findOne(options: object): Promise<T | null>; findOneBy(filter: object): Promise<T | null>;
  }`;
  const scan = (declaration: string) =>
    lint(source, { 'node_modules/typeorm/index.d.ts': declaration })
      .filter((finding: Finding) => finding.ruleId === 'typeorm-existence-materialization')
      .map((finding: Finding) => finding.line);
  assert.deepEqual(scan(declarations), []);
  assert.deepEqual(
    scan(
      declarations.replace(
        '}',
        'exists(options: object):Promise<boolean>; existsBy(filter: object):Promise<boolean>; }',
      ),
    ),
    [4, 5, 15],
  );
});

test('a finite type describes item values, while a literal collection bounds query count', () => {
  const source = `import { Repository } from 'typeorm';
    declare const repo: Repository<{ locale: string }>;
    export async function lookup(locales: ('en' | 'fr')[]) {
      for (const locale of locales) { await repo.findOneBy({ locale }); }
      for (const locale of ['en', 'fr'] as const) { await repo.findOneBy({ locale }); }
      const fallbackNames = { en: 'English', fr: 'French' } as const;
      for (const locale of Object.keys(fallbackNames)) { await repo.findOneBy({ locale }); }
    }`;
  assert.deepEqual(
    lint(source, files)
      .filter(({ ruleId }) => ruleId === 'orm-query-in-loop')
      .map(({ line }) => line),
    [4],
  );
});

test('TypeORM recognizes In on the current batch while preserving per-record and custom predicates', () => {
  const source = `import {Repository, In as among} from 'typeorm';
    declare const repo: Repository<{id: number}>, groups: number[][];
    declare function custom(ids: number[]): object;
    async function check() {
      for (const page of groups) {
        await repo.find({ where: { id: among(page) } });
        await repo.findBy({ id: custom(page) });
        for (const id of page) await repo.findBy({ id, scope: among(page) });
      }
    }`;
  const declarations = {
    ...files,
    'node_modules/typeorm/index.d.ts': repository + 'export function In(ids: number[]): object;',
  };
  assert.deepEqual(
    lint(source, declarations)
      .filter((finding: Finding) => finding.ruleId === 'orm-query-in-loop')
      .map((finding: Finding) => finding.line),
    [7, 8],
  );
});

function assertMarked(source: string) {
  const expectations = [];
  for (const [index, line] of source.split('\n').entries()) {
    if (line.endsWith('// loop')) expectations.push([index + 1, 'orm-query-in-loop']);
    if (line.endsWith('// count')) expectations.push([index + 1, 'orm-count-materialization']);
  }
  assert.deepEqual(
    lint(source, files)
      .filter((finding: Finding) => finding.ruleId.startsWith('orm-'))
      .map(({ line, ruleId }) => [line, ruleId]),
    expectations,
  );
}

test('discarded ORM counts do not recommend a replacement database query', () => {
  assertMarked(`import type {Repository} from 'typeorm';
    async function count(repo: Repository<object>) {
      void (await repo.find()).length;
      ((await repo.find()).length, 1);
      return (0, (await repo.find()).length); // count
    }`);
});

test('identifies eager Repository and inherited Sequelize Model reads using declaration provenance', () => {
  assertMarked(`
    import {Repository} from 'typeorm';
    import {Model} from 'sequelize';
    import {Model as NewModel} from '@sequelize/core';
    class Person extends Model {}
    class Record extends NewModel {}
    declare const users: Repository<{id: number}>;
    declare const other: { findOneBy(filter: object): unknown; findAll(): Promise<number[]>; };
    async function fetch(ids: number[]) {
      for (const id of ids) {
        users.findOneBy({id}); // loop
        await Person.findByPk(id); // loop
        await Record.findByPk(id); // loop
        await other.findOneBy({id});
      }
      const total = (await users.find({where: {id: 1}})).length; // count
      const byId = (await users.findBy({id: 1})).length; // count
      const count = (await Person.findAll()).length; // count
      const page = (await users.find({take: 5})).length;
      const groups = (await Person.findAll({group: ['city']})).length;
      const otherCount = (await other.findAll()).length;
      (await users.find()).length = 0;
    }`);
});

test('counts Mongoose executions but skips lazy builders, opaque options and arbitrary thenables', () => {
  assertMarked(`
    import type {Model, Query} from 'mongoose';
    declare const users: Model<{id:number}>, deferred: Query<unknown>;
    declare const fake: { find(): Query<unknown[]> };
    async function fetch(ids: number[]) {
      for (const id of ids) {
        users.findById(id);
        const queued = users.find({id}).lean();
        await users.findById(id); // loop
        await users.find({id}).lean(); // loop
        await users.find({id}).limit(1).exec(); // loop
        users.findById(id).then(() => {}); // loop
        deferred.exec(); // loop
      }
      ids.map(id => users.findById(id));
      Promise.all(ids.map(id => users.findById(id))); // loop
      ids.map(async id => users.findById(id)); // loop
      const direct = (await users.find({active:true})).length; // count
      const lean = (await users.find().lean().exec()).length; // count
      const firstPage = (await users.find().limit(5).lean().exec()).length;
      const geospatial = (await users.find({loc: {$near: [2,3]}})).length;
      const unknown = (await fake.find().lean().exec()).length;
    }`);
});

test('recognizes consumed Knex builders and Kysely select execution while leaving built queries alone', () => {
  assertMarked(`
    import type {Knex} from 'knex';
    import type {Kysely} from 'kysely';
    declare const knex: Knex, kysely: Kysely;
    async function fetch(ids: number[]) {
      for (const id of ids) {
        knex('people').where('id', id);
        await knex('people').where('id', id); // loop
        await knex('people'); // loop
        knex('people').select('id').then(() => {}); // loop
        knex('people').where('id', id).toSQL();
        const query = kysely.selectFrom('people').selectAll().where('id', '=', id);
        query.compile();
        query.executeTakeFirst(); // loop
        await query.execute(); // loop
      }
      const knexCount = (await knex('people').where('id', 1).select('id')).length; // count
      const kyselyCount = (await kysely.selectFrom('people').selectAll().where('id', '=', 1).execute()).length; // count
      const page = (await kysely.selectFrom('people').selectAll().limit(3).execute()).length;
      const limited = (await knex('people').limit(1).select('id')).length;
    }`);
});

test('loop checks distinguish package-backed execution from constructing a query', () => {
  const findings = lint(
    `import { SelectQueryBuilder } from 'typeorm';
    import { Model } from 'sequelize';
    import { Model as DocumentModel } from 'mongoose';
    export async function run(builder: SelectQueryBuilder, docs: DocumentModel, ids: number[]) {
      for (const id of ids) {
        await builder.where({id}).getOne();
        await Model.findOrCreate({where: {id}});
        await docs.aggregate([{$match: {id}}]);
        docs.aggregate([{$match: {id}}]);
        builder.where({id});
      }
    }`,
    {
      'node_modules/typeorm/index.d.ts':
        'export class SelectQueryBuilder {where(fields: object): this; getOne(): Promise<object>}',
      'node_modules/sequelize/index.d.ts':
        'export class Model { static findOrCreate(options: object): Promise<object> }',
      'node_modules/mongoose/index.d.ts': 'export class Model {aggregate(stages: object[]): PromiseLike<object[]>}',
    },
  );
  assert.deepEqual(
    findings.filter((finding) => finding.ruleId === 'orm-query-in-loop').map((finding) => finding.line),
    [6, 7, 8],
  );
});

test('TypeORM repository and manager writes and row-changing raw queries in loops are reported', () => {
  const source = `import { Repository, EntityManager, DataSource } from 'typeorm';
    declare const repo: Repository<{ id: number }>, manager: EntityManager, db: DataSource;
    declare const rows: { id: number }[], chunks: { id: number }[][];
    async function run() {
      for (const row of rows) await repo.save(row); // loop
      for (const row of rows) await repo.update({ id: row.id }, { id: row.id }); // loop
      for (const row of rows) await repo.increment({ id: row.id }, 'id', 1); // loop
      for (const row of rows) await manager.save(row); // loop
      for (const row of rows) await manager.query('UPDATE item SET seen = true WHERE id = $1', [row.id]); // loop
      for (const row of rows) await db.query(\`DELETE FROM item WHERE id = \${row.id}\`); // loop
      for (const row of rows) await db.query('SELECT 1 WHERE $1 > 0', [row.id]);
      for (const chunk of chunks) await repo.insert(chunk);
      for (const chunk of chunks) await repo.save(chunk.map((row) => ({ id: row.id + 1 })));
      for (const row of rows) {
        for (let attempt = 0; ; attempt++) {
          try {
            await repo.save(row); // loop
            break;
          } catch (error) {
            if (attempt > 2) throw error;
          }
        }
      }
      for (let attempt = 0; ; attempt++) {
        try {
          return await repo.save(rows[0]);
        } catch (error) {
          if (attempt > 2) throw error;
        }
      }
      for (const flag of [true, false]) await repo.delete({ id: Number(flag) });
      await repo.save(rows);
    }`;
  const declarations = `export class Repository<T> {
      save(entity: T | T[]): Promise<T>; insert(entity: T | T[]): Promise<object>; update(where: object, values: object): Promise<object>;
      delete(where: object): Promise<object>; increment(where: object, column: string, by: number): Promise<object>;
    }
    export class EntityManager { save<T>(entity: T): Promise<T>; query(sql: string, parameters?: unknown[]): Promise<unknown>; }
    export class DataSource { query(sql: string, parameters?: unknown[]): Promise<unknown>; }`;
  const findings = lint(source, { 'node_modules/typeorm/index.d.ts': declarations }).filter(
    (finding: Finding) => finding.ruleId === 'orm-query-in-loop',
  );
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    source.split('\n').flatMap((line, index) => (line.endsWith('// loop') ? [index + 1] : [])),
  );
  assert.match(findings[0].message, /^TypeORM\.save\(\) runs one write per item/);
  assert.match(findings[3].message, /^TypeORM EntityManager\.save\(\)/);
  assert.match(findings[5].message, /^TypeORM DataSource\.query\(\)/);
});

test('TypeORM counterpart writes and EntityManager reads in loops are reported', () => {
  const source = `import { Repository, EntityManager } from 'typeorm';
    class Item { id!: number; stock!: number; }
    declare const repo: Repository<Item>, manager: EntityManager;
    declare const ids: number[], items: Item[];
    async function run() {
      for (const id of ids) await repo.decrement({ id }, 'stock', 1); // loop
      for (const id of ids) await repo.softDelete({ id }); // loop
      for (const item of items) await repo.remove(item); // loop
      for (const item of items) await repo.softRemove(item); // loop
      for (const id of ids) await repo.restore({ id }); // loop
      for (const item of items) await repo.recover(item); // loop
      for (const id of ids) await manager.findOne(Item, { where: { id } }); // loop
      for (const id of ids) await manager.findOneBy(Item, { id }); // loop
      await repo.remove(items);
    }`;
  const declarations = `export class Repository<T> {
      decrement(where: object, column: string, by: number): Promise<object>; softDelete(where: object): Promise<object>;
      remove(entity: T | T[]): Promise<T>; softRemove(entity: T | T[]): Promise<T>; restore(where: object): Promise<object>;
      recover(entity: T | T[]): Promise<T>;
    }
    export class EntityManager {
      findOne<T>(entity: new () => T, options: object): Promise<T | null>;
      findOneBy<T>(entity: new () => T, where: object): Promise<T | null>;
    }`;
  const findings = lint(source, { 'node_modules/typeorm/index.d.ts': declarations }).filter(
    (finding: Finding) => finding.ruleId === 'orm-query-in-loop',
  );
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    source.split('\n').flatMap((line, index) => (line.endsWith('// loop') ? [index + 1] : [])),
  );
  assert.match(findings[6].message, /^TypeORM EntityManager\.findOne\(\) can run one database operation per item/);
});

test('existence checks returned or compared with null on the next statement are recognized', () => {
  const source = `import { Repository } from 'typeorm';
    declare const repo: Repository<object>;
    async function doubleNot() { const found = await repo.findOne({ where: { id: 1 } }); return !!found; } // exists
    async function boolean() { const found = await repo.findOneBy({ id: 1 }); return Boolean(found); } // exists
    async function looseNull() { const found = await repo.findOneBy({ id: 1 }); return found != null; } // exists
    async function strictNull() { const found = await repo.findOneBy({ id: 1 }); if (found !== null) throw Error(); } // exists
    async function notUndefined() { const found = await repo.findOneBy({ id: 1 }); if (found !== undefined) throw Error(); } // exists
    async function returnsRow() { const found = await repo.findOneBy({ id: 1 }); return found; }
    async function isNull() { const found = await repo.findOneBy({ id: 1 }); return found === null; }`;
  const declarations = `export class Repository<T> {
    findOne(options: object): Promise<T | null>; findOneBy(filter: object): Promise<T | null>;
    exists(options: object): Promise<boolean>; existsBy(filter: object): Promise<boolean>;
  }`;
  assert.deepEqual(
    lint(source, { 'node_modules/typeorm/index.d.ts': declarations })
      .filter((finding: Finding) => finding.ruleId === 'typeorm-existence-materialization')
      .map((finding: Finding) => finding.line),
    source.split('\n').flatMap((line, index) => (line.endsWith('// exists') ? [index + 1] : [])),
  );
});

test('skips per-item queries over the keys of an enum or a small const object', () => {
  const source = `import { Repository } from 'typeorm';
    declare const counters: Repository<{ kind: string }>;
    declare const kinds: string[];
    enum Channel { Sms = 'sms', Email = 'email', Push = 'push' }
    const LIMITS = { daily: 10, weekly: 50 };
    export async function reset() {
      for (const channel of Object.values(Channel)) await counters.update({ kind: channel }, { used: 0 });
      for (const [name] of Object.entries(LIMITS)) await counters.update({ kind: name }, { used: 0 });
      for (const kind of kinds) await counters.update({ kind }, { used: 0 });
    }`;
  const findings = lint(source, {
    'node_modules/typeorm/index.d.ts':
      'export class Repository<T> { update(criteria: object, values: object): Promise<object>; }',
  }).filter((finding: Finding) => finding.ruleId === 'orm-query-in-loop');
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    [9],
  );
});

test('declared Knex and Strapi connections report only executed per-row operations', () => {
  const source = `import type { Knex as SqlClient } from 'knex';
import type { Database as StrapiDatabase } from '@strapi/database';
class Catalog {
  constructor(private readonly database: SqlClient) {}
  async update(table: string, rows: { id: number }[], chunks: number[][]) {
    for (const row of rows) {
      await this.database(table)
        .update({ position: row.id })
        .where({ id: row.id });
      this.database(table).update({ position: row.id }).where({ id: row.id });
    }
    for (const chunk of chunks) {
      await this.database(table).update({ position: 1 }).whereIn('id', chunk);
    }
    await Promise.all(chunks.map((chunk) => this.database(table).update({ position: 1 }).whereIn('id', chunk)));
  }
  async optimisticUpdate(table: string, id: number, loadVersion: (target: number) => Promise<number>) {
    while (true) {
      const current = await loadVersion(id);
      const changed = await this.database(table)
        .update({ version: current + 1 })
        .where({ id, version: current });
      if (changed) break;
    }
  }
}
async function read(db: StrapiDatabase, table: string, rows: { id: number }[], chunks: number[][]) {
  await db.connection(table).select('id').whereIn('id', rows.map(row => row.id));
  for (const row of rows) {
    await db
      .connection(table)
      .select('id')
      .where('id', row.id)
      .first();
    db.connection(table).select('id').where('id', row.id).first();
  }
  for (const chunk of chunks) {
    await db.connection(table).select('id').whereIn('id', chunk);
  }
  await Promise.all(chunks.map((chunk) => db.connection(table).select('id').whereIn('id', chunk)));
  const singletons = rows.map((row) => [row.id]);
  await Promise.all(singletons.map((chunk) => db.connection(table).select('id').whereIn('id', chunk)));
}
async function local(db: { connection(table: string): { first(id: number): Promise<number> } }, ids: number[]) {
  for (const id of ids) await db.connection('local').first(id);
}`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'orm-query-in-loop');
  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [
      [7, 13],
      [30, 11],
      [42, 47],
    ],
  );
  assert.match(findings[0].message, /Knex\.update\(\).*one write per item/);
  assert.match(findings[1].message, /Knex\.first\(\).*one database operation per item/);
  assert.match(findings[2].message, /Knex\.whereIn\(\).*one database operation per item/);
});

test('Knex reads skip actual whereIn batches and retain per-row reads with and without installed types', () => {
  const source = `import type { Knex as SqlClient } from 'knex';
async function read(db: SqlClient, ids: number[], chunks: number[][]) {
  for (const chunk of chunks) await db('items').whereIn('id', chunk).select('name');
  await Promise.all(chunks.map(chunk => db('items').select('name').whereIn('id', chunk)));
  for (const id of ids) await db('items').whereIn('id', [id]).select('name');
  const singletons = ids.map(id => [id]);
  for (const chunk of singletons) await db('items').whereIn('id', chunk);
  for (const id of ids) await db('items').where('id', id).first();
}`;
  for (const dependencies of [{}, paginationStubs]) {
    const findings = lint(source, dependencies).filter((finding) => finding.ruleId === 'orm-query-in-loop');
    assert.deepEqual(
      findings.map((finding) => finding.line),
      [5, 7, 8],
    );
  }
});

test('Knex raw filters preserve chunk batches but an independent key list does not batch a per-tenant read', () => {
  const source = `import type { Knex } from 'knex';
async function read(db: Knex, ids: number[], chunks: number[][], tenants: number[]) {
  for (const chunk of chunks) await db('items').whereIn('id', chunk).whereRaw('active = true').select('id');
  for (const id of tenants) await db('items').whereIn('id', ids).where('tenant_id', id).select('id');
  for (const id of tenants) await db('items').whereIn('id', ids).whereRaw('tenant_id = ?', [id]).select('id');
  for (const chunk of chunks) await db('items').whereIn('id', chunk).orWhereRaw('featured = true').select('id');
  for (const chunk of chunks) await db('items').whereIn('id', chunk).whereRaw('active = true');
  for (const chunk of chunks) await db('items').whereRaw('id = ANY(?)', [chunk]);
  for (const chunk of chunks) await db('items').whereIn('id', chunk).andWhereRaw('active = true').select('id');
  for (const id of ids) await db('items').whereIn('id', ids).where('tenant_id', id).select('id');
  for (const id of ids) await db('items').whereIn('id', ids).andWhereRaw('tenant_id = ?', [id]).select('id');
}`;
  const knexTypes = 'node_modules/knex/index.d.ts';
  const dependencies = {
    [knexTypes]: paginationStubs[knexTypes].replace(
      'where(...',
      `whereRaw(sql: string, bindings?: unknown[]): QueryBuilder<T>;
       andWhereRaw(sql: string, bindings?: unknown[]): QueryBuilder<T>;
       orWhereRaw(sql: string, bindings?: unknown[]): QueryBuilder<T>; where(...`,
    ),
  };
  const findings = lint(source, dependencies).filter((finding) => finding.ruleId === 'orm-query-in-loop');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [4, 5, 10, 11],
  );
});

test('Knex del retries and singleton chunks that grow stay quiet while unchanged singletons are reported', () => {
  const source = `import type { Knex as SqlClient } from 'knex';
import type { Database as StrapiDatabase } from '@strapi/database';
async function remove(db: SqlClient, table: string, id: number, loadVersion: (target: number) => Promise<number>) {
  while (true) {
    const current = await loadVersion(id);
    const removed = await db(table).where({ id, version: current }).del();
    if (removed) break;
  }
}
async function grown(db: StrapiDatabase, table: string, ids: number[]) {
  const chunks = ids.map(id => [id]);
  chunks.forEach(chunk => chunk.push(1000));
  await Promise.all(chunks.map(chunk => db.connection(table).select('id').whereIn('id', chunk)));
}
async function unchanged(db: StrapiDatabase, table: string, ids: number[]) {
  const chunks = ids.map(id => [id]);
  await Promise.all(chunks.map(chunk => db.connection(table).select('id').whereIn('id', chunk)));
}`;
  assert.deepEqual(
    lint(source)
      .filter((finding: Finding) => finding.ruleId === 'orm-query-in-loop')
      .map((finding: Finding) => finding.line),
    [17],
  );
});
