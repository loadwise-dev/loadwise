import assert from 'node:assert/strict';
import { test } from 'node:test';
import ts from 'typescript';
import { withProgram } from '../helpers.js';
import { check } from '../../../lib/performance/request/backend-mastery.js';
import { topLevelSelectStar } from '../../../lib/performance/request/sql-select-star.js';
import { typeFromPackage } from '../../../lib/performance/analysis/package-types.js';
import fixes from '../../../lib/performance/site-fixes/backend-mastery-fixes.js';
import type { Node, SourceFile } from 'typescript';
import type { Finding, PerformanceRuleContext, ProgramAdapter, SiteFixInput } from '../../../lib/shared/types.js';
import { reasonOf } from '../../types/finding-reason.js';
import type { FileMap } from '../../types/project-files.js';
import { typeScriptProgramOf } from '../../types/program-files.js';

interface NodeFinding extends Finding {
  node: Node;
}

// The rules are not registered in analyze.cjs yet, so the check is driven directly with the context
// analyze builds.
function scan(sourceFile: SourceFile, program: ProgramAdapter) {
  const checker = program.getTypeChecker();
  const found: NodeFinding[] = [];
  const context: PerformanceRuleContext = {
    checker,
    program,
    strictNullChecks: true,
    verbatimModuleSyntax: false,
    fireAndForgetNames: new Set(),
    isRepeated: () => false,
    isPackageType: (node: Node, packages: readonly string[], typeNames?: readonly string[]) =>
      typeFromPackage(checker.getTypeAtLocation(node), packages, typeNames),
    report(node: Node, ruleId: string, message: string, contextualReason?: string) {
      const { line } = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
      found.push({ ruleId, line: line + 1, message, contextualReason, node });
    },
  };
  (function visit(node: Node): void {
    if (ts.isCallExpression(node)) check(node, context);
    ts.forEachChild(node, visit);
  })(sourceFile);
  return found;
}

function findings(source: string, files: FileMap, ruleId: string) {
  return withProgram(source, files, (program: ProgramAdapter, sourceFile: SourceFile) =>
    scan(sourceFile, program).filter((finding) => finding.ruleId === ruleId),
  );
}

const pgFiles = {
  'node_modules/pg/index.d.ts': `
    export interface QueryResult { rows: unknown[] }
    export class Pool { query(text: string, values?: unknown[]): Promise<QueryResult> }
  `,
};
const selectStarRule = 'sql-select-star-in-query';

test('SELECT star recognizes dialect modifiers, quoted aliases and materialized CTEs', () => {
  for (const sql of [
    'SELECT DISTINCT ON (lower(name), id) * FROM users',
    'SELECT TOP 25 * FROM users',
    'SELECT TOP (5) PERCENT WITH TIES [u].* FROM users u',
    'WITH users AS MATERIALIZED (SELECT id FROM people) SELECT "u".* FROM users u',
    'WITH users AS NOT MATERIALIZED (SELECT id FROM people) SELECT * FROM users',
    'SELECT `u`.* FROM users u',
  ])
    assert.equal(topLevelSelectStar(sql)?.isSelectStar, true, sql);
  for (const sql of [
    'SELECT DISTINCT ON (id) count(*) FROM users',
    'WITH users AS MATERIALIZED (SELECT * FROM people) SELECT id FROM users',
    'SELECT TOP 3 amount * price FROM orders',
    'SELECT "u.*" FROM users',
  ])
    assert.equal(topLevelSelectStar(sql), undefined, sql);
});

test('SELECT * through a typed pg pool is reported', () => {
  const source = `import { Pool } from 'pg';
const pool = new Pool();
export async function list() { return pool.query('SELECT * FROM orders WHERE status = $1', ['open']); }`;
  const found = findings(source, pgFiles, selectStarRule);
  assert.equal(found.length, 1);
  assert.equal(found[0].contextualReason, undefined);
});

test('SELECT * of one row by id is contextual', () => {
  const source = `import { Pool } from 'pg';
const pool = new Pool();
export async function one(id: string) { return pool.query('SELECT * FROM orders WHERE id = $1', [id]); }`;
  const found = findings(source, pgFiles, selectStarRule);
  assert.equal(found.length, 1);
  assert.match(reasonOf(found[0]), /single-row/);
});

test('SELECT * stays quiet for a column list, an EXISTS subquery, COUNT(*) and a catalog read', () => {
  const source = `import { Pool } from 'pg';
const pool = new Pool();
export async function run() {
  await pool.query('SELECT id, total FROM orders');
  await pool.query('SELECT EXISTS (SELECT * FROM orders)');
  await pool.query('SELECT COUNT(*) FROM orders');
  await pool.query('SELECT * FROM information_schema.tables');
  await pool.query('/* outer /* inner */ SELECT * FROM ignored */ SELECT id FROM orders');
  await pool.query('SELECT (price) * (quantity) FROM orders');
  await pool.query('SELECT $$a,*,b$$ FROM orders');
  await pool.query('SELECT "a,*,b" FROM orders');
  await pool.query("SELECT E'foo\\\\', * FROM orders --' AS label FROM orders");
  await pool.query("SELECT text$e'foo\\\\', 'x, * FROM orders --' AS label FROM orders");
}`;
  assert.deepEqual(findings(source, pgFiles, selectStarRule), []);
});

test('SELECT * on a project-defined query method is quiet', () => {
  const source = `const db = { query(text: string) { return text; } };
db.query('SELECT * FROM orders');`;
  assert.deepEqual(findings(source, {}, selectStarRule), []);
});

test('SELECT * detects CTE projections, mixed projections, comments, and template LIMIT 1', () => {
  const source = `import { Pool } from 'pg';
const pool = new Pool();
export async function run(id: string, cols: string) {
  await pool.query('WITH active AS (SELECT id FROM orders) SELECT * FROM active');
  await pool.query('SELECT u.*, 1 AS flag FROM users u');
  await pool.query('/* SELECT * FROM ignored */ SELECT COUNT(*), \\'SELECT *\\' FROM orders');
  await pool.query(\`SELECT * FROM orders WHERE account_id = \${id} LIMIT 1\`);
  await pool.query(\`SELECT \${cols} FROM orders\`);
}`;
  const found = findings(source, pgFiles, selectStarRule);
  assert.deepEqual(
    found.map((f: Finding) => f.line),
    [4, 5, 7],
  );
  assert.match(reasonOf(found[2]), /single-row/);
});

