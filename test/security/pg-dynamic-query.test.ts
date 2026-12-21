import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';

const declarations = `type Input = string | {text: string, values?: unknown[]};
export class Pool {
  query(statement: Input, values?: unknown[]): Promise<unknown>;
  connect(): Promise<PoolClient>;
}
export class Client {query(statement: Input, values?: unknown[]): Promise<unknown>}
export interface PoolClient extends Client {release(): void}`;
const files = { 'node_modules/@types/pg/index.d.ts': declarations };

test('review inline runtime SQL while preserving bound values, literal fragments and SQL tags', () => {
  const findings = lint(
    `import type {Pool, Client} from 'pg';
declare function sql(template: TemplateStringsArray, ...values: unknown[]): { text: string, values: unknown[] };
async function run(pool: Pool, client: Client, id: number, table: string, descending: boolean) {
  await pool.query(\`SELECT id FROM accounts WHERE id = \${id}\`);
  await client.query('SELECT id FROM ' + table);
  await client.query({text: \`SELECT id FROM \${table} WHERE id = $1\`, values: [id]});
  await pool.query('SELECT id FROM accounts WHERE id = $1', [id]);
  await client.query({text: 'SELECT id FROM accounts WHERE id = $1', values: [id]});
  await pool.query(sql\`SELECT id FROM accounts WHERE id = \${id}\`);
  await pool.query('SELECT id ' + 'FROM accounts');
  const literalColumn = 'id';
  await pool.query(\`SELECT \${literalColumn} FROM accounts ORDER BY id \${descending ? 'DESC' : 'ASC'}\`);
  const statement = 'SELECT id FROM accounts WHERE id = $1';
  await pool.query(statement, [id]);
  await pool.query(\`SELECT \${-1}, \${10n}\`);
}`,
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [4, 5, 6].map((line) => ['pg-dynamic-query-text', line]),
  );
});

test('dynamic SQL held by a local constant or stable let is checked', () => {
  const source = [
    "import type { Pool } from 'pg';",
    'function run(pool: Pool, table: string) {',
    "  const text = 'SELECT * FROM ' + table;",
    '  pool.query(text);',
    "  let selected = 'SELECT * FROM ' + table;",
    '  pool.query(selected);',
    "  let reset = 'SELECT * FROM ' + table;",
    "  reset = 'SELECT 1'; pool.query(reset);",
    '}',
  ].join('\n');
  assert.deepEqual(
    lint(source, files)
      .filter((finding) => finding.ruleId === 'pg-dynamic-query-text')
      .map((finding) => finding.line),
    [4, 6],
  );
});

test('local query objects and shorthand text keep runtime SQL visible', () => {
  const source = [
    "import type { Pool } from 'pg';",
    'function run(pool: Pool, table: string) {',
    "  const text = 'SELECT * FROM ' + table;",
    '  const values: unknown[] = [];',
    '  pool.query({text, values});',
    '  const options = {text, values}; pool.query(options);',
    "  const fixed = {text: 'SELECT 1', values}; pool.query(fixed);",
    "  const changed = {text, values}; changed.text = 'SELECT 1'; pool.query(changed);",
    '}',
  ].join('\n');
  assert.deepEqual(
    lint(source, files)
      .filter((finding) => finding.ruleId === 'pg-dynamic-query-text')
      .map((finding) => finding.line),
    [5, 6],
  );
});

