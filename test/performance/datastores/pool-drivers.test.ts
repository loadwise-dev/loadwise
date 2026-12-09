import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from '../helpers.js';

const files = {
  'node_modules/ioredis/index.d.ts':
    'export default class Redis { constructor(url?: string) } export { Redis }; export declare class Cluster { constructor(nodes: string[]) }',
  'node_modules/mysql2/index.d.ts':
    'export interface Pool {} export declare function createPool(config: object): Pool; export declare function createConnection(config: object): {};',
  'node_modules/mysql2/promise.d.ts':
    'export interface Pool {} export declare function createPool(config: object): Pool;',
  'node_modules/postgres/index.d.ts':
    'declare function postgres(url?: string): { end(): Promise<void> }; export default postgres;',
  'node_modules/knex/index.d.ts':
    'export interface Knex {} export declare function knex(config: object): Knex; export default knex;',
  'node_modules/sequelize/index.d.ts': 'export declare class Sequelize { constructor(url: string) }',
  'node_modules/typeorm/index.d.ts':
    'export declare class DataSource { constructor(options: object); initialize(): Promise<DataSource> }',
  'node_modules/drizzle-orm/node-postgres/index.d.ts':
    'export declare function drizzle(config: string | object, options?: object): { $client: unknown };',
  'node_modules/mongoose/index.d.ts':
    'declare const mongoose: { createConnection(uri: string): object }; export default mongoose; export declare function createConnection(uri: string): object;',
  'node_modules/better-sqlite3/index.d.ts': 'declare class Database { constructor(file: string) } export = Database;',
  'node_modules/@mikro-orm/postgresql/index.d.ts':
    'export declare class MikroORM { static init(options: object): Promise<MikroORM> }',
  'node_modules/@types/express/index.d.ts': 'export interface Router { get(path: string, handle: () => void): void }',
};

const imports = [
  "import Redis, { Cluster } from 'ioredis';",
  "import * as mysql from 'mysql2/promise';",
  "import { createConnection as connectMysql } from 'mysql2';",
  "import postgres from 'postgres';",
  "import { knex } from 'knex';",
  "import { Sequelize } from 'sequelize';",
  "import { DataSource } from 'typeorm';",
  "import { drizzle } from 'drizzle-orm/node-postgres';",
  "import mongoose from 'mongoose';",
  "import Database from 'better-sqlite3';",
  "import { MikroORM } from '@mikro-orm/postgresql';",
  "import type { Router } from 'express';",
  'declare const router: Router, url: string;',
];

function poolFindings(body: string[]): number[] {
  return lint([...imports, ...body].join('\n'), files)
    .filter(({ ruleId }) => ruleId === 'pool-created-per-request-or-item')
    .map(({ line }) => Number(line) - imports.length);
}

test('reports database clients and pools from each supported library on a repeated path', () => {
  assert.deepEqual(
    poolFindings([
      'for (const id of [1, 2]) { new Redis(url); }',
      "router.get('/c', () => new Cluster([url]));",
      'for (const id of [1, 2]) { mysql.createPool({}); }',
      "router.get('/m', () => connectMysql({}));",
      'for (const id of [1, 2]) { postgres(url); }',
      "router.get('/k', () => knex({ client: 'pg' }));",
      'for (const id of [1, 2]) { new Sequelize(url); }',
      "router.get('/t', () => new DataSource({}).initialize());",
      'for (const id of [1, 2]) { drizzle(url); }',
      "router.get('/d', () => drizzle({ connection: url }));",
      "router.get('/g', () => mongoose.createConnection(url));",
      "for (const file of ['a.db', 'b.db']) { new Database(file); }",
      "router.get('/o', async () => MikroORM.init({}));",
    ]),
    [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13],
  );
});

test('shared clients, memoized factories and drizzle over an existing pool stay quiet', () => {
  assert.deepEqual(
    poolFindings([
      'const redis = new Redis(url);',
      'const sql = postgres(url);',
      'const pool = mysql.createPool({});',
      'let orm: MikroORM | undefined;',
      'let db: Sequelize | undefined;',
      "router.get('/a', async () => { orm ??= await MikroORM.init({}); });",
      "router.get('/b', () => { if (!db) db = new Sequelize(url); });",
      "router.get('/c', () => drizzle(pool));",
      "router.get('/d', () => drizzle({ client: pool }));",
    ]),
    [],
  );
});

test('a local class or factory named like a driver export stays quiet', () => {
  const source = [
    "import 'ioredis';",
    "import 'knex';",
    'class Redis { constructor(url: string) {} }',
    'function knex(config: object) { return config; }',
    "for (const url of ['a', 'b']) { new Redis(url); knex({}); }",
  ].join('\n');
  assert.deepEqual(lint(source, files), []);
});
