// Operator injection beyond Mongoose and the MongoDB driver: MikroORM and TypeORM Mongo filters
// under `nosql-operator-injection`, Prisma `where` values under `prisma-operator-injection`, and
// `mysql`/`mysql2` object placeholders under `mysql-object-placeholder-injection`. Coerced, typed
// and code-built values stay quiet.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const mikroOrm = {
  'node_modules/@mikro-orm/core/index.d.ts': [
    'export declare class EntityManager { find(entity: unknown, where: object): Promise<unknown[]>;',
    '  findOne(entity: unknown, where: object): Promise<unknown>; nativeDelete(entity: unknown, where: object): Promise<number> }',
    'export declare class EntityRepository<T> { find(where: object): Promise<T[]>; findOne(where: object): Promise<T | null>;',
    '  count(where: object): Promise<number> }',
  ].join('\n'),
};
const typeorm = {
  'node_modules/typeorm/index.d.ts': [
    'export declare class MongoRepository<T> { find(options?: object): Promise<T[]>; findOneBy(where: object): Promise<T | null>;',
    '  deleteMany(query: object): Promise<unknown> }',
    'export declare class Repository<T> { find(options?: object): Promise<T[]>; findOneBy(where: object): Promise<T | null> }',
  ].join('\n'),
};
const prisma = {
  'node_modules/@prisma/client/index.d.ts': [
    'export interface UserDelegate { findFirst(args: object): Promise<unknown>; findMany(args: object): Promise<unknown[]>;',
    '  findUnique(args: object): Promise<unknown>; count(args: object): Promise<number>; deleteMany(args: object): Promise<unknown> }',
    'export declare class PrismaClient { user: UserDelegate }',
    'export namespace Prisma { export interface UserDelegate { findMany(args: object): Promise<unknown[]> } }',
  ].join('\n'),
};
const mysql = {
  'node_modules/mysql2/promise.d.ts': [
    'export interface Pool { query(sql: string | object, values?: unknown): Promise<unknown>;',
    '  execute(sql: string, values?: unknown): Promise<unknown> }',
    'export declare function createPool(options: object): Pool;',
  ].join('\n'),
};
const packages = { ...stubs.express, ...mikroOrm, ...typeorm, ...prisma, ...mysql };

function route(imports: string[], ...body: string[]) {
  return [
    "import express from 'express';",
    ...imports,
    'const app = express();',
    "app.post('/login', async (req, res) => {",
    ...body,
    '});',
  ].join('\n');
}

// [line, ruleId] for every finding of the three rules, in source order.
function findings(source: string) {
  const ruleIds = new Set([
    'nosql-operator-injection',
    'prisma-operator-injection',
    'mysql-object-placeholder-injection',
  ]);
  return lintBothWays(source, packages)
    .typed.filter((finding: LocatedFinding) => ruleIds.has(finding.ruleId))
    .map((finding: LocatedFinding) => [finding.line, finding.ruleId]);
}

test('Prisma query options from a request can supply a filter unless where is overridden', () => {
  const source = route(
    ["import { PrismaClient, Prisma } from '@prisma/client';", 'const prisma = new PrismaClient();'],
    'await prisma.user.findMany(req.body);',
    'await prisma.user.findMany({ ...req.body });',
    'function list(users: Prisma.UserDelegate) { return users.findMany({ where: { email: req.body.email } }); }',
    'await prisma.user.findMany({ ...req.body, where: { active: true } });',
    'const paging = { take: req.body.take }; await prisma.user.findMany({ ...paging });',
    'function local(users: { findMany(options: object): void }) { users.findMany(req.body); }',
  );
  assert.deepEqual(
    findings(source),
    [6, 7, 8].map((line) => [line, 'prisma-operator-injection']),
  );
});

