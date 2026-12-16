import assert from 'node:assert/strict';
import test from 'node:test';
import { lint, requireContextualReason } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';

const rule = 'find-then-create-race';

function findings(source: string, files: FileMap): Finding[] {
  return lint(source, files).filter((finding: Finding) => finding.ruleId === rule);
}

const sequelizeStub = {
  'node_modules/sequelize/index.d.ts': `export declare class Model<T = any> {
  static findOne<M>(this: new () => M, options?: object): Promise<M | null>;
  static create<M>(this: new () => M, values: object, options?: object): Promise<M>;
  static init(attributes: object, options: object): void;
}
export declare const DataTypes: { STRING: unknown };`,
};
const sequelizeHeader = `import { Model, DataTypes } from 'sequelize';
declare const sequelize: unknown;
class Member extends Model {}
Member.init({ email: { type: DataTypes.STRING, unique: true }, handle: DataTypes.STRING }, { sequelize });
`;

test('Sequelize: findOne then create on a non-unique column is reported, a unique column is quiet', () => {
  const claim = (key: string) => `${sequelizeHeader}export async function claim(${key}: string) {
  const found = await Member.findOne({ where: { ${key} } });
  if (found) throw new Error('taken');
  return Member.create({ ${key} });
}`;
  const [finding] = findings(claim('handle'), sequelizeStub);
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.match(finding.message, /^`findOne` looks for `handle` and `create` inserts/);
  assert.match(finding.message, /findOrCreate/);
  assert.deepEqual(findings(claim('email'), sequelizeStub), []);
});

test('Sequelize setup functions only establish a schema for the same model binding', () => {
  const source =
    sequelizeHeader.replace('Member.init', 'const setup = () => { Member.init') +
    `
  };
  export async function claim(handle: string) {
    const found = await Member.findOne({ where: { handle } });
    if (!found) return Member.create({ handle });
  }`;
  assert.equal(findings(source, sequelizeStub)[0].contextualReason, undefined);
  const shadowed = source.replace('setup = ()', 'setup = (Member: any)');
  assert.ok(findings(shadowed, sequelizeStub)[0].contextualReason);
});

const mongooseStub = {
  'node_modules/mongoose/index.d.ts': `export declare class Query<T> extends Promise<T> { lean(): this; exec(): Promise<T> }
export declare class Model<T> {
  static findOne(filter?: object): Query<unknown>;
  static exists(filter?: object): Query<unknown>;
  static create(doc: object): Promise<unknown>;
}
export declare class Schema<T = unknown> { constructor(definition: object, options?: object) }
export declare function model<T>(name: string, schema?: Schema<T>): typeof Model;`,
};
const mongooseHeader = `import { Schema, model } from 'mongoose';
const memberSchema = new Schema({ email: { type: String, unique: true }, handle: String });
const Member = model('Member', memberSchema);
`;

test('Mongoose: findOne().lean() then create on a non-unique field is reported, a unique field is quiet', () => {
  const claim = (key: string) => `${mongooseHeader}export async function claim(${key}: string) {
  const found = await Member.findOne({ ${key} }).lean();
  if (!found) await Member.create({ ${key} });
}`;
  const [finding] = findings(claim('handle'), mongooseStub);
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.match(finding.message, /\$setOnInsert/);
  assert.deepEqual(findings(claim('email'), mongooseStub), []);
});

const mongodbStub = {
  'node_modules/mongodb/index.d.ts': `export declare class Collection<T = any> {
  findOne(filter: object): Promise<T | null>;
  insertOne(doc: object): Promise<unknown>;
}`,
};
const mongodbHeader = `import { Collection } from 'mongodb';
declare const members: Collection;
`;

test('MongoDB driver: findOne then insertOne is contextual, a handled duplicate key is quiet', () => {
  const [finding] = findings(
    `${mongodbHeader}export async function claim(handle: string) {
  if (await members.findOne({ handle })) return;
  await members.insertOne({ handle });
}`,
    mongodbStub,
  );
  assert.ok(finding);
  assert.match(requireContextualReason(finding), /createIndex/);
  assert.deepEqual(
    findings(
      `${mongodbHeader}export async function claim(handle: string) {
  if (await members.findOne({ handle })) return;
  try {
    await members.insertOne({ handle });
  } catch (error) {
    if ((error as { code?: number }).code !== 11000) throw error;
  }
}`,
      mongodbStub,
    ),
    [],
  );
});

