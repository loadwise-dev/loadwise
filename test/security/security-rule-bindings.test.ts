import assert from 'node:assert/strict';
import test from 'node:test';
import { lintWithoutTypes, sinkArgument, withContext } from './helpers.js';
import { urlReferenceEscapes } from '../../lib/security/request-forgery/shared.js';
import { hasVmMemberReplacement } from '../../lib/security/vm-module-members.js';
import { ts } from '../../lib/shared/analysis/compiler.js';

function routeLines(rule: string, body: string[], declarations = '', files = {}) {
  const source = [declarations, "app.get('/preview', async (req, res) => {", ...body, '});'].join('\n');
  const headerLines = declarations.split('\n').length + 1;
  return lintWithoutTypes(source, files)
    .filter(({ ruleId }) => ruleId === rule)
    .map(({ line }) => line - headerLines);
}

test('a superagent payload cannot configure redirect handling', () => {
  const lines = routeLines(
    'ssrf-redirect-bypass',
    [
      'await client.post(req.query.url, {redirect: "manual"});',
      'await client.post(req.query.url, {redirect: "error"}).redirects(0);',
      'await got(req.query.url, {maxRedirects: 0});',
      'await got(req.query.url, {followRedirect: false});',
    ],
    "import client from 'superagent'; import got from 'got';",
  );
  assert.deepEqual(lines, [1]);
});

test('recursive merges match the original function identity and actual entries key', () => {
  const merge = [
    'export function merge(target, source) {',
    '  for (const [key, value] of Object.entries(source)) {',
    '    if (typeof value === "object") merge(target[key], value);',
    '    else target[key] = value;',
    '  }',
    '}',
  ].join('\n');
  const guarded = merge.replace('if (typeof', "if (!['label', 'count'].includes(key)) continue; if (typeof");
  const lines = routeLines(
    'prototype-pollution',
    ['combine({}, req.body);', 'checked({}, req.body);'],
    "import { merge as combine } from './merge'; import { merge as checked } from './checked';",
    { 'merge.ts': merge, 'checked.ts': guarded },
  );
  assert.deepEqual(lines, [1]);
});

test('pattern inputs include string unions, global constructors and shorthand operators', () => {
  const lines = routeLines(
    'regex-from-input',
    [
      'title.search(req.query.term);',
      'new globalThis.RegExp(req.query.term);',
      'const $regex = req.body.term;',
      'lookup({ $regex });',
      'const index = { search(term) { return term; } };',
      'index.search(req.query.term);',
      '{ const globalThis = { RegExp(term) { return term; } }; globalThis.RegExp(req.query.term); }',
    ],
    "declare const title: 'a' | 'b';",
  );
  assert.deepEqual(lines, [1, 2, 4]);
});

test('cross-spawn is covered for selected executables without conflating arguments and shell mode', () => {
  const lines = routeLines(
    'request-selected-executable',
    [
      'run(req.query.tool, []);',
      'run.sync(req.query.tool, []);',
      'run("preview", [req.query.tool]);',
      'run(req.query.tool, [], {shell:true});',
    ],
    "import run from 'cross-spawn';",
  );
  assert.deepEqual(lines, [1, 2]);
});

test('rewriting the origin requires an HTTP URL and excludes subsequent bulk changes', () => {
  const request = 'const target = new URL(req.query.url, "https://example.com");';
  const guard = 'if (target.protocol !== "https:") return;';
  const rewrite = 'target.protocol = "https:"; target.hostname = "api.example.com"; target.port = "443";';
  const sink = 'await fetch(target);';
  assert.deepEqual(routeLines('ssrf-request-url', [request, rewrite, sink]), [3]);
  assert.deepEqual(routeLines('ssrf-request-url', [request, guard, rewrite, sink]), []);
  assert.deepEqual(
    routeLines('ssrf-request-url', [request, guard, rewrite, 'Object.assign(target, req.body);', sink]),
    [5],
  );
});

