// SQL-text sinks for postgres.js, the SQLite clients, Kysely, MikroORM and Objection: request data in
// raw text is default, assembled text with no traced part is contextual, and tagged templates, bound
// values and statement handles are silent.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const sqlRules = new Set([
  'pg-dynamic-query-text',
  'sqlite-dynamic-query-text',
  'kysely-sql-raw-dynamic',
  'mikro-orm-dynamic-query-text',
  'knex-raw-dynamic-text',
  'typeorm-dynamic-query-text',
  'mysql-dynamic-query-text',
]);

const packages = {
  ...stubs.express,
  'node_modules/postgres/index.d.ts': [
    'export interface Sql { (template: TemplateStringsArray, ...values: unknown[]): Promise<unknown[]>;',
    '  unsafe(text: string, values?: unknown[]): Promise<unknown[]> }',
    'declare function postgres(url?: string): Sql; export default postgres;',
  ].join('\n'),
  'node_modules/better-sqlite3/index.d.ts': [
    'declare namespace Database { interface Statement { run(...values: unknown[]): unknown; get(...values: unknown[]): unknown; all(...values: unknown[]): unknown[] }',
    '  interface Database { prepare(text: string): Statement; exec(text: string): Database } }',
    'declare const Database: { new (file: string): Database.Database };',
    'export = Database;',
  ].join('\n'),
  'node_modules/sqlite3/index.d.ts': [
    'export declare class Statement { run(...values: unknown[]): this; get(...values: unknown[]): this; all(...values: unknown[]): this }',
    'export declare class Database { constructor(file: string); run(text: string, ...values: unknown[]): this;',
    '  get(text: string, ...values: unknown[]): this; all(text: string, ...values: unknown[]): this;',
    '  exec(text: string): this; prepare(text: string, ...values: unknown[]): Statement }',
  ].join('\n'),
  'node_modules/kysely/index.d.ts': [
    'export interface RawBuilder { readonly brand: unique symbol }',
    'export declare const sql: { (template: TemplateStringsArray, ...values: unknown[]): RawBuilder;',
    '  raw(text: string): RawBuilder; lit(value: unknown): RawBuilder; ref(name: string): RawBuilder;',
    '  id(...names: string[]): RawBuilder; table(name: string): RawBuilder };',
    'export declare class CompiledQuery { static raw(text: string, values?: unknown[]): CompiledQuery }',
  ].join('\n'),
  'node_modules/@mikro-orm/core/index.d.ts': [
    'export declare class QueryBuilder { where(cond: string | object, params?: unknown[]): this;',
    '  andWhere(cond: string | object, params?: unknown[]): this; execute(mode?: string): Promise<unknown> }',
    'export declare class Connection { execute(text: string, params?: unknown[]): Promise<unknown> }',
    'export declare class EntityManager { execute(text: string, params?: unknown[]): Promise<unknown>;',
    '  getConnection(): Connection; createQueryBuilder(entity: string): QueryBuilder }',
    'export declare function raw(text: string, params?: unknown[]): unknown;',
  ].join('\n'),
  'node_modules/objection/index.d.ts': [
    'export declare function raw(text: string, bindings?: unknown[]): unknown;',
    'export declare class Model { static raw(text: string, bindings?: unknown[]): unknown; static query(): any }',
  ].join('\n'),
};

function sqlFindings(source: string) {
  const { typed } = lintBothWays(source, packages);
  return typed
    .filter((finding: LocatedFinding) => sqlRules.has(finding.ruleId))
    .map((finding: LocatedFinding) => [finding.ruleId, finding.line, finding.contextualReason ? 'C' : 'D']);
}

function route(body: string[], preamble: string[]) {
  return [
    "import express from 'express';",
    ...preamble,
    'const app = express();',
    "app.get('/x', async (req, res) => {",
    ...body,
    '});',
  ].join('\n');
}

test('postgres.js unsafe with request text is reported; tagged templates and bound unsafe text are not', () => {
  const source = route(
    [
      'await sql.unsafe(`SELECT * FROM users ORDER BY ${req.query.sort}`);',
      "await sql.unsafe('SELECT * FROM users WHERE id = $1', [req.query.id]);",
      'await sql`SELECT * FROM users WHERE id = ${req.query.id}`;',
      'await other.unsafe(`SELECT ${req.query.sort}`);',
    ],
    ["import postgres from 'postgres';", "const sql = postgres('postgres://db');", 'declare const other: any;'],
  );
  assert.deepEqual(sqlFindings(source), [['pg-dynamic-query-text', 7, 'D']]);
  const { typed } = lintBothWays(source, packages);
  assert.match(typed.find(({ ruleId }) => ruleId === 'pg-dynamic-query-text')?.message ?? '', /postgres\.js/);
});

test('better-sqlite3 prepare and exec with request text are reported; statement values are not', () => {
  const source = route(
    [
      'db.prepare(`SELECT * FROM users WHERE name = ${req.query.name}`).all();',
      "db.prepare('SELECT * FROM users WHERE name = ?').all(req.query.name);",
      "db.exec('DELETE FROM t WHERE id = ' + req.params.id);",
      'statement.run(req.body.name);',
    ],
    [
      "import Database from 'better-sqlite3';",
      "const db = new Database('app.db');",
      "const statement = db.prepare('INSERT INTO t (name) VALUES (?)');",
    ],
  );
  assert.deepEqual(sqlFindings(source), [
    ['sqlite-dynamic-query-text', 7, 'D'],
    ['sqlite-dynamic-query-text', 9, 'D'],
  ]);
});

