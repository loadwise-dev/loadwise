// The six SQL-text rules: request data reaching SQL text is default, assembled text with no traced
// part is contextual, and constant fragments, bound values, number-like values and allowlisted
// identifiers are silent.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, lintWithoutTypes, sourceFileNamed, stubs } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import type { LocatedFinding } from '../types/security.js';

const sqlRules = new Set([
  'prisma-raw-unsafe-dynamic',
  'typeorm-dynamic-query-text',
  'knex-raw-dynamic-text',
  'mysql-dynamic-query-text',
  'sequelize-dynamic-query-text',
  'drizzle-sql-raw-dynamic',
]);

const packages = {
  ...stubs.express,
  ...stubs.nest,
  ...stubs.typeorm,
  'node_modules/knex/index.d.ts': [
    'export interface Knex { raw(text: string, bindings?: unknown[]): unknown; (table: string): QueryBuilder }',
    'export interface QueryBuilder { whereRaw(text: string, bindings?: unknown[]): QueryBuilder }',
    'export declare function knex(config: object): Knex; export default knex;',
  ].join('\n'),
  'node_modules/mysql2/index.d.ts': [
    'export interface Pool { query(text: string, values?: unknown[]): Promise<unknown>;',
    '  execute(text: string, values?: unknown[]): Promise<unknown> }',
    'export declare function createPool(config: object): Pool;',
  ].join('\n'),
  'node_modules/sequelize/index.d.ts': [
    'export declare class Sequelize { constructor(url: string); query(text: string, options?: object): Promise<unknown>;',
    '  static literal(text: string): unknown }',
    'export declare function literal(text: string): unknown;',
  ].join('\n'),
  'node_modules/drizzle-orm/index.d.ts':
    'export declare const sql: { raw(text: string): unknown; identifier(name: string): unknown };',
};

function sqlFindings(source: string, files = packages) {
  const { typed } = lintBothWays(source, files);
  return typed
    .filter((finding: LocatedFinding) => sqlRules.has(finding.ruleId))
    .map((finding: LocatedFinding) => [finding.ruleId, finding.line, finding.contextualReason ? 'C' : 'D']);
}

function route(body: string, preamble = '') {
  return [
    "import express from 'express';",
    preamble,
    'const app = express();',
    `app.get('/x', (req, res) => {`,
    body,
    '});',
  ].join('\n');
}

test('prisma raw unsafe calls with request data in the text are default', () => {
  const source = route(
    [
      'prisma.$queryRawUnsafe(`SELECT * FROM users ORDER BY ${req.query.sort}`);',
      'const sort = req.query.sort;',
      "prisma.$executeRawUnsafe('DELETE FROM t WHERE c = ' + sort);",
      'prisma.$queryRaw(Prisma.raw(`SELECT ${sort}`));',
      'prisma.$queryRawUnsafe(req.body.sql);',
    ].join('\n'),
    'declare const prisma: any, Prisma: any;',
  );
  assert.deepEqual(sqlFindings(source), [
    ['prisma-raw-unsafe-dynamic', 5, 'D'],
    ['prisma-raw-unsafe-dynamic', 7, 'D'],
    ['prisma-raw-unsafe-dynamic', 8, 'D'],
    ['prisma-raw-unsafe-dynamic', 9, 'D'],
  ]);
  const [finding] = lintWithoutTypes(source, packages);
  assert.match(finding.message, /runtime value \(`req\.query\.sort`\), which allows SQL injection/);
  assert.ok(finding.trace && finding.trace.length >= 2);
});

test('prisma raw text with placeholders, constants, numbers and allowlisted identifiers is silent', () => {
  const source = [
    'declare const prisma: any;',
    "const TABLE = 'users';",
    "const COLUMNS = ['name', 'createdAt'];",
    'async function list(limit: number, column: string, id: string) {',
    "  await prisma.$queryRawUnsafe('SELECT * FROM users WHERE id = $1', id);",
    '  await prisma.$queryRawUnsafe(`SELECT * FROM ${TABLE} LIMIT ${limit}`);',
    "  if (!COLUMNS.includes(column)) throw new Error('bad column');",
    '  await prisma.$queryRawUnsafe(`SELECT * FROM users ORDER BY ${column}`);',
    "  let text = 'SELECT * FROM users';",
    "  if (limit) text += ' LIMIT ' + limit;",
    '  await prisma.$queryRawUnsafe(text);',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), []);
});