test('a copied HTTP route URL retains its scheme only for an unchanged, exclusively routed input', () => {
  const source = [
    'const forward = async (request: Request) => {',
    '  const original = new URL(request.url);',
    '  const host = original.pathname.startsWith("/static") ? "cdn.example.com" : "api.example.com";',
    '  const target = new URL(original);',
    '  target.protocol = "https"; target.hostname = host; target.port = "443";',
    '  return fetch(target);',
    '};',
    'export function loader({request}: Route.LoaderArgs) { return forward(request); }',
    'export function action({request}: Route.ActionArgs) { return forward(request); }',
  ].join('\n');
  const count = (code: string) => lintWithoutTypes(code).filter(({ ruleId }) => ruleId === 'ssrf-request-url').length;
  assert.equal(count(source), 0);
  assert.equal(count(source.replace('request.url', 'await request.text()')), 1);
  assert.equal(count(source.replace('const target', 'original.href = await request.text(); const target')), 1);
  assert.equal(count(source + '\nforward(other);'), 1);
  assert.equal(count(source.replace('const forward', 'export const forward')), 1);
  assert.equal(count(source.replace('Route.LoaderArgs', 'CustomArgs')), 1);
  assert.equal(count(source.replace('const original', 'request = other; const original')), 1);
});

test('an unrelated declaration with overlapping offsets cannot prove a local URL', () => {
  const files = { 'global.d.ts': '                          declare const sharedUrl: URL;' };
  const escapes = withContext(
    'function send() { sink(sharedUrl);                           }',
    files,
    (context, source) => {
      const url = sinkArgument(source);
      assert.ok(ts.isIdentifier(url));
      const declaration = context.checker.getSymbolAtLocation(url)?.valueDeclaration;
      assert.ok(declaration && declaration.getSourceFile() !== source);
      return urlReferenceEscapes(url.parent, url, context.checker);
    },
  );
  assert.equal(escapes, true);
});

test('multer callbacks resolve named functions, destructuring and single-use options', () => {
  const lines = routeLines(
    'upload-client-filename',
    [
      'function filename(request, {originalname: original}, done) { done(null, original.trim()); }',
      'const options = { filename };',
      'diskStorage(options);',
      'const store = (request, file, finish) => finish(null, file.originalname);',
      'diskStorage({filename:store});',
      'diskStorage({filename(request, { originalname }, done) { done(null, originalname); }});',
      'diskStorage({filename(request, { mimetype }, done) { done(null, mimetype); }});',
      'const changed = {filename}; changed.filename = safeName; diskStorage(changed);',
    ],
    "import { diskStorage } from 'multer';",
  );
  assert.deepEqual(lines, [1, 4, 6]);
});

test('tar options resolve shorthand and constant values only while the object is stable', () => {
  const lines = routeLines(
    'zip-slip-extraction',
    [
      'const preservePaths = true;',
      'const options = { preservePaths };',
      'tar.extract(options);',
      'tar.x({ P: preservePaths });',
      'new tar.Unpack({ preservePaths });',
      'const replaced = {preservePaths}; replaced.preservePaths = false; tar.extract(replaced);',
      'tar.x({preservePaths, ...otherOptions});',
    ],
    "import * as tar from 'tar';",
  );
  assert.deepEqual(lines, [3, 4, 5]);
});

test('a swapped substring with a large bound is still long for a fixed polynomial regex', () => {
  const lines = routeLines('regex-catastrophic-backtracking', [
    String.raw`/\s+.*\s+$/.test(req.body.email.substring(1_000_000, 200));`,
    String.raw`/\s+.*\s+$/.test(req.body.email.substring(500, 200));`,
    String.raw`new RegExp(('^(a+)+$' as const), ('i')).test(req.body.email);`,
    String.raw`/\s+.*\s+$/.test(req.body.email.substring(1_000_000, 999_990));`,
  ]);
  assert.deepEqual(lines, [1, 3]);
});

test('evaluators resolve global member aliases without treating nested callback parameters as inputs', () => {
  const lines = routeLines('code-injection', [
    'const evaluate = globalThis.eval;',
    'evaluate(req.query.code);',
    'eval(["fixed"].map(item => item).join(""));',
    'function parse(text) { eval(text); }',
  ]);
  assert.deepEqual(lines, [2, 4]);
});

test('a cyclic receiver cannot establish a VM method replacement', () => {
  const result = withContext('var first = second, second = first; sink(first);', {}, (context, source) => {
    const receiver = sinkArgument(source);
    return hasVmMemberReplacement(receiver.parent, receiver, 'runInContext', context.checker);
  });
  assert.equal(result, false);
});