test('closed SQL identifier guards must exclude whitespace and apply to the same unmodified symbol', () => {
  const escapes = ['\\t', '\\r', '\\n', '\\v', '\\f', '\\cI', '\\011'];
  const source = [
    "import type { Pool } from 'pg';",
    'export function run(pool: Pool, table: string, other: string) {',
    ...escapes.map((escape) => '  if (/^[a-z' + escape + "]+$/.test(table)) pool.query('SELECT * FROM ' + table);"),
    "  if (/^[a-z]+$/.test(table)) { const table = other; pool.query('SELECT * FROM ' + table); }",
    "  if (/^[a-z]+$/.test(table)) pool.query('SELECT * FROM ' + table);",
    '}',
    'export function objectWrite(pool: Pool, table: string, other: string) {',
    "  if (/^[a-z]+$/.test(table)) { ({table} = {table:other}); pool.query('SELECT * FROM ' + table); }",
    '}',
    'export function arrayWrite(pool: Pool, table: string, other: string) {',
    "  if (/^[a-z]+$/.test(table)) { [table] = [other]; pool.query('SELECT * FROM ' + table); }",
    '}',
  ].join('\n');
  assert.deepEqual(
    lint(source, files)
      .filter((finding) => finding.ruleId === 'pg-dynamic-query-text')
      .map((finding) => finding.line),
    [3, 4, 5, 6, 7, 8, 9, 10, 14, 17],
  );
});

test('trace scalar SQL constants through imports, aliases and fixed formatters', () => {
  const findings = lint(
    [
      "import type {Pool} from 'pg';",
      "import {channel as topic, runtimeValue} from './channels';",
      'declare const pool: Pool, table: string;',
      'const format = (prefix: string, value: string) => `${prefix}_${value}`;',
      "const fixed = format('release', topic);",
      'pool.query(`LISTEN ${fixed}`);',
      'pool.query(`LISTEN ${runtimeValue}`);',
      "pool.query(`LISTEN ${format('release', table)}`);",
      'const external = () => table;',
      'pool.query(`LISTEN ${external()}`);',
      'const cycle: string = cycle;',
      'pool.query(`LISTEN ${cycle}`);',
      'const recursive = (value: string): string => recursive(value);',
      "pool.query(`LISTEN ${recursive('fixed')}`);",
      "const asyncFormat = async () => 'fixed';",
      'pool.query(`LISTEN ${asyncFormat()}`);',
      "const overwrite = (name: string) => (name = table) ? name : 'fixed';",
      "pool.query(`LISTEN ${overwrite('fixed')}`);",
      "const preset = { channel: 'fixed' } as const;",
      'declare function configure(config: { channel: string }): void;',
      'configure(preset);',
      'pool.query(`LISTEN ${preset.channel}`);',
    ].join('\n'),
    {
      ...files,
      'channels.ts':
        "declare function configured(): string; export const channel = 'updates', runtimeValue = configured();",
    },
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [7, 8, 10, 12, 14, 16, 18, 22].map((line) => ['pg-dynamic-query-text', line]),
  );
});

