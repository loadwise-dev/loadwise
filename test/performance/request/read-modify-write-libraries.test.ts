import assert from 'node:assert/strict';
import { test } from 'node:test';
import ts from 'typescript';
import { withProgram } from '../helpers.js';
import { check } from '../../../lib/performance/request/backend-mastery.js';
import { typeFromPackage } from '../../../lib/performance/analysis/package-types.js';
import type { Node, SourceFile } from 'typescript';
import type { PerformanceRuleContext, ProgramAdapter } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';

const raceRule = 'check-then-update-race';

function raceLines(source: string, files: FileMap): number[] {
  return withProgram(source, files, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const checker = program.getTypeChecker();
    const lines: number[] = [];
    const context: PerformanceRuleContext = {
      checker,
      program,
      strictNullChecks: true,
      verbatimModuleSyntax: false,
      fireAndForgetNames: new Set(),
      isRepeated: () => false,
      isPackageType: (node: Node, packages: readonly string[], typeNames?: readonly string[]) =>
        typeFromPackage(checker.getTypeAtLocation(node), packages, typeNames),
      report(node: Node, ruleId: string) {
        if (ruleId !== raceRule) return;
        lines.push(sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile)).line + 1);
      },
    };
    (function visit(node: Node): void {
      if (ts.isCallExpression(node)) check(node, context);
      ts.forEachChild(node, visit);
    })(sourceFile);
    return lines;
  });
}

const typeormFiles = {
  'node_modules/typeorm/index.d.ts': `
    export declare function VersionColumn(): (target: object, key: string) => void;
    export declare class Repository<T> {
      findOneBy(where: object): Promise<T>;
      findOne(options: object): Promise<T>;
      save<E>(entity: E): Promise<E>;
      update(criteria: unknown, partial: object): Promise<unknown>;
      createQueryBuilder(alias: string): SelectQueryBuilder<T>;
    }
    export interface SelectQueryBuilder<T> { where(condition: string): SelectQueryBuilder<T>; getOne(): Promise<T>; update(): UpdateQueryBuilder }
    export interface UpdateQueryBuilder { set(values: object): UpdateQueryBuilder; where(condition: string): UpdateQueryBuilder; execute(): Promise<unknown> }`,
};

test('TypeORM: an entity edited and saved, or an update computed from it, is reported', () => {
  const source = `import { Repository } from 'typeorm';
class Wallet { id = ''; balance = 0; }
declare const wallets: Repository<Wallet>;
export async function pay(id: string, amount: number) {
  const wallet = await wallets.findOneBy({ id });
  wallet.balance -= amount;
  await wallets.save(wallet);
}
export async function refund(id: string, amount: number) {
  const wallet = await wallets.findOneBy({ id });
  await wallets.update(id, { balance: wallet.balance + amount });
}`;
  assert.deepEqual(raceLines(source, typeormFiles), [7, 11]);
});

test('TypeORM: a lock, another column or a filter argument is quiet, a version column alone is not', () => {
  const source = `import { Repository, VersionColumn } from 'typeorm';
class Wallet { id = ''; balance = 0; }
class VersionedWallet { id = ''; balance = 0; @VersionColumn() version = 0; }
declare const wallets: Repository<Wallet>;
declare const versioned: Repository<VersionedWallet>;
export async function locked(id: string, amount: number) {
  const wallet = await wallets.findOne({ where: { id }, lock: { mode: 'pessimistic_write' } });
  wallet.balance -= amount;
  await wallets.save(wallet);
}
export async function optimistic(id: string, amount: number) {
  const wallet = await versioned.findOneBy({ id });
  wallet.balance -= amount;
  await versioned.save(wallet);
}
export async function snapshot(id: string, amount: number) {
  const wallet = await wallets.findOneBy({ id });
  await wallets.update(id, { previousBalance: wallet.balance - amount });
}
export async function filterOnly(id: string, amount: number) {
  const wallet = await wallets.findOneBy({ id });
  await wallets.update({ balance: wallet.balance - amount }, { status: 'reviewed' });
}`;
  assert.deepEqual(raceLines(source, typeormFiles), [14]);
});

test('TypeORM: a query builder update set from getOne is reported', () => {
  const source = `import { Repository } from 'typeorm';
class Wallet { id = ''; balance = 0; }
declare const wallets: Repository<Wallet>;
export async function pay(id: string, amount: number) {
  const wallet = await wallets.createQueryBuilder('w').where('w.id = :id').getOne();
  await wallets.createQueryBuilder('w').update().set({ balance: wallet.balance - amount }).where('id = :id').execute();
}`;
  assert.deepEqual(raceLines(source, typeormFiles), [6]);
});

const drizzleFiles = {
  'node_modules/drizzle-orm/index.d.ts': `
    export interface Select<T> extends PromiseLike<T[]> {
      from(table: unknown): Select<T>; where(condition: unknown): Select<T>; for(strength: string): Select<T>;
    }
    export interface Update { set(values: object): Update; where(condition: unknown): Promise<unknown> }
    export interface Database {
      select(): Select<{ id: string; balance: number }>;
      update(table: unknown): Update;
      transaction<R>(run: (tx: Database) => Promise<R>): Promise<R>;
    }`,
};

test('Drizzle: an update set from a destructured select row is reported', () => {
  const source = `import type { Database } from 'drizzle-orm';
declare const db: Database;
declare const accounts: unknown;
export async function pay(id: string, amount: number) {
  const [account] = await db.select().from(accounts).where(id);
  await db.update(accounts).set({ balance: account.balance - amount }).where(id);
}`;
  assert.deepEqual(raceLines(source, drizzleFiles), [6]);
});