const mikroStub = {
  'node_modules/@mikro-orm/core/index.d.ts': `export declare class EntityManager {
  findOne<T>(entity: new () => T, where: object, options?: object): Promise<T | null>;
  create<T>(entity: new () => T, data: object, options?: object): T;
  insert<T>(entity: new () => T, data: object): Promise<unknown>;
  flush(): Promise<void>;
}
export declare function Entity(options?: object): ClassDecorator;
export declare function Property(options?: object): PropertyDecorator;
export declare function PrimaryKey(options?: object): PropertyDecorator;
export declare function Unique(options?: object): any;`,
};
const mikroHeader = `import { EntityManager, Entity, Property, PrimaryKey, Unique } from '@mikro-orm/core';
@Entity()
@Unique({ properties: ['tenant', 'slug'] })
class Member {
  @PrimaryKey() id!: number;
  @Property({ unique: true }) email!: string;
  @Property() handle!: string;
  @Property() tenant!: string;
  @Property() slug!: string;
}
declare const em: EntityManager;
`;

test('MikroORM: findOne then create and flush is reported, unique properties and keys are quiet', () => {
  const claim = (
    keys: string,
  ) => `${mikroHeader}export async function claim(${keys.replaceAll(',', ': string,')}: string) {
  const found = await em.findOne(Member, { ${keys} });
  if (found) return found;
  const member = em.create(Member, { ${keys} });
  await em.flush();
  return member;
}`;
  const [finding] = findings(claim('handle'), mikroStub);
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.match(finding.message, /em\.upsert/);
  assert.deepEqual(findings(claim('email'), mikroStub), []);
  assert.deepEqual(findings(claim('tenant, slug'), mikroStub), []);
});

test('MikroORM: unique keys declared with the v7 decorators package are read', () => {
  const [core, decorators] = mikroStub['node_modules/@mikro-orm/core/index.d.ts'].split(
    '\nexport declare function Entity',
  );
  const split = {
    'node_modules/@mikro-orm/core/index.d.ts': core,
    'node_modules/@mikro-orm/decorators/legacy/index.d.ts': `export declare function Entity${decorators}`,
  };
  const source = `${mikroHeader.replace(
    "import { EntityManager, Entity, Property, PrimaryKey, Unique } from '@mikro-orm/core';",
    "import { EntityManager } from '@mikro-orm/core';\nimport { Entity, Property, PrimaryKey, Unique } from '@mikro-orm/decorators/legacy';",
  )}export async function claim(email: string, handle: string) {
  const byEmail = await em.findOne(Member, { email });
  if (!byEmail) em.create(Member, { email });
  const byHandle = await em.findOne(Member, { handle });
  if (!byHandle) em.create(Member, { handle });
  await em.flush();
}`;
  const found = findings(source, split);
  assert.equal(found.length, 1, 'only the lookup by the non-unique handle races');
  assert.match(found[0].message, /`handle`/);
});

test('MikroORM: a detached create with persist: false is quiet', () => {
  assert.deepEqual(
    findings(
      `${mikroHeader}export async function preview(handle: string) {
  const found = await em.findOne(Member, { handle });
  if (found) return found;
  return em.create(Member, { handle }, { persist: false });
}`,
      mikroStub,
    ),
    [],
  );
});

const knexStub = {
  'node_modules/knex/index.d.ts': `export interface QueryBuilder extends Promise<any> {
  where(...args: any[]): QueryBuilder;
  whereIn(column: string, values: unknown[]): QueryBuilder;
  first(...columns: string[]): Promise<any>;
  insert(data: object): QueryBuilder;
  onConflict(columns: string | string[]): { ignore(): QueryBuilder; merge(): QueryBuilder };
}
export interface Knex { (table: string): QueryBuilder }`,
};
const knexHeader = `import type { Knex } from 'knex';
declare const knex: Knex;
`;

test('Knex: first then insert is reported as contextual, onConflict and other filters are quiet', () => {
  const claim = (
    insert: string,
    filter = `.where({ handle })`,
  ) => `${knexHeader}export async function claim(handle: string) {
  const found = await knex('members')${filter}.first();
  if (found) return;
  await ${insert};
}`;
  const [finding] = findings(claim(`knex('members').insert({ handle })`), knexStub);
  assert.ok(finding);
  assert.match(requireContextualReason(finding), /`members`/);
  assert.match(finding.message, /onConflict/);
  assert.equal(findings(claim(`knex('members').insert({ handle })`, `.where('handle', handle)`), knexStub).length, 1);
  assert.deepEqual(findings(claim(`knex('members').insert({ handle }).onConflict('handle').ignore()`), knexStub), []);
  assert.deepEqual(
    findings(claim(`knex('members').insert({ handle })`, `.where({ handle }).whereIn('state', ['a'])`), knexStub),
    [],
  );
});