test('assembled raw text with no traced part is contextual; a plain wrapper parameter is silent', () => {
  const source = [
    'declare const prisma: any;',
    'export async function bySchema(schema: string, text: string) {',
    '  await prisma.$queryRawUnsafe(`SELECT * FROM ${schema}.users`);',
    '  await prisma.$queryRawUnsafe(text);',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [['prisma-raw-unsafe-dynamic', 3, 'C']]);
  assert.match(lintWithoutTypes(source)[0].contextualReason ?? '', /No request value was traced/);
});

test('request data through a let accumulator and a service hop is default', () => {
  const source = [
    "import { Controller, Get, Query } from '@nestjs/common';",
    "import { DataSource } from 'typeorm';",
    'class Reports {',
    '  constructor(private readonly dataSource: DataSource) {}',
    '  run(sort: string) {',
    "    let text = 'SELECT * FROM report';",
    '    text += ` ORDER BY ${sort}`;',
    '    return this.dataSource.query(text);',
    '  }',
    '}',
    '@Controller() class ReportsController {',
    '  constructor(private readonly reports: Reports) {}',
    "  @Get() list(@Query('sort') sort: string) { return this.reports.run(sort); }",
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [['typeorm-dynamic-query-text', 8, 'D']]);
});

test('typeorm query builder conditions with interpolation are reported; parameters and aliases are not', () => {
  const source = route(
    [
      "const qb = dataSource.createQueryBuilder('user');",
      'qb.where(`user.name = ${req.query.name}`);',
      "dataSource.createQueryBuilder('user').where('user.name = :name', { name: req.query.name });",
      'dataSource.createQueryBuilder(ALIAS).andWhere(`${ALIAS}.id = :id`, { id: req.query.id });',
      'dataSource.createQueryBuilder(ALIAS).orderBy(req.query.sort as string);',
      "dataSource.createQueryBuilder(ALIAS).leftJoin('user.photos', 'photo', `photo.kind = '${req.query.kind}'`);",
      'dataSource.createQueryBuilder(ALIAS).select([`${ALIAS}.id`, `${ALIAS}.${req.query.field}`]);',
    ].join('\n'),
    "import { DataSource } from 'typeorm';\ndeclare const dataSource: DataSource;\nconst ALIAS = 'user';",
  );
  assert.deepEqual(sqlFindings(source), [
    ['typeorm-dynamic-query-text', 8, 'D'],
    ['typeorm-dynamic-query-text', 11, 'D'],
    ['typeorm-dynamic-query-text', 12, 'D'],
    ['typeorm-dynamic-query-text', 13, 'D'],
  ]);
});

test('typeorm where on a non-builder receiver is not a typeorm sink', () => {
  const source = route('repository.where(`a = ${req.query.a}`);', 'declare const repository: any;');
  assert.deepEqual(sqlFindings(source), []);
});

test('knex raw fragments and knex.raw with request text are reported; bindings are not', () => {
  const source = route(
    [
      "db('users').whereRaw(`name = '${req.query.name}'`);",
      "db('users').whereRaw('name = ?', [req.query.name]);",
      'db.raw(`SELECT ${req.query.column} FROM users`);',
      "db.raw('SELECT ?? FROM users', [req.query.column]);",
      'other.raw(`SELECT ${req.query.column}`);',
    ].join('\n'),
    "import knex from 'knex';\nconst db = knex({});\ndeclare const other: { raw(text: string): void };",
  );
  assert.deepEqual(sqlFindings(source), [
    ['knex-raw-dynamic-text', 7, 'D'],
    ['knex-raw-dynamic-text', 9, 'D'],
  ]);
});