const knexFiles = {
  'node_modules/knex/index.d.ts': `export interface Knex {
      (table: string): Knex.QueryBuilder; select(...columns: string[]): Knex.QueryBuilder; from(table: string): Knex.QueryBuilder;
    }
    export namespace Knex {
      export interface QueryBuilder extends PromiseLike<object[]> {
        select(...columns: string[]): QueryBuilder; columns(...columns: string[]): QueryBuilder;
        from(table: string): QueryBuilder; where(...args: unknown[]): QueryBuilder; whereIn(column: string, values: unknown): QueryBuilder;
        andWhereIn(column: string, values: unknown): QueryBuilder; leftOuterJoin(table: string, first: string, second: string): QueryBuilder;
        orderBy(column: string): QueryBuilder; first(...columns: string[]): QueryBuilder; insert(row: object): QueryBuilder;
        update(row: object): QueryBuilder; del(): QueryBuilder; count(column?: string): QueryBuilder; toSQL(): object;
        transacting(trx: unknown): QueryBuilder; distinct(...columns: string[]): QueryBuilder;
        clear(statement: string): QueryBuilder; clearSelect(): QueryBuilder;
      }
    }`,
};
const kyselyFiles = {
  'node_modules/kysely/index.d.ts': `export class QueryCreator { selectFrom(table: string): SelectQueryBuilder }
    export class Kysely extends QueryCreator {}
    export interface SelectQueryBuilder {
      selectAll(table?: string): SelectQueryBuilder; select(column: string): SelectQueryBuilder;
      where(...args: unknown[]): SelectQueryBuilder; as(alias: string): unknown;
      execute(): Promise<object[]>; executeTakeFirst(): Promise<object>; clearSelect(): SelectQueryBuilder; compile(): unknown;
      $if(condition: boolean, fn: (qb: SelectQueryBuilder) => SelectQueryBuilder): SelectQueryBuilder;
      $call<T>(fn: (qb: SelectQueryBuilder) => T): T;
    }
    export class ExpressionBuilder { selectFrom(table: string): SelectQueryBuilder }`,
};

test('Knex select(*), select() and columns(*) on a typed client are reported', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function run() {
  await db('orders').select('*');
  await db('orders').select().where('status', 'open');
  await db('orders').columns('*');
  await db.select('*').from('orders');
  await db('orders').where('id', 1).select('*').first();
}`;
  const found = findings(source, knexFiles, selectStarRule);
  assert.deepEqual(
    found.map((f: Finding) => f.line),
    [4, 5, 6, 7, 8],
  );
  assert.match(found[0].message, /select\('\*'\)/);
  assert.equal(found[0].contextualReason, undefined);
  assert.match(reasonOf(found[4]), /single-row/);
});

test('a Knex read that never picks columns is reported when awaited or chained with then', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function run(id: number) {
  await db('orders');
  await db('orders').where('status', 'open').orderBy('id');
  db.from('orders').where('status', 'open').then((rows) => rows);
  return await db('orders').where('id', id).first();
}`;
  const found = findings(source, knexFiles, selectStarRule);
  assert.deepEqual(
    found.map((f: Finding) => f.line),
    [4, 5, 6, 7],
  );
  assert.match(found[1].message, /without `\.select\(\.\.\.\)`/);
  assert.match(reasonOf(found[3]), /single-row/);
});

test('Knex column lists, writes, aggregates, subqueries, unread implicit chains and unknown receivers are quiet', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
declare const other: any;
export async function run(id: number) {
  await db('orders').select('id', 'total');
  await db('orders').where('id', id).first('id', 'total');
  await db('orders').insert({ total: 1 });
  await db('orders').where('id', id).update({ total: 2 });
  await db('orders').where('id', id).del();
  await db('orders').count('id');
  await db('orders').select('id').whereIn('id', db('archived').select('*'));
  await db('orders').select().select('id');
  await db('orders').where('id', id).transacting(other);
  const pending = db('orders').where('status', 'open');
  db('orders').select('*').toSQL();
  await other('orders').select('*');
  await other('orders').where('status', 'open');
  return pending;
}`;
  assert.deepEqual(findings(source, knexFiles, selectStarRule), []);
});

test('Kysely selectAll on a selectFrom chain is reported; column lists, subqueries and other receivers are quiet', () => {
  const source = `import { Kysely, ExpressionBuilder } from 'kysely';
declare const db: Kysely;
declare const eb: ExpressionBuilder;
export async function run() {
  await db.selectFrom('orders').selectAll().execute();
  await db.selectFrom('orders').selectAll('orders').where('id', '=', 1).executeTakeFirst();
  await db.selectFrom('orders').select('id').execute();
  const sub = db.selectFrom('orders').selectAll().as('o');
  await eb.selectFrom('orders').selectAll().execute();
  return sub;
}`;
  const found = findings(source, kyselyFiles, selectStarRule);
  assert.deepEqual(
    found.map((f: Finding) => f.line),
    [5, 6],
  );
  assert.equal(found[0].contextualReason, undefined);
  assert.match(reasonOf(found[1]), /single-row/);
});

test('an awaited builder read passed to a response call is reported, not treated as a subquery', () => {
  const source = `import type { Knex } from 'knex';
import { Kysely } from 'kysely';
declare const db: Knex;
declare const kdb: Kysely;
declare const res: { json(body: unknown): void };
export async function run() {
  res.json(await db('orders').select('*'));
  res.json(await kdb.selectFrom('orders').selectAll().execute());
}`;
  assert.deepEqual(
    findings(source, { ...knexFiles, ...kyselyFiles }, selectStarRule).map((f: Finding) => f.line),
    [7, 8],
  );
});

test('Knex table-qualified and array wildcards are reported; array column lists are quiet', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function run() {
  await db('orders').select('orders.*');
  await db('orders').select(['*'] as any);
  await db('orders').select(['id', 'total'] as any);
}`;
  const found = findings(source, knexFiles, selectStarRule);
  assert.deepEqual(
    found.map((f: Finding) => f.line),
    [4, 5],
  );
  assert.match(found[0].message, /select\('orders\.\*'\)/);
});

