import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import { reasonOf } from '../../types/finding-reason.js';
import type { FileMap } from '../../types/project-files.js';

const RULE_ID = 'list-query-overfetch';

function drizzleCore(prefix: string): string {
  return `export declare class Column { notNull(): this; primaryKey(): this; unique(): this; array(): this }
export declare function serial(name?: string): Column;
export declare function integer(name?: string, config?: object): Column;
export declare function varchar(name?: string, config?: object): Column;
export declare function text(name?: string, config?: object): Column;
export declare function json(name?: string): Column;
export declare function jsonb(name?: string): Column;
export declare function blob(name?: string, config?: object): Column;
export declare function customType<T>(config: object): (name?: string) => Column;
export declare function ${prefix}Table<T extends Record<string, Column>>(name: string, columns: T): T;
export declare class Query extends Promise<any[]> {
  from(table: unknown): this; where(condition: unknown): this; orderBy(...columns: unknown[]): this;
  limit(count: number): this; leftJoin(table: unknown, on: unknown): this; as(name: string): this;
}`;
}

const drizzleFiles: FileMap = {
  'node_modules/drizzle-orm/package.json': '{"name":"drizzle-orm","types":"index.d.ts"}',
  'node_modules/drizzle-orm/index.d.ts': `export declare class SQL {}
export declare function eq(left: unknown, right: unknown): SQL;
export declare function and(...conditions: SQL[]): SQL;`,
  'node_modules/drizzle-orm/pg-core/package.json': '{"types":"index.d.ts"}',
  'node_modules/drizzle-orm/pg-core/index.d.ts': `${drizzleCore('pg')}
import type { RelationalQueryBuilder } from './query-builders/query';
export declare class PgDatabase<TSchema = {}> {
  select(fields?: object): Query;
  query: { [K in keyof TSchema]: RelationalQueryBuilder };
}`,
  'node_modules/drizzle-orm/pg-core/query-builders/query.d.ts': `export declare class RelationalQueryBuilder {
  findMany(config?: object): Promise<any[]>;
  findFirst(config?: object): Promise<any>;
}`,
  'node_modules/drizzle-orm/mysql-core/package.json': '{"types":"index.d.ts"}',
  'node_modules/drizzle-orm/mysql-core/index.d.ts': drizzleCore('mysql'),
  'node_modules/drizzle-orm/sqlite-core/package.json': '{"types":"index.d.ts"}',
  'node_modules/drizzle-orm/sqlite-core/index.d.ts': drizzleCore('sqlite'),
  'node_modules/drizzle-orm/node-postgres/package.json': '{"types":"index.d.ts"}',
  'node_modules/drizzle-orm/node-postgres/index.d.ts': `import type { PgDatabase } from '../pg-core';
export declare function drizzle<TSchema>(client: unknown, config?: { schema?: TSchema }): PgDatabase<TSchema>;`,
};

const drizzleHeader = `import { pgTable, serial, varchar, text, jsonb, customType } from 'drizzle-orm/pg-core';
import { mysqlTable, text as mysqlText, int } from 'drizzle-orm/mysql-core';
import { sqliteTable, integer, text as sqliteText, blob } from 'drizzle-orm/sqlite-core';
import { eq, and } from 'drizzle-orm';
import { drizzle } from 'drizzle-orm/node-postgres';
const bytes = customType<{ data: Buffer }>({ dataType() { return 'bytea'; } });
const posts = pgTable('posts', {
  id: serial('id').primaryKey(),
  title: varchar('title'),
  body: text('body'),
  payload: jsonb('payload'),
  file: bytes('file'),
});
const labels = pgTable('labels', { id: serial('id').primaryKey(), name: text('name') });
const notes = mysqlTable('notes', { id: serial('id'), body: mysqlText('body'), kind: mysqlText('kind', { enum: ['a'] }) });
const docs = sqliteTable('docs', {
  id: integer('id'),
  data: sqliteText('data', { mode: 'json' }),
  name: sqliteText('name'),
  raw: blob('raw'),
  big: blob('big', { mode: 'bigint' }),
});
declare const client: unknown;
const db = drizzle(client, { schema: { posts, labels } });
`;