test('Knex bindings do not make a separately composed query fragment fixed', () => {
  const source = [
    "import type { Knex } from 'knex';",
    'export class Store {',
    '  #db: { knex: Knex }; #formatter: any;',
    '  constructor(db: { knex: Knex }, formatter: any) { this.#db = db; this.#formatter = formatter; }',
    '  find() { return this.#db.knex("orders").where("open", true).select("id"); }',
    '  save(rows: { id: string; label: string }[]) {',
    '    const fragments = rows.map(({ label }) => `WHEN TRUE THEN ${label}`).join(" ");',
    '    const placeholders = rows.map(() => "?").join(",");',
    '    const text = `SELECT CASE ${fragments} END WHERE id IN (${placeholders})`;',
    '    const ids = rows.map(({ id }) => id);',
    '    this.#db.knex.raw(text, ids);',
    '    this.#db.knex.raw(`SELECT ? WHERE id IN (${placeholders})`, ["label", ...ids]);',
    '    this.#formatter.knex.raw(text, ids);',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [['knex-raw-dynamic-text', 11, 'C']]);
});

test('a resolved formatter does not become Knex through a same-shaped builder', () => {
  const source = [
    'class Labels {',
    '  #formatter = { knex: Object.assign((_key: string) => ({ select: () => [] }), { raw: (text: string) => text }) };',
    '  list() { return this.#formatter.knex("labels").select(); }',
    '  render(label: string) { return this.#formatter.knex.raw(`Label: ${label}`); }',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), []);
});

test('a Knex-annotated dependency member identifies composed text without installed types', () => {
  const source = [
    "import type { Knex as DatabaseClient } from 'knex';",
    'type Formatter = { raw(text: string, values: unknown[]): string };',
    'export class Store {',
    '  constructor(private db: { client: DatabaseClient }, private renderer: { client: Formatter }) {}',
    '  build(labels: string[], ids: string[], mixed: { client: DatabaseClient } | { client: Formatter }) {',
    '    const changes = labels.map(label => `WHEN TRUE THEN ${label}`).join(" ");',
    '    const text = `SELECT CASE ${changes} END WHERE id = ?`;',
    '    this.db.client.raw(text, ids);',
    '    this.db.client.raw("SELECT ? WHERE id = ?", ["name", ...ids]);',
    '    this.renderer.client.raw(text, ids);',
    '    mixed.client.raw(text, ids);',
    '  }',
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, packages);
  for (const findings of [typed, untyped]) {
    assert.deepEqual(
      findings
        .filter(({ ruleId }) => ruleId === 'knex-raw-dynamic-text')
        .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
      [[8, true]],
    );
  }
});

test('an unresolved formatter does not become Knex through a same-shaped builder', () => {
  const source = [
    'class Labels {',
    '  #formatter: any;',
    '  constructor(formatter: any) { this.#formatter = formatter; }',
    '  list() { return this.#formatter.knex("labels").select(); }',
    '  render(label: string) { return this.#formatter.knex.raw(`Label: ${label}`); }',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), []);
});