test('Knex raw filters and queryBuilder table reads retain implicit star projections', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
declare const unrelated: any;
export async function load() {
  await db('orders').whereRaw('status = ?', ['ready']);
  await db.queryBuilder().from('orders').orWhereRaw('status = ?', ['ready']);
  await db.queryBuilder().table('orders').where('id', 1);
  await db.queryBuilder().from('orders').select('id').whereRaw('status = ?', ['ready']);
  await unrelated.queryBuilder().from('orders').orWhereRaw('status = ?', ['ready']);
}`;
  assert.deepEqual(
    findings(source, knexFiles, selectStarRule).map(({ line }) => line),
    [5, 6, 7],
  );
});

test('a wildcard narrowed by distinct columns, cleared, or followed past parentheses is quiet', () => {
  const source = `import type { Knex } from 'knex';
import { Kysely } from 'kysely';
declare const db: Knex;
declare const kdb: Kysely;
export async function run() {
  await db('orders').distinct('id').select();
  await db('orders').select('*').clear('select').select('id');
  await (db('orders').select()).select('id');
  const q = db('orders').select();
  await q.select('id');
  const star = db('orders').select('*');
  await star.select('id');
  await kdb.selectFrom('orders').selectAll().clearSelect().select('id').execute();
  await kdb.selectFrom('orders').selectAll().$call((qb: any) => qb.clearSelect().select('id')).execute();
  await kdb.selectFrom('orders').selectAll().$if(true, (qb) => qb.clearSelect().select('id')).execute();
  await kdb.selectFrom('orders').selectAll().$if(true, (qb) => qb.where('id', '=', 1)).execute();
  const kq = kdb.selectFrom('orders').selectAll();
  const alias = kq;
  await alias.$call((qb: any) => qb.clearSelect().select('id')).execute();
  await db('orders').select('id').clearSelect().select();
  await db('orders').distinct().select();
}`;
  assert.deepEqual(
    findings(source, { ...knexFiles, ...kyselyFiles }, selectStarRule).map((f: Finding) => f.line),
    [11, 16, 20, 21],
  );
});

test('projection clears only affect earlier Knex and Kysely selections', () => {
  const source = `import type { Knex } from 'knex';
import { Kysely } from 'kysely';
declare const db: Knex;
declare const kdb: Kysely;
declare const other: any;
export async function run() {
  await db('orders').select('id').clearSelect();
  await db('orders').select('id').clear('select').select('orders.*');
  await db('orders').select('id').clear('columns').where('id', 1);
  await db('orders').select('*').clearSelect().select('id');
  db('orders').select('*').clearSelect();
  await db('orders').select('id').clearSelect().update({ id: 1 });
  await db('orders').select('id').clear('where');
  await kdb.selectFrom('orders').select('id').clearSelect().selectAll().execute();
  await kdb.selectFrom('orders').selectAll().clearSelect().select('id').execute();
  await kdb.selectFrom('orders').select('id').clearSelect().execute();
  await other('orders').select('id').clearSelect().select('*');
  await db.select('id').from('orders').clearSelect();
  await db('orders').select('*').clear('select').select('id');
  await db('orders').select('id').clearSelect().distinct();
  await db('orders').distinct();
  await db('orders').distinct('id');
}`;
  assert.deepEqual(
    findings(source, { ...knexFiles, ...kyselyFiles }, selectStarRule).map((finding) => finding.line),
    [7, 8, 9, 14, 18, 20, 21],
  );
});

test('a known Knex clause clear leaves an explicit or implicit projection intact', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function run(clause: string) {
  await db('orders').clear('where').select('*');
  await db('orders').select('*').clear('order');
  await db('orders').where('id', 1).clear('where').clear('offset');
  await db('orders').select('id').clearSelect().clear('limit');
  await db('orders').select('id').clear('join');
  await db('orders').select('id').clear('where');
  await db('orders').select('id').clear('order');
  await db('orders').select('*').clear('group');
  await db('orders').select('*').clear('having');
  await db('orders').select('id').clear('group');
  await db('orders').clear(clause).select('*');
  await db('orders').clear('unknown').select('*');
  await db('orders').clear('where').update({ id: 1 });
  db('orders').clear('where');
}`;
  assert.deepEqual(
    findings(source, knexFiles, selectStarRule).map((finding) => finding.line),
    [4, 5, 6, 7, 11, 12, 14],
  );
});

test('uninstalled Knex and Kysely clients are recognised from their construction', () => {
  const source = `import knex from 'knex';
import { Kysely } from 'kysely';
const db = knex({ client: 'pg' });
const kdb = new Kysely<any>({} as any);
export async function run() {
  await db('orders').select('*');
  await db('orders').where('status', 'open');
  await kdb.selectFrom('orders').selectAll().execute();
}`;
  assert.deepEqual(
    findings(source, {}, selectStarRule).map((f: Finding) => f.line),
    [6, 7, 8],
  );
});

test('deferred Knex reads, async returns, and stored Knex/Kysely builders are reported', () => {
  const source = `import type { Knex } from 'knex';
import { Kysely } from 'kysely';
declare const db: Knex;
declare const kdb: Kysely;
export async function deferred() {
  const q = db('orders').where('status', 'open');
  return await q;
}
export async function deferredThen() {
  const q = db('orders').where('status', 'open');
  return q.then((rows) => rows);
}
export async function storedBuilders() {
  const kq = db('orders').where('status', 'open');
  await kq.select('*');
  const ky = kdb.selectFrom('orders').where('id', '=', 1);
  await ky.selectAll().execute();
}
export async function narrowedStored() {
  const q = db('orders').where('status', 'open');
  q.select('id');
  return await q;
}
export async function mutatedBeforeWhere() {
  const q = db('orders');
  q.select('id');
  await q.where('status', 'open');
}
export async function reassignedBeforeWhere() {
  let q = db('orders');
  q = db('orders').select('id');
  await q.where('status', 'open');
}
export async function typedBuilderImplicit(query: Knex.QueryBuilder) {
  await query.where('status', 'open');
}
export async function typedBuilderExplicit(query: Knex.QueryBuilder) {
  await query.select('*');
}`;
  assert.deepEqual(
    findings(source, { ...knexFiles, ...kyselyFiles }, selectStarRule).map((f: Finding) => f.line),
    [6, 11, 15, 17, 38],
  );
});

test('compiling a stored Kysely query does not cancel its separate execution', () => {
  const source = `import { Kysely } from 'kysely';
declare const db: Kysely;
export async function run() {
  const executed = db.selectFrom('orders').selectAll();
  await executed.execute();
  executed.compile();
  const compiled = db.selectFrom('orders').selectAll();
  compiled.compile();
  const narrowed = db.selectFrom('orders').selectAll();
  narrowed.compile();
  const unused = () => narrowed.execute();
  await narrowed.clearSelect().select('id').execute();
}`;
  assert.deepEqual(
    findings(source, kyselyFiles, selectStarRule).map((finding: Finding) => finding.line),
    [4],
  );
});

test('Knex extended filters/joins, stored subqueries, and ordered clearSelect behavior', () => {
  const source = `import type { Knex } from 'knex';
import { Kysely } from 'kysely';
declare const db: Knex;
declare const kdb: Kysely;
export async function run(ids: number[]) {
  await db('orders').leftOuterJoin('users', 'users.id', 'orders.user_id').andWhereIn('orders.id', ids);
  const sub = db('archived').select('*');
  await db('orders').select('id').whereIn('id', sub);
  const ksub = kdb.selectFrom('archived').selectAll();
  await kdb.selectFrom('orders').select('id').where('id', 'in', ksub).execute();
  const clearedKnex = db('orders').select('*');
  clearedKnex.clearSelect().select('id');
  await clearedKnex;
  await kdb.selectFrom('orders').clearSelect().selectAll().execute();
  const clearedKysely = kdb.selectFrom('orders').selectAll();
  await clearedKysely.clearSelect().select('id').execute();
}`;
  assert.deepEqual(
    findings(source, { ...knexFiles, ...kyselyFiles }, selectStarRule).map((f: Finding) => f.line),
    [6, 14],
  );
});

const axiosFiles = {
  'node_modules/axios/index.d.ts': `
    export interface AxiosInstance { get(url: string): Promise<{ data: unknown }>; post(url: string, body?: unknown): Promise<unknown> }
    export interface AxiosStatic extends AxiosInstance { create(): AxiosInstance }
    declare const axios: AxiosStatic;
    export default axios;`,
};
const httpRule = 'sequential-http-in-loop';