test('Drizzle: a row locked with for update is quiet', () => {
  const source = `import type { Database } from 'drizzle-orm';
declare const db: Database;
declare const accounts: unknown;
export async function pay(id: string, amount: number) {
  const [account] = await db.select().from(accounts).where(id).for('update');
  await db.update(accounts).set({ balance: account.balance - amount }).where(id);
}`;
  assert.deepEqual(raceLines(source, drizzleFiles), []);
});

const knexFiles = {
  'node_modules/knex/index.d.ts': `
    interface QueryBuilder extends PromiseLike<any[]> {
      where(filter: object): QueryBuilder; first(): Promise<any>; forUpdate(): QueryBuilder;
      update(values: object): QueryBuilder; transacting(trx: unknown): QueryBuilder;
    }
    export interface Knex { (table: string): QueryBuilder; transaction<R>(run: (trx: Knex) => Promise<R>): Promise<R> }`,
};

test('Knex: an untyped row written back to the same column is reported', () => {
  const source = `import type { Knex } from 'knex';
declare const knex: Knex;
export async function pay(id: string, amount: number) {
  const row = await knex('accounts').where({ id }).first();
  await knex('accounts').where({ id }).update({ balance: row.balance - amount });
}`;
  assert.deepEqual(raceLines(source, knexFiles), [5]);
});

test('Knex: a locked read stays quiet and a transaction on the write alone reports', () => {
  const source = `import type { Knex } from 'knex';
declare const knex: Knex;
declare const trx: unknown;
export async function locked(id: string, amount: number) {
  const row = await knex('accounts').where({ id }).forUpdate().first();
  await knex('accounts').where({ id }).update({ balance: row.balance - amount });
}
export async function inTransaction(id: string, amount: number) {
  const row = await knex('accounts').where({ id }).first();
  await knex('accounts').where({ id }).update({ balance: row.balance - amount }).transacting(trx);
}
export async function otherColumn(id: string, amount: number) {
  const row = await knex('accounts').where({ id }).first();
  await knex('accounts').where({ id }).update({ label: row.balance - amount });
}`;
  assert.deepEqual(raceLines(source, knexFiles), [10]);
});

const objectionFiles = {
  'node_modules/objection/index.d.ts': `
    export interface SingleQueryBuilder<M> extends PromiseLike<M> {
      forUpdate(): SingleQueryBuilder<M>; patch(values: object): PromiseLike<number>;
    }
    export interface QueryBuilder<M> extends PromiseLike<M[]> { forUpdate(): QueryBuilder<M>; findById(id: unknown): SingleQueryBuilder<M> }
    export declare class Model { static query<M extends Model>(this: { new (): M }): QueryBuilder<M> }`,
};

test('Objection: a patch computed from a fetched model is reported', () => {
  const source = `import { Model } from 'objection';
class Account extends Model { id = ''; balance = 0; }
export async function pay(id: string, amount: number) {
  const account = await Account.query().findById(id);
  await Account.query().findById(id).patch({ balance: account.balance - amount });
}`;
  assert.deepEqual(raceLines(source, objectionFiles), [5]);
});

test('Objection: a model read for update is quiet', () => {
  const source = `import { Model } from 'objection';
class Account extends Model { id = ''; balance = 0; }
export async function pay(id: string, amount: number) {
  const account = await Account.query().forUpdate().findById(id);
  await Account.query().findById(id).patch({ balance: account.balance - amount });
}`;
  assert.deepEqual(raceLines(source, objectionFiles), []);
});

const kyselyFiles = {
  'node_modules/kysely/index.d.ts': `
    export interface SelectQueryBuilder<O> {
      where(...args: unknown[]): SelectQueryBuilder<O>; select(columns: string[]): SelectQueryBuilder<O>;
      forUpdate(): SelectQueryBuilder<O>; executeTakeFirstOrThrow(): Promise<O>;
    }
    export interface UpdateQueryBuilder { set(values: object): UpdateQueryBuilder; where(...args: unknown[]): UpdateQueryBuilder; execute(): Promise<unknown> }
    export interface Kysely {
      selectFrom(table: string): SelectQueryBuilder<{ id: string; balance: number }>;
      updateTable(table: string): UpdateQueryBuilder;
      transaction(): { execute<R>(run: (trx: Kysely) => Promise<R>): Promise<R> };
    }`,
};

test('Kysely: an updateTable set from executeTakeFirst is reported', () => {
  const source = `import type { Kysely } from 'kysely';
declare const db: Kysely;
export async function pay(id: string, amount: number) {
  const account = await db.selectFrom('accounts').select(['balance']).where('id', '=', id).executeTakeFirstOrThrow();
  await db.updateTable('accounts').set({ balance: account.balance - amount }).where('id', '=', id).execute();
}`;
  assert.deepEqual(raceLines(source, kyselyFiles), [5]);
});

test('Kysely: the same steps inside transaction().execute are quiet', () => {
  const source = `import type { Kysely } from 'kysely';
declare const db: Kysely;
export async function pay(id: string, amount: number) {
  await db.transaction().execute(async (trx) => {
    const account = await trx.selectFrom('accounts').where('id', '=', id).executeTakeFirstOrThrow();
    await trx.updateTable('accounts').set({ balance: account.balance - amount }).where('id', '=', id).execute();
  });
}`;
  assert.deepEqual(raceLines(source, kyselyFiles), []);
});