test('an untyped dependency member named knex identifies composed text', () => {
  const source = [
    'export class Storage {',
    '  #db;',
    '  constructor({ db }) { this.#db = db; }',
    '  save(rows) {',
    '    const changes = rows.map(row => `WHEN TRUE THEN ${row.label}`).join(" ");',
    '    const sql = `SELECT CASE ${changes} END WHERE id = ?`;',
    '    this.#db.knex.raw(sql, rows.map(row => row.id));',
    '    this.#db.knex.raw("select ?", [rows[0].id]);',
    '    this.#db.other.raw(`select ${rows[0].label}`);',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(
    sqlFindings(source).map(([ruleId, line]) => [ruleId, line]),
    [['knex-raw-dynamic-text', 7]],
  );
});

test('untyped knex member detection looks through parentheses and enclosing annotations', () => {
  const source = [
    'function open(db, value: string) { (db).knex.raw("select " + value); }',
    'function annotated(db: any, value: string) { (db).knex.raw("select " + value); }',
    'function destructured({ db }: any, value: string) { db.knex.raw("select " + value); }',
    'function bare({ db }, value: string) { db.knex.raw("select " + value); }',
  ].join('\n');
  assert.deepEqual(
    sqlFindings(source).map(([ruleId, line]) => [ruleId, line]),
    [
      ['knex-raw-dynamic-text', 1],
      ['knex-raw-dynamic-text', 4],
    ],
  );
});

test('a type assertion on the knex member base keeps it quiet', () => {
  const source = [
    'function asserted(db, value: string) { (db as { knex: { raw(text: string): void } }).knex.raw("select " + value); }',
    'function anyAsserted(db, value: string) { (db as any).knex.raw("select " + value); }',
    'function bare(db, value: string) { (db).knex.raw("select " + value); }',
    'function receiverAsserted(db, value: string) { (db.knex as { raw(text: string): void }).raw("select " + value); }',
  ].join('\n');
  assert.deepEqual(
    sqlFindings(source).map(([ruleId, line]) => [ruleId, line]),
    [['knex-raw-dynamic-text', 3]],
  );
});

test('JSDoc annotated receivers in JavaScript stay quiet like TypeScript annotations', () => {
  const source = [
    '/** @param {any} db */',
    'function typedParam(db, value) { db.knex.raw("select " + value); }',
    '/** @param {string} value */',
    'function otherParam(db, value) { db.knex.raw("select " + value); }',
    'function untyped(db, value) { db.knex.raw("select " + value); }',
    'function asserted(db, value) { (/** @type {any} */ (db)).knex.raw("select " + value); }',
    'function parenthesised(db, value) { (db).knex.raw("select " + value); }',
    'function typedVariable(value) {',
    '  /** @type {any} */',
    '  const db = globalThis.db;',
    '  db.knex.raw("select " + value);',
    '}',
  ].join('\n');
  const findings = withProgram('', { 'store.js': source }, (program: ProgramAdapter) =>
    analyzeFile(program, sourceFileNamed(program, 'store.js')),
  );
  assert.deepEqual(
    findings.filter(({ ruleId }) => ruleId === 'knex-raw-dynamic-text').map(({ line }) => line),
    [4, 5, 7],
  );
});

test('explicit any roots keep the knex member quiet', () => {
  const source = [
    'function parameter(deps: any, value: string) { deps.db.knex.raw("select " + value); }',
    'function thisTyped(this: any, value: string) { this.db.knex.raw("select " + value); }',
    'function nested(deps: { db: any }, value: string) { deps.db.inner.knex.raw("select " + value); }',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), []);
  const jsSource = ['/** @this {any} */', 'function thisTagged(value) { this.db.knex.raw("select " + value); }'].join(
    '\n',
  );
  const findings = withProgram('', { 'store.js': jsSource }, (program: ProgramAdapter) =>
    analyzeFile(program, sourceFileNamed(program, 'store.js')),
  );
  assert.deepEqual(
    findings.filter(({ ruleId }) => ruleId === 'knex-raw-dynamic-text'),
    [],
  );
});

test('an indexed property annotated any stays quiet like its dotted form', () => {
  const source = [
    'function dotted(deps: { db: any }, value: string) { deps.db.knex.raw("select " + value); }',
    'function indexed(deps: { db: any }, value: string) { deps["db"].knex.raw("select " + value); }',
    'function ghost({ db }, value: string) { db.knex.raw("select " + value); }',
  ].join('\n');
  assert.deepEqual(
    sqlFindings(source).map(([ruleId, line]) => [ruleId, line]),
    [['knex-raw-dynamic-text', 3]],
  );
});

