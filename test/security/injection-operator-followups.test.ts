// Operator-injection shapes from review follow-ups: Prisma options, aggregates, saved delegates,
// relation filters and later `where` writes; mysql bindings around spreads, request-supplied
// binding arrays, spreads into bound objects, `const` options and overridden `stringifyObjects`;
// TypeORM Mongo `where` shapes and a value assigned again after its `typeof` check.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const packages: Record<string, string> = {
  ...stubs.express,
  'node_modules/@prisma/client/index.d.ts': [
    'export interface UserDelegate { findFirst(args: object): Promise<unknown>; findMany(args?: object): Promise<unknown[]>;',
    '  aggregate(args: object): Promise<unknown>; groupBy(args: object): Promise<unknown>; count(args?: object): Promise<number> }',
    'export declare class PrismaClient { user: UserDelegate }',
  ].join('\n'),
  'node_modules/mysql2/promise.d.ts': [
    'export interface Pool { query(sql: string | object, values?: unknown): Promise<unknown> }',
    'export declare function createPool(options: object): Pool;',
  ].join('\n'),
  'node_modules/typeorm/index.d.ts': [
    'export declare class MongoRepository<T> { find(options?: object): Promise<T[]>; findOne(options?: object): Promise<T | null> }',
  ].join('\n'),
};

const ruleIds = new Set([
  'nosql-operator-injection',
  'prisma-operator-injection',
  'mysql-object-placeholder-injection',
]);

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

// [line, column, ruleId] for every finding of the three rules, in source order.
function findings(source: string) {
  return lintBothWays(source, packages)
    .typed.filter((finding: LocatedFinding) => ruleIds.has(finding.ruleId))
    .map((finding: LocatedFinding) => [finding.line, finding.column, finding.ruleId]);
}

function lines(source: string) {
  return findings(source).map(([line, , ruleId]) => [line, ruleId]);
}

const prismaImports = ["import { PrismaClient } from '@prisma/client';", 'const prisma = new PrismaClient();'];
const mysqlImports = ["import * as mysql from 'mysql2/promise';", "const pool = mysql.createPool({ host: 'db' });"];

test('Prisma aggregate and groupBy check explicit filters and request options can supply where', () => {
  const source = route(
    prismaImports,
    'await prisma.user.aggregate({ where: { resetToken: req.body.token }, _count: true });',
    "await prisma.user.groupBy({ by: ['role'], where: { email: req.body.email } });",
    'await prisma.user.findMany(req.body);',
    'await prisma.user.findFirst({ ...req.body });',
    'await prisma.user.aggregate({ where: { resetToken: String(req.body.token) }, _count: true });',
    "await prisma.user.findMany({ take: 10, orderBy: { name: 'asc' } });",
  );
  assert.deepEqual(lines(source), [
    [6, 'prisma-operator-injection'],
    [7, 'prisma-operator-injection'],
    [8, 'prisma-operator-injection'],
    [9, 'prisma-operator-injection'],
  ]);
});

test('Prisma saved delegates, aliased and spread AND/OR arrays and later where writes are reported', () => {
  const source = route(
    prismaImports,
    'const users = prisma.user;',
    'await users.findFirst({ where: { resetToken: req.body.token } });',
    'const conditions = [{ email: req.body.email }];',
    'await prisma.user.findMany({ where: { OR: conditions } });',
    'await prisma.user.findMany({ where: { AND: [...req.body.filters] } });',
    'const where: Record<string, unknown> = {};',
    'where.resetToken = req.body.token;',
    'await prisma.user.findFirst({ where });',
    "const safe = [{ email: String(req.body.email) }, { role: 'admin' }];",
    'await prisma.user.findMany({ where: { OR: safe } });',
  );
  assert.deepEqual(lines(source), [
    [7, 'prisma-operator-injection'],
    [8, 'prisma-operator-injection'],
    [10, 'prisma-operator-injection'],
    [12, 'prisma-operator-injection'],
  ]);
});