const mikroOrmFiles = {
  'node_modules/@mikro-orm/core/index.d.ts': `
    export declare enum LockMode { PESSIMISTIC_WRITE = 2 }
    export declare function Property(options?: object): (target: object, key: string) => void;
    export declare class EntityManager {
      findOne<T>(entity: new () => T, where: object, options?: object): Promise<T>;
      flush(): Promise<void>;
      persistAndFlush(entity: object): Promise<void>;
    }`,
};

test('MikroORM: an entity edited then flushed is reported', () => {
  const source = `import { EntityManager } from '@mikro-orm/core';
class Wallet { id = ''; balance = 0; }
declare const em: EntityManager;
export async function pay(id: string, amount: number) {
  const wallet = await em.findOne(Wallet, { id });
  wallet.balance -= amount;
  await em.flush();
}
export async function refund(id: string, amount: number) {
  const wallet = await em.findOne(Wallet, { id });
  wallet.balance += amount;
  await em.persistAndFlush(wallet);
}`;
  assert.deepEqual(raceLines(source, mikroOrmFiles), [7, 12]);
});

test('MikroORM: a lockMode read, a version property or another manager flushing is quiet', () => {
  const source = `import { EntityManager, LockMode, Property } from '@mikro-orm/core';
class Wallet { id = ''; balance = 0; }
class VersionedWallet { id = ''; balance = 0; @Property({ version: true }) version = 1; }
declare const em: EntityManager;
export async function locked(id: string, amount: number) {
  const wallet = await em.findOne(Wallet, { id }, { lockMode: LockMode.PESSIMISTIC_WRITE });
  wallet.balance -= amount;
  await em.flush();
}
export async function optimistic(id: string, amount: number) {
  const wallet = await em.findOne(VersionedWallet, { id });
  wallet.balance -= amount;
  await em.flush();
}
declare const otherEm: EntityManager;
export async function otherManager(id: string, amount: number) {
  const wallet = await em.findOne(Wallet, { id });
  wallet.balance -= amount;
  await otherEm.flush();
}`;
  assert.deepEqual(raceLines(source, mikroOrmFiles), []);
});

const mongodbFiles = {
  'node_modules/mongodb/index.d.ts': `
    export declare class Collection<T> {
      findOne(filter: object, options?: object): Promise<T>;
      updateOne(filter: object, update: object, options?: object): Promise<unknown>;
    }`,
};

test('mongodb: a $set computed from findOne is reported', () => {
  const source = `import type { Collection } from 'mongodb';
declare const wallets: Collection<{ _id: string; balance: number }>;
export async function pay(id: string, amount: number) {
  const wallet = await wallets.findOne({ _id: id });
  await wallets.updateOne({ _id: id }, { $set: { balance: wallet.balance - amount } });
}`;
  assert.deepEqual(raceLines(source, mongodbFiles), [5]);
});

test('mongodb: $inc is quiet and a session without a transaction is insufficient', () => {
  const source = `import type { Collection } from 'mongodb';
declare const wallets: Collection<{ _id: string; balance: number }>;
declare const session: object;
export async function atomic(id: string, amount: number) {
  await wallets.updateOne({ _id: id }, { $inc: { balance: -amount } });
}
export async function inSession(id: string, amount: number) {
  const wallet = await wallets.findOne({ _id: id }, { session });
  await wallets.updateOne({ _id: id }, { $set: { balance: wallet.balance - amount } });
}`;
  assert.deepEqual(raceLines(source, mongodbFiles), [9]);
});

const redisFiles = {
  'node_modules/ioredis/index.d.ts': `
    declare class Redis {
      get(key: string): Promise<string | null>;
      set(key: string, value: string | number): Promise<'OK'>;
      hget(key: string, field: string): Promise<string | null>;
      hset(key: string, field: string, value: string | number): Promise<number>;
      watch(...keys: string[]): Promise<'OK'>;
    }
    export default Redis;`,
  'node_modules/@redis/client/index.d.ts': `
    export interface RedisClientType {
      get(key: string): Promise<string | null>;
      set(key: string, value: string | number): Promise<string | null>;
    }
    export declare function createClient(): RedisClientType;`,
};

test('Redis: GET then SET of a parsed value is reported for ioredis and node-redis', () => {
  const source = `import Redis from 'ioredis';
import { createClient } from '@redis/client';
const redis = new Redis();
const client = createClient();
export async function addPoints(userId: string, points: number) {
  const key = 'points:' + userId;
  const current = await redis.get(key);
  await redis.set(key, Number(current ?? 0) + points);
}
export async function takeStock(sku: string) {
  const stock = await redis.hget('stock', sku);
  await redis.hset('stock', sku, String(parseInt(stock || '0', 10) - 1));
}
export async function addVisit(page: string) {
  const visits = await client.get(page);
  await client.set(page, Number(visits) + 1);
}`;
  assert.deepEqual(raceLines(source, redisFiles), [8, 12, 16]);
});

test('Redis: a value parsed at the read or inside the write is reported', () => {
  const source = `import Redis from 'ioredis';
const redis = new Redis();
export async function parsedAtRead(key: string, points: number) {
  const current = Number(await redis.get(key));
  await redis.set(key, current + points);
}
export async function inlineRead(key: string, points: number) {
  await redis.set(key, Number(await redis.get(key)) + points);
}
export async function otherKey(key: string, other: string, points: number) {
  await redis.set(other, Number(await redis.get(key)) + points);
}`;
  assert.deepEqual(raceLines(source, redisFiles), [5, 8]);
});

