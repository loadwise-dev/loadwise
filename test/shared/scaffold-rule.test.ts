import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { parsePage } from '../../scripts/rule-docs.js';
import { tempDirectory } from './temp-project.js';

const registry = 'lib/shared/rules/maintainability/rule-ids.ts';
const schema = 'schema/loadwise.config.schema.json';
const ruleId = 'array-iteration-example';
const description = 'Use Set<T> for {curly} inputs.';
const page = 'docs/rules/maintainability/' + ruleId + '.md';
const regression = 'test/maintainability/' + ruleId + '.test.ts';

function fixture(context: TestContext): string {
  const root = tempDirectory(context, 'loadwise-scaffold-');
  for (const relative of [registry, schema, page, regression]) {
    fs.mkdirSync(path.dirname(path.join(root, relative)), { recursive: true });
  }
  for (const relative of [registry, schema]) fs.copyFileSync(packagePath(relative), path.join(root, relative));
  return root;
}

function scaffold(root: string, id = ruleId, nodeArgs: readonly string[] = []) {
  return spawnSync(
    process.execPath,
    [
      ...nodeArgs,
      packagePath('dist/scripts/scaffold-rule.js'),
      '--id',
      id,
      '--description',
      description,
      '--impact',
      'medium',
    ],
    { cwd: root, encoding: 'utf8', windowsHide: true },
  );
}

test('scaffolding writes a canonical maintainability page, positive/control tests, and sorted rule metadata', (context) => {
  const root = fixture(context);
  const create = scaffold(root);
  assert.equal(create.status, 0, create.stderr);
  const pageText = fs.readFileSync(path.join(root, page), 'utf8');
  const canonical = parsePage('maintainability/' + ruleId + '.md', pageText);
  assert.equal(canonical.id, ruleId);
  assert.equal(canonical.impact, 'medium');
  assert.equal(canonical.description, description);
  assert.ok(pageText.includes('Use Set\\<T\\> for \\{curly\\} inputs.'));
  assert.match(pageText, /\{\/\* Add a failing example.* \*\/\}/);
  assert.doesNotMatch(pageText, /<!--/);
  const starter = fs.readFileSync(path.join(root, regression), 'utf8');
  assert.match(starter, /test\.todo.*positive/);
  assert.match(starter, /test\.todo.*control/);
  const updated = fs.readFileSync(path.join(root, registry), 'utf8');
  assert.match(updated, /'array-iteration-example',\s*'data-access-boundary'/);
  assert.match(updated, /'array-iteration-example': 'medium',\s*'data-access-boundary'/);
  const schemaText = fs.readFileSync(path.join(root, schema), 'utf8');
  assert.equal([...schemaText.matchAll(/"array-iteration-example"/g)].length, 2);
});

test('appending to a registry without trailing commas keeps its comments and separates the new entries', (context) => {
  const root = fixture(context);
  const filename = path.join(root, registry);
  const tables = [
    "const knownRules = new Set([\n  'old-rule' // list\n]);",
    "const impactByRule = {\n  'old-rule': 'low' // level\n};",
    "const descriptionByRule = {\n  'old-rule': 'Original.' // text\n};",
  ];
  fs.writeFileSync(filename, tables.join('\n').replaceAll('\n', '\r\n'));
  const result = scaffold(root, 'second-rule');
  assert.equal(result.status, 0, result.stderr);
  const updated = fs.readFileSync(filename, 'utf8');
  for (const comment of ['list', 'level', 'text']) {
    assert.ok(updated.includes(', // ' + comment + "\r\n  'second-rule'"), updated);
  }
});

test('scaffolding refuses duplicate IDs, invalid names, and existing destinations before editing metadata', (context) => {
  const root = fixture(context);
  const originalRegistry = fs.readFileSync(path.join(root, registry), 'utf8');
  const originalSchema = fs.readFileSync(path.join(root, schema), 'utf8');
  for (const id of ['large-module', '../write-elsewhere', 'array-repeated-membership']) {
    assert.equal(scaffold(root, id).status, 2, id);
  }
  fs.writeFileSync(path.join(root, regression), 'existing author work');
  const refused = scaffold(root);
  assert.equal(refused.status, 2, refused.stderr);
  assert.match(refused.stderr, /already exists/i);
  assert.equal(fs.readFileSync(path.join(root, registry), 'utf8'), originalRegistry);
  assert.equal(fs.readFileSync(path.join(root, schema), 'utf8'), originalSchema);
  assert.equal(fs.readFileSync(path.join(root, regression), 'utf8'), 'existing author work');
  assert.ok(!fs.existsSync(path.join(root, page)));
});