test('MikroORM entity manager and repository filters with request values are reported, coerced values are not', () => {
  const source = route(
    [
      "import { EntityManager, EntityRepository } from '@mikro-orm/core';",
      'declare const em: EntityManager;',
      'declare const users: EntityRepository<unknown>;',
      'class User {}',
    ],
    'await em.findOne(User, { email: req.body.email });',
    'await users.find({ token: req.body.token });',
    'await em.nativeDelete(User, req.body);',
    'await em.findOne(User, { email: String(req.body.email) });',
    'await users.count({ token: { $eq: req.body.token } });',
    'await users.find({ id: req.params.id });',
  );
  assert.deepEqual(findings(source), [
    [8, 'nosql-operator-injection'],
    [9, 'nosql-operator-injection'],
    [10, 'nosql-operator-injection'],
  ]);
});

test('TypeORM MongoRepository filters and find-option where are reported, SQL repositories are not', () => {
  const source = route(
    [
      "import { MongoRepository, Repository } from 'typeorm';",
      'declare const sessions: MongoRepository<unknown>;',
      'declare const accounts: Repository<unknown>;',
    ],
    'await sessions.findOneBy({ token: req.body.token });',
    'await sessions.find({ where: { owner: req.body.owner } });',
    'await sessions.deleteMany({ token: `${req.body.token}` });',
    'await accounts.findOneBy({ token: req.body.token });',
  );
  assert.deepEqual(findings(source), [
    [7, 'nosql-operator-injection'],
    [8, 'nosql-operator-injection'],
  ]);
});

test('Prisma where values that can be objects are reported; coerced, checked, code-built and unique lookups are not', () => {
  const source = route(
    ["import { PrismaClient } from '@prisma/client';", 'const prisma = new PrismaClient();'],
    'await prisma.user.findFirst({ where: { resetToken: req.body.token } });',
    'await prisma.user.findMany({ where: { OR: [{ email: req.body.email }] } });',
    'await prisma.user.count({ where: req.body });',
    'await prisma.user.findFirst({ where: { resetToken: String(req.body.token) } });',
    'await prisma.user.findFirst({ where: { resetToken: { equals: req.body.token } } });',
    'await prisma.user.findUnique({ where: { email: req.body.email } });',
    'await prisma.user.deleteMany({ where: { id: req.params.id } });',
    "if (typeof req.body.token === 'string') await prisma.user.findFirst({ where: { resetToken: req.body.token } });",
  );
  assert.deepEqual(findings(source), [
    [6, 'prisma-operator-injection'],
    [7, 'prisma-operator-injection'],
    [8, 'prisma-operator-injection'],
  ]);
});

test('a Prisma-shaped call on an unknown client is silent', () => {
  const source = route(
    ['declare const prisma: any;'],
    'await prisma.user.findFirst({ where: { token: req.body.token } });',
  );
  assert.deepEqual(findings(source), []);
});

test('TypeORM Mongo spreads can override where unless the final predicate is explicit', () => {
  const source = route(
    ["import { MongoRepository } from 'typeorm';", 'declare const sessions: MongoRepository<unknown>;'],
    'await sessions.find({ take: 10, ...req.body });',
    "await sessions.find({ take: 10, ...req.body, where: { owner: 'fixed' } });",
  );
  assert.deepEqual(findings(source), [[6, 'nosql-operator-injection']]);
});

test('MySQL binding checks later alternatives after a fixed object literal', () => {
  const source = route(
    ["import * as mysql from 'mysql2/promise';", "const pool = mysql.createPool({ host: 'db' });"],
    "await pool.query('SELECT id FROM users WHERE token = ?', [flag ? {} : req.body.token]);",
  );
  assert.deepEqual(findings(source), [[6, 'mysql-object-placeholder-injection']]);
});

