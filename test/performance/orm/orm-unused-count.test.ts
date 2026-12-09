import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'orm-unused-count';
const files = {
  'node_modules/sequelize/index.d.ts': `export declare abstract class Model {
      static findAndCountAll<M>(this: new () => M, options?: object): Promise<{ rows: M[]; count: number }>;
    }`,
  'node_modules/@mikro-orm/core/index.d.ts': `export declare class EntityManager {
      findAndCount<T extends object>(entity: new () => T, where: object, options?: object): Promise<[T[], number]>;
    }`,
  'node_modules/objection/index.d.ts': `export interface Page<M> { total: number; results: M[]; }
    export declare class QueryBuilder<M> {
      where(column: string, value: unknown): this;
      page(page: number, pageSize: number): Promise<Page<M>>;
    }
    export declare class Model {
      static query<M>(this: new () => M): QueryBuilder<M>;
    }`,
};
const header = `import { Model as SequelizeModel } from 'sequelize';
import { EntityManager } from '@mikro-orm/core';
import { Model } from 'objection';
class Order extends SequelizeModel { id!: number; }
class Invoice { id!: number; }
class Person extends Model { id!: number; }
declare const em: EntityManager;
declare const custom: { findAndCountAll(): Promise<{ rows: unknown[]; count: number }> };
`;

function findings(body: string) {
  return lint(header + body, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

test('reports a rows-plus-total call whose total is never bound', () => {
  const found = findings(`
export async function orders() {
  const { rows } = await Order.findAndCountAll({ where: { open: true }, limit: 20 });
  return rows;
}
export async function invoices() {
  const [items] = await em.findAndCount(Invoice, {}, { limit: 20 });
  return items;
}
export async function people() {
  const { results } = await Person.query().where('active', true).page(0, 20);
  return results;
}`);
  assert.deepEqual(
    found.map((finding: Finding) => finding.message.match(/Use (`[^`]+`)/)?.[1]),
    ['`findAll`', '`find`', '`.limit(pageSize).offset(page * pageSize)`'],
  );
});

test('used totals, rest elements, whole results and unrelated receivers stay quiet', () => {
  assert.deepEqual(
    findings(`
export async function quiet() {
  const { rows, count } = await Order.findAndCountAll();
  const { rows: renamed, ...others } = await Order.findAndCountAll();
  const [items, total] = await em.findAndCount(Invoice, {});
  const [...tuple] = await em.findAndCount(Invoice, {});
  const page = await Person.query().page(0, 20);
  const { total: onlyTotal } = await Person.query().page(0, 20);
  const { rows: otherRows } = await custom.findAndCountAll();
  return { rows, count, renamed, others, items, total, tuple, page, onlyTotal, otherRows };
}`),
    [],
  );
});
