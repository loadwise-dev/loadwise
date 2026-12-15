import test from 'node:test';
import assert from 'node:assert/strict';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

function fixtures(dialect: string): Record<string, string> {
  const root = 'node_modules/drizzle-orm/' + dialect;
  return {
    [root + '/db.d.ts']: `import {Query} from './query-builders/select';
import {Relations} from './query-builders/query';
export class Database {
  readonly query: { users: Relations };
  execute(statement: unknown): Promise<unknown[]>;
  select(): {from(table: string): Query};
  update(table: string): {set(fields: object): Query};
  insert(table: string): {values(fields: object): Query};
  delete(table: string): Query;
}`,
    [root + '/query-builders/select.d.ts']: `export class Query extends Promise<unknown[]> {
  where(predicate: unknown): Query;
  returning(): Query;
  limit(size: number): Query;
  prepare(name?: string): PreparedQuery;
  execute(): Promise<unknown[]>;
  run(): unknown[];
  toSQL(): object;
}
export class PreparedQuery { execute(): Promise<unknown[]> }`,
    [root + '/query-builders/query.d.ts']: `import {Query} from './select';
export class Relations {findFirst(options: object): Query; findMany(options: object): Query;}`,
    'node_modules/drizzle-orm/sql/sql.d.ts':
      'export declare function sql(parts: TemplateStringsArray, ...values: unknown[]): unknown;',
  };
}

test('Drizzle accepts imported inArray on chunks while retaining singleton probes and raw SELECTs', () => {
  const source = `import {Database} from 'drizzle-orm/pg-core/db';
    import {inArray as includesIds} from 'drizzle-orm';
    import {sql} from 'drizzle-orm/sql/sql';
    export async function run(db: Database, ids: number[]) {
      for (let offset = 0; offset < ids.length; offset += 50) {
        const chunk = ids.slice(offset, Math.min(ids.length, offset + 50));
        await db.select().from('users').where(includesIds('id', Array.from(new Set(chunk))));
        await db.select().from('users').where(includesIds('id', [ids[offset]]));
        await db.execute(sql\`select id from users where id = \${ids[offset]} ;\`);
      }
    }`;
  const findings = lint(source, {
    ...fixtures('pg-core'),
    'node_modules/drizzle-orm/index.d.ts': 'export declare function inArray(field: string, ids: number[]): unknown;',
  });
  assert.deepEqual(
    findings.filter((finding) => finding.ruleId === 'drizzle-query-in-loop').map((finding) => finding.line),
    [8, 9],
  );
});

test('Drizzle raw SELECT execution uses existing repeated-query controls', () => {
  const source = `import { Database } from 'drizzle-orm/pg-core/db';
    import { sql } from 'drizzle-orm/sql/sql';
    declare const database: Database;
    declare const unrelated: { execute(statement: unknown): Promise<unknown[]> };
    export async function loop(ids: number[]) {
      for (const id of ids) await database.execute(sql\`select id from events where id = \${id}\`);
      for (const id of ids) await database.execute(sql\`update events set done = true where id = \${id}\`);
      for (const id of ids) await unrelated.execute(sql\`select id from events where id = \${id}\`);
      for (const id of ids) { const read = sql\`select id from events where id = \${id}\`; }
      await database.execute(sql\`select id from events where id = any(\${ids})\`);
      for (const id of ids) { const lazy = database.execute(sql\`select id from events where id = \${id}\`); }
      for (let offset = 0; offset < ids.length; offset += 100) {
        const batch = ids.slice(offset, offset + 100);
        await database.execute(sql\`select id from events where id = any(\${batch})\`);
        await database.execute(sql\`select \${batch} from events where id = \${ids[offset]}\`);
      }
    }`;
  const findings = lint(source, fixtures('pg-core')).filter(({ ruleId }) => ruleId === 'drizzle-query-in-loop');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [6, 15],
  );
});

test('Drizzle eager MySQL raw SELECT executes even when its result is ignored', () => {
  const source = `import { Database } from 'drizzle-orm/mysql-core/db';
    import { sql } from 'drizzle-orm/sql/sql';
    declare const database: Database;
    export function loop(ids: number[]) {
      for (const id of ids) database.execute(sql\`select id from events where id = \${id}\`);
    }`;
  const findings = lint(source, fixtures('mysql-core')).filter(({ ruleId }) => ruleId === 'drizzle-query-in-loop');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [5],
  );
});