const mikroOrmFiles: FileMap = {
  'node_modules/@mikro-orm/core/package.json': '{"name":"@mikro-orm/core","types":"index.d.ts"}',
  'node_modules/@mikro-orm/core/index.d.ts': `export declare function Entity(options?: object): (...args: any[]) => any;
export declare function Property(options?: object): (...args: any[]) => any;
export declare function PrimaryKey(options?: object): (...args: any[]) => any;
export declare function Unique(options?: object): (...args: any[]) => any;
export declare class JsonType {}
export declare class TextType {}
export declare class BlobType {}
export declare const types: { json: unknown; text: unknown; blob: unknown; string: unknown; integer: unknown };
export declare class EntitySchema<T = any> { constructor(meta: object) }
interface Builder { primary(): this; unique(): this; nullable(): this; lazy(): this }
export declare const p: { integer(): Builder; string(): Builder; json(): Builder; text(): Builder; blob(): Builder };
export declare function defineEntity(meta: object): unknown;
export declare class EntityManager {
  find<T>(entity: unknown, where: object, options?: object): Promise<T[]>;
  findAll<T>(entity: unknown, options?: object): Promise<T[]>;
}
export declare class EntityRepository<T> {
  find(where: object, options?: object): Promise<T[]>;
  findAll(options?: object): Promise<T[]>;
}`,
};

const mikroOrmHeader = `import { Entity, Property, PrimaryKey, Unique, JsonType, TextType, types, EntitySchema, defineEntity, p, EntityManager, EntityRepository } from '@mikro-orm/core';
@Entity() class Article {
  @Property() id!: number;
  @Property() title!: string;
  @Property({ type: 'json' }) payload!: object;
  @Property({ type: TextType }) body!: string;
  @Property({ type: 'text', lazy: true }) notes!: string;
}
@Entity() class Tag { @Property() id!: number; @Property({ type: 'string' }) name!: string; }
@Entity() class Keyed {
  @PrimaryKey() slug!: string;
  @Property({ unique: true }) code!: string;
  @Unique() @Property() title!: string;
  @Property({ type: 'json' }) payload!: object;
}
const KeyedSchema = new EntitySchema({ name: 'KeyedSchema', properties: { ref: { type: 'string', primary: true }, body: { type: 'text' } } });
const KeyedNote = defineEntity({ name: 'KeyedNote', properties: { handle: p.string().unique(), meta: p.json() } });
class Plain { @Property({ type: JsonType }) payload!: object; }
const Doc = new EntitySchema({ name: 'Doc', properties: { id: { type: 'number', primary: true }, content: { type: types.text } } });
const Note = defineEntity({ name: 'Note', properties: { id: p.integer().primary(), meta: p.json(), cache: p.blob().lazy() } });
declare const em: EntityManager;
declare const repo: EntityRepository<Article>;
`;

