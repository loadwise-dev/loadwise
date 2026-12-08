import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf } from './exposure-helpers.js';
import { lintWithoutTypes, stubs } from './helpers.js';

const ruleId = 'mass-assignment';

const expressRoute = (body: string, preamble: string) =>
  `import express from 'express';\n${preamble}\ndeclare const schema: any;\nconst app = express();\napp.post('/items', async (req, res) => { ${body} });`;

interface LibraryCase {
  name: string;
  files: Record<string, string>;
  preamble: string;
  reported: string[];
  clean: string[];
}

const cases: LibraryCase[] = [
  {
    name: 'Drizzle',
    files: {
      'node_modules/drizzle-orm/node-postgres/index.d.ts': [
        'export declare class PgInsertBuilder { values(values: object): Promise<void> }',
        'export declare class PgUpdateBuilder { set(values: object): { where(condition: unknown): Promise<void> } }',
        'export declare class NodePgDatabase { insert(table: object): PgInsertBuilder; update(table: object): PgUpdateBuilder }',
        'export declare function drizzle(client: unknown): NodePgDatabase;',
      ].join('\n'),
    },
    preamble:
      "import { drizzle } from 'drizzle-orm/node-postgres';\ndeclare const pool: unknown; declare const users: object;\nconst db = drizzle(pool);",
    reported: ['await db.insert(users).values(req.body);', 'await db.update(users).set(req.body).where(1);'],
    clean: [
      'await db.insert(users).values({ name: req.body.name });',
      'await db.update(users).set(schema.parse(req.body)).where(1);',
    ],
  },
  {
    name: 'Knex',
    files: {
      'node_modules/knex/index.d.ts': [
        'interface Builder { insert(values: object): Builder; update(values: object | string, value?: unknown): Builder;',
        '  where(filter: object): Builder; onConflict(column: string): Builder; merge(values?: object): Builder }',
        'interface Knex { (table: string): Builder }',
        'declare function knex(config: object): Knex;',
        'export default knex;',
      ].join('\n'),
    },
    preamble: "import knex from 'knex';\nconst db = knex({});",
    reported: [
      "await db('users').insert(req.body);",
      "await db('users').where({ id: 1 }).update(req.body);",
      "await db('users').insert({ id: 1 }).onConflict('id').merge(req.body);",
    ],
    clean: ["await db('users').insert({ name: req.body.name });", "await db('users').update('name', req.body);"],
  },
  {
    name: 'Kysely',
    files: {
      'node_modules/kysely/index.d.ts': [
        'export declare class InsertQueryBuilder { values(values: object): InsertQueryBuilder; execute(): Promise<void> }',
        'export declare class UpdateQueryBuilder { set(values: object): UpdateQueryBuilder;',
        '  where(...args: unknown[]): UpdateQueryBuilder; execute(): Promise<void> }',
        'export declare class Kysely<T> { constructor(config: object);',
        '  insertInto(table: string): InsertQueryBuilder; updateTable(table: string): UpdateQueryBuilder }',
      ].join('\n'),
    },
    preamble: "import { Kysely } from 'kysely';\nconst db = new Kysely<object>({});",
    reported: [
      "await db.insertInto('users').values(req.body).execute();",
      "await db.updateTable('users').set(req.body).where('id', '=', 1).execute();",
    ],
    clean: [
      "await db.insertInto('users').values({ name: req.body.name }).execute();",
      "await db.updateTable('users').set(schema.parse(req.body)).execute();",
    ],
  },
  {
    name: 'MikroORM',
    files: {
      'node_modules/@mikro-orm/core/index.d.ts': [
        'export declare class EntityManager { create<T>(entity: new () => T, data: object): T; assign<T>(entity: T, data: object): T }',
        'export declare class EntityRepository<T> { create(data: object): T }',
        'export declare function wrap<T>(entity: T): { assign(data: object): T };',
      ].join('\n'),
    },
    preamble: [
      "import { EntityManager, EntityRepository, wrap } from '@mikro-orm/core';",
      'class User { name = "" }',
      'declare const em: EntityManager; declare const repository: EntityRepository<User>; declare const user: User;',
    ].join('\n'),
    reported: [
      'em.create(User, req.body);',
      'em.assign(user, req.body);',
      'wrap(user).assign(req.body);',
      'repository.create(req.body);',
    ],
    clean: [
      'em.create(User, { name: req.body.name });',
      'wrap(user).assign(schema.parse(req.body));',
      'repository.create({ name: req.body.name });',
    ],
  },
  {
    name: 'Objection',
    files: {
      'node_modules/objection/index.d.ts': [
        'export declare class QueryBuilder { insert(values: object): QueryBuilder; patch(values: object): QueryBuilder;',
        '  where(...args: unknown[]): QueryBuilder; patchAndFetchById(id: unknown, values: object): QueryBuilder;',
        '  upsertGraph(graph: object): QueryBuilder }',
        'export declare class Model { static query(): QueryBuilder }',
      ].join('\n'),
    },
    preamble:
      "import { Model } from 'objection';\nclass Person extends Model {}\nclass Other { static query(): any { return undefined; } }",
    reported: [
      'await Person.query().insert(req.body);',
      "await Person.query().patch(req.body).where('id', 1);",
      'await Person.query().patchAndFetchById(1, req.body);',
      'await Person.query().upsertGraph(req.body);',
    ],
    clean: [
      'await Person.query().insert({ name: req.body.name });',
      "await Person.query().patchAndFetchById(req.body, { name: 'x' });",
      'await Other.query().insert(req.body);',
    ],
  },
  {
    name: 'the MongoDB driver',
    files: {
      'node_modules/mongodb/index.d.ts': [
        'export declare class Collection { insertOne(doc: object): Promise<void>; replaceOne(filter: object, doc: object): Promise<void>;',
        '  updateOne(filter: object, update: object): Promise<void>; updateMany(filter: object, update: object): Promise<void>;',
        '  findOne(filter: object): Promise<unknown> }',
        'export declare class Db { collection(name: string): Collection }',
        'export declare class MongoClient { constructor(uri: string); db(name?: string): Db }',
      ].join('\n'),
    },
    preamble:
      "import { MongoClient } from 'mongodb';\nconst client = new MongoClient('mongodb://localhost');\nconst users = client.db().collection('users');",
    reported: [
      'await users.insertOne(req.body);',
      'await users.replaceOne({ _id: 1 }, req.body);',
      'await users.updateOne({ _id: 1 }, { $set: req.body });',
      'await users.updateMany({}, req.body);',
    ],
    clean: [
      'await users.updateOne({ _id: 1 }, { $set: { name: req.body.name } });',
      'await users.updateOne({ _id: 1 }, { $inc: { visits: 1 }, $set: { name: req.body.name } });',
      'await users.findOne(req.body);',
    ],
  },
  {
    name: 'mysql2',
    files: {
      'node_modules/mysql2/promise/index.d.ts': [
        'export interface Pool { query(sql: string, values?: unknown): Promise<unknown>; execute(sql: string, values?: unknown): Promise<unknown> }',
        'export declare function createPool(config: object): Pool;',
      ].join('\n'),
    },
    preamble: "import * as mysql from 'mysql2/promise';\nconst pool = mysql.createPool({});",
    reported: [
      "await pool.query('INSERT INTO users SET ?', [req.body]);",
      "await pool.query('UPDATE users SET ? WHERE id = ?', [req.body, 1]);",
      "await pool.query('INSERT INTO users SET ?', req.body);",
      "await pool.query('INSERT INTO ?? SET ?', ['users', req.body]);",
      "await pool.query('UPDATE ?? SET ? WHERE id = ?', ['users', req.body, 1]);",
    ],
    clean: [
      "await pool.query('UPDATE users SET name = ? WHERE id = ?', [req.body.name, 1]);",
      "await pool.query('UPDATE users SET ? WHERE id = ?', [{ name: req.body.name }, req.body]);",
      "await pool.execute('INSERT INTO users SET ?', [req.body]);",
      "await pool.query('UPDATE ?? SET ? WHERE id = ?', [req.body, { name: req.body.name }, 1]);",
    ],
  },
  {
    name: 'postgres.js',
    files: {
      'node_modules/postgres/index.d.ts': [
        'interface Sql { (strings: TemplateStringsArray, ...values: unknown[]): Promise<unknown>; (value: object, ...columns: string[]): unknown }',
        'declare function postgres(url?: string): Sql;',
        'export default postgres;',
      ].join('\n'),
    },
    preamble: "import postgres from 'postgres';\nconst sql = postgres();",
    reported: [
      'await sql`insert into users ${sql(req.body)}`;',
      'await sql`update users set ${sql(req.body)} where id = ${1}`;',
    ],
    clean: [
      "await sql`insert into users ${sql(req.body, 'name', 'email')}`;",
      'await sql`select * from users where id in ${sql(req.body)}`;',
    ],
  },
];