test('Redis: another key or client, or a shadowed or call-built key stays quiet', () => {
  const source = `import Redis from 'ioredis';
const redis = new Redis();
export async function copyPoints(from: string, to: string, points: number) {
  const current = await redis.get(from);
  await redis.set(to, Number(current) + points);
}
declare function nextKey(): string;
export async function generatedKeys(points: number) {
  const current = await redis.get(nextKey());
  await redis.set(nextKey(), Number(current) + points);
}
export async function copyToSnapshot(points: number) {
  let key = 'source';
  const current = await redis.get(key);
  key = 'snapshot';
  await redis.set(key, Number(current) + points);
}
const cache = new Redis();
export async function otherClient(key: string, points: number) {
  const current = await redis.get(key);
  await cache.set(key, Number(current) + points);
}
export async function shadowedKey(key: string, points: number) {
  const current = await redis.get(key);
  {
    const key = 'snapshot';
    await redis.set(key, Number(current) + points);
  }
}
export async function guarded(key: string, points: number) {
  await redis.watch(key);
  const current = await redis.get(key);
  await redis.set(key, Number(current) + points);
}`;
  assert.deepEqual(raceLines(source, redisFiles), [33]);
});

test('Redis: reports only executed queues and requires an immutable WATCH key', () => {
  const source = `import Redis from 'ioredis';
const redis = new Redis();
export async function mutableWatch(config: { key: string }, changes: boolean) {
  await redis.watch(config.key);
  const current = await redis.get(config.key);
  if (changes) config.key = 'other-points';
  await redis.multi().set(config.key, Number(current) + 1).exec(); // finding
}
export async function frozenWatch() {
  const config = Object.freeze({ key: 'points' });
  await redis.watch(config.key);
  const current = await redis.get(config.key);
  await redis.multi().set(config.key, Number(current) + 1).exec();
}
export async function snapshotWatch(config: { key: string }) {
  const key = config.key;
  await redis.watch(key);
  const current = await redis.get(key);
  config.key = 'other-points';
  await redis.multi().set(key, Number(current) + 1).exec();
}
export async function conditionalExec(key: string, save: boolean) {
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + 1); // finding
  if (save) {
    await transaction.exec();
  }
}
export async function watchedConditionalExec(key: string, save: boolean) {
  await redis.watch(key);
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + 1);
  if (save) await transaction.exec();
}
export async function watchedAlternativeExec(key: string, save: boolean) {
  await redis.watch(key);
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + 1);
  if (save) return transaction.exec();
  await transaction.exec();
}
export async function unwatchOnAnotherPath(key: string, skip: boolean) {
  await redis.watch(key);
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + 1);
  if (skip) await redis.unwatch();
  else await transaction.exec();
}
export async function sometimesUnwatched(key: string, save: boolean) {
  await redis.watch(key);
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + 1); // finding
  if (save) {
    await transaction.exec();
  } else {
    await redis.unwatch();
    await transaction.exec();
  }
}
export async function unreachableExec(key: string) {
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + 1);
  if (false) await transaction.exec();
}
export async function unexecutedQueues(key: string) {
  const current = await redis.get(key);
  redis.multi().set(key, Number(current) + 1);
  redis.pipeline().set(key, Number(current) + 1);
}
export async function differentQueue(key: string, save: boolean) {
  const current = await redis.get(key);
  const transaction = redis.multi();
  const unrelated = redis.multi();
  transaction.set(key, Number(current) + 1);
  if (save) await unrelated.exec();
}
export async function deferredExec(key: string) {
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + 1);
  const later = () => transaction.exec();
  return Boolean(later);
}`;
  const files = {
    'node_modules/ioredis/index.d.ts': `
    declare class Queue {
      set(key: string, value: string | number): Queue;
      exec(): Promise<unknown[]>;
    }
    declare class Redis {
      get(key: string): Promise<string | null>;
      watch(...keys: string[]): Promise<'OK'>;
      unwatch(): Promise<'OK'>;
      multi(): Queue;
      pipeline(): Queue;
    }
    export default Redis;`,
  };
  const reportLines = source.split('\n').flatMap((line, index) => (line.endsWith('// finding') ? [index + 1] : []));
  assert.deepEqual(raceLines(source, files), reportLines);
});

test('TypeORM: entity arrays, computed locals and an optimistic lock are reported', () => {
  const source = `import { Repository } from 'typeorm';
class Wallet { id = ''; balance = 0; }
declare const wallets: Repository<Wallet>;
export async function pair(id: string, amount: number) {
  const wallet = await wallets.findOneBy({ id });
  wallet.balance -= amount;
  await wallets.save([wallet]);
}
export async function computed(id: string, amount: number) {
  const wallet = await wallets.findOneBy({ id });
  const balance = wallet.balance - amount;
  await wallets.update(id, { balance });
}
export async function optimistic(id: string, amount: number, version: number) {
  const wallet = await wallets.findOne({ where: { id }, lock: { mode: 'optimistic', version } });
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function optimisticBuilder(id: string, amount: number) {
  const wallet = await wallets.createQueryBuilder('w').setLock('optimistic', 1).where('w.id = :id').getOne();
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function lockedThroughConst(id: string, amount: number) {
  const options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function computedElsewhere(id: string, amount: number) {
  const wallet = await wallets.findOneBy({ id });
  const previousBalance = wallet.balance - amount;
  await wallets.update(id, { previousBalance });
}`;
  const files = {
    'node_modules/typeorm/index.d.ts': typeormFiles['node_modules/typeorm/index.d.ts'].replace(
      'where(condition: string): SelectQueryBuilder<T>;',
      'where(condition: string): SelectQueryBuilder<T>; setLock(mode: string, version?: number): SelectQueryBuilder<T>;',
    ),
  };
  assert.deepEqual(raceLines(source, files), [7, 12, 16, 20]);
});