function findings(source: string, files: FileMap) {
  return lint(source, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

const drizzleFindings = (body: string) => findings(drizzleHeader + body, drizzleFiles);
const mikroOrmFindings = (body: string) => findings(mikroOrmHeader + body, mikroOrmFiles);

test('Drizzle: reports select() with no field map on a table with jsonb and bytea columns', () => {
  const found = drizzleFindings(`export const all = () => db.select().from(posts).where(eq(posts.title, 'x'));
export const big = () => db.select().from(posts).limit(500);`);
  assert.equal(found.length, 2);
  assert.match(found[0].message, /^select\(\) has no projection/);
  assert.match(found[0].message, /payload \(jsonb\), file \(bytea\)/);
  assert.match(found[0].message, /field map/);
  // Postgres text is the everyday string type, so it is not called large.
  assert.doesNotMatch(found[0].message, /body/);
  assert.match(reasonOf(found[0]), /returned or passed on whole/);
});

test('Drizzle: reports relational findMany() without columns', () => {
  const found = drizzleFindings(`export const a = () => db.query.posts.findMany({ where: eq(posts.title, 'x') });
export const b = () => db.query.posts.findMany();`);
  assert.equal(found.length, 2);
  assert.match(found[0].message, /^findMany\(\) has no projection.*payload \(jsonb\)/);
  assert.match(found[0].message, /Add `columns`/);
});

test('Drizzle: reports MySQL text, SQLite JSON text and blobs, and drops columns the code reads', () => {
  const found = drizzleFindings(`export const n = () => db.select().from(notes);
export async function names() {
  const rows = await db.select().from(docs);
  return rows.map((row) => ({ id: row.id, raw: row.raw }));
}`);
  assert.equal(found.length, 2);
  assert.match(found[0].message, /\(body \(text\)\)/);
  assert.match(found[1].message, /\(data \(text json\)\)/);
  assert.equal(found[1].contextualReason, undefined);
});

test('Drizzle: stays silent with a projection, a small or unknown limit, one row, or an unreadable query', () => {
  assert.deepEqual(
    drizzleFindings(`declare const pageSize: number, id: number, options: object, other: any;
declare const fake: { select(): { from(table: unknown): Promise<any[]> } };
export const a = () => db.select({ id: posts.id }).from(posts);
export const b = () => db.query.posts.findMany({ columns: { id: true, title: true } });
export const c = () => db.select().from(posts).limit(20);
export const d = () => db.select().from(posts).limit(pageSize);
export const e = () => db.query.posts.findMany({ limit: 50 });
export const f = () => db.select().from(labels);
export const g = () => db.select().from(other);
export const h = () => db.select().from(posts).where(and(eq(posts.id, id), eq(posts.title, 'x')));
export async function i() { const [row] = await db.select().from(posts); return row; }
export const j = () => db.query.posts.findMany(options);
export const k = () => db.select().from(posts).leftJoin(labels, eq(labels.id, posts.id));
export const l = () => fake.select().from(posts);
export const m = () => db.query.labels.findMany();
export const n = () => db.query.posts.findMany({ ...options });
export const o = () => db.query.posts.findMany({ where: eq(posts.id, id) });
export const p = () => db.query.posts.findMany({ where: (table, { eq }) => eq(table.id, id) });
export const q = () => db.query.posts.findMany({ where: (table, { and, eq }) => and(eq(table.title, 'x'), eq(table.id, id)) });
export async function r() { return (await db.query.posts.findMany())[0]; }`),
    [],
  );
});

test('Drizzle: a relational filter on a non-key column is still a list', () => {
  const found =
    drizzleFindings(`export const a = () => db.query.posts.findMany({ where: (table, { eq }) => eq(table.title, 'x') });
export const b = () => db.query.posts.findMany({ where: eq(posts.title, 'x') });`);
  assert.equal(found.length, 2);
});

test('MikroORM: reports find() and findAll() on entities with large properties', () => {
  const found = mikroOrmFindings(`export const a = () => em.find(Article, { title: 'x' });
export const b = () => em.findAll(Article, { limit: 500 });
export const c = () => em.find(Doc, {});
export const d = () => em.findAll(Note);`);
  assert.equal(found.length, 4);
  assert.match(found[0].message, /^find\(\) has no projection.*\(payload \(json\), body \(TextType\)\)/);
  assert.doesNotMatch(found[0].message, /notes/);
  assert.match(found[0].message, /Add `fields`/);
  assert.match(found[1].message, /^findAll\(\)/);
  assert.match(found[2].message, /content \(text\)/);
  assert.match(found[3].message, /\(meta \(json\)\)/);
});

test('MikroORM: a filter on a non-key property or a list of keys is still reported', () => {
  const found = mikroOrmFindings(`declare const ids: number[];
export const a = () => em.find(Article, { title: 'x' });
export const b = () => em.find(Article, { id: { $in: ids } });
export const c = () => em.find(KeyedNote, { meta: null });`);
  assert.equal(found.length, 3);
});

test('MikroORM: stays silent with fields, exclude, small limits, narrow or unknown entities and other receivers', () => {
  assert.deepEqual(
    mikroOrmFindings(`declare const options: object, limit: number;
declare const fake: { find(entity: unknown, where: object): Promise<any[]> };
export const a = () => em.find(Article, {}, { fields: ['id', 'title'] });
export const b = () => em.find(Article, {}, { exclude: ['payload', 'body'] });
export const c = () => em.find(Article, {}, { limit: 20 });
export const d = () => em.findAll(Article, { limit });
export const e = () => em.find(Tag, {});
export const f = () => em.find('Article', {});
export const g = () => em.find(Plain, {});
export const h = () => em.find(Article, {}, options);
export const i = () => repo.find({});
export const j = () => fake.find(Article, {});
export async function k() { const [first] = await em.find(Article, {}); return first; }
declare const id: number, slug: string, code: string;
export const l = () => em.find(Article, { id });
export const m = () => em.find(Article, 1);
export const n = () => em.find(Keyed, { slug: { $eq: slug } });
export const o = () => em.find(Keyed, { code, title: 'x' });
export const q = () => em.findAll(Article, { where: { id: 1 } });
export const r = () => em.find(KeyedSchema, { ref: code });
export const s = () => em.find(KeyedNote, { handle: code });`),
    [],
  );
});