for (const { name, files, preamble, reported, clean } of cases) {
  test(`${name} writes of the whole request body are reported, also without installed types`, () => {
    const allFiles = { ...stubs.express, ...files };
    for (const body of reported) {
      const source = expressRoute(body, preamble);
      const findings = findingsOf(ruleId, source, allFiles);
      assert.equal(findings.length, 1, body);
      assert.ok(findings[0].contextualReason, body);
      assert.equal(lintWithoutTypes(source, allFiles).filter((finding) => finding.ruleId === ruleId).length, 1, body);
    }
  });

  test(`${name} field picks, schema parses and other shapes are clean`, () => {
    for (const body of clean) {
      const source = expressRoute(body, preamble);
      assert.equal(findingsOf(ruleId, source, { ...stubs.express, ...files }).length, 0, body);
    }
  });
}

test('a write call on a receiver from no known library is clean', () => {
  const source = expressRoute(
    [
      'await db.insert(users).values(req.body);',
      "await store.query('INSERT INTO users SET ?', [req.body]);",
      'await collection.insertOne(req.body);',
      'await sql`insert into users ${sql(req.body)}`;',
    ].join(' '),
    'declare const db: any; declare const users: object; declare const store: any; declare const collection: any; declare const sql: any;',
  );
  assert.equal(findingsOf(ruleId, source, stubs.express).length, 0);
});
