import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { checkModernSyntax } from '../../lib/maintainability/quality/modern-syntax.js';

function findingsOf(ruleId: string, source: string, file = 'src/module.ts') {
  const sourceFile = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  return checkModernSyntax(sourceFile, file).filter((finding) => finding.ruleId === ruleId);
}

function linesOf(ruleId: string, source: string, file = 'src/module.ts'): number[] {
  return findingsOf(ruleId, source, file).map((finding) => finding.line ?? 0);
}

// Lines reported by default, without the findings set aside as contextual.
function primaryLinesOf(ruleId: string, source: string, file = 'src/module.ts'): number[] {
  return findingsOf(ruleId, source, file)
    .filter((finding) => !finding.contextualReason)
    .map((finding) => finding.line ?? 0);
}

test('then-chain-in-async: reports awaited and returned .then chains in async functions', () => {
  const source = [
    'export async function a() { const user = await load().then((r) => r.json()); return user; }',
    'export async function b() { return load().then(parse).catch(report); }',
    'export const c = async () => load().then(parse);',
    'export async function d() { return await load().catch(report).then(parse); }',
  ].join('\n');
  assert.deepEqual(linesOf('then-chain-in-async', source), [1, 2, 3, 4]);
});

test('then-chain-in-async: reports multi-step chains by default', () => {
  const source = [
    'export async function a() { return load().then(async (user) => save(await enrich(user))); }',
    'export async function b() { await load().then((rows) => { log(rows); count += rows.length; }); }',
    'export async function c() { return fetch(url).then((res) => res.json()).then((body) => body.items); }',
    'export async function d() { return load().then(parse).catch(async (error) => fallback(await reload())); }',
    'export async function e() { return load().then(parse).catch((error) => { log(error); return null; }); }',
    'export async function f() { return load().then(function (rows) { if (!rows) return []; return rows; }); }',
  ].join('\n');
  assert.deepEqual(primaryLinesOf('then-chain-in-async', source), [1, 2, 3, 4, 5, 6]);
});

test('then-chain-in-async: sets aside one-step projections and probes as contextual', () => {
  const source = [
    'export async function a() { return await fetch(url).then((res) => res.json()); }',
    'export async function b() { return db.select().execute().then(fromRow); }',
    'export async function c() { return access(path).then(() => true).catch(() => false); }',
    'export async function d() { return await run().then(() => null, (error) => error); }',
    'export async function e() { return load().then((rows) => { return rows[0]; }); }',
    'export async function f() { return load().then(parse).catch((error) => { throw wrap(error); }); }',
  ].join('\n');
  assert.deepEqual(linesOf('then-chain-in-async', source), [1, 2, 3, 4, 5, 6]);
  assert.deepEqual(primaryLinesOf('then-chain-in-async', source), []);
});

test('then-chain-in-async: sets aside async one-liners and outcomes settled into a variable', () => {
  const source = [
    'export async function a() { return fetch(url).then(async (res) => res.arrayBuffer()); }',
    'export async function b() { await run().then(async (data) => await done(data)); }',
    'export async function c() { const ok = await probe().then(() => true, (error) => { log(error); return false; }); return ok; }',
    'export async function d() { let row; row = await load().then(parse).catch((error) => { log(error); return null; }); return row; }',
  ].join('\n');
  assert.deepEqual(linesOf('then-chain-in-async', source), [1, 2, 3, 4]);
  assert.deepEqual(primaryLinesOf('then-chain-in-async', source), []);
});

test('then-chain-in-async: still reports multi-step look-alikes of settled outcomes', () => {
  const source = [
    'export async function a() { return fetch(url).then(async (res) => (await res.text()).split(sep)); }',
    'export async function b() { return probe().then(() => true, (error) => { log(error); return false; }); }',
    'export async function c() { const ok = await probe().then((v) => { log(v); return true; }).catch(() => false); return ok; }',
    'export async function d() { const ok = await probe().then(a).then(b, (error) => { log(error); return 0; }); return ok; }',
  ].join('\n');
  assert.deepEqual(primaryLinesOf('then-chain-in-async', source), [1, 2, 3, 4]);
});