test('mysql2 query() binding a request object to ? is reported; execute, SET, ?? and coerced values are not', () => {
  const source = route(
    ["import * as mysql from 'mysql2/promise';", "const pool = mysql.createPool({ host: 'db' });"],
    "await pool.query('SELECT id FROM users WHERE email = ? AND password = ?', [req.body.email, req.body.password]);",
    "await pool.query({ sql: 'SELECT id FROM users WHERE token = ?', values: [req.body.token] });",
    "await pool.query('SELECT id FROM users WHERE token = ?', req.body.token);",
    "await pool.execute('SELECT id FROM users WHERE token = ?', [req.body.token]);",
    "await pool.query('UPDATE users SET ? WHERE id = 1', [req.body]);",
    "await pool.query('SELECT ?? FROM users WHERE id = ?', [req.body.column, req.params.id]);",
    "await pool.query('SELECT id FROM users WHERE token = ?', [String(req.body.token)]);",
  );
  assert.deepEqual(findings(source), [
    [6, 'mysql-object-placeholder-injection'],
    [6, 'mysql-object-placeholder-injection'],
    [7, 'mysql-object-placeholder-injection'],
    [8, 'mysql-object-placeholder-injection'],
  ]);
});

test('a mysql2 pool created with stringifyObjects is silent', () => {
  const source = route(
    [
      "import * as mysql from 'mysql2/promise';",
      "const pool = mysql.createPool({ host: 'db', stringifyObjects: true });",
    ],
    "await pool.query('SELECT id FROM users WHERE token = ?', [req.body.token]);",
  );
  assert.deepEqual(findings(source), []);
});

test('an early exit on typeof !== "string" clears the value for the query after it', () => {
  const source = route(
    ["import * as mysql from 'mysql2/promise';", "const pool = mysql.createPool({ host: 'db' });"],
    "if (typeof req.body.token !== 'string') return res.send('bad');",
    "await pool.query('SELECT id FROM users WHERE token = ?', [req.body.token]);",
    "await pool.query('SELECT id FROM users WHERE email = ?', [req.body.email]);",
  );
  assert.deepEqual(findings(source), [[8, 'mysql-object-placeholder-injection']]);
});

test('review follow-ups: TypeORM find options, a commented SET ?, const pool options and a nested Prisma where', () => {
  const source = route(
    [
      "import { MongoRepository } from 'typeorm';",
      "import { PrismaClient } from '@prisma/client';",
      "import * as mysql from 'mysql2/promise';",
      'declare const sessions: MongoRepository<unknown>;',
      'const prisma = new PrismaClient();',
      "const options = { host: 'db', stringifyObjects: true };",
      'const safePool = mysql.createPool(options);',
      "const pool = mysql.createPool({ host: 'db' });",
    ],
    'await sessions.find({ order: req.body.order, take: 10 });',
    "await pool.query('UPDATE users SET /* columns */ ? WHERE id = 1', [req.body.profile]);",
    "await safePool.query('SELECT id FROM users WHERE token = ?', [req.body.token]);",
    'await prisma.user.findMany({ where: req.body.filter });',
  );
  assert.deepEqual(findings(source), [[15, 'prisma-operator-injection']]);
});

test('a quoted stringifyObjects key and positional values that replace options.values are honoured', () => {
  const source = route(
    [
      "import * as mysql from 'mysql2/promise';",
      "const safePool = mysql.createPool({ 'stringifyObjects': true });",
      "const pool = mysql.createPool({ host: 'db' });",
    ],
    "await safePool.query('SELECT id FROM users WHERE token = ?', [req.body.token]);",
    "await pool.query({ sql: 'SELECT id FROM users WHERE token = ?', values: [req.body.token] }, [String(req.body.token)]);",
    "await pool.query({ sql: 'SELECT id FROM users WHERE token = ?' }, [req.body.token]);",
  );
  assert.deepEqual(findings(source), [[9, 'mysql-object-placeholder-injection']]);
});

test('TypeORM Mongo find options held in a local const are read through where only', () => {
  const source = route(
    ["import { MongoRepository } from 'typeorm';", 'declare const sessions: MongoRepository<unknown>;'],
    'const sorted = { order: req.body.order, take: 10 };',
    'await sessions.find(sorted);',
    'const filtered = { where: { owner: req.body.owner } };',
    'await sessions.find(filtered);',
  );
  assert.deepEqual(findings(source), [[8, 'nosql-operator-injection']]);
});
