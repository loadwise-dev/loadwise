// `builder.toQuery()` and `builder.toString()` inline a Knex builder's bound values into SQL text, so a request
// value bound with `where(...)` and then concatenated into raw SQL is injectable.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const packages = {
  ...stubs.express,
  'node_modules/knex/index.d.ts': [
    'export interface Knex { raw(text: string, bindings?: unknown[]): unknown; (table: string): QueryBuilder }',
    'export interface QueryBuilder { where(column: string, value: unknown): QueryBuilder;',
    '  toQuery(): string; toString(): string; toSQL(): { sql: string; bindings: unknown[] } }',
    'type KnexQueryBuilder = QueryBuilder; export declare namespace Knex { type QueryBuilder = KnexQueryBuilder }',
    'export declare function knex(config: object): Knex; export default knex;',
  ].join('\n'),
};

function knexFindings(source: string) {
  return lintBothWays(source, packages)
    .typed.filter((finding: LocatedFinding) => finding.ruleId === 'knex-raw-dynamic-text')
    .map((finding: LocatedFinding) => [finding.line, finding.contextualReason ? 'C' : 'D']);
}

function route(body: string) {
  return [
    "import express from 'express';",
    "import knex from 'knex';",
    'const db = knex({});',
    'const app = express();',
    `app.get('/x', (req, res) => {`,
    body,
    '});',
  ].join('\n');
}

test('a request value bound into a builder and inlined with toQuery() is reported as default', () => {
  const source = route(
    [
      "const inner = db('posts').where('author', String(req.query.author));",
      "db.raw('select count(*) from (' + inner.toQuery() + ') as sub');",
    ].join('\n'),
  );
  assert.deepEqual(knexFindings(source), [[7, 'D']]);
});

test('toString() on an inline builder chain carries the bound request value', () => {
  const source = route("db.raw(`(${db('posts').where('id', String(req.query.id)).toString()})`);");
  assert.deepEqual(knexFindings(source), [[6, 'D']]);
});

test('a reassigned builder keeps the request value an earlier where() bound', () => {
  const source = route(
    [
      "let inner = db('posts').where('author', String(req.query.author));",
      "if (req.query.limit) inner = inner.where('flag', 1);",
      'db.raw(`(${inner.toQuery()})`);',
    ].join('\n'),
  );
  assert.deepEqual(knexFindings(source), [[8, 'D']]);
});

test('a builder with only fixed bindings stays contextual and names the inlined values', () => {
  const source = route(
    ["const inner = db('posts').where('author', 'admin');", "db.raw('(' + inner.toQuery() + ')');"].join('\n'),
  );
  assert.deepEqual(knexFindings(source), [[7, 'C']]);
  const [finding] = lintBothWays(source, packages).typed.filter(
    (candidate: LocatedFinding) => candidate.ruleId === 'knex-raw-dynamic-text',
  );
  assert.match(finding.contextualReason ?? '', /inlines its bound values.*toSQL\(\)/);
});

test('other untraced dynamic text keeps the generic reason', () => {
  const source = [
    "import knex from 'knex';",
    'const db = knex({});',
    "export function list(column: string) { return db.raw('select ' + column + ' from posts'); }",
  ].join('\n');
  const [finding] = lintBothWays(source, packages).typed.filter(
    (candidate: LocatedFinding) => candidate.ruleId === 'knex-raw-dynamic-text',
  );
  assert.match(finding?.contextualReason ?? '', /^No request value was traced/);
});

test('toSQL() with separate bindings is not reported', () => {
  const source = route(
    [
      "const { sql, bindings } = db('posts').where('author', String(req.query.author)).toSQL();",
      "db.raw('(' + sql + ')', bindings);",
    ].join('\n'),
  );
  assert.deepEqual(knexFindings(source), []);
});

test('a reassigned builder compiled with toSQL() and its sql read directly are not reported', () => {
  const source = route(
    [
      "let inner = db('posts').where('author', String(req.query.author));",
      "if (req.query.limit) inner = inner.where('flag', 1);",
      'const { sql, bindings } = inner.toSQL();',
      'db.raw(`(${sql})`, bindings);',
      'db.raw(inner.toSQL().sql, inner.toSQL().bindings);',
    ].join('\n'),
  );
  assert.deepEqual(knexFindings(source), []);
});

test('a sql field that does not come from a Knex toSQL() is still reported', () => {
  const source = route(
    [
      'const { sql } = { sql: String(req.query.text) };',
      'const compiled = { toSQL: () => ({ sql: String(req.query.text) }) };',
      "db.raw('(' + sql + ')');",
      "db.raw('(' + compiled.toSQL().sql + ')');",
    ].join('\n'),
  );
  assert.deepEqual(knexFindings(source), [
    [8, 'D'],
    [9, 'D'],
  ]);
});

test('a toSQL() result is trusted only when every value reaching the builder is a Knex builder', () => {
  const source = route(
    [
      "let current: any = db('posts').where('id', 1);",
      'if (req.query.swap) current = { toSQL: () => ({ sql: String(req.query.text) }) };',
      "db.raw('(' + current.toSQL().sql + ')');",
    ].join('\n'),
  );
  assert.equal(knexFindings(source).length, 1);
});

test('a stable compiled toSQL() binding read through .sql is not reported', () => {
  const source = route(
    [
      "const compiled = db('posts').where('author', String(req.query.author)).toSQL();",
      "db.raw('(' + compiled.sql + ')', compiled.bindings);",
    ].join('\n'),
  );
  assert.deepEqual(knexFindings(source), []);
});