test('Mongoose: a document updateOne computed from the document itself is reported', () => {
  const source = `import { model } from 'mongoose';
const Account = model('Account');
export async function pay(id: string, amount: number) {
  const account = await Account.findById(id);
  await account.updateOne({ balance: account.balance - amount });
}
export async function payFilter(id: string, amount: number) {
  const account = await Account.findById(id);
  await account.updateOne({ status: 'paid' }, { balance: account.balance - amount });
}`;
  const files = {
    'node_modules/mongoose/index.d.ts': `
      export declare class Document {
        balance: number;
        updateOne(update?: object, options?: object): Promise<unknown>;
      }
      export interface Model {
        findById(id: string): Promise<Document>;
        updateOne(filter: object, update: object): Promise<unknown>;
      }
      export declare function model(name: string): Model;`,
  };
  assert.deepEqual(raceLines(source, files), [5]);
});

test('MikroORM: repository nativeUpdate, orm.em and getRepository reads flushed by the same manager are reported', () => {
  const source = `import { EntityManager, EntityRepository } from '@mikro-orm/core';
class Wallet { id = ''; balance = 0; }
declare const wallets: EntityRepository<Wallet>;
declare const em: EntityManager;
declare const orm: { em: EntityManager };
export async function native(id: string, amount: number) {
  const wallet = await wallets.findOne({ id });
  await wallets.nativeUpdate({ id }, { balance: wallet.balance - amount });
}
export async function throughOrm(id: string, amount: number) {
  const wallet = await orm.em.findOne(Wallet, { id });
  wallet.balance -= amount;
  await orm.em.flush();
}
export async function throughRepository(id: string, amount: number) {
  const wallet = await em.getRepository(Wallet).findOne({ id });
  wallet.balance -= amount;
  await em.flush();
}
declare const otherOrm: { em: EntityManager };
export async function otherOrmFlush(id: string, amount: number) {
  const wallet = await orm.em.findOne(Wallet, { id });
  wallet.balance -= amount;
  await otherOrm.em.flush();
}`;
  const files = {
    'node_modules/@mikro-orm/core/index.d.ts': `
      export declare class EntityRepository<T> {
        findOne(where: object, options?: object): Promise<T>;
        nativeUpdate(where: object, data: object): Promise<number>;
      }
      export declare class EntityManager {
        findOne<T>(entity: new () => T, where: object, options?: object): Promise<T>;
        getRepository<T>(entity: new () => T): EntityRepository<T>;
        flush(): Promise<void>;
      }`,
  };
  assert.deepEqual(raceLines(source, files), [8, 13, 18]);
});

test('MikroORM flush resolves stable local manager and repository aliases', () => {
  const source = `import { EntityManager } from '@mikro-orm/core';
class Wallet { id = ''; balance = 0; }
declare const orm: { em: EntityManager };
declare const otherOrm: { em: EntityManager };
export async function fromManager(id: string) {
  const manager = orm.em;
  const wallet = await manager.findOne(Wallet, { id });
  wallet.balance -= 1;
  await orm.em.flush();
}
export async function fromRepository(id: string) {
  const repository = orm.em.getRepository(Wallet);
  const wallet = await repository.findOne({ id });
  wallet.balance -= 1;
  await orm.em.flush();
}
export async function distinctManager(id: string) {
  const repository = orm.em.getRepository(Wallet);
  const wallet = await repository.findOne({ id });
  wallet.balance -= 1;
  await otherOrm.em.flush();
}`;
  const files = {
    'node_modules/@mikro-orm/core/index.d.ts': `
      export interface EntityRepository<T> { findOne(where: object): Promise<T> }
      export interface EntityManager {
        findOne<T>(entity: new () => T, where: object): Promise<T>;
        getRepository<T>(entity: new () => T): EntityRepository<T>;
        flush(): Promise<void>;
      }`,
  };
  assert.deepEqual(raceLines(source, files), [9, 15]);
});

test('mongodb: a parameter with a session is only protected in a transaction', () => {
  const source = `import type { Collection } from 'mongodb';
declare const wallets: Collection<{ _id: string; balance: number }>;
type Options = { session: { withTransaction(run: () => Promise<void>): Promise<void> } };
export async function sessionOnly(id: string, amount: number, options: Options) {
  const alias = options;
  const wallet = await wallets.findOne({ _id: id }, alias);
  await wallets.updateOne({ _id: id }, { $set: { balance: wallet.balance - amount } }, alias);
}
export async function inTransaction(id: string, amount: number, options: Options) {
  await options.session.withTransaction(async () => {
    const wallet = await wallets.findOne({ _id: id }, options);
    await wallets.updateOne({ _id: id }, { $set: { balance: wallet.balance - amount } }, options);
  });
}`;
  assert.deepEqual(raceLines(source, mongodbFiles), [7]);
});