test('mysql pool queries with request text are reported; placeholders are not', () => {
  const source = route(
    [
      "pool.query('SELECT * FROM t WHERE id = ' + req.params.id);",
      "pool.execute('SELECT * FROM t WHERE id = ?', [req.params.id]);",
      'pool.execute(`SELECT * FROM t ORDER BY ${req.query.sort}`);',
    ].join('\n'),
    "import mysql from 'mysql2';\nconst pool = mysql.createPool({});",
  );
  assert.deepEqual(sqlFindings(source), [
    ['mysql-dynamic-query-text', 6, 'D'],
    ['mysql-dynamic-query-text', 8, 'D'],
  ]);
});

test('a lookup in a read-only const map of string literals is fixed SQL text', () => {
  const preamble = (table: string, extra = '') =>
    `import mysql from 'mysql2';\nconst pool = mysql.createPool({});\n${table}${extra}`;
  const columns = "const SORT: Record<string, string> = { name: 'name', created: 'created_at' };";
  const body = [
    "const column = SORT[String(req.query.sort)] ?? 'created_at';",
    'pool.query(`SELECT id FROM t ORDER BY ${column}`);',
    'pool.query(`SELECT id FROM t ORDER BY ${SORT[String(req.query.sort)]}`);',
  ].join('\n');
  assert.deepEqual(sqlFindings(route(body, preamble(columns))), []);
  for (const [table, extra] of [
    [columns, "\nSORT['evil'] = 'x';"],
    [columns, '\nObject.assign(SORT, {});'],
    [columns.replace('const SORT', 'let SORT'), ''],
    [columns.replace("created: 'created_at'", 'created: String(Date.now())'), ''],
    [`export ${columns}`, ''],
  ])
    assert.equal(sqlFindings(route(body, preamble(table, extra))).length, 2, table + extra);
});

test('sequelize query and literal with request text are reported; replacements are not', () => {
  const source = route(
    [
      'sequelize.query(`SELECT * FROM t WHERE name = ${req.body.name}`);',
      "sequelize.query('SELECT * FROM t WHERE name = :name', { replacements: { name: req.body.name } });",
      'literal(`(SELECT COUNT(*) FROM t WHERE c = ${req.query.c})`);',
      "Sequelize.literal('id = ' + req.query.id);",
    ].join('\n'),
    "import { Sequelize, literal } from 'sequelize';\nconst sequelize = new Sequelize('db');",
  );
  assert.deepEqual(sqlFindings(source), [
    ['sequelize-dynamic-query-text', 6, 'D'],
    ['sequelize-dynamic-query-text', 8, 'D'],
    ['sequelize-dynamic-query-text', 9, 'D'],
  ]);
});

test('drizzle sql.raw with request text is reported; sql.raw of a constant and other raw helpers are not', () => {
  const source = route(
    [
      'sql.raw(`ORDER BY ${req.query.sort}`);',
      "sql.raw('ORDER BY created_at');",
      'local.raw(`ORDER BY ${req.query.sort}`);',
    ].join('\n'),
    "import { sql } from 'drizzle-orm';\ndeclare const local: { raw(text: string): void };",
  );
  assert.deepEqual(sqlFindings(source), [['drizzle-sql-raw-dynamic', 6, 'D']]);
});

test('a parsing pipe and a number type keep request values out of the SQL rules', () => {
  const source = [
    "import { Controller, Get, Param, ParseIntPipe, Query } from '@nestjs/common';",
    'declare const prisma: any;',
    '@Controller() class Items {',
    "  @Get() one(@Param('id', ParseIntPipe) id: number) { return prisma.$queryRawUnsafe(`SELECT ${id}`); }",
    "  @Get() page(@Query('page') page: string) { return prisma.$queryRawUnsafe(`SELECT ${Number(page)}`); }",
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), []);
});

test('a bracket write to a private field keeps the field from counting as fixed text', () => {
  const source = [
    'declare const prisma: any;',
    'class Reports {',
    "  private table = 'users';",
    "  rename(next: string) { this['table'] = next; }",
    '  run() { return prisma.$queryRawUnsafe(`SELECT * FROM ${this.table}`); }',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [['prisma-raw-unsafe-dynamic', 5, 'C']]);
});