test('then-chain-in-async: sets aside chains in tests as contextual', () => {
  const source = [
    'it("reads", async () => request(app).get("/").expect(200).then((res) => { expect(res.body).ok; check(res); }));',
  ].join('\n');
  for (const file of ['src/api.e2e-spec.ts', 'src/api.test.ts', 'test/api/read.ts']) {
    assert.deepEqual(linesOf('then-chain-in-async', source, file), [1]);
    assert.deepEqual(primaryLinesOf('then-chain-in-async', source, file), []);
  }
  assert.deepEqual(primaryLinesOf('then-chain-in-async', source, 'src/latest.ts'), [1]);
});

test('then-chain-in-async: leaves fallbacks, fire-and-forget, combinators and plain functions alone', () => {
  const source = [
    'export async function a() { return await load().catch(() => null); }',
    'export async function b() { load().then(parse); }',
    'export async function c() { await Promise.all([a().then(parse), b().then(parse)]); }',
    'export function d() { return load().then(parse); }',
    'export async function e() { return items.map((item) => item.then(parse)); }',
    'export async function f() { await load().finally(done); }',
    'export async function g() { return run(() => load().then(parse)); }',
    "export async function h() { return await import('./m').then((m) => m.x); }",
    "export const i = async () => import('./m').then((m) => m.default);",
  ].join('\n');
  assert.deepEqual(linesOf('then-chain-in-async', source), []);
});

test('redundant-promise-wrapper: reports executors that only forward a promise', () => {
  const source = [
    'export const a = () => new Promise((resolve, reject) => load().then(resolve, reject));',
    'export const b = () => new Promise((resolve, reject) => { load().then(resolve).catch(reject); });',
    'export const c = () => new Promise(function (ok) { return load().then(ok); });',
    'export const d = (u) => new Promise((resolve, reject) => api.get(u).then(resolve, reject));',
    'export const e = (u) => new Promise((resolve, reject) => { api.get(u).then(resolve).catch(reject); });',
  ].join('\n');
  assert.deepEqual(linesOf('redundant-promise-wrapper', source), [1, 2, 3, 4, 5]);
});

test('redundant-promise-wrapper: leaves real work, async executors and a shadowed Promise alone', () => {
  const real = [
    'export const a = () => new Promise((resolve) => setTimeout(resolve, 10));',
    'export const b = () => new Promise((resolve, reject) => load().then((v) => resolve(v * 2), reject));',
    'export const c = () => new Promise(async (resolve) => resolve(await load()));',
    'export const d = () => new Promise((resolve, reject) => { log(); load().then(resolve, reject); });',
    'export const e = () => new Promise((resolve, reject) => load().then(reject, resolve));',
  ].join('\n');
  assert.deepEqual(linesOf('redundant-promise-wrapper', real), []);
  const shadowed = [
    "import Promise from 'bluebird';",
    'export const a = () => new Promise((resolve, reject) => load().then(resolve, reject));',
  ].join('\n');
  assert.deepEqual(linesOf('redundant-promise-wrapper', shadowed), []);
});

test('var-declaration: a lowered arrow export needs a matching TypeScript source to be contextual', () => {
  const file = 'seed/index.mjs';
  function reason(text: string, sibling?: string) {
    const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
    const findings = checkModernSyntax(source, file, (specifier) => (specifier === './index.ts' ? sibling : undefined));
    const finding = findings.find(({ ruleId }) => ruleId === 'var-declaration');
    assert.ok(finding);
    return finding.contextualReason;
  }
  const emitted = 'var main = async (input) => input; export { main };';
  assert.ok(reason(emitted, 'seed/index.ts'));
  assert.equal(reason(emitted), undefined);
  assert.equal(reason(emitted, 'other/index.ts'), undefined);
  assert.equal(reason('var main = 1; export { main };', 'seed/index.ts'), undefined);
  assert.equal(reason('var main = () => 1; export { other };', 'seed/index.ts'), undefined);
});

test('var-declaration: reports var in modules and inside TypeScript functions', () => {
  const source = ['export var a = 1;', 'export function b() {', '  for (var i = 0; i < 2; i++) {}', '}'].join('\n');
  assert.deepEqual(linesOf('var-declaration', source), [1, 3]);
  assert.deepEqual(linesOf('var-declaration', 'var a = 1;', 'src/tool.mjs'), [1]);
  assert.deepEqual(linesOf('var-declaration', 'function f() { var x = 1; return x; }', 'src/script.ts'), [1]);
});