test('Redis: queued writes respect the watch through execution and definite GET replacement', () => {
  const source = `import Redis from 'ioredis';
const redis = new Redis();
export async function queued(key: string, points: number) {
  const current = await redis.get(key);
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function reassigned(key: string, points: number) {
  let current = await redis.get(key);
  current = await redis.get('defaults:' + key);
  await redis.set(key, Number(current) + points);
}
export async function guarded(key: string, points: number) {
  await redis.watch(key);
  const current = await redis.get(key);
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function stableLet(key: string, points: number) {
  let current = await redis.get(key);
  await redis.set(key, Number(current) + points);
  current = null;
}
export async function wrongKey(key: string, points: number) {
  await redis.watch('other');
  const current = await redis.get(key);
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function wrongClient(key: string, points: number) {
  await new Redis().watch(key);
  const current = await redis.get(key);
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function lateWatch(key: string, points: number) {
  const current = await redis.get(key);
  await redis.watch(key);
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function benignPipeline(key: string, points: number) {
  await redis.watch(key);
  const current = await redis.get(key);
  await redis.pipeline().set('another-key', 1).exec();
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function storedQueue(key: string, points: number) {
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + points);
  await transaction.exec();
}
export async function executedQueue(key: string, points: number) {
  await redis.watch(key);
  const current = await redis.get(key);
  const first = redis.multi();
  await first.exec();
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function storedGuardedQueue(key: string, points: number) {
  await redis.watch(key);
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + points);
  await transaction.exec();
}
export async function unusedClosure(key: string, points: number) {
  let current = await redis.get(key);
  const reset = () => { current = null; };
  await redis.set(key, Number(current) + points);
}
export async function usedClosure(key: string, points: number) {
  let current = await redis.get(key);
  const reset = () => { current = null; };
  reset();
  await redis.set(key, Number(current) + points);
}
export async function cancelledWatch(key: string, points: number) {
  await redis.watch(key);
  const current = await redis.get(key);
  await redis.unwatch();
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function watchClearedBeforeExec(key: string, points: number) {
  await redis.watch(key);
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + points);
  await redis.unwatch();
  await transaction.exec();
}
export async function watchClearedAfterExec(key: string, points: number) {
  await redis.watch(key);
  const current = await redis.get(key);
  const transaction = redis.multi();
  transaction.set(key, Number(current) + points);
  await transaction.exec();
  await redis.unwatch();
}
export async function clearedByLocalHelper(key: string, points: number) {
  const clear = () => redis.unwatch();
  await redis.watch(key);
  const current = await redis.get(key);
  await clear();
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function unusedLocalHelper(key: string, points: number) {
  const clear = () => redis.unwatch();
  await redis.watch(key);
  const current = await redis.get(key);
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function conditionalReplacement(key: string, points: number, replace: boolean) {
  let current = await redis.get(key);
  if (replace) current = '0';
  await redis.set(key, Number(current) + points);
}
export async function replacementInWriteBlock(key: string, points: number, replace: boolean) {
  let current = await redis.get(key);
  if (replace) {
    current = '0';
    await redis.set(key, Number(current) + points);
  }
}
export async function forwardedCalculation(key: string, points: number) {
  const current = await redis.get(key);
  const calculated = Number(current) + points;
  const next = calculated;
  await redis.set(key, String(next));
}
export async function clearedByDeclaredHelper(key: string, points: number) {
  async function clear() { await redis.unwatch(); }
  await redis.watch(key);
  const current = await redis.get(key);
  await clear();
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function otherClientHelper(key: string, points: number) {
  const other = new Redis();
  const clear = () => other.unwatch();
  await redis.watch(key);
  const current = await redis.get(key);
  await clear();
  await redis.multi().set(key, Number(current) + points).exec();
}
export async function replacedEitherWay(key: string, points: number, replace: boolean) {
  let current = await redis.get(key);
  if (replace) current = '0';
  else current = '1';
  await redis.set(key, Number(current) + points);
}
export async function cleanupAfterInlineExec(key: string, points: number) {
  await redis.watch(key);
  const current = await redis.get(key);
  return [await redis.multi().set(key, Number(current) + points).exec(), await redis.unwatch()];
}`;
  const files = {
    'node_modules/ioredis/index.d.ts': `
      declare class Pipeline {
        set(key: string, value: string | number): Pipeline;
        exec(): Promise<unknown[]>;
      }
      declare class Redis {
        get(key: string): Promise<string | null>;
        set(key: string, value: string | number): Promise<'OK'>;
        watch(...keys: string[]): Promise<'OK'>;
        unwatch(): Promise<'OK'>;
        multi(): Pipeline;
        pipeline(): Pipeline;
      }
      export default Redis;`,
  };
  assert.deepEqual(raceLines(source, files), [5, 19, 25, 30, 35, 46, 54, 66, 78, 84, 101, 112, 125, 132]);
});