const kyselyStub = {
  'node_modules/kysely/index.d.ts': `export declare class SelectQueryBuilder {
  where(column: string, operator: string, value: unknown): SelectQueryBuilder;
  selectAll(): SelectQueryBuilder;
  executeTakeFirst(): Promise<any>;
}
export declare class InsertQueryBuilder {
  values(row: object): InsertQueryBuilder;
  onConflict(build: (builder: any) => any): InsertQueryBuilder;
  execute(): Promise<unknown>;
}
export declare class Kysely<DB> {
  selectFrom(table: string): SelectQueryBuilder;
  insertInto(table: string): InsertQueryBuilder;
}`,
};
const kyselyHeader = `import { Kysely } from 'kysely';
declare const db: Kysely<unknown>;
`;

test('Kysely: executeTakeFirst then insertInto is reported, onConflict and a non-equality filter are quiet', () => {
  const claim = (insert: string, operator = '=') => `${kyselyHeader}export async function claim(handle: string) {
  const found = await db.selectFrom('members').where('handle', '${operator}', handle).selectAll().executeTakeFirst();
  if (!found) await ${insert}.execute();
}`;
  const [finding] = findings(claim(`db.insertInto('members').values({ handle })`), kyselyStub);
  assert.ok(finding);
  assert.match(finding.message, /^`executeTakeFirst` looks for `handle` and `insertInto` inserts/);
  requireContextualReason(finding);
  assert.deepEqual(
    findings(
      claim(`db.insertInto('members').values({ handle }).onConflict((oc) => oc.column('handle').doNothing())`),
      kyselyStub,
    ),
    [],
  );
  assert.deepEqual(findings(claim(`db.insertInto('members').values({ handle })`, 'like'), kyselyStub), []);
});

const objectionStub = {
  'node_modules/objection/index.d.ts': `export declare class QueryBuilder extends Promise<any> {
  where(...args: any[]): QueryBuilder;
  findOne(...args: any[]): QueryBuilder;
  first(): QueryBuilder;
  insert(data: object): QueryBuilder;
  onConflict(columns: string): { ignore(): QueryBuilder };
}
export declare class Model { static query(trx?: unknown): QueryBuilder }`,
};
const objectionHeader = `import { Model } from 'objection';
class Member extends Model {
  static tableName = 'members';
}
`;

test('Objection: findOne then insert is reported, onConflict is quiet', () => {
  const claim = (insert: string) => `${objectionHeader}export async function claim(handle: string) {
  const found = await Member.query().findOne({ handle });
  if (found) return found;
  return ${insert};
}`;
  const [finding] = findings(claim(`Member.query().insert({ handle })`), objectionStub);
  assert.ok(finding);
  assert.match(requireContextualReason(finding), /`members`/);
  assert.deepEqual(
    findings(claim(`Member.query().insert({ handle }).onConflict('handle').ignore()`), objectionStub),
    [],
  );
});

const redisStub = {
  'node_modules/ioredis/index.d.ts': `export class Redis {
  get(key: string): Promise<string | null>;
  exists(key: string): Promise<number>;
  set(key: string, value: string | number, ...options: (string | number)[]): Promise<'OK' | null>;
}`,
  'node_modules/redis/index.d.ts': `declare class RedisClient {
  get(key: string): Promise<string | null>;
  exists(key: string): Promise<number>;
  set(key: string, value: string, options?: object): Promise<string | null>;
}
export type RedisClientType = RedisClient & { extra: true };
export function createClient(): RedisClientType;`,
};

test('Redis (ioredis): get then set of a marker is reported, NX and a cache fill are quiet', () => {
  const claim = (write: string) => `import { Redis } from 'ioredis';
declare const redis: Redis;
declare function load(id: string): Promise<string>;
export async function claim(id: string) {
  const held = await redis.get(\`lock:\${id}\`);
  if (held) return false;
  await ${write};
  return true;
}`;
  const [finding] = findings(claim("redis.set(`lock:${id}`, '1', 'EX', 30)"), redisStub);
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.match(finding.message, /^`get` checks `` `lock:\$\{id\}` `` and `set` claims it/);
  assert.match(finding.message, /'NX'/);
  assert.deepEqual(findings(claim("redis.set(`lock:${id}`, '1', 'EX', 30, 'NX')"), redisStub), []);
  assert.deepEqual(findings(claim('redis.set(`lock:${id}`, await load(id))'), redisStub), []);
  assert.deepEqual(findings(claim("redis.set(`other:${id}`, '1')"), redisStub), []);
});

test('Redis (node-redis): exists then set is reported, { NX: true } is quiet', () => {
  const claim = (write: string) => `import { createClient } from 'redis';
const client = createClient();
export async function claim(key: string) {
  if (await client.exists(key)) throw new Error('duplicate');
  await ${write};
}`;
  assert.equal(findings(claim("client.set(key, 'processing')"), redisStub).length, 1);
  assert.deepEqual(findings(claim("client.set(key, 'processing', { NX: true })"), redisStub), []);
});