test('sqlite3 database methods with request text are reported; placeholders and statements are not', () => {
  const source = route(
    [
      'db.all(`SELECT * FROM users WHERE name = ${req.query.name}`, (error, rows) => res.json(rows));',
      "db.get('SELECT * FROM users WHERE id = ?', [req.query.id]);",
      'statement.get(req.query.id);',
    ],
    [
      "import sqlite3 from 'sqlite3';",
      "const db = new sqlite3.Database('app.db');",
      "const statement = db.prepare('SELECT * FROM users WHERE id = ?');",
    ],
  );
  assert.deepEqual(sqlFindings(source), [['sqlite-dynamic-query-text', 7, 'D']]);
});

test('assembled SQLite text with no traced part is contextual', () => {
  const source = [
    "import Database from 'better-sqlite3';",
    "const db = new Database('app.db');",
    'export function count(table: string) {',
    '  return db.prepare(`SELECT count(*) FROM ${table}`).get();',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [['sqlite-dynamic-query-text', 4, 'C']]);
});

test('Kysely sql.raw with request text and identifier helpers with request values are reported', () => {
  const source = route(
    [
      'sql.raw(`ORDER BY ${req.query.sort}`);',
      "sql.raw('ORDER BY created_at');",
      'sql`WHERE id = ${req.query.id}`;',
      'sql.ref(req.query.column as string);',
      'CompiledQuery.raw(`SELECT ${req.query.column}`);',
      "CompiledQuery.raw('SELECT * FROM t WHERE id = $1', [req.query.id]);",
      'local.raw(`ORDER BY ${req.query.sort}`);',
    ],
    ["import { sql, CompiledQuery } from 'kysely';", 'declare const local: { raw(text: string): void };'],
  );
  assert.deepEqual(sqlFindings(source), [
    ['kysely-sql-raw-dynamic', 6, 'D'],
    ['kysely-sql-raw-dynamic', 9, 'D'],
    ['kysely-sql-raw-dynamic', 10, 'D'],
  ]);
});

test('Kysely identifier helpers stay quiet without request data', () => {
  const source = [
    "import { sql } from 'kysely';",
    'export function column(table: string, name: string) {',
    '  return [sql.ref(`${table}.${name}`), sql.id(table), sql.raw(`ORDER BY ${name}`)];',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [['kysely-sql-raw-dynamic', 3, 'C']]);
});

test('MikroORM execute, raw and text conditions with request text are reported; bound forms are not', () => {
  const source = route(
    [
      'await em.execute(`SELECT * FROM users WHERE name = ${req.query.name}`);',
      "await em.execute('SELECT * FROM users WHERE name = ?', [req.query.name]);",
      "await em.getConnection().execute('SELECT * FROM t ORDER BY ' + req.query.sort);",
      'raw(`lower(${req.query.column})`);',
      "em.createQueryBuilder('User').where(`name = '${req.query.name}'`);",
      "em.createQueryBuilder('User').where('name = ?', [req.query.name]);",
      "em.createQueryBuilder('User').where({ name: req.query.name });",
      "await em.createQueryBuilder('User').execute('all');",
    ],
    ["import { EntityManager, raw } from '@mikro-orm/core';", 'declare const em: EntityManager;'],
  );
  assert.deepEqual(sqlFindings(source), [
    ['mikro-orm-dynamic-query-text', 6, 'D'],
    ['mikro-orm-dynamic-query-text', 8, 'D'],
    ['mikro-orm-dynamic-query-text', 9, 'D'],
    ['mikro-orm-dynamic-query-text', 10, 'D'],
  ]);
});

test('a query builder from another ORM does not become MikroORM', () => {
  const source = route(
    [
      "other.createQueryBuilder('User').where(`name = '${req.query.name}'`);",
      'other.execute(`SELECT ${req.query.a}`);',
    ],
    ['declare const other: any;'],
  );
  assert.deepEqual(sqlFindings(source), []);
});

test('Objection raw and Model.raw with request text are knex-raw-dynamic-text; bindings are not', () => {
  const source = route(
    [
      'raw(`lower(${req.query.column})`);',
      "raw('lower(??)', [req.query.column]);",
      "Model.raw('SELECT ' + req.query.column);",
    ],
    ["import { Model, raw } from 'objection';"],
  );
  assert.deepEqual(sqlFindings(source), [
    ['knex-raw-dynamic-text', 5, 'D'],
    ['knex-raw-dynamic-text', 7, 'D'],
  ]);
});

test('node:sqlite DatabaseSync text is reported; its statement values are not', () => {
  const source = route(
    [
      'db.exec(`DELETE FROM t WHERE id = ${req.params.id}`);',
      "db.prepare('SELECT * FROM t WHERE id = ?').get(req.params.id);",
      'statement.run(req.body.name);',
    ],
    [
      "import { DatabaseSync } from 'node:sqlite';",
      "const db = new DatabaseSync('app.db');",
      "const statement = db.prepare('INSERT INTO t (name) VALUES (?)');",
    ],
  );
  assert.deepEqual(sqlFindings(source), [['sqlite-dynamic-query-text', 7, 'D']]);
});

test('Objection orWhereRaw, andWhereRaw and orHavingRaw with request text are reported; bindings are not', () => {
  const source = route(
    [
      "Person.query().orWhereRaw(`name = '${req.query.name}'`);",
      "Person.query().andWhereRaw('name = ' + req.query.name);",
      'Person.query().orHavingRaw(`count(*) > ${req.query.min}`);',
      "Person.query().orWhereRaw('name = ?', [req.query.name]);",
    ],
    ["import { Model } from 'objection';", 'class Person extends Model {}'],
  );
  assert.deepEqual(sqlFindings(source), [
    ['knex-raw-dynamic-text', 6, 'D'],
    ['knex-raw-dynamic-text', 7, 'D'],
    ['knex-raw-dynamic-text', 8, 'D'],
  ]);
});