test('awaited fetch and axios calls in a loop are reported', () => {
  const source = `import axios from 'axios';
export async function run(urls: string[]) {
  for (const url of urls) { await fetch(url); }
  for (const url of urls) { await axios.get(url); }
  const client = axios.create();
  for (const url of urls) { const res = await client.get(url); console.log(res.data); }
  let index = 0;
  while (index < urls.length) { await axios.post(urls[index]); index++; }
}`;
  const found = findings(source, axiosFiles, httpRule);
  assert.deepEqual(
    found.map((finding: Finding) => finding.line),
    [3, 4, 6, 8],
  );
});

test('a request in a loop stays quiet when iterations depend on each other', () => {
  const source = `export async function run(urls: string[], first: string) {
  for (const url of urls) { const res = await fetch(url); if (res.ok) return res; }
  let next: string | undefined = first;
  for (const url of urls) { const res = await fetch(next ?? url); next = res.headers.get('x') ?? undefined; }
  let page = 0;
  while (page < 5) { const res = await fetch('/p?n=' + page); if (!res.ok) break; page++; }
  for await (const url of urls) { await fetch(url); }
}`;
  assert.deepEqual(findings(source, {}, httpRule), []);
});

test('requests already started together, outside a loop, or by a project function are quiet', () => {
  const source = `function get(url: string) { return url; }
export async function run(urls: string[]) {
  await Promise.all(urls.map(async (url) => { await fetch(url); }));
  await fetch('/one');
  for (const url of urls) { await get(url); }
  for (const url of ['a', 'b']) { await fetch(url); }
}`;
  assert.deepEqual(findings(source, {}, httpRule), []);
});

test('a shadowed fetch is quiet', () => {
  const source = `export async function run(urls: string[], fetch: (url: string) => Promise<void>) {
  for (const url of urls) { await fetch(url); }
}`;
  assert.deepEqual(findings(source, {}, httpRule), []);
});

test('cursor writes through destructured members and invoked closures keep a loop quiet', () => {
  // `({ next: state.next } = ...)` writes the member the request reads, and an invoked closure that
  // reassigns the cursor also carries the previous response into the next iteration.
  const source = `export async function run(state: { next?: string }, urls: string[]) {
  while (state.next) {
    const response = await fetch(state.next);
    ({ next: state.next } = { next: response.headers.get('x-next') ?? undefined });
  }
  let next: string | undefined = urls[0];
  while (next) {
    const response = await fetch(next);
    (() => { next = response.headers.get('x-next') ?? undefined; })();
  }
  for (const url of urls) { await fetch(url); }
}`;
  assert.deepEqual(
    findings(source, {}, httpRule).map(({ line }) => line),
    [11],
  );
});

test('a per-item try/catch makes the report contextual', () => {
  const source = `export async function run(urls: string[]) {
  for (const url of urls) { try { await fetch(url); } catch (error) { console.log(error); } }
}`;
  const found = findings(source, {}, httpRule);
  assert.equal(found.length, 1);
  const reason = reasonOf(found[0]);
  assert.match(reason, /handle a failure for one item and move on/);
  assert.match(reason, /preserve which failures let processing continue/);
});

function applyHttpFix(source: string) {
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const [finding] = scan(sourceFile, program).filter((candidate) => candidate.ruleId === httpRule);
    const input: SiteFixInput = { node: finding.node, sourceFile, text: sourceFile.text, finding, load: () => null };
    const fix = fixes[httpRule](input);
    if (!fix) return undefined;
    assert.ok(fix.edits);
    const [edit] = fix.edits;
    return { fix, output: sourceFile.text.slice(0, edit.start) + edit.text + sourceFile.text.slice(edit.end) };
  });
}