test('Prisma relation filters are checked as nested where objects; scalar operators stay quiet', () => {
  const source = route(
    prismaImports,
    'await prisma.user.findFirst({ where: { profile: { resetToken: req.body.token } } });',
    'await prisma.user.findMany({ where: { posts: { some: { secret: req.body.secret } } } });',
    'await prisma.user.findMany({ where: { profile: { is: { email: req.body.email } } } });',
    "await prisma.user.findMany({ where: { name: { contains: req.body.q, mode: 'insensitive' } } });",
    'await prisma.user.findMany({ where: { tags: { has: req.body.tag } } });',
    "await prisma.user.findMany({ where: { meta: { path: ['a'], equals: req.body.value } } });",
    'await prisma.user.findMany({ where: { posts: { some: { secret: String(req.body.secret) } } } });',
  );
  assert.deepEqual(lines(source), [
    [6, 'prisma-operator-injection'],
    [7, 'prisma-operator-injection'],
    [8, 'prisma-operator-injection'],
  ]);
});

test('Prisma considers the effective where and writes that precede each query', () => {
  const earlierQuery = route(
    prismaImports,
    'const where: Record<string, unknown> = {};',
    'const options = { where };',
    'await prisma.user.findMany(options);',
    'where.email = req.body.email;',
  );
  assert.deepEqual(lines(earlierQuery), []);
  const source = route(
    prismaImports,
    'const where: Record<string, unknown> = {};',
    'const options = { where };',
    'await prisma.user.findMany(options);',
    'where.email = req.body.email;',
    'await prisma.user.findMany(options);',
    'await prisma.user.findMany({ where: { email: req.body.email }, where: { email: String(req.body.email) } });',
  );
  assert.deepEqual(lines(source), [[9, 'prisma-operator-injection']]);
});

test('Prisma keeps current filter writes and retains conditional alternatives', () => {
  const source = route(
    prismaImports,
    'const normalized: Record<string, unknown> = { category: req.body.category };',
    'normalized.category = req.body.category;',
    'normalized.category = String(req.body.category);',
    'await prisma.user.findMany({ where: normalized });',
    'const conditional: Record<string, unknown> = {};',
    'conditional.category = req.body.category;',
    'if (req.body.normalize) conditional.category = String(req.body.category);',
    'await prisma.user.findMany({ where: conditional });',
    'const current: Record<string, unknown> = { category: "stationery" };',
    'current.category = req.body.category;',
    'await prisma.user.findMany({ where: current });',
    'const separate: Record<string, unknown> = { category: req.body.category };',
    'if (req.body.normalize) separate.category = String(req.body.category);',
    'else await prisma.user.findMany({ where: separate });',
  );
  assert.deepEqual(lines(source), [
    [11, 'prisma-operator-injection'],
    [15, 'prisma-operator-injection'],
    [17, 'prisma-operator-injection'],
  ]);
});

test('Prisma checks computed names in explicit where filters', () => {
  const source = route(
    prismaImports,
    "await prisma.user.findFirst({ ['where']: { ['profile']: { ['is']: { email: req.body.email } } } });",
  );
  assert.deepEqual(lines(source), [[6, 'prisma-operator-injection']]);
});

test('Prisma inspects authored logical spreads at field level', () => {
  const source = route(
    prismaImports,
    'const filters = [{ category: { equals: req.body.category } }];',
    'await prisma.user.findMany({ where: { AND: [...filters] } });',
    'await prisma.user.findMany({ where: { AND: [...[{ category: { equals: req.body.category } }]] } });',
    'const direct = [{ category: req.body.category }];',
    'await prisma.user.findMany({ where: { AND: [...direct] } });',
    'await prisma.user.findMany({ where: { AND: [...req.body.filters] } });',
  );
  assert.deepEqual(lines(source), [
    [9, 'prisma-operator-injection'],
    [11, 'prisma-operator-injection'],
  ]);
});