test('private helper parameters need fixed arguments at every call and no escapes or reassignments', () => {
  const findings = lint(
    [
      "import type {Pool} from 'pg';",
      'export function run(pool: Pool, input: string, forward: (fn: (x:string)=>void)=>void) {',
      '  function fixed(channel: string) { pool.query(`LISTEN ${channel}`); }',
      "  fixed('one'); fixed('two');",
      '  function mixed(channel: string) { pool.query(`LISTEN ${channel}`); }',
      "  mixed('one'); mixed(input);",
      '  function escaped(channel: string) { pool.query(`LISTEN ${channel}`); }',
      "  escaped('one'); forward(escaped);",
      '  function changed(value: string) { value = input; pool.query(`LISTEN ${value}`); }',
      "  changed('one');",
      '  function spread(channel: string) { pool.query(`LISTEN ${channel}`); }',
      '  spread(...[input] as [string]);',
      '  function defaultWrite(channel: string, marker = (channel = input)) { pool.query(`LISTEN ${channel}`); }',
      "  defaultWrite('fixed');",
      '}',
      'export function publicApi(pool: Pool, channel: string) { pool.query(`LISTEN ${channel}`); }',
    ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [5, 7, 9, 11, 13, 16].map((line) => ['pg-dynamic-query-text', line]),
  );
});

test('an identifier validated by an anchored regex or literal allowlist before the query is not dynamic text', () => {
  const findings = lint(
    [
      "import type {Pool} from 'pg';",
      "const ALLOWED = ['users', 'orders'];",
      "const ALLOWED_SET = new Set(['users']);",
      'const SCHEMA = /^app(?:_test_[a-f0-9]+)?$/;',
      'export async function guarded(pool: Pool, schema: string) {',
      "  if (!/^app(?:_test_[a-f0-9]+)?$/.test(schema)) throw new Error('bad');",
      '  await pool.query(`CREATE SCHEMA "${schema}"`);',
      '}',
      'export async function viaConstant(pool: Pool, schema: string, other: boolean) {',
      '  if (other || !SCHEMA.test(schema)) return;',
      '  await pool.query(`SET search_path TO ${schema}`);',
      '}',
      'export async function allowlist(pool: Pool, table: string, name: string) {',
      '  if (!ALLOWED.includes(table)) throw new Error();',
      '  if (!ALLOWED_SET.has(name)) throw new Error();',
      "  await pool.query('SELECT 1 FROM ' + table + name);",
      '}',
      'export async function inside(pool: Pool, table: string) {',
      '  if (ALLOWED.includes(table)) await pool.query(`SELECT 1 FROM ${table}`);',
      '}',
    ].join('\n'),
    files,
  );
  assert.deepEqual(findings, []);
});

test('string-literal unions and read-only literal map lookups are fixed text; strings and numbers are not', () => {
  const findings = lint(
    [
      "import type {Pool} from 'pg';",
      "const TABLES = { people: 'users', sales: 'orders' };",
      'export async function count(pool: Pool, table: "users" | "orders", key: string, id: number, name: string) {',
      '  await pool.query(`SELECT count(*) FROM ${table}`);',
      "  await pool.query(`SELECT count(*) FROM ${TABLES[key] ?? 'users'}`);",
      '  const chosen = TABLES[key];',
      '  await pool.query(`SELECT count(*) FROM ${chosen}`);',
      '  await pool.query(`SELECT count(*) FROM ${name}`);',
      '  await pool.query(`SELECT count(*) FROM users WHERE id = ${id}`);',
      '}',
    ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [8, 9].map((line) => ['pg-dynamic-query-text', line]),
  );
});

test('a decorated or reassigned literal-union parameter keeps the finding', () => {
  const findings = lint(
    [
      "import type {Pool} from 'pg';",
      'declare function Query(name: string): ParameterDecorator;',
      'export class Orders {',
      "  async list(pool: Pool, @Query('sort') sort: 'asc' | 'desc') {",
      '    await pool.query(`SELECT id FROM orders ORDER BY id ${sort}`);',
      '  }',
      '}',
      "export async function count(pool: Pool, table: 'users' | 'orders', raw: string) {",
      '  table = raw as any;',
      '  await pool.query(`SELECT count(*) FROM ${table}`);',
      '}',
    ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [5, 10].map((line) => ['pg-dynamic-query-text', line]),
  );
});

test('a lookup table published through an export or an object keeps the finding', () => {
  for (const publish of [
    'export { TABLES };',
    'export { TABLES as tables };',
    'export default TABLES;',
    'module.exports = { TABLES };',
    'export const registry = { TABLES };',
  ]) {
    const findings = lint(
      [
        "import type {Pool} from 'pg';",
        "const TABLES = { people: 'users', sales: 'orders' };",
        publish,
        'export async function count(pool: Pool, key: string) {',
        "  await pool.query(`SELECT count(*) FROM ${TABLES[key] ?? 'users'}`);",
        '}',
      ].join('\n'),
      files,
    );
    assert.deepEqual(
      findings.map((item) => [item.ruleId, item.line]),
      [['pg-dynamic-query-text', 5]],
      publish,
    );
  }
});

test('a parenthesized, non-null, destructuring or for-of write to the lookup table keeps the finding', () => {
  for (const write of [
    "(TABLES[key]) = 'x';",
    "TABLES[key]! = 'x';",
    "[TABLES[key]] = ['x'];",
    "for (TABLES[key] of ['x']) break;",
    'delete (TABLES[key]);',
  ]) {
    const findings = lint(
      [
        "import type {Pool} from 'pg';",
        "const TABLES = { people: 'users', sales: 'orders' };",
        'export async function count(pool: Pool, key: string) {',
        `  ${write}`,
        "  await pool.query(`SELECT count(*) FROM ${TABLES[key] ?? 'users'}`);",
        '}',
      ].join('\n'),
      files,
    );
    assert.deepEqual(
      findings.map((item) => [item.ruleId, item.line]),
      [['pg-dynamic-query-text', 5]],
      write,
    );
  }
});

test('a guard that is unanchored, open, non-dominating or bypassed keeps the dynamic text finding', () => {
  const findings = lint(
    [
      "import type {Pool} from 'pg';",
      "const ALLOWED = ['users'];",
      'export async function unanchored(pool: Pool, schema: string) {',
      "  if (!/^app/.test(schema)) throw new Error('bad');",
      '  await pool.query(`CREATE SCHEMA ${schema}`);',
      '}',
      'export async function alternation(pool: Pool, schema: string) {',
      "  if (!/^a|b$/.test(schema)) throw new Error('bad');",
      '  await pool.query(`CREATE SCHEMA ${schema}`);',
      '}',
      'export async function wildcard(pool: Pool, schema: string) {',
      "  if (!/^app.*$/.test(schema)) throw new Error('bad');",
      '  await pool.query(`CREATE SCHEMA ${schema}`);',
      '}',
      'export async function noExit(pool: Pool, schema: string) {',
      '  if (!/^app$/.test(schema)) console.log(schema);',
      '  await pool.query(`CREATE SCHEMA ${schema}`);',
      '}',
      'export async function afterwards(pool: Pool, schema: string) {',
      '  await pool.query(`CREATE SCHEMA ${schema}`);',
      "  if (!/^app$/.test(schema)) throw new Error('bad');",
      '}',
      'export async function reassigned(pool: Pool, schema: string, raw: string) {',
      "  if (!/^app$/.test(schema)) throw new Error('bad');",
      '  schema = raw;',
      '  await pool.query(`CREATE SCHEMA ${schema}`);',
      '}',
      'export async function otherValue(pool: Pool, schema: string, raw: string) {',
      "  if (!/^app$/.test(schema)) throw new Error('bad');",
      '  await pool.query(`CREATE SCHEMA ${schema}.${raw}`);',
      '}',
      'export async function mutableList(pool: Pool, table: string, list: string[]) {',
      '  if (!list.includes(table)) throw new Error();',
      '  await pool.query(`SELECT 1 FROM ${table}`);',
      '}',
    ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [5, 9, 13, 17, 20, 26, 30, 34].map((line) => ['pg-dynamic-query-text', line]),
  );
});

test('runtime text in an assembled transaction command is dynamic', () => {
  const findings = lint(
    [
      "import type {Pool} from 'pg';",
      'declare const pool: Pool, input: string;',
      "const suffix = '';",
      'pool.query(`BEGIN${suffix}`);',
      'pool.query(`BEGIN ${input}`);',
    ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [['pg-dynamic-query-text', 5]],
  );
});

test('runtime text in a query configuration is dynamic and custom query implementations stay clean', () => {
  const findings = lint(
    `import type {Pool} from 'pg';
async function run(pool: Pool, table: string, options: {text: string}, optionName: string, fake: {query(text:string): void}) {
  await pool.query({...options, text: 'BEGIN'});
  await pool.query({text: 'BEGIN', ...options});
  await pool.query({...options, text: 'SELECT id FROM ' + table});
  await pool.query({text: 'SELECT id FROM ' + table, [optionName]: 'SELECT 1'});
  await pool.query({text: 'BEGIN', ['text']: 'SELECT 1'});
  fake.query('BEGIN');
  fake.query(\`SELECT id FROM \${table}\`);
  await pool.query({text: 'BEGIN'});
  await pool.query({['text']: 'SELECT id FROM ' + table});
}`,
    files,
  );
  assert.deepEqual(
    findings.map((item) => [item.ruleId, item.line]),
    [['pg-dynamic-query-text', 11]],
  );
});

test('pg dynamic text built only from code-owned constants, config objects and random hex is not reported', () => {
  const source = `import { randomBytes, randomUUID } from 'node:crypto';
    import type { Pool } from 'pg';
    declare const pool: Pool, runtimeName: string, row: { table: string };
    const SIZES = { S: { users: 1_000, name: 'small' }, L: { users: 20_000 } };
    const size = SIZES.L;
    const schema = \`bench_\${randomBytes(8).toString('hex')}\`;
    const run = \`run_\${randomUUID()}\`;
    declare function configure(config: object): void;
    const leaked = { name: 'x' };
    configure(leaked);
    const rewritten = { name: 'x' };
    rewritten.name = runtimeName;
    const uuidOf = (kind: string, n: string) => \`md5('\${kind}-'||\${n})::uuid\`;
    async function setup() {
      await pool.query(\`CREATE SCHEMA "\${schema}"\`);
      await pool.query(\`DROP SCHEMA "\${run}" CASCADE\`);
      await pool.query(\`INSERT INTO t SELECT \${uuidOf('user', 'n')} FROM generate_series(1, \${size.users}) n\`);
      await pool.query(\`SELECT * FROM \${SIZES.S.name}\`);
      await pool.query(\`SELECT * FROM \${runtimeName}\`); // report
      await pool.query(\`SELECT * FROM \${row.table}\`); // report
      await pool.query(\`SELECT * FROM \${randomBytes(8).toString('base64')}\`); // report
      await pool.query(\`SELECT * FROM \${schema.toUpperCase()}\`); // report
      await pool.query(\`SELECT * FROM \${leaked.name}\`); // report
      await pool.query(\`SELECT * FROM \${rewritten.name}\`); // report
    }`;
  const reported = lint(source, files).map((finding: Finding) => finding.line);
  const marked = source.split('\n').flatMap((line, index) => (line.endsWith('// report') ? [index + 1] : []));
  assert.deepEqual(reported, marked);
});

test('pg.escapeIdentifier fragments are allowed when bound to pg while lookalikes and mixed dynamic fragments remain reported', () => {
  const source = `import pg, { escapeIdentifier as esc, type Pool } from 'pg';
    import { escapeIdentifier as reexportedEsc } from './reexport';
    import bridgedPg from './bridge';
    declare const pool: Pool, col: string, dir: string, id: number;
    let reassigned = pg.escapeIdentifier;
    reassigned = (name: string) => name;
    const quote = pg.escapeIdentifier;
    const bridgedQuote = bridgedPg.escapeIdentifier;
    declare const injected: Pick<typeof pg, 'escapeIdentifier'>;
    const injectedQuote = injected.escapeIdentifier;
    function escapeIdentifier(name: string) { return name; }
    const quotedPrefix = "SELECT * FROM accounts WHERE name = '";
    const selectPrefix = "SELECT * FROM ";
    async function run(helpers: Pick<typeof pg, 'escapeIdentifier'>) {
      await pool.query(\`SELECT \${pg.escapeIdentifier(col)} FROM accounts WHERE id = $1\`, [id]);
      await pool.query(\`SELECT \${esc(col)} FROM accounts WHERE id = $1\`, [id]);
      await pool.query(\`SELECT \${reexportedEsc(col)} FROM accounts WHERE id = $1\`, [id]);
      await pool.query({ text: \`SELECT \${esc(col)} FROM accounts WHERE id = $1\`, values: [id] });
      await pool.query(\`SELECT \${escapeIdentifier(col)} FROM accounts WHERE id = $1\`, [id]); // report
      await pool.query(\`SELECT \${quote(col)} FROM accounts WHERE id = $1\`, [id]);
      await pool.query(\`SELECT \${bridgedQuote(col)} FROM accounts WHERE id = $1\`, [id]);
      await pool.query(\`SELECT \${helpers.escapeIdentifier(col)} FROM accounts WHERE id = $1\`, [id]); // report
      await pool.query(\`SELECT \${reassigned(col)} FROM accounts WHERE id = $1\`, [id]); // report
      await pool.query(\`SELECT * FROM accounts WHERE name = '\${pg.escapeIdentifier(col)}'\`); // report
      await pool.query(\`\${quotedPrefix}\${pg.escapeIdentifier(col)}'\`); // report
      await pool.query(\`\${selectPrefix}\${pg.escapeIdentifier(col)}\`);
      await pool.query(\`SELECT \${esc(col)} FROM accounts ORDER BY \${dir}\`, [id]); // report
    }`;
  const pgFiles = {
    'node_modules/@types/pg/index.d.ts': `${declarations}\nexport function escapeIdentifier(str: string): string;\nexport default { Pool, Client, escapeIdentifier };`,
    'reexport.ts': "export { escapeIdentifier } from 'pg';",
    'bridge.ts': "export { default } from 'pg';",
  };
  const reported = lint(source, pgFiles).map((finding: Finding) => [finding.ruleId, finding.line]);
  const marked = source
    .split('\n')
    .flatMap((line, index) => (line.endsWith('// report') ? [['pg-dynamic-query-text', index + 1]] : []));
  assert.deepEqual(reported, marked);
});

test('escapeIdentifier is recognised on a namespace import and a required pg module', () => {
  const source = `import * as driver from 'pg';
    import type { Pool } from 'pg';
    import * as other from 'other';
    declare function require(name: 'pg'): typeof driver;
    const required = require('pg');
    declare const pool: Pool, col: string;
    async function run() {
      await pool.query(\`SELECT \${driver.escapeIdentifier(col)} FROM accounts\`);
      await pool.query(\`SELECT \${required.escapeIdentifier(col)} FROM accounts\`);
      await pool.query(\`SELECT \${other.escapeIdentifier(col)} FROM accounts\`); // report
    }`;
  const escaper = 'export function escapeIdentifier(str: string): string;';
  const reported = lint(source, {
    'node_modules/@types/pg/index.d.ts': `${declarations}\n${escaper}`,
    'node_modules/other/index.d.ts': escaper,
  }).map((finding: Finding) => finding.line);
  assert.deepEqual(reported, [10]);
});

test('bound numeric placeholder lists from built-in Array.from or map are allowed when values are bound separately', () => {
  const source = `import type { Pool } from 'pg';
    import type { Rows } from 'rows-lib';
    declare const pool: Pool, ids: string[];
    declare function buildMarkers(count: number): string;
    async function run() {
      const markers = Array.from({ length: ids.length }, (_, index) => '$' + (index + 1)).join(', ');
      await pool.query(\`SELECT * FROM items WHERE id IN (\${markers})\`, ids);
      await pool.query(\`SELECT * FROM items WHERE id IN (\${ids.map((_, i) => '$' + (i + 1)).join(', ')})\`, ids);
      await pool.query({ text: \`SELECT * FROM items WHERE id IN (\${markers})\`, values: ids });
      await pool.query(\`SELECT * FROM items WHERE id IN (\${(Array.from)({ length: 1 }, () => '$1').join(', ')})\`, ids);
      await pool.query(\`SELECT * FROM items WHERE id IN (\${markers})\`); // report
      await pool.query(\`SELECT * FROM items WHERE id IN (\${buildMarkers(ids.length)})\`, ids); // report
      await pool.query(\`SELECT * FROM items WHERE id IN (\${ids.map((id) => '$' + id).join(', ')})\`, ids); // report
    }
    function shadowed(Array: { from(source: object, mapper: unknown): string[] }) {
      return pool.query(\`SELECT * FROM items WHERE id IN (\${Array.from({ length: 1 }, () => '$1').join(', ')})\`, ids); // report
    }
    function packageMap(rows: Rows) {
      return pool.query(\`SELECT * FROM items WHERE id IN (\${rows.map((_, index) => '$' + (index + 1)).join(', ')})\`, ids); // report
    }`;
  const reported = lint(source, {
    ...files,
    'node_modules/rows-lib/index.d.ts':
      'export interface Rows { map(callback: (item: unknown, index: number) => string): string[] }',
  }).map((finding: Finding) => [finding.ruleId, finding.line]);
  const marked = source
    .split('\n')
    .flatMap((line, index) => (line.endsWith('// report') ? [['pg-dynamic-query-text', index + 1]] : []));
  assert.deepEqual(reported, marked);
});