test('the fix batches a plain loop with Promise.all, asks for review and compiles', () => {
  const result = applyHttpFix(
    'export async function run(urls: string[]) {\n  for (const url of urls) {\n    await fetch(url);\n  }\n}\n',
  );
  assert.ok(result);
  assert.equal(result.fix.requiresReview, true);
  assert.match(result.output, /const requestItems = Array\.from\(urls\);/);
  assert.match(result.output, /requestOffset < requestItems\.length; requestOffset \+= 8/);
  assert.match(
    result.output,
    /await Promise\.all\(requestItems\.slice\(requestOffset, requestOffset \+ 8\)\.map\(async \(url\) => \{/,
  );
  assert.match(result.output, /await fetch\(url\);/);
  const errors = withProgram(
    `declare function fetch(url: string): Promise<unknown>;
${result.output}`,
    {},
    (program: ProgramAdapter, sourceFile: SourceFile) =>
      ts
        .getPreEmitDiagnostics(typeScriptProgramOf(program), sourceFile)
        .filter((diagnostic) => diagnostic.category === ts.DiagnosticCategory.Error)
        .map((diagnostic) => ts.flattenDiagnosticMessageText(diagnostic.messageText, ' ')),
  );
  assert.deepEqual(errors, []);
});

test('the fix declines a loop with a comment inside', () => {
  const commented = applyHttpFix(
    'export async function run(urls: string[]) {\n  for (const url of urls) {\n    // keep order\n    await fetch(url);\n  }\n}\n',
  );
  assert.equal(commented, undefined);
});

const mongooseFiles = {
  'node_modules/mongoose/index.d.ts': `
    export interface Query<T> extends PromiseLike<T> { session(value: unknown): Query<T>; lean(): Query<T> }
    export class Model<T> {
      static findById(id: string): Query<{ balance: number; name: string; save(options?: object): Promise<unknown> }>;
      static updateOne(filter: object, update: object, options?: object): Promise<unknown>;
      save(options?: object): Promise<this>;
    }`,
  'models.ts': `
    import { Model } from 'mongoose';
    export class Account extends Model<unknown> { balance!: number; name!: string; }`,
};
const raceRule = 'check-then-update-race';

test('a numeric field changed on a read document and saved is reported', () => {
  const source = `import { Account } from './models';
export async function withdraw(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance -= amount;
  await account.save();
}
export async function deposit(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance = account.balance + amount;
  await account.save();
}`;
  const found = findings(source, mongooseFiles, raceRule);
  assert.deepEqual(
    found.map((finding: Finding) => finding.line),
    [5, 10],
  );
  assert.match(reasonOf(found[0]), /request handler/);
});

test('an update computed from the read value is reported', () => {
  const source = `import { Account } from './models';
export async function withdraw(id: string, amount: number) {
  const account = await Account.findById(id);
  await Account.updateOne({ _id: id }, { balance: account.balance - amount });
}`;
  assert.equal(findings(source, mongooseFiles, raceRule).length, 1);
});

test('a bare session reports while a transaction callback or a non-numeric edit is quiet', () => {
  const source = `import { Account } from './models';
declare const session: object;
declare const connection: { transaction(run: () => Promise<void>): Promise<void> };
export async function a(id: string, amount: number) {
  const account = await Account.findById(id).session(session);
  account.balance -= amount;
  await account.save({ session });
}
export async function aQuoted(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance -= amount;
  await account.save({ 'session': session });
}
export async function aQuotedTransaction(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance -= amount;
  await account.save({ 'transaction': session });
}
export async function b(id: string, amount: number) {
  await connection.transaction(async () => {
    const account = await Account.findById(id);
    account.balance -= amount;
    await account.save();
  });
}
export async function c(id: string) {
  const account = await Account.findById(id);
  account.name = 'x';
  await account.save();
}
export async function d(id: string, amount: number) {
  const account = await Account.findById(id);
  await Account.updateOne({ _id: id }, { balance: amount });
}`;
  assert.deepEqual(
    findings(source, mongooseFiles, raceRule).map(({ line }) => line),
    [7, 12, 17],
  );
});

test('the transaction callback needs to include the original read', () => {
  const source = `import { Account } from './models';
declare const connection: { transaction(run: (session: object) => Promise<void>): Promise<void> };
export async function outside(id: string, amount: number) {
  const account = await Account.findById(id);
  await connection.transaction(async (session) => {
    await Account.updateOne({ _id: id }, { balance: account.balance - amount }, { session });
  });
}
export async function inside(id: string, amount: number) {
  await connection.transaction(async (session) => {
    const account = await Account.findById(id).session(session);
    await Account.updateOne({ _id: id }, { balance: account.balance - amount }, { session });
  });
}`;
  assert.deepEqual(
    findings(source, mongooseFiles, raceRule).map(({ line }) => line),
    [6],
  );
});

test('a write-only transaction option cannot protect the earlier read', () => {
  const source = [
    "import {Account} from './models';",
    'declare const tx:object; declare const unknown:object;',
    'export async function update(id:string) {',
    '  const account = await Account.findById(id);',
    "  account.balance -= 1; await account.save({...{'transaction': tx}});",
    "  account.balance -= 1; await account.save({transaction: tx, ...{'transaction': undefined}});",
    '  account.balance -= 1; await account.save({...{other: 1}});',
    '}',
  ].join('\n');
  assert.deepEqual(
    findings(source, mongooseFiles, raceRule).map(({ line }) => line),
    [5, 6, 7],
  );
});

const stripeFiles = {
  'node_modules/stripe/index.d.ts': `
    declare class Stripe {
      paymentIntents: { create(params: object, options?: { idempotencyKey?: string }): Promise<unknown> };
      customers: { create(params: object, options?: { idempotencyKey?: string }): Promise<unknown> };
      subscriptions: { create(params: object, options?: { idempotencyKey?: string }): Promise<unknown> };
      transfers: {
        createReversal(id: string, params?: object, options?: { idempotencyKey?: string }): Promise<unknown>;
      };
    }
    export default Stripe;`,
};
const paymentRule = 'payment-missing-idempotency-key';

test('a Stripe money call without an idempotency key is reported', () => {
  const source = `import Stripe from 'stripe';
const stripe = new Stripe();
export async function charge(amount: number) { return stripe.paymentIntents.create({ amount }); }`;
  assert.equal(findings(source, stripeFiles, paymentRule).length, 1);
});

test('a Stripe call with a key, a non-money resource, or a non-Stripe client is quiet', () => {
  const source = `import Stripe from 'stripe';
const stripe = new Stripe();
const other = { paymentIntents: { create(params: object) { return params; } } };
export async function run(amount: number, options: { idempotencyKey: string }, key: string) {
  await stripe.paymentIntents.create({ amount }, { idempotencyKey: key });
  await stripe.paymentIntents.create({ amount }, { 'idempotencyKey': key });
  await stripe.paymentIntents.create({ amount }, { ['idempotencyKey']: key });
  await stripe.paymentIntents.create({ amount }, { other: 1, 'idempotencyKey': key });
  await stripe.paymentIntents.create({ amount }, { ...options });
  await stripe.paymentIntents.create({ amount }, options);
  await stripe.customers.create({ name: 'x' });
  other.paymentIntents.create({ amount });
}`;
  assert.deepEqual(findings(source, stripeFiles, paymentRule), []);
});

test('Stripe idempotency evidence follows the last effective option', () => {
  const source = [
    "import Stripe from 'stripe'; const stripe = new Stripe();",
    'declare const unknown: object;',
    "stripe.paymentIntents.create({}, {'idempotencyKey':'event'});",
    "stripe.paymentIntents.create({}, {...unknown, ['idempotencyKey']: undefined});",
    'stripe.paymentIntents.create({}, {idempotencyKey:undefined, ...unknown});',
    "stripe.paymentIntents.create({}, {idempotencyKey:'event', ...{'idempotencyKey':''}});",
    'stripe.paymentIntents.create({}, {...{other: 1}});',
  ].join('\n');
  assert.deepEqual(
    findings(source, stripeFiles, paymentRule).map(({ line }) => line),
    [4, 6, 7],
  );
});

test('Stripe subscriptions and transfer reversals without a key are reported, a key in any options slot is quiet', () => {
  const source = [
    "import Stripe from 'stripe'; const stripe = new Stripe();",
    'declare const options: object;',
    'stripe.subscriptions.create({ customer: "c" });',
    'stripe.transfers.createReversal("tr_1", { amount: 5 });',
    'stripe.subscriptions.create({ customer: "c" }, { idempotencyKey: "k" });',
    'stripe.transfers.createReversal("tr_1", { amount: 5 }, { idempotencyKey: "k" });',
    'stripe.transfers.createReversal("tr_1", options);',
    'declare const args: [object, { idempotencyKey: string }];',
    'stripe.subscriptions.create(...args);',
  ].join('\n');
  assert.deepEqual(
    findings(source, stripeFiles, paymentRule).map(({ line }) => line),
    [3, 4],
  );
});

const adyenFiles = {
  'node_modules/@adyen/api-library/index.d.ts': `
    interface RequestOptions { idempotencyKey?: string }
    declare class PaymentsApi { payments(request: object, options?: RequestOptions): Promise<unknown> }
    declare class ModificationsApi {
      captureAuthorisedPayment(psp: string, request: object, options?: RequestOptions): Promise<unknown>;
      refundCapturedPayment(psp: string, request: object, options?: RequestOptions): Promise<unknown>;
      cancelAuthorisedPaymentByPspReference(psp: string, request: object, options?: RequestOptions): Promise<unknown>;
    }
    export declare class CheckoutAPI { PaymentsApi: PaymentsApi; ModificationsApi: ModificationsApi }`,
};

test('Adyen payments, captures and refunds without an idempotencyKey are reported', () => {
  const source = [
    "import { CheckoutAPI } from '@adyen/api-library'; declare const checkout: CheckoutAPI;",
    'checkout.PaymentsApi.payments({ amount: 5 });',
    'checkout.ModificationsApi.captureAuthorisedPayment("psp", { amount: 5 });',
    'checkout.ModificationsApi.refundCapturedPayment("psp", { amount: 5 }, { other: 1 });',
  ].join('\n');
  assert.deepEqual(
    findings(source, adyenFiles, paymentRule).map(({ line }) => line),
    [2, 3, 4],
  );
});

test('Adyen calls with a key, reused options, a cancel or a look-alike client are quiet', () => {
  const source = [
    "import { CheckoutAPI } from '@adyen/api-library'; declare const checkout: CheckoutAPI;",
    'declare const requestOptions: { idempotencyKey: string };',
    'const local = { PaymentsApi: { payments(request: object) { return request; } } };',
    'checkout.PaymentsApi.payments({ amount: 5 }, { idempotencyKey: "k" });',
    'checkout.ModificationsApi.refundCapturedPayment("psp", { amount: 5 }, requestOptions);',
    'checkout.ModificationsApi.cancelAuthorisedPaymentByPspReference("psp", {});',
    'local.PaymentsApi.payments({ amount: 5 });',
    'declare const args: [object, { idempotencyKey: string }];',
    'checkout.PaymentsApi.payments(...args);',
  ].join('\n');
  assert.deepEqual(findings(source, adyenFiles, paymentRule), []);
});

const payPalFiles = {
  'node_modules/@paypal/paypal-server-sdk/index.d.ts': `
    interface Request { paypalRequestId?: string; [key: string]: unknown }
    export declare class PaymentsController {
      captureAuthorizedPayment(request: Request): Promise<unknown>;
      refundCapturedPayment(request: Request): Promise<unknown>;
    }
    export declare class OrdersController { captureOrder(request: Request): Promise<unknown> }`,
};

test('PayPal captures and refunds without a paypalRequestId are reported; with one, or an order capture, are quiet', () => {
  const source = [
    "import { OrdersController, PaymentsController } from '@paypal/paypal-server-sdk';",
    'declare const payments: PaymentsController; declare const orders: OrdersController; declare const request: object;',
    'payments.refundCapturedPayment({ captureId: "c", body: {} });',
    'payments.captureAuthorizedPayment({ authorizationId: "a" });',
    'payments.refundCapturedPayment({ captureId: "c", paypalRequestId: "k" });',
    'payments.refundCapturedPayment(request);',
    'orders.captureOrder({ id: "o" });',
  ].join('\n');
  assert.deepEqual(
    findings(source, payPalFiles, paymentRule).map(({ line }) => line),
    [3, 4],
  );
});

const payPalLegacyFiles = {
  'node_modules/@paypal/checkout-server-sdk/index.d.ts': `
    declare class Request { requestBody(body: object): void; payPalRequestId(id: string): void; headers: Record<string, string> }
    declare const sdk: {
      core: { PayPalHttpClient: new (environment: object) => { execute(request: Request): Promise<unknown> } };
      payments: { CapturesRefundRequest: new (id: string) => Request; CapturesGetRequest: new (id: string) => Request };
    };
    export default sdk;`,
};

test('a legacy PayPal refund request executed without PayPal-Request-Id is reported', () => {
  const source = `import paypal from '@paypal/checkout-server-sdk';
const client = new paypal.core.PayPalHttpClient({});
export async function refund(captureId: string) {
  const request = new paypal.payments.CapturesRefundRequest(captureId);
  request.requestBody({ amount: { value: '5', currency_code: 'USD' } });
  return client.execute(request);
}`;
  assert.deepEqual(
    findings(source, payPalLegacyFiles, paymentRule).map(({ line }) => line),
    [6],
  );
});

test('a legacy PayPal request sent through a project client interface is quiet', () => {
  const source = `import paypal from '@paypal/checkout-server-sdk';
interface KeyedClient { execute(request: object): Promise<unknown> }
declare const keyedClient: KeyedClient;
export async function refund(captureId: string) {
  const request = new paypal.payments.CapturesRefundRequest(captureId);
  return keyedClient.execute(request);
}`;
  assert.deepEqual(findings(source, payPalLegacyFiles, paymentRule), []);
});

test('a legacy PayPal request with the header set, passed to a helper, or a read request is quiet', () => {
  const source = `import paypal from '@paypal/checkout-server-sdk';
const client = new paypal.core.PayPalHttpClient({});
declare function withRequestId(request: object): void;
declare function configure(options: { viaShorthand: object }): void;
const keyedClient = {
  async execute(request: { payPalRequestId(id: string): void }) {
    request.payPalRequestId('stable-id');
    return client.execute(request);
  },
};
export async function run(captureId: string, key: string) {
  const viaMethod = new paypal.payments.CapturesRefundRequest(captureId);
  viaMethod.payPalRequestId(key);
  await client.execute(viaMethod);
  const viaHeader = new paypal.payments.CapturesRefundRequest(captureId);
  viaHeader.headers['PayPal-Request-Id'] = key;
  await client.execute(viaHeader);
  const viaHelper = new paypal.payments.CapturesRefundRequest(captureId);
  withRequestId(viaHelper);
  await client.execute(viaHelper);
  const read = new paypal.payments.CapturesGetRequest(captureId);
  await client.execute(read);
  const viaShorthand = new paypal.payments.CapturesRefundRequest(captureId);
  configure({ viaShorthand });
  await client.execute(viaShorthand);
  const viaWrapper = new paypal.payments.CapturesRefundRequest(captureId);
  await keyedClient.execute(viaWrapper);
}`;
  assert.deepEqual(findings(source, payPalLegacyFiles, paymentRule), []);
});

const expressFiles = {
  'node_modules/express/index.d.ts': `
    export interface Request {
      body: { id: string; eventId: string; accountId: string };
      headers: Record<string, string>;
      get(name: string): string;
      header(name: string): string;
    }
    export interface Response { sendStatus(code: number): void }
    export interface Application {
      post(
        path: string,
        handler: (req: Request, res: Response, next: (err?: unknown) => void) => unknown,
      ): void;
      get(path: string, handler: (req: Request, res: Response) => unknown): void;
    }
    declare function express(): Application;
    export default express;`,
  'node_modules/mongoose/index.d.ts': `
    export class Model<T> {
      static create(doc: object): Promise<unknown>;
      static findOne(filter: object): Promise<unknown>;
      static updateOne(filter: object, update: object): Promise<unknown>;
    }`,
  'models.ts': "import { Model } from 'mongoose';\nexport class Payment extends Model<unknown> {}",
};
const webhookRule = 'webhook-missing-idempotency-check';

test('a webhook route that inserts without a prior lookup is reported as contextual', () => {
  const source = `import express from 'express';
import { Payment } from './models';
const app = express();
app.post('/webhooks/stripe', async (req, res) => {
  await Payment.create({ eventId: req.body.id });
  res.sendStatus(200);
});`;
  const found = findings(source, expressFiles, webhookRule);
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});

test('a lookup before insertion is not atomic; updates, unrelated routes and reads stay quiet', () => {
  const source = `import express from 'express';
import { Payment } from './models';
const app = express();
app.post('/webhooks/stripe', async (req, res) => {
  const seen = await Payment.findOne({ eventId: req.body.id });
  if (!seen) await Payment.create({ eventId: req.body.id });
  res.sendStatus(200);
});
app.post('/webhooks/paddle', async (req, res) => {
  await Payment.updateOne({ eventId: req.body.id }, { status: 'paid' });
  res.sendStatus(200);
});
app.post('/orders', async (req, res) => {
  await Payment.create({ eventId: req.body.id });
  res.sendStatus(200);
});
app.get('/webhooks/ping', async (req, res) => {
  await Payment.create({ eventId: req.body.id });
  res.sendStatus(200);
});`;
  assert.deepEqual(
    findings(source, expressFiles, webhookRule).map(({ line }) => line),
    [6],
  );
});

test('pg conflict handling needs an event ID that survives webhook retries', () => {
  const source = `import express from 'express';
import { Pool } from 'pg';
const app = express();
const pool = new Pool();
app.post('/webhooks/generated', async (req, res) => {
  await pool.query('INSERT INTO events (event_id) VALUES (gen_random_uuid()) ON CONFLICT (event_id) DO NOTHING');
});
app.post('/webhooks/provided', async (req, res) => {
  await pool.query('INSERT INTO events (event_id) VALUES ($1) ON CONFLICT (event_id) DO NOTHING', [req.body.id]);
});`;
  assert.deepEqual(
    findings(source, { ...expressFiles, ...pgFiles }, webhookRule).map(({ line }) => line),
    [6],
  );
});

test('webhook inserts require conflict handling on the same event identity', () => {
  const source = [
    "import express from 'express'; import {db, events, other} from 'drizzle-orm';",
    'const app = express();',
    "app.post('/webhook', async (req,res) => {",
    '  if(req.body.flag) { await db.query("SELECT 1"); } else { await db.insert(events).values({eventId:req.body.id}); }',
    '});',
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values([{eventId:req.body.id}]).onConflictDoNothing({target:events.eventId}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:[events.eventId]}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values([{eventId:req.body.id}]); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:other.eventId}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.name}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:[other.eventId]}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:[events.name]}); });",
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string;name:string}; export declare const other: typeof events;',
      'export declare const db: {query(s:string):unknown;insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):unknown}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [4, 9, 10, 11, 12, 13],
  );
});