test('a logical assignment to a local keeps the SQL text from counting as fixed', () => {
  const source = route(
    [
      "let text = '';",
      'text ||= req.query.q as string;',
      'prisma.$queryRawUnsafe(text);',
      "let fixed = 'SELECT 1';",
      "fixed += ' WHERE 1 = 1';",
      'prisma.$queryRawUnsafe(fixed);',
    ].join('\n'),
    'declare const prisma: any;',
  );
  assert.deepEqual(sqlFindings(source), [['prisma-raw-unsafe-dynamic', 7, 'D']]);
});

test('partially filling an array leaves dynamic SQL fragments intact', () => {
  const source = route(
    [
      "  prisma.$queryRawUnsafe(`SELECT ${req.body.ids.fill('?', 0, 1).join(',')}`);",
      "  prisma.$queryRawUnsafe(`SELECT ${req.body.ids.fill('?').join(',')}`);",
    ].join('\n'),
    'declare const prisma: any;',
  );
  assert.deepEqual(sqlFindings(source), [['prisma-raw-unsafe-dynamic', 5, 'D']]);
});

test('a map method that is not Array.prototype.map is not a placeholder list', () => {
  const source = [
    'declare const prisma: any;',
    'declare const ids: number[];',
    'class Names { map(callback: () => string): string { return process.env.X ?? callback(); } }',
    'export async function run(names: Names) {',
    "  await prisma.$queryRawUnsafe(`SELECT * FROM t WHERE id IN (${names.map(() => '?')})`);",
    "  await prisma.$queryRawUnsafe(`SELECT * FROM t WHERE id IN (${ids.map(() => '?').join(', ')})`);",
    "  await prisma.$queryRawUnsafe(`SELECT * FROM t WHERE id IN (${ids.map(() => { return '?'; }).join(', ')})`);",
    "  await prisma.$queryRawUnsafe(`SELECT * FROM t WHERE id IN (${ids.map((id) => { return id; }).join(', ')})`);",
    "  await prisma.$queryRawUnsafe(`SELECT * FROM t WHERE id IN (${ids.map(() => { const x = 1; return '?'; }).join(', ')})`);",
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [
    ['prisma-raw-unsafe-dynamic', 5, 'C'],
    ['prisma-raw-unsafe-dynamic', 8, 'C'],
    ['prisma-raw-unsafe-dynamic', 9, 'C'],
  ]);
});

test('a loop over a const array whose elements are reassigned is not a fixed value', () => {
  const source = [
    'declare const prisma: any;',
    "const TABLES = ['a', 'b'];",
    'export async function run(input: string) {',
    '  TABLES[0] = input;',
    '  for (const table of TABLES) await prisma.$queryRawUnsafe(`SELECT * FROM ${table}`);',
    "  for (const table of ['c', 'd']) await prisma.$queryRawUnsafe(`SELECT * FROM ${table}`);",
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [['prisma-raw-unsafe-dynamic', 5, 'C']]);
});

test('only a write that can add a value to a const array ends its fixed-text exemption', () => {
  const source = [
    'declare const prisma: any;',
    "const REORDERED = ['a', 'b'];",
    "const PUSHED = ['a', 'b'];",
    "const ALIASED = ['a', 'b'];",
    'export async function run(input: string) {',
    '  REORDERED.reverse();',
    "  PUSHED['push'](input);",
    '  const alias = ALIASED;',
    '  alias.push(input);',
    '  for (const table of REORDERED) await prisma.$queryRawUnsafe(`SELECT * FROM ${table}`);',
    '  for (const table of PUSHED) await prisma.$queryRawUnsafe(`SELECT * FROM ${table}`);',
    '  for (const table of ALIASED) await prisma.$queryRawUnsafe(`SELECT * FROM ${table}`);',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [
    ['prisma-raw-unsafe-dynamic', 11, 'C'],
    ['prisma-raw-unsafe-dynamic', 12, 'C'],
  ]);
});