test('var-declaration: leaves ambient, global-script and legacy JavaScript vars alone', () => {
  const ambient = ['declare var a: number;', 'declare global { var b: string; }', 'export {};'].join('\n');
  assert.deepEqual(linesOf('var-declaration', ambient), []);
  assert.deepEqual(linesOf('var-declaration', 'var shared = 1;', 'src/script.ts'), []);
  assert.deepEqual(linesOf('var-declaration', 'function f() { var x = 1; return x; }', 'src/legacy.js'), []);
  assert.deepEqual(linesOf('var-declaration', 'export let a = 1; export const b = 2;'), []);
  assert.deepEqual(linesOf('var-declaration', 'export var a = 1;', 'src/types.d.ts'), []);
});

test('var-declaration: leaves ESLint no-var suppressions and file-wide disables alone', () => {
  const suppressed = ['// eslint-disable-next-line no-var', 'export var hook = undefined;', 'export var other = 1;'];
  assert.deepEqual(linesOf('var-declaration', suppressed.join('\n')), [3]);
  const unrelated = ['// eslint-disable-next-line no-console', 'export var hook = undefined;'].join('\n');
  assert.deepEqual(linesOf('var-declaration', unrelated), [2]);
  const copied = [
    '/* eslint-disable */',
    "import cm from 'codemirror';",
    'var listRE = /x/;',
    'export { cm, listRE };',
  ];
  assert.deepEqual(linesOf('var-declaration', copied.join('\n')), []);
});

test('var-declaration: leaves hoisted test mocks alone but not vars inside test functions', () => {
  const source = [
    "import { vi } from 'vitest';",
    'var mockSend: () => void;',
    "vi.mock('./client', () => ({ send: (...args) => mockSend(...args) }));",
    "it('sends', () => { for (var i = 0; i < 2; i++) mockSend(); });",
  ].join('\n');
  assert.deepEqual(linesOf('var-declaration', source, 'src/client.test.ts'), [4]);
  assert.deepEqual(linesOf('var-declaration', source, 'src/client.ts'), [2, 4]);
});

test('var-declaration: leaves build output, bundled libraries and minified lines alone', () => {
  assert.deepEqual(
    linesOf('var-declaration', "'use strict';\nvar core = require('x');", 'plugin/dist-js/index.cjs'),
    [],
  );
  assert.deepEqual(linesOf('var-declaration', 'export var a = 1;', 'src/district/index.ts'), [1]);
  const bundled = 'export const lib = (() => {\n' + '  var helper = 1;\n'.repeat(15_000) + '})();';
  assert.deepEqual(linesOf('var-declaration', bundled), []);
  const minified = 'export const f = (function(){var t=1;return t' + '+t'.repeat(150) + '})();';
  assert.deepEqual(linesOf('var-declaration', minified), []);
  assert.deepEqual(linesOf('var-declaration', 'export const f = function () { var t = 1; return t; };'), [1]);
});

test('arguments-object: reports one finding per function that reads arguments', () => {
  const source = [
    'export function a() {',
    '  return arguments.length + arguments[0];',
    '}',
    'export function b() { return () => arguments[0]; }',
  ].join('\n');
  assert.deepEqual(linesOf('arguments-object', source), [2, 4]);
});

test('arguments-object: leaves properties, top-level names and legacy scripts alone', () => {
  const source = [
    'export function a(call: { arguments: string[] }) { return call.arguments; }',
    'export const b = { arguments: 1 };',
    'export function c(call: { arguments: string[] }) { const { arguments: args } = call; return args; }',
  ].join('\n');
  assert.deepEqual(linesOf('arguments-object', source), []);
  assert.deepEqual(linesOf('arguments-object', 'function f() { return arguments[0]; }', 'src/legacy.js'), []);
});