test('an atomic event claim with an empty-result early return guards later inserts', () => {
  const claim =
    'const claimed = await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId});';
  const source = [
    "import express from 'express'; import {db, events} from 'drizzle-orm'; import { Payment } from './models';",
    'const app = express();',
    `app.post('/webhook', async (req,res) => { ${claim} if (!claimed.length) return; await Payment.create({eventId:req.body.id}); });`,
    `app.post('/webhook', async (req,res) => { ${claim} if (claimed.length === 0) { res.sendStatus(200); return; } await Payment.create({eventId:req.body.id}); });`,
    `app.post('/webhook', async (req,res) => { ${claim} await Payment.create({eventId:req.body.id}); });`,
    `app.post('/webhook', async (req,res) => { ${claim} if (claimed.length) return; await Payment.create({eventId:req.body.id}); });`,
    "app.post('/webhook', async (req,res) => { const seen = await db.query('SELECT 1'); if (!seen) return; await Payment.create({eventId:req.body.id}); });",
    `app.post('/webhook', async (req,res) => { ${claim} if (!claimed.length) { await Payment.create({eventId:req.body.id}); return; } });`,
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string}; export declare const db: {query(s:string):unknown;',
      'insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):{returning(fields:unknown):Promise<unknown[]>}}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [5, 6, 7, 8],
  );
});