test('unbounded Drizzle relational lists are reported only for a returned findMany', () => {
  const files = {
    ...fixtures('pg-core'),
    'node_modules/@nestjs/common/index.d.ts': 'export declare function Get(path?: string): MethodDecorator;',
  };
  const source = `import { Get } from '@nestjs/common';
    import { Database } from 'drizzle-orm/pg-core/db';
    declare const database: Database;
    export class Routes {
      @Get('all') all() { return database.query.users.findMany({}); }
      @Get('page') page() { return database.query.users.findMany({ limit: 20 }); }
      @Get('one') one() { return database.query.users.findFirst({}); }
      background() { return database.query.users.findMany({}); }
    }`;
  const findings = lint(source, files).filter(({ ruleId }) => ruleId === 'unbounded-list-query');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [5],
  );
});

test('a new program at the same path can introduce Drizzle through a re-export', () => {
  const source =
    "import type {Database} from './storage';\ndeclare const db: Database;\nasync function purge() { await db.delete('jobs'); }";
  assert.deepEqual(
    lint(source, { 'storage.ts': 'export interface Database { delete(table: string): Promise<void> }' }),
    [],
  );
  const files = { ...fixtures('pg-core'), 'storage.ts': "export {Database} from 'drizzle-orm/pg-core/db';" };
  assert.deepEqual(
    lint(source, files).map(({ line, ruleId }) => [line, ruleId]),
    [[3, 'drizzle-unfiltered-write']],
  );
});

for (const dialect of ['pg-core', 'mysql-core', 'sqlite-core']) {
  test('Drizzle only reports executed queries and clearly unfiltered mutations in ' + dialect, () => {
    const findings = lint(
      `import type {Database} from 'drizzle-orm/${dialect}/db';
async function load(db: Database, ids: number[]) {
  const prepared = db.select().from('users').prepare('ids');
  for (const id of ids) {
    const statement = db.select().from('users').where({id});
    db.select().from('users').prepare('users');
    await db.select().from('users').where({id});
    await db.query.users.findFirst({where: {id}});
    db.delete('users').where({id}).execute();
    await prepared.execute();
    await db.update('users').set({active: true}).where({id}).execute();
    db.insert('users').values({id});
  }
  const pending = db.delete('users');
  await db.delete('users');
  await db.update('users').set({active: true}).returning().execute();
  await db.delete('users').where(undefined);
  await db.delete('users').where({id: 1});
  await db.delete('users').limit(1);
  db.update('users').set({active: true}).toSQL();
  db.update('users').set({active: true}).prepare();
  await db.select().from('users').where({ids});
}`,
      fixtures(dialect),
    );
    assert.deepEqual(
      findings.filter(({ ruleId }) => ruleId !== 'floating-promise').map(({ line, ruleId }) => [line, ruleId]),
      [
        ...[7, 8, 9, 10, 11].map((line) => [line, 'drizzle-query-in-loop']),
        ...[15, 16, 17].map((line) => [line, 'drizzle-unfiltered-write']),
      ],
    );
  });
}

test('insert distinguishes multi-row slices from overlapping slices and individual records', () => {
  const source = `import type { Database } from 'drizzle-orm/pg-core/db';
    async function save(db: Database, names: string[]) {
      const size = 100;
      for (let i = 0; i < names.length; i += size) {
        const rows = [...new Set(names.slice(i, i + size))].map(name => ({name}));
        await db.insert('people').values(rows);
      }
      for (let i = 0; i < names.length; i++) {
        await db.insert('people').values(names.slice(i, i + size));
      }
      for (const name of names) await db.insert('people').values({name});
      for (const row of names.map(name => ({name}))) await db.insert('people').values(row);
    }`;
  assert.deepEqual(
    lint(source, fixtures('pg-core'))
      .filter((finding: Finding) => finding.ruleId === 'drizzle-query-in-loop')
      .map((finding: Finding) => finding.line),
    [9, 11, 12],
  );
});

