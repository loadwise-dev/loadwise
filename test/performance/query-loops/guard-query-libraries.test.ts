import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'guard-query-per-request';
const files = {
  'node_modules/@nestjs/common/index.d.ts': `export interface CanActivate { canActivate(context: unknown): boolean | Promise<boolean>; }
    export declare const APP_GUARD: string;`,
  'node_modules/@mikro-orm/core/index.d.ts': `export declare class Collection<T extends object> { count(): number; }
    export declare class QueryBuilder<T extends object> implements PromiseLike<T[]> {
      then<R1 = T[], R2 = never>(onfulfilled?: ((value: T[]) => R1 | PromiseLike<R1>) | null, onrejected?: ((reason: unknown) => R2 | PromiseLike<R2>) | null): PromiseLike<R1 | R2>;
      count(): QueryBuilder<T>;
      getCount(): Promise<number>;
      execute(): Promise<number>;
    }
    export declare class EntityManager {
      findOne<T extends object>(entity: new () => T, where: object): Promise<T | null>;
      count<T extends object>(entity: new () => T, where: object): Promise<number>;
      createQueryBuilder<T extends object>(entity: new () => T): QueryBuilder<T>;
    }`,
  'node_modules/mongodb/index.d.ts': `export declare class FindCursor<T> { limit(size: number): this; toArray(): Promise<T[]>; }
    export declare class Collection<T> { findOne(filter: object): Promise<T | null>; find(filter: object): FindCursor<T>; }`,
  'node_modules/mysql2/promise.d.ts': `export interface Pool { execute(sql: string, values?: unknown[]): Promise<[any, unknown]>; }`,
  'node_modules/kysely/index.d.ts': `export interface SelectQueryBuilder {
      selectAll(): SelectQueryBuilder;
      where(column: string, operator: string, value: unknown): SelectQueryBuilder;
      executeTakeFirst(): Promise<any>;
    }
    export declare class Kysely<Database> { selectFrom(table: string): SelectQueryBuilder; }`,
  'node_modules/knex/index.d.ts': `export interface QueryBuilder extends PromiseLike<any[]> {
      where(filter: object): QueryBuilder;
      first(): QueryBuilder;
      countDistinct(column: string): QueryBuilder;
      toSQL(): object;
      toString(): string;
    }
    export interface Knex { (table: string): QueryBuilder; }`,
  'node_modules/objection/index.d.ts': `export declare class QueryBuilder<M> extends Promise<M | undefined> {
      findById(id: unknown): this;
      page(index: number, size: number): Promise<M[]>;
    }
    export declare class Model { static query<M>(this: new () => M): QueryBuilder<M>; }`,
};
const header = `import { CanActivate, APP_GUARD } from '@nestjs/common';
import { Collection as MikroCollection, EntityManager } from '@mikro-orm/core';
import { Collection } from 'mongodb';
import type { Pool } from 'mysql2/promise';
import { Kysely } from 'kysely';
import type { Knex } from 'knex';
import { Model } from 'objection';
class Session { id!: number; }
class Person extends Model { id!: number; }
declare const em: EntityManager, sessions: Collection<{ id: number }>, pool: Pool, db: Kysely<object>, knex: Knex;
declare const userId: number;
`;