test('a claimed first row, a thrown conflict and loose empty checks also guard later inserts', () => {
  const insert =
    'await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId});';
  const handler = (claim: string) =>
    `app.post('/webhook', async (req,res) => { ${claim} await Payment.create({eventId:req.body.id}); });`;
  const source = [
    "import express from 'express'; import {db, events} from 'drizzle-orm'; import { Payment } from './models';",
    'const app = express();',
    handler(`const [claimed] = ${insert} if (!claimed) return;`),
    handler(`const claimed = ${insert} if (!claimed.length) throw new Error('duplicate');`),
    handler(`const claimed = ${insert} if (claimed.length == 0) return;`),
    handler(`const claimed = ${insert} if (claimed.length < 1) return;`),
    handler(`const claimed = ${insert} if (!claimed) return;`),
    handler(`const [claimed] = ${insert} if (!claimed.length) return;`),
    handler(`const [claimed = {}] = ${insert} if (!claimed) return;`),
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string}; export declare const db: {query(s:string):unknown;',
      'insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):{returning(fields:unknown):Promise<unknown[]>}}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [7, 8, 9],
  );
});

test('a post() on an untyped object is quiet for webhook paths', () => {
  const source = `const app = { post(path: string, handler: () => void) { handler(); } };
const db = { create(doc: object) { return doc; } };
app.post('/webhooks/stripe', () => { db.create({}); });`;
  assert.deepEqual(findings(source, {}, webhookRule), []);
});

test('non-stable claim keys and aliased next() calls do not guard later webhook inserts', () => {
  const source = [
    "import express from 'express'; import crypto from 'node:crypto'; import {db, events} from 'drizzle-orm'; import { Payment } from './models';",
    'const app = express();',
    "app.post('/webhook', async (req,res) => { const claimed = await db.insert(events).values({eventId:req.body.accountId}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return; await Payment.create({eventId:req.body.id}); });",
    "app.post('/webhook', async (req,res) => { const claimed = await db.insert(events).values({eventId:req.body.id ?? crypto.randomUUID()}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return; await Payment.create({eventId:req.body.id}); });",
    "app.post('/webhook', async (req,res,next) => { const advance = next; const claimed = await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return advance(); }, async (req,res) => { await Payment.create({eventId:req.body.id}); });",
    "app.post('/webhook', async (req,res,next) => { const callNext = () => next(); const claimed = await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return callNext(); }, async (req,res) => { await Payment.create({eventId:req.body.id}); });",
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string}; export declare const db: {query(s:string):unknown;',
      'insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):{returning(fields:unknown):Promise<unknown[]>}}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [3, 4, 5, 6],
  );
});

test('claim keys read through fallbacks and request header getters stay stable', () => {
  const claim = (value: string): string =>
    `const claimed = await db.insert(events).values({eventId:${value}}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return res.sendStatus(200); await Payment.create({eventId:req.body.id});`;
  const source = [
    "import express from 'express'; import crypto from 'node:crypto'; import {db, events} from 'drizzle-orm'; import { Payment } from './models';",
    'const app = express();',
    `app.post('/webhook', async (req,res) => { const body = req.body; ${claim('body.eventId ?? body.id')} });`,
    `app.post('/webhook', async (req,res) => { ${claim("req.get('X-GitHub-Delivery')")} });`,
    `app.post('/webhook', async (req,res) => { ${claim("req.get('X-Request-Id')")} });`,
    `app.post('/webhook', async (req,res) => { const body = req.body; ${claim('body.eventId ?? crypto.randomUUID()')} });`,
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string};',
      'export declare const db: {query(s:string):unknown;',
      'insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):{returning(fields:unknown):Promise<unknown[]>}}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [5, 6],
  );
});

