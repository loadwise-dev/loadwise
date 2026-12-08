// mass-assignment shapes from review follow-ups: MongoDB update documents with spreads or field
// operators other than `$set`, `insertMany`, CommonJS clients, mysql options objects and `const`
// SQL, stored query builders, aliased postgres.js tables and a stored MikroORM `wrap()`.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf } from './exposure-helpers.js';
import { stubs } from './helpers.js';

const ruleId = 'mass-assignment';

const expressRoute = (body: string, preamble: string) =>
  `import express from 'express';\n${preamble}\ndeclare const schema: any;\nconst app = express();\napp.post('/items', async (req, res) => { ${body} });`;

const packages: Record<string, string> = {
  ...stubs.express,
  'node_modules/mongodb/index.d.ts': [
    'export declare class Collection { insertOne(doc: object): Promise<void>; insertMany(docs: object[]): Promise<void>;',
    '  updateOne(filter: object, update: object): Promise<void>; findOneAndUpdate(filter: object, update: object): Promise<void> }',
    'export declare class Db { collection(name: string): Collection }',
    'export declare class MongoClient { constructor(uri: string); db(name?: string): Db }',
  ].join('\n'),
  'node_modules/mongoose/index.d.ts': [
    'export interface Model<T> { insertMany(docs: object[]): Promise<unknown>;',
    '  updateOne(filter: object, update: object): Promise<unknown>; findByIdAndUpdate(id: string, update: object): Promise<unknown> }',
  ].join('\n'),
  'node_modules/knex/index.d.ts': [
    'interface Builder { insert(values: object): Builder; where(filter: object): Builder; update(values: object): Builder }',
    'interface Knex { (table: string): Builder }',
    'declare function knex(config: object): Knex;',
    'export = knex;',
  ].join('\n'),
  'node_modules/mysql2/promise/index.d.ts': [
    'export interface Pool { query(sql: string | object, values?: unknown): Promise<unknown> }',
    'export declare function createPool(config: object): Pool;',
  ].join('\n'),
  'node_modules/drizzle-orm/node-postgres/index.d.ts': [
    'export declare class PgInsertBuilder { values(values: object): Promise<void> }',
    'export declare class PgUpdateBuilder { set(values: object): { where(condition: unknown): Promise<void> } }',
    'export declare class NodePgDatabase { insert(table: object): PgInsertBuilder; update(table: object): PgUpdateBuilder }',
    'export declare function drizzle(client: unknown): NodePgDatabase;',
  ].join('\n'),
  'node_modules/kysely/index.d.ts': [
    'export declare class UpdateQueryBuilder { set(values: object): UpdateQueryBuilder; execute(): Promise<void> }',
    'export declare class Kysely<T> { constructor(config: object); updateTable(table: string): UpdateQueryBuilder }',
  ].join('\n'),
  'node_modules/postgres/index.d.ts': [
    'interface Sql { (strings: TemplateStringsArray, ...values: unknown[]): Promise<unknown>; (value: object, ...columns: string[]): unknown }',
    'declare function postgres(url?: string): Sql;',
    'export default postgres;',
  ].join('\n'),
  'node_modules/@mikro-orm/core/index.d.ts': [
    'export declare class EntityManager { fork(): EntityManager; assign<T>(entity: T, data: object): T }',
    'export declare function wrap<T>(entity: T): { assign(data: object): T };',
  ].join('\n'),
};

interface ShapeCase {
  name: string;
  preamble: string;
  reported: string[];
  clean: string[];
}