test('a parenthesized or asserted alias of a const array ends its fixed-text exemption', () => {
  const source = [
    'declare const prisma: any;',
    "const PARENTHESIZED = ['a', 'b'];",
    "const ASSERTED = ['a', 'b'];",
    'export async function run(input: string) {',
    '  const alias = (PARENTHESIZED);',
    '  alias[0] = input;',
    '  const asserted = ASSERTED as string[];',
    '  asserted.push(input);',
    '  for (const table of PARENTHESIZED) await prisma.$queryRawUnsafe(`SELECT * FROM ${table}`);',
    '  for (const table of ASSERTED) await prisma.$queryRawUnsafe(`SELECT * FROM ${table}`);',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), [
    ['prisma-raw-unsafe-dynamic', 9, 'C'],
    ['prisma-raw-unsafe-dynamic', 10, 'C'],
  ]);
});

test('a computed-key write cannot reach an ECMAScript private field', () => {
  const source = [
    'declare const prisma: any;',
    'class Reports {',
    "  #table = 'users';",
    '  rename(key: string, next: string) { this[key] = next; }',
    '  run() { return prisma.$queryRawUnsafe(`SELECT * FROM ${this.#table}`); }',
    '}',
  ].join('\n');
  assert.deepEqual(sqlFindings(source), []);
});

test('awaited database factories and pool.promise() are recognised without installed types', () => {
  const source = route(
    [
      'const conn = await mysqlPromise.createConnection({});',
      "await conn.query('SELECT * FROM t WHERE id = ' + req.params.id);",
      "await pool.promise().query('SELECT * FROM t WHERE id = ' + req.params.id);",
      "const db = await open({ filename: ':memory:', driver: sqlite3.Database });",
      "await db.all('SELECT * FROM t WHERE id = ' + req.params.id);",
      "await pool.promise().query('SELECT * FROM t WHERE id = ?', [req.params.id]);",
    ].join('\n'),
    [
      "import mysqlPromise from 'mysql2/promise';",
      "import mysql from 'mysql2';",
      "import sqlite3 from 'sqlite3';",
      "import { open } from 'sqlite';",
      'const pool = mysql.createPool({});',
    ].join('\n'),
  ).replace('(req, res) => {', 'async (req, res) => {');
  const reported = lintWithoutTypes(source, stubs.express)
    .filter((finding: LocatedFinding) => /^(mysql|sqlite)-dynamic-query-text$/.test(finding.ruleId))
    .map((finding: LocatedFinding) => [finding.ruleId, finding.line]);
  assert.deepEqual(reported, [
    ['mysql-dynamic-query-text', 10],
    ['mysql-dynamic-query-text', 11],
    ['sqlite-dynamic-query-text', 13],
  ]);
});

test('the mysql driver escape helpers count as fixed SQL text; a project escape does not', () => {
  const source = route(
    [
      "pool.query('SELECT * FROM t WHERE name = ' + mysql.escape(String(req.query.name)));",
      "pool.query('SELECT * FROM t WHERE name = ' + pool.escape(String(req.query.name)));",
      "pool.query('SELECT * FROM t ORDER BY ' + mysql.escapeId(String(req.query.sort)));",
      "pool.query('SELECT * FROM t WHERE name = ' + escape(String(req.query.name)));",
    ].join('\n'),
    "import mysql from 'mysql2';\nconst pool = mysql.createPool({});\ndeclare function escape(value: string): string;",
  );
  assert.deepEqual(sqlFindings(source), [['mysql-dynamic-query-text', 10, 'C']]);
});

test('mysql escape earns credit only for a value that cannot expand as an object', () => {
  const source = route(
    [
      "pool.query('SELECT * FROM t WHERE password = ' + mysql.escape(req.body.password));",
      "pool.query('SELECT * FROM t WHERE name = ' + mysql.escape(`${req.query.name}`));",
      "pool.query('SELECT * FROM t WHERE id = ' + mysql.escape(Number(req.query.id)));",
    ].join('\n'),
    "import mysql from 'mysql2';\nconst pool = mysql.createPool({});",
  );
  assert.deepEqual(sqlFindings(source), [['mysql-dynamic-query-text', 6, 'C']]);
});