test('Knex chain steps written as bracket access are followed like dot access', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function run() {
  await db('orders').select('*')['clearSelect']().select('id');
  const q = db('orders').select('*');
  q['clearSelect']().select('id');
  await q;
  await db('orders')['select']('*');
}`;
  assert.deepEqual(
    findings(source, knexFiles, selectStarRule).map(({ line }) => line),
    [8],
  );
});

test('Knex clear() resets the projection under both names and through a constant target', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
const projection = 'select';
declare const dynamic: string;
export async function run() {
  await db('orders').select('*').clear('columns').select('id');
  await db('orders').select('*').clear(projection).select('id');
  await db('orders').select('*').clear(dynamic).select('id');
  await db('orders').select('*').clear('where');
}`;
  assert.deepEqual(
    findings(source, knexFiles, selectStarRule).map(({ line }) => line),
    [9],
  );
});

test('a builder stored in an object or array literal is quiet, while a plainly awaited one is reported', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function stored() {
  const q = db('orders').select('*');
  const holder = { query: q };
  holder.query.clearSelect().select('id');
  await q;
}
export async function awaited() {
  const q = db('orders').select('*');
  await q;
}`;
  assert.deepEqual(
    findings(source, knexFiles, selectStarRule).map(({ line }) => line),
    [10],
  );
});

test('an empty .select() on a typed builder has no known projection history and stays quiet', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function narrowed() {
  const q = db('orders').select('id');
  q.where('status', 'open');
  await q.select();
}
export async function typed(query: Knex.QueryBuilder) {
  await query.select('*');
}
export async function fresh() {
  await db('orders').select();
}`;
  assert.deepEqual(
    findings(source, knexFiles, selectStarRule).map(({ line }) => line),
    [9, 12],
  );
});

test('Kysely $if and $call replace the projection only when the callback drops the builder it was given', () => {
  const source = `import { Kysely } from 'kysely';
declare const db: Kysely;
export async function run() {
  await db.selectFrom('orders').selectAll().$if(true, () => db.selectFrom('orders').select('id')).execute();
  await db.selectFrom('orders').selectAll().$if(true, (qb) => qb.where('id', '=', 1)).execute();
  await db.selectFrom('orders').selectAll().$call((qb: any) => qb.where('id', '=', 1)).execute();
  await db.selectFrom('orders').selectAll().$call((qb: any) => qb.clearSelect().select('id')).execute();
  await db.selectFrom('orders').selectAll().$call(() => db.selectFrom('orders').select('id')).execute();
}`;
  assert.deepEqual(
    findings(source, { ...knexFiles, ...kyselyFiles }, selectStarRule).map(({ line }) => line),
    [5, 6],
  );
});

test('a declared next() wrapper is not treated as advancing the chain before the claim', () => {
  const claim =
    'const claimed = await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId});';
  const source = [
    "import express from 'express'; import {db, events} from 'drizzle-orm'; import { Payment } from './models';",
    'const app = express();',
    `app.post('/webhook', async (req,res,next) => { const advance = () => next(); ${claim} if (!claimed.length) return res.sendStatus(200); advance(); }, async (req,res) => { await Payment.create({eventId:req.body.id}); });`,
    `app.post('/webhook', async (req,res,next) => { const advance = next; ${claim} if (!claimed.length) return advance(); }, async (req,res) => { await Payment.create({eventId:req.body.id}); });`,
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string};',
      'export declare const db: {query(s:string):unknown;',
      'insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):{returning(fields:unknown):Promise<unknown[]>}}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [4],
  );
});

test('Knex distinct(*) and first(*) transfer every column while named columns stay quiet', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function run() {
  await db('orders').distinct('*');
  await db('orders').first('*');
  await db('orders').first(['*']);
  await db('orders').distinct('id');
  await db('orders').first('id', 'total');
}`;
  const found = findings(source, knexFiles, selectStarRule);
  assert.deepEqual(
    found.map(({ line }) => line),
    [4, 5, 6],
  );
  assert.match(found[0].message, /distinct\('\*'\)/);
  assert.match(found[1].message, /first\('\*'\)/);
});

test('a Knex builder returned from an async function is executed by promise assimilation', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function bare() {
  return db('orders');
}
export async function filtered() {
  return db('orders').where('status', 'open');
}
export async function narrowed() {
  return db('orders').select('id');
}
export function sync() {
  return db('orders');
}
export const arrowed = async () => db('orders').where('id', 1);`;
  assert.deepEqual(
    findings(source, knexFiles, selectStarRule).map(({ line }) => line),
    [4, 7, 15],
  );
});

test('a Knex projection cleared without a later column list reports the wildcard it runs', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function run() {
  await db('orders').select('*').clearSelect();
  await db('orders').select('*').clear('select');
  await db('orders').where('id', 1).clearSelect();
  await db('orders').select('id').clearSelect().select('total');
  await db('orders').select('*').clear('where');
}`;
  assert.deepEqual(
    findings(source, knexFiles, selectStarRule).map(({ line }: Finding) => line),
    [4, 5, 6, 8],
  );
});

test('Kysely callbacks only replace the projection when their returned builder proves it', () => {
  const source = `import { Kysely } from 'kysely';
declare const db: Kysely;
declare const other: any;
declare function condition(): boolean;
const narrow = (qb: any) => qb.where('id', '=', 1);
export async function run() {
  await db.selectFrom('orders').selectAll().$call((qb) => { other.clearSelect(); return qb.where('id', '=', 1); }).execute();
  await db.selectFrom('orders').selectAll().$call((qb) => { qb.clearSelect(); return qb; }).execute();
  await db.selectFrom('orders').selectAll().$call((qb) => { const cleared = qb.clearSelect(); return qb; }).execute();
  await db.selectFrom('orders').selectAll().$call(narrow).execute();
  await db.selectFrom('orders').selectAll().$call((qb) => qb.clearSelect().select('id')).execute();
  await db.selectFrom('orders').selectAll().$call((qb) => { if (condition()) return db.selectFrom('orders').select('id'); return qb; }).execute();
  await db.selectFrom('orders').selectAll().$call((qb) => { qb = db.selectFrom('orders').select('id'); return qb; }).execute();
  await db.selectFrom('orders').selectAll().$if(condition(), (qb) => qb.clearSelect()).execute();
}`;
  assert.deepEqual(
    findings(source, { ...knexFiles, ...kyselyFiles }, selectStarRule).map(({ line }: Finding) => line),
    [7, 8, 9, 10, 14],
  );
});

test('a builder that is never executed or consumed stays quiet', () => {
  const source = `import type { Knex } from 'knex';
import { Kysely } from 'kysely';
declare const db: Knex;
declare const kdb: Kysely;
export function makeKnex() {
  const unused = db('orders').select('*');
}
export function makeKysely() {
  const unused = kdb.selectFrom('orders').selectAll();
}
export async function awaited() {
  await db('orders').select('*');
}
export async function returned() {
  return kdb.selectFrom('orders').selectAll().execute();
}`;
  assert.deepEqual(
    findings(source, { ...knexFiles, ...kyselyFiles }, selectStarRule).map(({ line }: Finding) => line),
    [12, 15],
  );
});

test('a mutable clear target is not read as its initializer', () => {
  const source = `import type { Knex } from 'knex';
declare const db: Knex;
export async function run() {
  let target = 'where';
  target = 'select';
  await db('orders').select('*').clear(target).select('id');
}`;
  assert.deepEqual(findings(source, knexFiles, selectStarRule), []);
});