test('TypeORM: a lock passed through a variable must apply before the read', () => {
  const source = `import { Repository } from 'typeorm';
class Wallet { id = ''; balance = 0; }
declare const wallets: Repository<Wallet>;
export async function viaLet(id: string, amount: number) {
  let options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function viaParameter(id: string, amount: number, options: { where: object; lock?: object }) {
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function lockAddedLater(id: string, amount: number) {
  const options: { where: object; lock?: object } = { where: { id } };
  options.lock = { mode: 'pessimistic_write' };
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function unlockedConst(id: string, amount: number) {
  const options = { where: { id } };
  options.where = { id: id.trim() };
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function lockAddedAfterRead(id: string, amount: number) {
  const options: { where: object; lock?: object } = { where: { id } };
  const wallet = await wallets.findOne(options);
  options.lock = { mode: 'pessimistic_write' };
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function viaOptimisticLet(id: string, amount: number) {
  let options = { where: { id }, lock: { mode: 'optimistic', version: 1 } };
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function clearedLock(id: string, amount: number) {
  const options: { where: object; lock?: object } = { where: { id }, lock: { mode: 'pessimistic_write' } };
  options.lock = undefined;
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function replacedOptions(id: string, amount: number) {
  let options: { where: object; lock?: object } = { where: { id }, lock: { mode: 'pessimistic_write' } };
  options = { where: { id } };
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function overwrittenLock(id: string, amount: number) {
  const options: { where: object; lock?: object } = { where: { id } };
  options.lock = { mode: 'pessimistic_write' };
  Object.assign(options, { lock: undefined });
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}`;
  assert.deepEqual(raceLines(source, typeormFiles), [11, 23, 29, 34, 40, 46, 53]);
});

test('TypeORM guard evidence must hold on every path that reaches the read', () => {
  const source = `import { Repository } from 'typeorm';
class Wallet { id = ''; balance = 0; }
declare const wallets: Repository<Wallet>;
enum LockMode { Optimistic = 'optimistic' }
const optimisticMode = 'optimistic';
const optimisticLock = { mode: optimisticMode };
const pessimisticMode = 'pessimistic_write';
export async function inlineAlias(id: string, amount: number) {
  const wallet = await wallets.findOne({ where: { id }, lock: { mode: optimisticMode } });
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function objectAlias(id: string, amount: number) {
  const lock = optimisticLock;
  const wallet = await wallets.findOne({ where: { id }, lock });
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function enumBuilder(id: string, amount: number) {
  const wallet = await wallets.createQueryBuilder('wallet').setLock(LockMode.Optimistic, 1).where('wallet.id = :id').getOne();
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function nestedMode(id: string, amount: number) {
  const options = { where: { id }, lock: { mode: pessimisticMode } };
  options.lock.mode = optimisticMode;
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function conditionalClear(id: string, amount: number, clear: boolean) {
  const options: { where: object; lock?: object } = { where: { id }, lock: { mode: pessimisticMode } };
  if (clear) options.lock = undefined;
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function conditionalReturn(id: string, amount: number, clear: boolean) {
  const options: { where: object; lock?: object } = { where: { id }, lock: { mode: pessimisticMode } };
  if (clear) { options.lock = undefined; return; }
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function optionalValue(id: string, amount: number, options: { where: object; lock: object | undefined }) {
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function requiredValue(id: string, amount: number, options: { where: object; lock: object }) {
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}`;
  const files = {
    'node_modules/typeorm/index.d.ts': typeormFiles['node_modules/typeorm/index.d.ts'].replace(
      'where(condition: string): SelectQueryBuilder<T>;',
      'where(condition: string): SelectQueryBuilder<T>; setLock(mode: string, version?: number): SelectQueryBuilder<T>;',
    ),
  };
  assert.deepEqual(raceLines(source, files), [10, 15, 19, 25, 31, 41, 45]);
});

test('TypeORM follows live option and lock aliases, enclosing blocks and loop clears', () => {
  const source = `import { Repository } from 'typeorm';
class Wallet { id = ''; balance = 0; }
declare const wallets: Repository<Wallet>;
type Options = { where: object; lock?: { mode: string } };
export async function aliasCleared(id: string, amount: number) {
  const options: Options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  const alias = options;
  options.lock = undefined;
  const wallet = await wallets.findOne(alias);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function aliasedMode(id: string, amount: number) {
  const options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  const lock = options.lock;
  lock.mode = 'optimistic';
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function loopCleared(id: string, amount: number, clear: boolean) {
  const options: Options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  while (clear) { options.lock = undefined; break; }
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function outerClear(id: string, amount: number, include: boolean) {
  const options: Options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  options.lock = undefined;
  if (include) {
    const wallet = await wallets.findOne(options);
    await wallets.update(id, { balance: wallet.balance - amount });
  }
}
export async function unrelatedWrite(id: string, amount: number, include: boolean) {
  const options: Options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  const alias = options;
  const unrelated: Options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  if (include) {
    unrelated.lock = undefined;
    const wallet = await wallets.findOne(alias);
    await wallets.update(id, { balance: wallet.balance - amount });
  }
}
export async function oldLock(id: string, amount: number) {
  const options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  const previous = options.lock;
  options.lock = { mode: 'pessimistic_write' };
  previous.mode = 'optimistic';
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}
export async function neverClears(id: string, amount: number) {
  const options: Options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  while (false) { options.lock = undefined; }
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - amount });
}`;
  assert.deepEqual(raceLines(source, typeormFiles), [10, 17, 23, 30]);
});