test('Redis: a write that runs only when the key exists is quiet, a write when it is missing is reported', () => {
  const touch = (statements: string) => `import { createClient } from 'redis';
const client = createClient();
export async function touch(key: string) {
${statements}
}`;
  assert.deepEqual(findings(touch("  if (await client.exists(key)) await client.set(key, 'active');"), redisStub), []);
  assert.deepEqual(
    findings(
      touch(`  if (!(await client.exists(key))) return;
  await client.set(key, 'active');`),
      redisStub,
    ),
    [],
  );
  assert.equal(
    findings(touch("  if (!(await client.exists(key))) await client.set(key, 'active');"), redisStub).length,
    1,
  );
  assert.equal(
    findings(
      touch(`  const held = await client.get(key);
  if (held === null) await client.set(key, 'active');`),
      redisStub,
    ).length,
    1,
  );
});

test('MikroORM: one part of a composite primary key or a computed unique flag does not prove the key unique', () => {
  const header = `import { EntityManager, Entity, Property, PrimaryKey } from '@mikro-orm/core';
declare const strict: boolean;
@Entity()
class Seat {
  @PrimaryKey() room!: string;
  @PrimaryKey() row!: string;
  @Property({ unique: strict }) label!: string;
}
declare const em: EntityManager;
`;
  const claim = (key: string) => `${header}export async function claim(${key}: string) {
  if (await em.findOne(Seat, { ${key} })) return;
  await em.insert(Seat, { ${key} });
}`;
  const [partial] = findings(claim('room'), mikroStub);
  // The computed flag leaves the entity incomplete, so even the composite-key finding is contextual.
  assert.ok(partial);
  const [computed] = findings(claim('label'), mikroStub);
  assert.ok(computed);
  assert.match(requireContextualReason(computed), /could not be read/);
});

test('Sequelize: lock: false does not silence the rule, a spread over the options does', () => {
  const claim = (options: string) => `${sequelizeHeader}declare const extra: object;
export async function claim(handle: string) {
  if (await Member.findOne(${options})) return;
  await Member.create({ handle });
}`;
  assert.equal(findings(claim('{ where: { handle }, lock: false }'), sequelizeStub).length, 1);
  assert.deepEqual(findings(claim('{ where: { handle }, lock: true }'), sequelizeStub), []);
  assert.deepEqual(findings(claim('{ where: { handle }, ...extra }'), sequelizeStub), []);
});

test("Redis (node-redis): { condition: 'NX' } is quiet, { NX: false } is reported", () => {
  const claim = (write: string) => `import { createClient } from 'redis';
const client = createClient();
export async function claim(key: string) {
  if (await client.exists(key)) return;
  await ${write};
}`;
  assert.deepEqual(findings(claim("client.set(key, '1', { condition: 'NX' })"), redisStub), []);
  assert.equal(findings(claim("client.set(key, '1', { NX: false })"), redisStub).length, 1);
});

const initializerForms = [
  'function setup(flag = true)',
  'const setup = (flag = true) =>',
  'const setup = function(flag = true)',
];
function initializedMember(setup: string, body: string) {
  const model = sequelizeHeader.slice(0, sequelizeHeader.indexOf('Member.init'));
  return findings(
    `${model}
    ${setup} { ${body} }
    setup();
    export async function claim(handle: string) {
      const found = await Member.findOne({ where: { handle } });
      if (!found) return Member.create({ handle });
    }`,
    sequelizeStub,
  );
}

test('Sequelize keeps alternative conditional initializers unknown in every setup form', () => {
  const ordinary = 'Member.init({ handle: DataTypes.STRING }, { sequelize });';
  const unique = 'Member.init({ handle: { type: DataTypes.STRING, unique: true } }, { sequelize });';
  for (const setup of initializerForms) {
    assert.ok(initializedMember(setup, `if (flag) { ${unique} return; } ${ordinary}`)[0].contextualReason);
    assert.ok(initializedMember(setup, `${ordinary} if (flag) { ${unique} }`)[0].contextualReason);
    assert.equal(
      initializedMember(setup, `if (flag) { class Member extends Model {} ${unique} } ${ordinary}`)[0].contextualReason,
      undefined,
    );
  }
});

test('Sequelize preserves uncertainty when unique depends on a setup parameter', () => {
  for (const form of initializerForms) {
    const setup = form.replace('flag', 'unique');
    const claim = (option: string) =>
      initializedMember(setup, `Member.init({ handle: { type: DataTypes.STRING, ${option} } }, { sequelize });`);
    for (const option of ['unique', 'unique: unique', 'unique: choose()', '...settings']) {
      assert.ok(claim(option)[0].contextualReason, option);
    }
    assert.deepEqual(claim('unique: true'), []);
    assert.deepEqual(claim("unique: 'handle_idx'"), []);
    assert.equal(claim('unique: false')[0].contextualReason, undefined);
  }
});