const cases: ShapeCase[] = [
  {
    name: 'MongoDB driver update documents and insertMany',
    preamble:
      "import { MongoClient } from 'mongodb';\nconst client = new MongoClient('mongodb://localhost');\nconst users = client.db().collection('users');",
    reported: [
      'await users.updateOne({ _id: 1 }, { ...req.body });',
      'await users.updateOne({ _id: 1 }, { $inc: req.body });',
      'await users.updateOne({ _id: 1 }, { $bit: req.body });',
      "await users.updateOne({ _id: 1 }, { ['$inc']: req.body });",
      'await users.findOneAndUpdate({ _id: 1 }, { $set: { updatedAt: 1 }, $unset: req.body });',
      'await users.insertMany(req.body);',
    ],
    clean: [
      'await users.updateOne({ _id: 1 }, { $inc: { visits: 1 } });',
      'await users.updateOne({ _id: 1 }, { $inc: req.body, $inc: { visits: 1 } });',
      'await users.updateOne({ _id: 1 }, { $set: { name: req.body.name }, ...{ $inc: { visits: 1 } } });',
      'await users.insertMany([{ name: req.body.name }]);',
    ],
  },
  {
    name: 'Mongoose update operators and insertMany',
    preamble: "import { Model } from 'mongoose';\ndeclare const User: Model<{ name: string }>;",
    reported: [
      'await User.updateOne({ _id: 1 }, { $set: req.body });',
      'await User.updateOne({ _id: 1 }, { $bit: req.body });',
      'await User.findByIdAndUpdate(req.params.id, { $inc: req.body });',
      'await User.updateOne({ _id: 1 }, { ...req.body });',
      'await User.insertMany(req.body);',
    ],
    clean: [
      'await User.updateOne({ _id: 1 }, { $set: { name: req.body.name }, $inc: { visits: 1 } });',
      'await User.insertMany([{ name: req.body.name }]);',
    ],
  },
  {
    name: 'CommonJS require() clients',
    preamble: [
      "const knex = require('knex')({ client: 'pg' });",
      "const mongodb = require('mongodb');",
      "const accounts = new mongodb.MongoClient('mongodb://localhost').db().collection('accounts');",
    ].join('\n'),
    reported: ["await knex('users').insert(req.body);", 'await accounts.insertOne(req.body);'],
    clean: [
      "await knex('users').insert({ name: req.body.name });",
      'await accounts.insertOne(schema.parse(req.body));',
    ],
  },
  {
    name: 'mysql2 options objects, const SQL and const values',
    preamble: [
      "import * as mysql from 'mysql2/promise';",
      'const pool = mysql.createPool({});',
      "const insertUser = 'INSERT INTO users SET ?';",
    ].join('\n'),
    reported: [
      "await pool.query({ sql: 'INSERT INTO users SET ?', values: [req.body] });",
      'await pool.query(insertUser, [req.body]);',
      "const values = [req.body, 1]; await pool.query('UPDATE users SET ? WHERE id = ?', values);",
      'const options = { sql: insertUser, values: [req.body] }; await pool.query(options);',
      "await pool.query('UPDATE ?? SET ? WHERE id = ?', [...['users'], req.body, 1]);",
      "await pool.query('UPDATE users SET /* columns */ ? WHERE id = ?', [req.body, 1]);",
      "await pool.query('INSERT INTO users SET -- columns\\n ?', [req.body]);",
      "await pool.query('UPDATE ?? SET /* diagnostic ? */ ? WHERE id = ?', ['users', 'label', req.body, 1]);",
      "await pool.query('INSERT INTO users (id) VALUES (?) ON DUPLICATE KEY UPDATE /* columns */ ?', [1, req.body]);",
    ],
    clean: [
      "await pool.query({ sql: 'INSERT INTO users SET ?', values: [{ name: req.body.name }] });",
      'await pool.query(insertUser, [schema.parse(req.body)]);',
      "await pool.query('UPDATE users SET ? WHERE id = ?', [...[{ name: req.body.name }], req.body]);",
      "await pool.query('UPDATE users SET /* columns */ ? WHERE id = ?', [{ name: req.body.name }, req.body]);",
      'await pool.query("SELECT \'SET ?\', ?", [req.body, 1]);',
      "await pool.query('SELECT 1 /* SET ? */, ?', [req.body, 1]);",
      "await pool.query('INSERT INTO users SET ??', [req.body]);",
    ],
  },
  {
    name: 'Drizzle and Kysely builders stored in a const',
    preamble: [
      "import { drizzle } from 'drizzle-orm/node-postgres';",
      "import { Kysely } from 'kysely';",
      'declare const pool: unknown; declare const users: object;',
      'const db = drizzle(pool);',
      'const kysely = new Kysely<object>({});',
    ].join('\n'),
    reported: [
      'const insert = db.insert(users); await insert.values(req.body);',
      "const update = kysely.updateTable('users'); await update.set(req.body).execute();",
    ],
    clean: [
      'const insert = db.insert(users); await insert.values({ name: req.body.name });',
      "const update = kysely.updateTable('users'); await update.set(schema.parse(req.body)).execute();",
    ],
  },
  {
    name: 'postgres.js tables with an alias',
    preamble: "import postgres from 'postgres';\nconst sql = postgres();",
    reported: [
      'await sql`update users u set ${sql(req.body)} where u.id = ${1}`;',
      'await sql`update users as u set ${sql(req.body)}`;',
      'await sql`insert into users as u ${sql(req.body)}`;',
    ],
    clean: [
      "await sql`update users u set ${sql(req.body, 'name')} where u.id = ${1}`;",
      'await sql`select * from users u where u.id in ${sql(req.body)}`;',
    ],
  },
  {
    name: 'MikroORM wrap() stored in a const',
    preamble: [
      "import { EntityManager, wrap } from '@mikro-orm/core';",
      'class User { name = "" }',
      'declare const em: EntityManager; declare const user: User;',
    ].join('\n'),
    reported: [
      'const wrapped = wrap(user); wrapped.assign(req.body);',
      'const forked = em.fork(); forked.assign(user, req.body);',
    ],
    clean: ['const wrapped = wrap(user); wrapped.assign({ name: req.body.name });'],
  },
];

for (const { name, preamble, reported, clean } of cases) {
  test(`${name}: writes of the whole request body are reported once`, () => {
    for (const body of reported) {
      const findings = findingsOf(ruleId, expressRoute(body, preamble), packages);
      assert.equal(findings.length, 1, body);
    }
  });

  test(`${name}: field picks, schema parses and code-built documents are clean`, () => {
    for (const body of clean) assert.equal(findingsOf(ruleId, expressRoute(body, preamble), packages).length, 0, body);
  });
}