test('SQLite execution without await is checked, and unrelated query builders stay clean', () => {
  const files = fixtures('sqlite-core');
  for (const [name, contents] of Object.entries(files))
    files[name.replace('drizzle-orm/sqlite-core', 'custom-driver')] = contents;
  const findings = lint(
    `import type {Database} from 'drizzle-orm/sqlite-core/db';
import type {Database as Custom} from 'custom-driver/db';
function use(db: Database, other: Custom, ids: number[]) {
  for (const id of ids) {
    db.select().from('users').where({id}).run();
    other.select().from('users').where({id}).run();
    other.delete('users').execute();
  }
  db.delete('users').run();
}`,
    files,
  );
  assert.deepEqual(
    findings.map(({ line, ruleId }) => [line, ruleId]),
    [
      [5, 'drizzle-query-in-loop'],
      [9, 'drizzle-unfiltered-write'],
    ],
  );
});

test('async returns execute thenable writes and preserve synchronous builder factories', () => {
  const findings = lint(
    `import type {Database} from 'drizzle-orm/pg-core/db';
declare const db: Database;
async function clear() { return db.delete('jobs'); }
const reset = async () => db.update('jobs').set({active: false});
function build() { return db.delete('jobs'); }
async function prepare() { return db.delete('jobs').prepare('clear'); }
async function filtered() { return db.delete('jobs').where({id: 1}); }
async function* delayed() { return db.delete('jobs'); }
async function partial() { return db.update('jobs'); }
async function dynamic(value: boolean) { return db.update('jobs').set({active: value}); }
`,
    fixtures('pg-core'),
  );
  assert.deepEqual(
    findings.map(({ line, ruleId }) => [line, ruleId]),
    [3, 4, 10].map((line) => [line, 'drizzle-unfiltered-write']),
  );
  assert.match(findings[1].message, /same boolean/);
  assert.doesNotMatch(findings[0].message, /same boolean/);
  assert.doesNotMatch(findings[2].message, /same boolean/);
});

test('objects whose then is non-callable or only sometimes callable stay unverified on async return', () => {
  const files = fixtures('pg-core');
  files['node_modules/drizzle-orm/pg-core/db.d.ts'] = `export class Database {
    delete(table: string): {then: number};
    update(table: string): {set(input: object): Promise<void> | {then: number}};
  }`;
  assert.deepEqual(
    lint(
      `import type {Database} from 'drizzle-orm/pg-core/db';
    declare const db: Database;
    const build = async () => db.delete('jobs');
    const maybe = async () => db.update('jobs').set({active: true});`,
      files,
    ),
    [],
  );
});

test('Drizzle handles empty predicate groups and only known SQL tautologies on the final WHERE', () => {
  const files = {
    ...fixtures('pg-core'),
    'node_modules/drizzle-orm/sql/expressions/conditions.d.ts':
      'export function and(...parts: unknown[]): unknown; export function or(...parts: unknown[]): unknown;',
    'node_modules/drizzle-orm/sql/sql.d.ts':
      'export function sql(parts: TemplateStringsArray, ...values: unknown[]): unknown;',
  };
  const findings = lint(
    `import type {Database} from 'drizzle-orm/pg-core/db';
import {and as every, or} from 'drizzle-orm/sql/expressions/conditions';
import {sql} from 'drizzle-orm/sql/sql';
declare function custom(...values: unknown[]): unknown;
async function work(db: Database, active: boolean) {
  await db.delete('users').where(every());
  await db.delete('users').where(every(or(undefined), void 0));
  await db.delete('users').where(sql\` 1 = 1 \`);
  await db.delete('users').where({id: 3}).where(undefined);
  await db.delete('users').where(every(undefined, {id: 3}));
  await db.delete('users').where(sql\`false\`);
  await db.delete('users').where(sql\`active = \${active}\`);
  await db.delete('users').where(custom());
  await db.delete('users').where(undefined).where({id: 3});
  db.delete('users').where(every()).prepare('reviewed');
  const lookup = db.select().from('users').prepare('lookup');
}`,
    files,
  );
  assert.deepEqual(
    findings.map(({ line, ruleId }) => [line, ruleId]),
    [6, 7, 8, 9].map((line) => [line, 'drizzle-unfiltered-write']),
  );
});