test('Prisma can inspect a shared local filter again on a separate branch', () => {
  const source = route(
    prismaImports,
    'const shared = { profile: { category: req.body.category } };',
    'const deep = { team: { some: { group: { some: { member: { some: { posts: { some: shared } } } } } } } };',
    'await prisma.user.findMany({ where: { OR: [deep, shared, { status: req.body.status }] } });',
  );
  assert.deepEqual(lines(source), [
    [6, 'prisma-operator-injection'],
    [8, 'prisma-operator-injection'],
  ]);
});

test('mysql2 bindings after a spread, request binding arrays and request keys spread into a bound object are reported', () => {
  const source = route(
    mysqlImports,
    "await pool.query('SELECT id FROM users WHERE tenant = ? AND token = ?', [...[1], req.body.token]);",
    "await pool.query('SELECT id FROM users WHERE email = ? AND password = ?', req.body.values);",
    "await pool.query('SELECT id FROM users WHERE ?', [{ ...req.body }]);",
    "const lookup = { sql: 'SELECT id FROM users WHERE token = ?', values: [req.body.token] };",
    'await pool.query(lookup);',
    "await pool.query('SELECT id FROM users WHERE tenant = ? AND token = ?', [...[req.body.token], 1]);",
    "await pool.query('SELECT id FROM users WHERE ?', [{ token: req.body.token }]);",
    "await pool.query('UPDATE users SET -- columns\\n ? WHERE id = 1', [req.body.profile]);",
    "await pool.query('UPDATE users SET # columns\\n ? WHERE id = 1', [req.body.profile]);",
  );
  assert.deepEqual(findings(source), [
    [6, 82, 'mysql-object-placeholder-injection'],
    [7, 75, 'mysql-object-placeholder-injection'],
    [8, 51, 'mysql-object-placeholder-injection'],
    [9, 72, 'mysql-object-placeholder-injection'],
    [11, 78, 'mysql-object-placeholder-injection'],
  ]);
});

test('the two bindings of one query are told apart by column', () => {
  const source = route(
    mysqlImports,
    "await pool.query('SELECT id FROM users WHERE email = ? AND password = ?', [req.body.email, req.body.password]);",
  );
  assert.deepEqual(findings(source), [
    [6, 76, 'mysql-object-placeholder-injection'],
    [6, 92, 'mysql-object-placeholder-injection'],
  ]);
});

test('a stringifyObjects flag that a spread or a later write can turn off is not trusted', () => {
  const source = route(
    [
      "import * as mysql from 'mysql2/promise';",
      'declare const overrides: object;',
      'const spreadPool = mysql.createPool({ stringifyObjects: true, ...overrides });',
      'const options = { stringifyObjects: true };',
      'options.stringifyObjects = false;',
      'const writtenPool = mysql.createPool(options);',
      'const safePool = mysql.createPool({ ...overrides, stringifyObjects: true });',
    ],
    "await spreadPool.query('SELECT id FROM users WHERE token = ?', [req.body.token]);",
    "await writtenPool.query('SELECT id FROM users WHERE token = ?', [req.body.token]);",
    "await safePool.query('SELECT id FROM users WHERE token = ?', [req.body.token]);",
  );
  assert.deepEqual(lines(source), [
    [11, 'mysql-object-placeholder-injection'],
    [12, 'mysql-object-placeholder-injection'],
  ]);
});

test('TypeORM Mongo uses shorthand, quoted and explicit logical filters', () => {
  const source = route(
    ["import { MongoRepository } from 'typeorm';", 'declare const sessions: MongoRepository<unknown>;'],
    'const where = { token: req.body.token };',
    'await sessions.find({ where, take: 1 });',
    "await sessions.findOne({ 'where': { owner: req.body.owner } });",
    'await sessions.find({ where: [{ owner: req.body.owner }] });',
    "await sessions.find({ 'order': req.body.order, take: 10 });",
    'await sessions.find({ where: { $or: [{ owner: req.body.owner }] } });',
  );
  assert.deepEqual(lines(source), [
    [6, 'nosql-operator-injection'],
    [8, 'nosql-operator-injection'],
    [11, 'nosql-operator-injection'],
  ]);
});

