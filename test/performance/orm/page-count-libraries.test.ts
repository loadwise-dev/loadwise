import assert from 'node:assert/strict';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { scanWithFixes, requireOnlyChange } from '../site-fix-helpers.js';
import { paginationStubs } from '../fixtures/schema/pagination-stubs.js';

const sequelizeStub = `export declare class Model {
  static count(options?: object): Promise<number>;
  static findAll(options?: object): Promise<object[]>;
}`;
const mongooseStub = `export declare class Query<T> implements PromiseLike<T> {
  skip(count: number): this;
  limit(count: number): this;
  sort(sort: object): this;
  exec(): Promise<T>;
  then: PromiseLike<T>['then'];
}
export interface Model<T> {
  find(filter?: object): Query<T[]>;
  countDocuments(filter?: object): Query<number>;
}`;
const header = `import { Model as SequelizeModel } from 'sequelize';
import type { Model } from 'mongoose';
import type { Collection } from 'mongodb';
import type { EntityManager, EntityRepository } from '@mikro-orm/core';
class User extends SequelizeModel {}
declare const People: Model<{ name: string }>, users: Collection<{ name: string }>;
declare const em: EntityManager, repo: EntityRepository<object>;
declare const where: { active: boolean }, offset: number, limit: number;
`;

function reportedFunctions(context: TestContext, body: string) {
  const source = header + body;
  const { findings } = scanWithFixes(context, {
    ...paginationStubs,
    'node_modules/sequelize/index.d.ts': sequelizeStub,
    'node_modules/mongoose/index.d.ts': mongooseStub,
    'src/service.ts': source,
  });
  const lines = source.split('\n');
  const reported = findings.filter((finding) => finding.ruleId === 'count-then-page-serial');
  const names = reported.map((finding) => {
    const above = lines.slice(0, finding.line).reverse();
    return /function (\w+)/.exec(above.find((line) => line.includes('function')) ?? '')?.[1];
  });
  return { names, reported };
}

test('reports Sequelize, Mongoose, MongoDB and MikroORM count-then-page pairs and starts them together', (context) => {
  const { names, reported } = reportedFunctions(
    context,
    `export async function sequelizePair() {
  const total = await User.count({ where });
  const rows = await User.findAll({ where, offset, limit });
  return { rows, total };
}
export async function mongoosePair() {
  const total = await People.countDocuments(where);
  const rows = await People.find(where).skip(offset).limit(limit);
  return { rows, total };
}
export async function mongodbPair() {
  const total = await users.countDocuments(where);
  const rows = await users.find(where).sort({ name: 1 }).skip(offset).limit(limit).toArray();
  return { rows, total };
}
export async function mikroManagerPair() {
  const total = await em.count('User', where);
  const rows = await em.find('User', where, { limit, offset });
  return { rows, total };
}
export async function mikroRepositoryPair() {
  const total = await repo.count(where);
  const rows = await repo.find(where, { limit, offset, orderBy: { id: 'asc' } });
  return { rows, total };
}`,
  );
  assert.deepEqual(names, ['sequelizePair', 'mongoosePair', 'mongodbPair', 'mikroManagerPair', 'mikroRepositoryPair']);
  assert.equal(
    requireOnlyChange(reported[0]).after,
    [
      'const [total, rows] = await Promise.all([',
      '  User.count({ where }),',
      '  User.findAll({ where, offset, limit }),',
      ']);',
    ].join('\n'),
  );
});

test('leaves different filters, unpaged reads, grouped counts and row-changing options alone', (context) => {
  const { names } = reportedFunctions(
    context,
    `declare const other: object;
declare function nextFilter(): object;
export async function sequelizeOtherFilter() {
  const total = await User.count({ where: other });
  const rows = await User.findAll({ where, offset, limit });
  return { rows, total };
}
export async function sequelizeGrouped() {
  const total = await User.count({ where });
  const rows = await User.findAll({ where, offset, limit, group: ['role'] });
  return { rows, total };
}
export async function sequelizeUnpaged() {
  const total = await User.count({ where });
  const rows = await User.findAll({ where });
  return { rows, total };
}
export async function mongooseOtherFilter() {
  const total = await People.countDocuments(other);
  const rows = await People.find(where).skip(offset).limit(limit);
  return { rows, total };
}
export async function mongooseUnpaged() {
  const total = await People.countDocuments(where);
  const rows = await People.find(where).sort({ name: 1 });
  return { rows, total };
}
export async function mongodbCollation() {
  const total = await users.countDocuments(where);
  const rows = await users.find(where, { collation: { locale: 'en', strength: 2 } }).skip(offset).limit(limit).toArray();
  return { rows, total };
}
export async function mongooseEffectfulFilter() {
  const total = await People.countDocuments(nextFilter());
  const rows = await People.find(nextFilter()).skip(offset).limit(limit);
  return { rows, total };
}
export async function mikroFiltered() {
  const total = await em.count('User', where);
  const rows = await em.find('User', where, { limit, offset, filters: { active: false } });
  return { rows, total };
}
export async function mikroOtherEntity() {
  const total = await em.count('Order', where);
  const rows = await em.find('User', where, { limit, offset });
  return { rows, total };
}`,
  );
  assert.deepEqual(names, []);
});

test('leaves Sequelize pages with having or an effectful filter alone', (context) => {
  const { names } = reportedFunctions(
    context,
    `declare function nextFilter(): object;
export async function sequelizeHaving() {
  const total = await User.count({ where });
  const rows = await User.findAll({ where, offset, limit, having: { total: 2 } });
  return { rows, total };
}
export async function sequelizeEffectfulFilter() {
  const total = await User.count({ where: nextFilter() });
  const rows = await User.findAll({ where: nextFilter(), offset, limit });
  return { rows, total };
}
export async function sequelizeEffectfulRowsOnly() {
  const total = await User.count({ where });
  const rows = await User.findAll({ where: nextFilter(), offset, limit });
  return { rows, total };
}
export async function sequelizePair() {
  const total = await User.count({ where });
  const rows = await User.findAll({ where, offset, limit });
  return { rows, total };
}`,
  );
  assert.deepEqual(names, ['sequelizePair']);
});
