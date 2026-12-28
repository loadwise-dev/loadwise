import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';

const cli = path.join(import.meta.dirname, '../../bin/loadwise.js');
const operation = { get: { responses: { 200: { description: 'ok' } } } };
const document = { openapi: '3.1.0', paths: { '/orders': operation } };

function git(cwd: string, ...args: string[]) {
  return execFileSync('git', ['-c', 'user.name=Tests', '-c', 'user.email=tests@example.com', ...args], {
    cwd,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  }).trim();
}

function repository(context: TestContext, files: Record<string, string>) {
  const root = tempDirectory(context, 'loadwise-contract-snapshots-');
  git(root, 'init', '-q');
  for (const [file, text] of Object.entries(files)) {
    const filename = path.join(root, file);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename, text);
  }
  git(root, 'add', '.');
  return root;
}

function compare(root: string) {
  const run = spawnSync(process.execPath, [cli, 'rel', 'contracts', '--changed-since', 'HEAD', '--json'], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.ok(run.stdout, run.stderr);
  return { code: run.status, stderr: run.stderr, report: JSON.parse(run.stdout) };
}

test('a malformed existing entry leaves dependency-only coverage incomplete', (context) => {
  const root = repository(context, { 'openapi.json': '{', 'shared.json': '{"type":"number"}' });
  git(root, 'commit', '-qm', 'base');
  fs.writeFileSync(path.join(root, 'shared.json'), '{"type":"integer"}');

  const { report } = compare(root);
  assert.equal(report.incomplete, true);
  assert.deepEqual(report.findings, []);
});

test('an unsupported schema base leaves dependency-only coverage incomplete', (context) => {
  const contract = JSON.stringify({
    ...document,
    paths: {
      '/orders': {
        get: {
          responses: {
            200: { content: { 'application/json': { schema: { $id: 'models/base.json', $ref: 'order.json' } } } },
          },
        },
      },
    },
  });
  const root = repository(context, { 'openapi.json': contract, 'models/order.json': '{"type":"integer"}' });
  git(root, 'commit', '-qm', 'base');
  fs.writeFileSync(path.join(root, 'models/order.json'), '{"type":"string"}');

  const { report } = compare(root);
  assert.equal(report.incomplete, true);
  assert.deepEqual(report.findings, []);
});

test('an unchanged external reference keeps unrelated local changes covered', (context) => {
  const contract = JSON.stringify({
    ...document,
    paths: {
      '/orders': {
        get: {
          responses: {
            200: { content: { 'application/json': { schema: { $ref: 'https://example.invalid/model' } } } },
          },
        },
      },
    },
  });
  const root = repository(context, { 'openapi.json': contract, 'shared.json': '{}' });
  git(root, 'commit', '-qm', 'base');
  fs.writeFileSync(path.join(root, 'shared.json'), '{"type":"string"}');

  const { report } = compare(root);
  assert.equal(report.incomplete, undefined);
  assert.deepEqual(report.findings, []);
});

test('a base entry with an unavailable blob leaves coverage incomplete', (context) => {
  const root = repository(context, { 'openapi.json': JSON.stringify(document), 'shared.json': '{}' });
  git(root, '-c', 'gc.auto=0', 'commit', '-qm', 'base');
  fs.writeFileSync(path.join(root, 'shared.json'), '{ "type": "integer" }');
  const object = git(root, 'rev-parse', 'HEAD:openapi.json');
  const blob = path.join(root, '.git', 'objects', object.slice(0, 2), object.slice(2));
  const heldBlob = blob + '.fixture';
  fs.renameSync(blob, heldBlob);
  try {
    const { report } = compare(root);
    assert.equal(report.incomplete, true);
    assert.deepEqual(report.findings, []);
  } finally {
    fs.renameSync(heldBlob, blob);
  }
});

test('a newly added OpenAPI entry has no base contract to compare', (context) => {
  const root = repository(context, { 'shared.json': '{"type":"number"}' });
  git(root, 'commit', '-qm', 'base');
  fs.writeFileSync(path.join(root, 'openapi.json'), JSON.stringify(document));

  const { report } = compare(root);
  assert.equal(report.incomplete, undefined);
  assert.deepEqual(report.findings, []);
});

test('compares a contract left on disk after its index entry is removed', (context) => {
  const root = repository(context, { 'openapi.json': JSON.stringify(document) });
  git(root, 'commit', '-qm', 'base');
  git(root, 'rm', '-q', '--cached', 'openapi.json');
  fs.writeFileSync(path.join(root, 'openapi.json'), JSON.stringify({ ...document, paths: {} }));

  const run = compare(root);
  assert.equal(run.code, 1, run.stderr);
  assert.deepEqual(
    run.report.findings.map((finding: { ruleId: string }) => finding.ruleId),
    ['api-removed-operation'],
  );
});

test('rejects a referenced symlink recorded in the base tree', (context) => {
  const root = repository(context, {
    'openapi.json': JSON.stringify({ ...document, paths: { '/orders': { $ref: 'order-link.json' } } }),
    'order-link.json': 'target.json',
    'target.json': JSON.stringify(operation),
  });
  const target = git(root, 'hash-object', '-w', 'order-link.json');
  git(root, 'update-index', '--cacheinfo', `120000,${target},order-link.json`);
  git(root, 'commit', '-qm', 'base');
  fs.writeFileSync(path.join(root, 'order-link.json'), JSON.stringify(operation));

  const run = compare(root);
  assert.equal(run.code, 2, run.stderr);
  assert.equal(run.report.incomplete, true);
  assert.match(run.stderr, /symbolic links are unsupported.*order-link\.json/);
});

test('rejects a referenced symlink in the working tree', (context) => {
  const root = repository(context, {
    'openapi.json': JSON.stringify({ ...document, paths: { '/orders': { $ref: 'order-link.json' } } }),
    'order-link.json': JSON.stringify(operation),
    'target.json': JSON.stringify(operation),
  });
  git(root, 'commit', '-qm', 'base');
  const link = path.join(root, 'order-link.json');
  fs.unlinkSync(link);
  try {
    fs.symlinkSync('target.json', link);
  } catch (error) {
    if (!(process.platform === 'win32' && error instanceof Error && 'code' in error && error.code === 'EPERM')) {
      throw error;
    }
    context.skip('Creating file symlinks requires Windows Developer Mode or elevated privileges.');
    return;
  }

  const run = compare(root);
  assert.equal(run.code, 2, run.stderr);
  assert.equal(run.report.incomplete, true);
  assert.match(run.stderr, /symbolic links are unsupported.*order-link\.json/);
});
