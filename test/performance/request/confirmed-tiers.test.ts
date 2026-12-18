import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import { loadSettings } from '../../../lib/shared/config.js';
import {
  clearMultiProgramSchemaToolingReason,
  schemaToolingReason,
} from '../../../lib/performance/analysis/schema-tooling.js';
import { tempDirectory } from '../../shared/temp-project.js';
import { unprovenRuleReason } from '../../../lib/shared/review-first-rules.js';

function confidenceOf(source: string, ruleId: string) {
  return lint(source)
    .filter((finding) => finding.ruleId === ruleId)
    .map((finding) => [finding.line, finding.confidence ?? null]);
}

test('unbounded-promise-all is confirmed when request input fans out to async work per item', () => {
  const source = `export async function notify(
    request: { body: { emails: string[] } },
    send: (email: string) => Promise<void>,
  ) {
    const { emails } = request.body;
    await Promise.all(emails.map((email) => send(email)));
  }`;
  assert.deepEqual(confidenceOf(source, 'unbounded-promise-all'), [[6, 'confirmed']]);
});

test('unbounded-promise-all is not confirmed for uploaded files, which the upload middleware caps', () => {
  const source = `export async function upload(
    req: { files: { path: string }[] },
    store: (path: string) => Promise<void>,
  ) {
    await Promise.all(req.files.map((file) => store(file.path)));
  }`;
  for (const [, confidence] of confidenceOf(source, 'unbounded-promise-all')) assert.equal(confidence, null);
});

test('unbounded-promise-all is not confirmed when the mapper only wraps values', () => {
  const source = `export async function ids(request: { body: { items: { id: string }[] } }) {
    const { items } = request.body;
    return Promise.all(items.map(async (item) => item.id));
  }`;
  assert.deepEqual(confidenceOf(source, 'unbounded-promise-all'), [[3, null]]);
});

test('unbounded-promise-all is not confirmed for a directory listing, which is not query or request input', () => {
  const source = `import { promises } from 'node:fs';
  export async function readAll(dir: string) {
    const files = await promises.readdir(dir);
    await Promise.all(files.map((file) => promises.readFile(file)));
  }`;
  assert.deepEqual(confidenceOf(source, 'unbounded-promise-all'), [[4, null]]);
});

test('unbounded-promise-all counts a typed thenable that is not a Promise as async work', () => {
  const source = `interface Query<T> { then<R>(done: (value: T) => R): Query<R> }
  export async function update(
    request: { body: { ids: string[] } },
    save: (id: string) => Query<void>,
  ) {
    const { ids } = request.body;
    await Promise.all(ids.map(async (id) => save(id)));
  }`;
  assert.deepEqual(confidenceOf(source, 'unbounded-promise-all'), [[7, 'confirmed']]);
});

test('node-sync-fs-in-async is confirmed inside a request handler and not in a plain async helper', () => {
  const source = [
    "import fs from 'node:fs';",
    "import express from 'express';",
    'const app = express();',
    "app.get('/file', async (req: any, res: any) => {",
    '  res.send(fs.readFileSync(req.query.path));',
    '});',
    'export async function load(path: string) {',
    '  return fs.readFileSync(path);',
    '}',
  ].join('\n');
  assert.deepEqual(confidenceOf(source, 'node-sync-fs-in-async'), [
    [5, 'confirmed'],
    [8, null],
  ]);
});

test('unbounded-promise-all is confirmed when a loop over request input pushes async work', () => {
  const source = `export async function save(
    request: { body: { rows: { id: string }[] } },
    store: (id: string) => Promise<void>,
  ) {
    const { rows } = request.body;
    const promises = [];
    for (const row of rows) promises.push(store(row.id));
    await Promise.all(promises);
  }`;
  assert.deepEqual(confidenceOf(source, 'unbounded-promise-all'), [[8, 'confirmed']]);
});

test('unbounded-promise-all is not confirmed when the pushed array escapes', () => {
  const source = `export async function save(
    request: { body: { rows: { id: string }[] } },
    store: (id: string) => Promise<void>,
    keep: (values: Promise<void>[]) => void,
  ) {
    const { rows } = request.body;
    const promises = [];
    keep(promises);
    for (const row of rows) promises.push(store(row.id));
    await Promise.all(promises);
  }`;
  assert.deepEqual(
    confidenceOf(source, 'unbounded-promise-all').map(([, confidence]) => confidence),
    [null],
  );
});

test('a per-request sync fs call whose tooling reason a later stage clears keeps its confirmation label', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "import express from 'express';",
    'const app = express();',
    "app.get('/file', async (req: any, res: any) => {",
    '  if (process.env.DEBUG) res.send(fs.readFileSync(req.query.path));',
    '});',
  ].join('\n');
  const [finding] = lint(source).filter((candidate) => candidate.ruleId === 'node-sync-fs-in-async');
  // The rule records its per-request evidence even while a reason of its own keeps the finding contextual.
  assert.ok(finding.contextualReason);
  assert.equal(finding.confidence, 'confirmed');
  // The schema-tooling reason is the one a multi-program scan removes after the rule ran.
  finding.contextualReason = schemaToolingReason;
  clearMultiProgramSchemaToolingReason([finding], new Map(), (file) => file);
  assert.equal(finding.contextualReason, undefined);
  const root = tempDirectory(context, 'loadwise-confirmed-');
  // The rule is not admitted, so the strict default hides it; the confirmation still orders it first for review.
  const [settled] = loadSettings({ directory: root }).apply([finding], root);
  assert.equal(settled.contextualReason, unprovenRuleReason);
  assert.equal(settled.confidence, 'confirmed');
});

test('unbounded-promise-all is not confirmed after a length guard on the mapped input', () => {
  const source = `export async function notify(
    request: { body: { ids: string[] } },
    send: (id: string) => Promise<void>,
  ) {
    const ids = request.body.ids;
    if (ids.length > 5) return;
    await Promise.all(ids.map((id) => send(id)));
  }`;
  assert.deepEqual(confidenceOf(source, 'unbounded-promise-all'), [[7, null]]);
  assert.deepEqual(confidenceOf(source.replace('if (ids.length > 5) return;', ''), 'unbounded-promise-all'), [
    [7, 'confirmed'],
  ]);
});

test('unbounded-promise-all is not confirmed when the mapper starts work for only some items', () => {
  const source = `export async function notify(
    request: { body: { ids: string[] } },
    send: (id: string) => Promise<void>,
  ) {
    const ids = request.body.ids;
    await Promise.all(ids.map(async (id, i) => (i < 3 ? send(id) : undefined)));
  }`;
  assert.deepEqual(confidenceOf(source, 'unbounded-promise-all'), [[6, null]]);
  const earlyExit = source.replace(
    'async (id, i) => (i < 3 ? send(id) : undefined)',
    'async (id, i) => { if (i >= 3) return; await send(id); }',
  );
  assert.deepEqual(confidenceOf(earlyExit, 'unbounded-promise-all'), [[6, null]]);
});