test('arguments-object: leaves arity checks, forwarding, snippet queues, suppressions and minified lines alone', () => {
  const source = [
    'export class Service extends Base {',
    '  constructor(container: Container, declaration: Declaration) {',
    '    super(...arguments);',
    '  }',
    '  addNode(node: string, data?: unknown) { return arguments.length === 2 ? data : node; }',
    '}',
    'export function gtag() { window.dataLayer.push(arguments); }',
    'export function track() {',
    '  // eslint-disable-next-line prefer-rest-params',
    '  return validate(arguments[0]);',
    '}',
    'export const path = (function(){return Array.prototype.slice.call(arguments)' + '.concat(1)'.repeat(40) + '})();',
    'export function bound(this: Window) { return arguments[0]; }',
    'export function compare(...args: unknown[]) { return arguments.length < 1 || args.length; }',
  ].join('\n');
  assert.deepEqual(linesOf('arguments-object', source), [13, 14]);
});

test('node-callback-api: reports callback calls on fs, dns, crypto and zlib bindings', () => {
  const source = [
    "import fs from 'node:fs';",
    "import { lookup } from 'dns';",
    "import * as crypto from 'crypto';",
    "const { gzip } = require('zlib');",
    "fs.readFile('a', 'utf8', (err, text) => {});",
    "lookup('example.com', (err, address) => {});",
    'crypto.randomBytes(16, function (err, bytes) {});',
    "gzip('text', (err, out) => {});",
  ].join('\n');
  assert.deepEqual(linesOf('node-callback-api', source), [5, 6, 7, 8]);
});

test('node-callback-api: aliased imports and nested requires still pass the syntactic gate', () => {
  const source = [
    "import { readFile as read } from 'node:fs';",
    "import zlib = require('zlib');",
    "function load() { const { lookup: find } = require('dns'); find('a', (err) => {}); }",
    "read('a', (err, text) => {});",
    "zlib['gzip']('a', (err, out) => {});",
    "it('reads', () => {});",
    "describe.each(rows)('case', () => {});",
  ].join('\n');
  assert.deepEqual(linesOf('node-callback-api', source), [3, 4, 5]);
});

test('node-callback-api: leaves promise forms, sync forms, kept handles and same-named functions alone', () => {
  const source = [
    "import fs from 'node:fs';",
    "import { readFile } from 'node:fs/promises';",
    "import { exec } from 'node:child_process';",
    "import { randomBytes } from 'node:crypto';",
    "await readFile('a', 'utf8');",
    "await fs.promises.readFile('a');",
    'const bytes = randomBytes(16);',
    "const child = exec('ls', (err) => {});",
    "exec('ls', (err, stdout) => {});",
    'const stats = fs.stat;',
    "fs.mkdir('a', options);",
    "fs.watch('a', () => {});",
    'function stat(path: string, done: () => void) { done(); }',
    "stat('a', () => {});",
    'export { bytes, child, stats };',
  ].join('\n');
  assert.deepEqual(linesOf('node-callback-api', source), []);
  const shadowed = ["import fs from 'node:fs';", "function f(fs: any) { fs.readFile('a', () => {}); }"].join('\n');
  assert.deepEqual(linesOf('node-callback-api', shadowed), []);
});

test('node-callback-api: leaves a function that is itself a callback API, but not a hand-written promisify', () => {
  const source = [
    "import dns from 'node:dns';",
    "import fs from 'node:fs';",
    'const lookup = (host, options, done) => {',
    '  dns.lookup(host, options, (err, address, family) => {',
    '    if (err) return done(err, address, family);',
    '    done(null, address, family);',
    '  });',
    '};',
    'function safeLookup(host, optionsOrCallback, maybeCallback) {',
    "  const callback = typeof optionsOrCallback === 'function' ? optionsOrCallback : maybeCallback;",
    '  dns.lookup(host, { all: true }, (err, entries) => callback(err, entries));',
    '}',
    'const read = (path) => new Promise((resolve, reject) => {',
    "  fs.readFile(path, 'utf8', (err, text) => (err ? reject(err) : resolve(text)));",
    '});',
    'function handler(req, res, next) {',
    "  fs.readFile('a', (err, text) => { if (err) return next(); res.send(text); });",
    '}',
    'export { lookup, safeLookup, read, handler };',
  ].join('\n');
  assert.deepEqual(linesOf('node-callback-api', source), [14, 17]);
});

test('line comments cannot disable ESLint rules for the entire file', () => {
  assert.deepEqual(linesOf('var-declaration', '// eslint-disable no-var\nexport var item=1;'), [2]);
});