test('TypeORM guards require a proven mode and preserve object identity across aliases', () => {
  const source = `import { Repository } from 'typeorm';
class Wallet { id = ''; balance = 0; }
declare const wallets: Repository<Wallet>;
type Options = { where: object; lock?: { mode: string }; transaction?: boolean };
export async function widened(id: string, mode: string) {
  const wallet = await wallets.findOne({ where: { id }, lock: { mode } });
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function mixed(id: string, options: { lock: { mode: 'pessimistic_write' | 'optimistic' } }) {
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function protectedRead(id: string, options: { lock: { mode: 'pessimistic_write' } }) {
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function switched(id: string, action: string) {
  const options: Options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  switch (action) { case 'clear': options.lock = undefined; break; }
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function mutableOriginal(id: string) {
  let options: Options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  const alias = options;
  options.lock = undefined;
  options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  const wallet = await wallets.findOne(alias);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function reboundOriginal(id: string) {
  let options: Options = { where: { id }, lock: { mode: 'pessimistic_write' } };
  const alias = options;
  options = { where: { id } };
  options.lock = undefined;
  const wallet = await wallets.findOne(alias);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function compoundClear(id: string) {
  const options: Options = { where: { id }, transaction: true };
  options.transaction &&= undefined;
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function modeUpgrade(id: string) {
  const options = { where: { id }, lock: { mode: 'optimistic' } };
  options.lock.mode = 'pessimistic_write';
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}`;
  assert.deepEqual(raceLines(source, typeormFiles), [7, 11, 21, 29, 43]);
});

test('Redis: WATCH helper scan memoizes diamond call graphs without exponential blowup', () => {
  const helpers = Array.from({ length: 20 }, (_, i) =>
    i === 0
      ? 'function h0() { return 1; }'
      : `function h${i}(flag: boolean) { return flag ? h${i - 1}(true) : h${i - 1}(false); }`,
  ).join('\n');
  const source = `import Redis from 'ioredis';
const redis = new Redis();
${helpers}
export async function diamondWatch(key: string, flag: boolean) {
  await redis.watch(key);
  const current = await redis.get(key);
  h19(flag);
  await redis.multi().set(key, Number(current) + 1).exec();
}`;
  const ioredisFiles = {
    'node_modules/ioredis/index.d.ts': `export default class Redis {
      watch(...keys: string[]): Promise<'OK'>;
      get(key: string): Promise<string | null>;
      set(key: string, value: string | number): Promise<'OK'>;
      multi(): { set(key: string, value: string | number): any; exec(): Promise<unknown> };
    }`,
  };
  assert.deepEqual(raceLines(source, ioredisFiles), []);
});

test('Redis: WATCH helper budget exhaustion does not suppress race finding', () => {
  const helpers = Array.from({ length: 260 }, (_, i) => `function h${i}() { return 1; }`).join('\n');
  const calls = Array.from({ length: 260 }, (_, i) => `h${i}();`).join('\n  ');
  const source = `import Redis from 'ioredis';
const redis = new Redis();
${helpers}
export async function budgetExceeded(key: string) {
  await redis.watch(key);
  const current = await redis.get(key);
  ${calls}
  await redis.multi().set(key, Number(current) + 1).exec();
}`;
  const ioredisFiles = {
    'node_modules/ioredis/index.d.ts': `
      declare class Pipeline {
        set(key: string, value: string | number): Pipeline;
        exec(): Promise<unknown[]>;
      }
      export default class Redis {
        watch(...keys: string[]): Promise<'OK'>;
        get(key: string): Promise<string | null>;
        set(key: string, value: string | number): Promise<'OK'>;
        multi(): Pipeline;
      }`,
  };
  assert.deepEqual(raceLines(source, ioredisFiles), [526]);
});

test('TypeORM: any/unknown transaction, mutated shorthand lock, opaque helper call, and try/catch clear still report', () => {
  const typeormFiles = {
    'node_modules/typeorm/index.d.ts': `
      export class Repository<T> {
        findOne(options: any): Promise<T>;
        update(id: string, partial: object): Promise<void>;
      }`,
  };
  const source = `import { Repository } from 'typeorm';
declare const wallets: Repository<{ balance: number }>;
declare function mutate(opts: object): void;
declare function mayThrow(): void;

export async function anyTx(id: string, options: { transaction: any }) {
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function unknownTx(id: string, options: { transaction: unknown }) {
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function mutatedShorthandLock(id: string) {
  const lock = { mode: 'pessimistic_write' };
  const options = { lock };
  lock.mode = 'optimistic';
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function opaqueHelperClear(id: string) {
  const options = { lock: { mode: 'pessimistic_write' } };
  mutate(options);
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function tryBlockClear(id: string) {
  const options: { lock?: { mode: string } } = { lock: { mode: 'pessimistic_write' } };
  try {
    options.lock = undefined;
    mayThrow();
  } catch {}
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}`;
  assert.deepEqual(raceLines(source, typeormFiles), [8, 12, 19, 25, 34]);
});

test('TypeORM: proven non-mutating local helper preserves lock evidence while mutating local helper still reports', () => {
  const typeormFiles = {
    'node_modules/typeorm/index.d.ts': `
      export class Repository<T> {
        findOne(options: any): Promise<T>;
        update(id: string, partial: object): Promise<void>;
      }`,
  };
  const source = `import { Repository } from 'typeorm';
declare const wallets: Repository<{ balance: number }>;
function inspect(value: object) {}
const mutateLocal = (value: { lock?: unknown }) => { value.lock = undefined; };

export async function nonMutatingHelperKeepsLock(id: string) {
  const options = { lock: { mode: 'pessimistic_write' } };
  inspect(options);
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}
export async function mutatingLocalHelperClearsLock(id: string) {
  const options = { lock: { mode: 'pessimistic_write' } };
  mutateLocal(options);
  const wallet = await wallets.findOne(options);
  await wallets.update(id, { balance: wallet.balance - 1 });
}`;
  assert.deepEqual(raceLines(source, typeormFiles), [16]);
});