test('TypeORM Mongo preserves optional object options and checks unrelated filter fields', () => {
  const source = route(
    ["import { MongoRepository } from 'typeorm';", 'declare const inventory: MongoRepository<unknown>;'],
    'const order = req.body.order as Record<string, unknown> | undefined;',
    'await inventory.find({ order });',
    'await inventory.find({ order, category: req.body.category });',
    'await inventory.find({ take: req.body.count as Record<string, unknown> | undefined });',
  );
  const findingLines = lines(source).map(([line]) => line);
  assert.ok(!findingLines.includes(7));
  assert.ok(findingLines.includes(8));
  assert.ok(findingLines.includes(9));
});

test('TypeORM Mongo accepts order option or scalar alternatives without hiding other fields', () => {
  const source = route(
    ["import { MongoRepository } from 'typeorm';", 'declare const inventory: MongoRepository<unknown>;'],
    'const order = req.body.order as Record<string, unknown> | string;',
    'await inventory.find({ order });',
    'await inventory.find({',
    '  order,',
    '  category: req.body.category,',
    '});',
    'const options = { order };',
    'await inventory.find(options);',
    'await inventory.find({ order, where: { category: req.body.category } });',
  );
  assert.deepEqual(lines(source), [
    [10, 'nosql-operator-injection'],
    [14, 'nosql-operator-injection'],
  ]);
});

test('TypeORM Mongo distinguishes general object options from the where filter', () => {
  const source = route(
    ["import { MongoRepository } from 'typeorm';", 'declare const inventory: MongoRepository<unknown>;'],
    'const select = req.body.select as Record<string, unknown> | string;',
    'await inventory.find({ select });',
    'await inventory.find({',
    '  select,',
    '  category: req.body.category,',
    '});',
    'const where = req.body.criteria as Record<string, unknown> | string;',
    'await inventory.find({ where });',
  );
  assert.deepEqual(lines(source), [
    [10, 'nosql-operator-injection'],
    [13, 'nosql-operator-injection'],
  ]);
});

test('mysql2 uses the effective stringifyObjects flag when an options object is updated', () => {
  const source = route(
    [
      "import * as mysql from 'mysql2/promise';",
      "const computedPool = mysql.createPool({ stringifyObjects: true, ['stringifyObjects']: false });",
      'const mutable = { stringifyObjects: true };',
      'Object.assign(mutable, { stringifyObjects: false });',
      'const mutatedPool = mysql.createPool(mutable);',
    ],
    "await computedPool.query('SELECT id FROM users WHERE email = ?', [req.body.email]);",
    "await mutatedPool.query('SELECT id FROM users WHERE email = ?', [req.body.email]);",
  );
  assert.deepEqual(lines(source), [
    [9, 'mysql-object-placeholder-injection'],
    [10, 'mysql-object-placeholder-injection'],
  ]);
});

test('mysql2 resolves static computed keys, duplicate values and literal spreads in SQL options', () => {
  const source = route(
    mysqlImports,
    "await pool.query({ sql: 'SELECT id FROM users WHERE email = ?', ['values']: [req.body.email], values: ['fixed'] });",
    "await pool.query({ sql: 'SELECT id FROM users WHERE email = ?', values: [req.body.email], ...{ values: ['fixed'] } });",
    "await pool.query({ sql: 'SELECT id FROM users WHERE email = ?', values: ['fixed'], ...{ values: [req.body.email] } });",
  );
  assert.deepEqual(lines(source), [[8, 'mysql-object-placeholder-injection']]);
});

test('a value assigned again after its typeof check is not treated as checked', () => {
  const source = route(
    mysqlImports,
    'let token = req.body.token;',
    "if (typeof token === 'string') {",
    '  token = req.body.other;',
    "  await pool.query('SELECT id FROM users WHERE token = ?', [token]);",
    '}',
    'let email = req.body.email;',
    "if (typeof email === 'string') await pool.query('SELECT id FROM users WHERE email = ?', [email]);",
  );
  assert.deepEqual(lines(source), [[9, 'mysql-object-placeholder-injection']]);
});