test('scaffolding removes partial and completed outputs when an exclusive write fails', (context) => {
  const root = fixture(context);
  const testFile = path.join(fs.realpathSync(root), regression);
  const preload = path.join(root, 'failed-write.cjs');
  fs.writeFileSync(
    preload,
    `
const fs = require('node:fs');
const filename = ${JSON.stringify(testFile)};
const open = fs.openSync;
const write = fs.writeFileSync;
let descriptor;
fs.openSync = function (file, ...args) {
  const opened = open(file, ...args);
  if (file === filename) descriptor = opened;
  return opened;
};
fs.writeFileSync = function (file, contents, options) {
  if (file === filename || file === descriptor) {
    write(file, Buffer.from(contents).subarray(0, 8), options);
    throw Object.assign(new Error('simulated out of space'), { code: 'ENOSPC' });
  }
  return write(file, contents, options);
};
`,
  );
  const failed = scaffold(root, ruleId, ['--require', preload]);
  assert.equal(failed.status, 2, failed.stderr);
  assert.match(failed.stderr, /simulated out of space/);
  for (const output of [page, regression]) assert.equal(fs.existsSync(path.join(root, output)), false);
  for (const metadata of [registry, schema]) {
    assert.deepEqual(fs.readFileSync(path.join(root, metadata)), fs.readFileSync(packagePath(metadata)));
  }
  const retry = scaffold(root);
  assert.equal(retry.status, 0, retry.stderr);
});

test('scaffolding rejects hard-linked metadata before creating outputs', (context) => {
  const root = fixture(context);
  fs.linkSync(path.join(root, schema), path.join(root, 'linked.json'));
  const failed = scaffold(root);
  assert.equal(failed.status, 2, failed.stderr);
  assert.match(failed.stderr, /Expected an ordinary repository file/);
  for (const output of [page, regression]) assert.equal(fs.existsSync(path.join(root, output)), false);
  assert.deepEqual(fs.readFileSync(path.join(root, registry)), fs.readFileSync(packagePath(registry)));
});

test('scaffolding preserves an edit saved while the registry replacement is being flushed', (context) => {
  const root = fixture(context);
  const preload = path.join(root, 'edit-during-flush.cjs');
  fs.writeFileSync(
    preload,
    [
      "const fs = require('node:fs');",
      'const flush = fs.fsyncSync;',
      'fs.fsyncSync = function (descriptor) {',
      '  flush(descriptor);',
      '  fs.writeFileSync(' + JSON.stringify(registry) + ", 'changed registry');",
      '  fs.fsyncSync = flush;',
      '};',
    ].join('\n'),
  );
  const failed = scaffold(root, ruleId, ['--require', preload]);
  assert.equal(failed.status, 2, failed.stderr);
  assert.match(failed.stderr, /File changed during scaffolding/);
  assert.equal(fs.readFileSync(path.join(root, registry), 'utf8'), 'changed registry');
  assert.deepEqual(fs.readFileSync(path.join(root, schema)), fs.readFileSync(packagePath(schema)));
  for (const output of [page, regression]) assert.equal(fs.existsSync(path.join(root, output)), false);
});

test('scaffolding rolls back its registry change and preserves concurrent edits', (context) => {
  const root = fixture(context);
  const preload = path.join(root, 'edit-during-write.cjs');
  fs.writeFileSync(
    preload,
    `
const fs = require('node:fs');
const write = fs.writeFileSync;
let created = 0;
fs.writeFileSync = function (file, ...args) {
  write(file, ...args);
  if (typeof file === 'number' && ++created === 2) {
    write(${JSON.stringify(page)}, 'changed page');
    write(${JSON.stringify(schema)}, 'changed schema');
  }
};
`,
  );
  const failed = scaffold(root, ruleId, ['--require', preload]);
  assert.equal(failed.status, 2, failed.stderr);
  assert.match(failed.stderr, /File changed during scaffolding/);
  assert.equal(fs.readFileSync(path.join(root, page), 'utf8'), 'changed page');
  assert.equal(fs.readFileSync(path.join(root, schema), 'utf8'), 'changed schema');
  assert.equal(fs.existsSync(path.join(root, regression)), false);
  assert.deepEqual(fs.readFileSync(path.join(root, registry)), fs.readFileSync(packagePath(registry)));
});