test('a reassignable compiled binding stays reported', () => {
  const source = route(
    [
      "let compiled = db('posts').toSQL();",
      'if (req.query.swap) compiled = { sql: String(req.query.text), bindings: [] };',
      "db.raw('(' + compiled.sql + ')', compiled.bindings);",
    ].join('\n'),
  );
  assert.equal(knexFindings(source).length, 1);
});

test('a request value bound by an in-place builder call is traced like the chained form', () => {
  const chained = route(
    ["const query = db('posts').where('id', String(req.query.id));", "db.raw('(' + query.toQuery() + ')');"].join('\n'),
  );
  const standalone = route(
    [
      "const query = db('posts');",
      "query.where('id', String(req.query.id));",
      "db.raw('(' + query.toQuery() + ')');",
    ].join('\n'),
  );
  assert.deepEqual(knexFindings(chained), [[7, 'D']]);
  assert.deepEqual(knexFindings(standalone), [[8, 'D']]);
});

test('a cloned builder does not inherit the bindings added to the clone', () => {
  const source = route(
    [
      "const query = db('posts').where('flag', 1);",
      "const other = query.clone().where('id', String(req.query.id));",
      "db.raw('(' + query.toQuery() + ')');",
    ].join('\n'),
  );
  assert.deepEqual(knexFindings(source), [[8, 'C']]);
});

test('many conditional reassignments of a builder keep the analysis linear and the bindings traced', () => {
  const filters = Array.from(
    { length: 16 },
    (_, index) => `if (req.query.f${index}) query = query.where('c${index}', ${index});`,
  );
  const source = route(
    [
      "let query = db('posts');",
      ...filters,
      "query = query.where('author', String(req.query.author));",
      "db.raw('(' + query.toQuery() + ')');",
      'db.raw(query.toSQL().sql, query.toSQL().bindings);',
    ].join('\n'),
  );
  assert.deepEqual(knexFindings(source), [[24, 'D']]);
});

test('a builder reassigned from a helper that returns its annotated Knex builder stays a verified toSQL() source', () => {
  const helper = (returned: string) =>
    [
      "import type { Knex } from 'knex';",
      `function applyFilter(rootQuery: Knex.QueryBuilder, other: any) { rootQuery.where('x', 1); return { query: ${returned}, joined: true }; }`,
    ].join('\n');
  const body = [
    "let countQuery = db('posts').where('author', String(req.query.author));",
    'if (req.query.filter) countQuery = applyFilter(countQuery, req.query.filter).query;',
    'const { sql, bindings } = countQuery.toSQL();',
    'db.raw(`(${sql})`, bindings);',
  ].join('\n');
  assert.deepEqual(knexFindings(`${helper('rootQuery')}\n${route(body)}`), []);
  // Without installed types the `Knex.QueryBuilder` annotation still names the builder.
  const untyped = lintBothWays(`${helper('rootQuery')}\n${route(body)}`, packages).untyped;
  assert.deepEqual(
    untyped.filter((finding: LocatedFinding) => finding.ruleId === 'knex-raw-dynamic-text'),
    [],
  );
  assert.equal(knexFindings(`${helper('other')}\n${route(body)}`).length, 1);
  const untypedOther = lintBothWays(`${helper('other')}\n${route(body)}`, packages).untyped;
  assert.equal(untypedOther.filter((finding: LocatedFinding) => finding.ruleId === 'knex-raw-dynamic-text').length, 1);
});

test('a Knex.QueryBuilder annotation is not trusted over a non-Knex initializer or a later write', () => {
  const imports = "import type { Knex } from 'knex';\n";
  const initialized = route(
    [
      'const current: Knex.QueryBuilder = { toSQL: () => ({ sql: String(req.query.text) }) } as any;',
      "db.raw('(' + current.toSQL().sql + ')');",
    ].join('\n'),
  );
  assert.equal(knexFindings(imports + initialized).length, 1);
  const reassigned = [
    'function compile(current: Knex.QueryBuilder, text: string) {',
    '  current = { toSQL: () => ({ sql: text }) } as any;',
    "  return db.raw('(' + current.toSQL().sql + ')');",
    '}',
  ].join('\n');
  const source = `${imports}import knex from 'knex';\nconst db = knex({});\nexport ${reassigned}`;
  assert.equal(knexFindings(source).length, 1);
});

test('a helper result is not trusted when a spread or a second key can replace the returned builder', () => {
  const helper = (returned: string) =>
    [
      "import type { Knex } from 'knex';",
      `function applyFilter(rootQuery: Knex.QueryBuilder, other: any) { return { ${returned} }; }`,
    ].join('\n');
  const body = [
    "let countQuery = db('posts').where('author', String(req.query.author));",
    'if (req.query.filter) countQuery = applyFilter(countQuery, req.query.filter).query;',
    'const { sql, bindings } = countQuery.toSQL();',
    'db.raw(`(${sql})`, bindings);',
  ].join('\n');
  assert.deepEqual(knexFindings(`${helper('query: rootQuery, joined: true')}\n${route(body)}`), []);
  for (const returned of [
    'query: rootQuery, ...other',
    "query: rootQuery, ['query']: other",
    "query: rootQuery, 'query': other",
    'query: rootQuery, [other.key]: other',
  ])
    assert.equal(knexFindings(`${helper(returned)}\n${route(body)}`).length, 1, returned);
});

test('a direct toQuery() argument with untraceable bindings stays contextual', () => {
  const source = route(["const inner = db('posts').where('author', 'admin');", 'db.raw(inner.toQuery());'].join('\n'));
  assert.deepEqual(knexFindings(source), [[7, 'C']]);
});