function findings(body: string, registered: string) {
  const registration = `\nexport const providers = [{ provide: APP_GUARD, useClass: ${registered} }];`;
  return lint(header + body + registration, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

const guard = `
export class SessionGuard implements CanActivate {
  async canActivate() {
    const mikro = await em.findOne(Session, { id: userId });
    const mongo = await sessions.findOne({ id: userId });
    const [mysql] = await pool.execute('SELECT id FROM sessions WHERE id = ?', [userId]);
    const kysely = await db.selectFrom('sessions').selectAll().where('id', '=', userId).executeTakeFirst();
    const builder = await knex('sessions').where({ id: userId }).first();
    const person = await Person.query().findById(userId);
    return Boolean(mikro && mongo && mysql && kysely && builder && person);
  }
}`;

test('reports one finding per query for each library in a global guard', () => {
  const found = findings(guard, 'SessionGuard');
  assert.equal(found.length, 6);
  assert.equal(new Set(found.map((finding: Finding) => finding.line)).size, 6);
});

test('unregistered guards, look-alike receivers and inner builder calls stay quiet', () => {
  assert.deepEqual(findings(guard, 'OtherGuard'), []);
  const lookAlikes = `
declare const store: {
  findOne(filter: object): Promise<object | null>;
  execute(sql: string): Promise<unknown>;
  where(filter: object): { first(): Promise<object | undefined> };
};
export class LocalGuard implements CanActivate {
  async canActivate() {
    const builder = knex('sessions').where({ id: userId });
    return Boolean(builder && (await store.findOne({ id: userId })) && (await store.execute('x')) && (await store.where({}).first()));
  }
}`;
  assert.deepEqual(findings(lookAlikes, 'LocalGuard'), []);
});

test('in-memory MikroORM collection counts and unread MongoDB cursors stay quiet; read cursors report', () => {
  const source = `
declare const roles: MikroCollection<Session>;
export class RoleGuard implements CanActivate {
  async canActivate() {
    const cursor = sessions.find({ id: userId });
    const read = await sessions.find({ id: userId }).limit(1).toArray();
    return Boolean(cursor && read.length && roles.count() > 0);
  }
}`;
  const found = findings(source, 'RoleGuard');
  assert.equal(found.length, 1);
  assert.equal(found[0].line, 17);
  assert.match(found[0].message, /RoleGuard/);
});

test('does not count a builder in an unused local callback as a guard query', () => {
  const source = `
export class DeferredGuard implements CanActivate {
  async canActivate() {
    function deferred() { return knex('sessions').where({ id: userId }); }
    const later = () => knex('sessions').where({ id: userId });
    const callbacks: (() => unknown)[] = [];
    callbacks.push(() => knex('sessions').where({ id: userId }));
    const active = () => Person.query().findById(userId);
    return Boolean(deferred) && Boolean(await active());
  }
}`;
  const found = findings(source, 'DeferredGuard');
  assert.equal(found.length, 1);
  assert.equal(found[0].line, 19);
});

test('distinguishes lazy MikroORM QueryBuilder.count() from executed counts', () => {
  const unconsumed = `
export class LazyCountGuard implements CanActivate {
  async canActivate() {
    const pending = em.createQueryBuilder(Session).count();
    return Boolean(pending);
  }
}`;
  assert.deepEqual(findings(unconsumed, 'LazyCountGuard'), []);

  const executed = `
export class ExecutedCountGuard implements CanActivate {
  async canActivate() {
    const eager = await em.count(Session, { id: userId });
    const awaitedBuilder = await em.createQueryBuilder(Session).count();
    const explicitExec = await em.createQueryBuilder(Session).count().getCount();
    return Boolean(eager + awaitedBuilder + explicitExec);
  }
}`;
  const found = findings(executed, 'ExecutedCountGuard');
  assert.equal(found.length, 3);
});

test('an object-stored guard callback counts only when called', () => {
  const source = `
export class ObjectCallbackGuard implements CanActivate {
  async canActivate() {
    const deferred = { run: () => knex('sessions').where({ id: userId }) };
    const active = { run: () => Person.query().findById(userId) };
    return Boolean(deferred) && Boolean(await active.run());
  }
}`;
  assert.deepEqual(
    findings(source, 'ObjectCallbackGuard').map(({ line }) => line),
    [16],
  );
});

test('bare and parallel builders plus explicit then calls are reported once in a guard', () => {
  const source = `
export class BuilderGuard implements CanActivate {
  async canActivate() {
    const bareKnex = await knex('sessions');
    const bareObjection = await Person.query();
    const [count, page] = await Promise.all([knex('sessions').countDistinct('id'), Person.query().page(0, 20)]);
    const explicit = await knex('sessions').where({ id: userId }).then((rows) => rows);
    const promiseCallback = await Promise.resolve().then(() => Person.query().findById(userId));
    return Boolean(bareKnex && bareObjection && count && page && explicit && promiseCallback);
  }
}`;
  assert.deepEqual(
    findings(source, 'BuilderGuard').map(({ line }) => line),
    [15, 16, 17, 17, 18, 19],
  );
});

test('a named builder callback executes when passed to Promise.resolve().then', () => {
  const source = `
export class PromiseCallbackGuard implements CanActivate {
  async canActivate() {
    const load = () => knex('sessions').where({ id: userId });
    const rows = await Promise.resolve().then(load);
    return Boolean(rows);
  }
}`;
  assert.deepEqual(
    findings(source, 'PromiseCallbackGuard').map(({ line }) => line),
    [15],
  );
});

test('an array-held guard callback counts only when its known index is called', () => {
  const source = `
export class ArrayCallbackGuard implements CanActivate {
  async canActivate() {
    const saved = [
      () => knex('sessions').where({ id: userId }),
      () => { return Person.query().findById(userId); },
    ];
    return Boolean(await saved[1]());
  }
}`;
  assert.deepEqual(
    findings(source, 'ArrayCallbackGuard').map(({ line }) => line),
    [17],
  );
});

test('guard queries follow a stored builder or cursor to a later read', () => {
  const source = `
export class StoredQueryGuard implements CanActivate {
  async canActivate() {
    const knexQuery = knex('sessions').where({ id: userId });
    const alias = knexQuery;
    const rows = await alias;
    const objectionQuery = Person.query().findById(userId);
    const person = await (objectionQuery);
    const cursor = sessions.find({ id: userId }).limit(1);
    const documents = await cursor.toArray();
    return Boolean(rows && person && documents);
  }
}`;
  assert.deepEqual(
    findings(source, 'StoredQueryGuard').map(({ line }) => line),
    [15, 18, 20],
  );
});

test('unconsumed, replaced, escaped and deferred stored handles stay quiet', () => {
  const source = `
declare function retain(handle: unknown): void;
export class DeferredQueryGuard implements CanActivate {
  async canActivate() {
    const unused = knex('sessions').where({ id: userId });
    let replaced = Person.query().findById(userId);
    replaced = {} as typeof replaced;
    const escaped = sessions.find({ id: userId });
    retain(escaped);
    const read = () => escaped.toArray();
    const deferred = sessions.find({ id: userId });
    const retained = () => deferred.toArray();
    return Boolean(unused && (await replaced) && read && retained);
  }
}`;
  assert.deepEqual(findings(source, 'DeferredQueryGuard'), []);
});

test('guard helpers need a call path from the active method', () => {
  const source = `
export class ReachabilityGuard implements CanActivate {
  async canActivate() {
    async function recursive(remaining: number): Promise<unknown> {
      if (remaining > 0) return recursive(remaining - 1);
      return em.findOne(Session, { id: userId });
    }
    const fetchLater = () => em.findOne(Session, { id: userId });
    const otherDeferred = () => fetchLater();
    const active = () => em.findOne(Session, { id: userId });
    const forward = () => active();
    return Boolean(recursive && otherDeferred && await forward());
  }
}`;
  assert.deepEqual(
    findings(source, 'ReachabilityGuard').map(({ line }) => line),
    [21],
  );
});

test('tracks stored builders and MongoDB cursors while skipping unconsumed callbacks and IIFEs', () => {
  const source = `
export class DeferredAndCursorGuard implements CanActivate {
  async canActivate() {
    const q = knex('sessions').where({ id: userId });
    const row = await q;
    const cursor = sessions.find({ id: userId });
    const list = await cursor.toArray();
    const iterCursor = sessions.find({ id: userId });
    for await (const doc of iterCursor) {
      if (doc) break;
    }
    const returned = () => () => knex('sessions').where({ id: userId });
    (() => knex('sessions').where({ id: userId }))();
    return Boolean(row && list && returned);
  }
}`;
  assert.deepEqual(
    findings(source, 'DeferredAndCursorGuard').map(({ line }) => line),
    [15, 17, 19],
  );
});

test('handles direct async cursor iteration and skips uncalled methods, unreachable uses, and discarded callbacks', () => {
  const source = `
export class EdgeGuard implements CanActivate {
  async canActivate() {
    const q = knex('sessions').where({ id: userId });
    const thenFn = q.then;
    const uncalled = async () => await q;
    const cursor = sessions.find({ id: userId });
    const toArrayFn = cursor.toArray;
    const build = () => knex('sessions').where({ id: userId });
    build();
    for await (const doc of sessions.find({ id: userId })) {
      if (doc) break;
    }
    return Boolean(thenFn && uncalled && toArrayFn);
  }
}`;
  const found = findings(source, 'EdgeGuard');
  assert.equal(found.length, 1);
  assert.equal(found[0].line, 22);
});

test('handles cyclic local callbacks without stack overflow and skips uncalled cursor reads', () => {
  const source = `
export class CycleAndUncalledCursorGuard implements CanActivate {
  async canActivate() {
    const a = () => b();
    const b = () => a();
    const cursor = sessions.find({ id: userId });
    const load = () => cursor.toArray();
    return Boolean(a && b && load);
  }
}`;
  assert.deepEqual(findings(source, 'CycleAndUncalledCursorGuard'), []);
});

test('tracks configured, multi-declared, promise-grouped and invoked-callback stored handles', () => {
  const source = `
export class EdgeStoredQueryGuard implements CanActivate {
  async canActivate() {
    const configured = knex('sessions');
    configured.where({ id: userId });
    const configuredRows = await configured;
    const tag = 1, multi = Person.query().findById(userId), alias = multi;
    const [person, grouped] = await Promise.all([alias, knex('sessions').where({ id: userId })]);
    const cursor = sessions.find({ id: userId });
    cursor.limit(1);
    const read = () => cursor.toArray();
    const docs = await read();
    const deferred = knex('sessions').where({ id: userId });
    const run = () => deferred;
    const ran = await run();
    const unusedDeferred = knex('sessions').where({ id: userId });
    const unusedRun = () => unusedDeferred;
    return Boolean(configuredRows && person && grouped && docs && ran && unusedRun);
  }
}`;
  assert.deepEqual(
    findings(source, 'EdgeStoredQueryGuard').map(({ line }) => line),
    [15, 18, 19, 20, 24],
  );
});

test('skips discarded returned builders, rendering calls and uniterated generator callbacks', () => {
  const quiet = `
export class QuietStoredQueryGuard implements CanActivate {
  async canActivate() {
    const query = knex('sessions');
    const alias = query;
    const read = () => {
      const prepared = true;
      void prepared;
      return alias;
    };
    read();
    const sqlQuery = knex('sessions');
    const sql = sqlQuery.toSQL();
    const text = sqlQuery.toString();
    await sql;
    await text;
    const cursor = sessions.find({ id: userId });
    const gen = function* () {
      yield cursor.toArray();
    };
    gen();
    return true;
  }
}`;
  assert.deepEqual(findings(quiet, 'QuietStoredQueryGuard'), []);

  const active = `
export class ActiveStoredQueryGuard implements CanActivate {
  async canActivate() {
    const query = knex('sessions');
    const filtered = query.where({ id: userId });
    const read = () => {
      const prepared = true;
      if (prepared) {
        // return propagated builder
      }
      return filtered;
    };
    const rows = await read();
    const awaitedQuery = knex('sessions');
    const exec = async () => {
      await awaitedQuery;
    };
    await exec();
    return Boolean(rows);
  }
}`;
  assert.deepEqual(
    findings(active, 'ActiveStoredQueryGuard').map(({ line }) => line),
    [15, 16, 25],
  );
});

test('reports a stored handle whose only read discards the returned promise', () => {
  const source = `
export class DiscardedReadGuard implements CanActivate {
  async canActivate() {
    const cursor = sessions.find({ id: userId });
    cursor.limit(1);
    cursor.toArray();
    return true;
  }
}`;
  assert.deepEqual(
    findings(source, 'DiscardedReadGuard').map(({ line }) => line),
    [15],
  );
});

test('reports a stored handle read under a condition and keeps tracking past conditional configuration', () => {
  const source = `
export class ConditionalReadGuard implements CanActivate {
  async canActivate() {
    const cursor = sessions.find({ id: userId });
    if (userId) {
      await cursor.toArray();
    }
    const configured = knex('sessions').where({ id: userId });
    if (userId) {
      configured.where({ id: userId });
    }
    const rows = await configured;
    return Boolean(rows);
  }
}`;
  assert.deepEqual(
    findings(source, 'ConditionalReadGuard').map(({ line }) => line),
    [15, 19],
  );
});

test('follows a callback that returns the stored handle into a later binding', () => {
  const source = `
export class ReturnedHandleGuard implements CanActivate {
  async canActivate() {
    const query = knex('sessions').where({ id: userId });
    const reopen = () => query;
    const again = reopen();
    const rows = await again;
    return Boolean(rows);
  }
}`;
  assert.deepEqual(
    findings(source, 'ReturnedHandleGuard').map(({ line }) => line),
    [15],
  );
});

test('follows same-block function declarations that read the stored handle', () => {
  const source = `
export class FunctionDeclarationGuard implements CanActivate {
  async canActivate() {
    const cursor = sessions.find({ id: userId });
    const docs = await read();
    function read() {
      return cursor.toArray();
    }
    return Boolean(docs);
  }
}`;
  assert.deepEqual(
    findings(source, 'FunctionDeclarationGuard').map(({ line }) => line),
    [15],
  );
});

test('keeps a handle captured by a deferred callback tracked until a later direct read', () => {
  const source = `
declare function retain(handle: unknown): void;
export class DeferredCaptureGuard implements CanActivate {
  async canActivate() {
    const query = knex('sessions').where({ id: userId });
    const keep = () => {
      retain(query);
    };
    const rows = await query;
    return Boolean(rows && keep);
  }
}`;
  assert.deepEqual(
    findings(source, 'DeferredCaptureGuard').map(({ line }) => line),
    [16],
  );

  const captureOnly = `
declare function retain(handle: unknown): void;
export class DeferredOnlyGuard implements CanActivate {
  async canActivate() {
    const query = knex('sessions').where({ id: userId });
    const keep = () => {
      retain(query);
    };
    return Boolean(keep);
  }
}`;
  assert.deepEqual(findings(captureOnly, 'DeferredOnlyGuard'), []);
});

test('reports asynchronous iteration of a freshly built MongoDB cursor', () => {
  const source = `
export class DirectCursorGuard implements CanActivate {
  async canActivate() {
    for await (const doc of sessions.find({ id: userId }).limit(1)) {
      if (doc) break;
    }
    return true;
  }
}`;
  assert.deepEqual(
    findings(source, 'DirectCursorGuard').map(({ line }) => line),
    [15],
  );
});
