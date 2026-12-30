import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { scan } from '../../lib/shared/node-scan.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from './temp-project.js';
import { withReviewFirstOptIn } from './show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

test('rejects empty selections and blank config paths before opening the project', async () => {
  const directory = 'missing-project';
  const selection = await scan({ directory, checkers: [] });
  assert.equal(selection.status, 'invalid-input');
  assert.match(selection.notes, /at least one checker/);
  for (const config of ['', '  ']) {
    const result = await scan({ directory, config });
    assert.equal(result.status, 'invalid-input');
    assert.match(result.notes, /config requires a file path/);
  }
  for (const baseline of ['', '  ']) {
    const result = await scan({ directory, baseline });
    assert.equal(result.status, 'invalid-input');
    assert.match(result.notes, /baseline requires a file path/);
  }
  for (const changedSince of ['', '  ']) {
    const result = await scan({ directory, changedSince });
    assert.equal(result.status, 'invalid-input');
    assert.match(result.notes, /changedSince requires a Git ref/);
  }
});

test('a missing or blank workspace is invalid input', async (context) => {
  const directory = tempProject(context, { 'package.json': '{}' });
  for (const selector of ['missing', '', '  ']) {
    const result = await scan({ directory, workspace: [selector] });
    assert.equal(result.status, 'invalid-input');
    assert.match(result.notes, selector.trim() ? /matches no workspace package/ : /needs a name/);
  }
});

test('scan rejects sparse selections and null bytes before touching the project', async (context) => {
  const directory = tempProject(context);
  const workspace: string[] = [];
  workspace[1] = 'app';
  for (const options of [{ workspace }, { directory: 'a\0b' }, { config: 'a\0b' }, { ignore: ['a\0b'] }]) {
    const result = await scan({ directory, ...options, signal: AbortSignal.abort() });
    assert.equal(result.status, 'invalid-input');
    assert.equal(result.exitCode, 2);
  }
});

test('scan resolves relative paths at launch and observes cancellation after launch', async (context) => {
  const root = tempProject(context, { 'app/package.json': '{}' });
  const original = process.cwd();
  const controller = new AbortController();
  try {
    process.chdir(root);
    const pending = scan({ directory: 'app', signal: controller.signal });
    process.chdir(path.join(root, 'app'));
    controller.abort();
    assert.match((await pending).notes, /aborted/);
  } finally {
    process.chdir(original);
  }
});

test('scan preserves the submitted workspace selection if the caller reuses the options', async (context) => {
  const options = { directory: tempProject(context), workspace: ['initial-selection'] };
  const pending = scan(options);
  options.workspace[0] = 'later-selection';
  const result = await pending;
  assert.equal(result.status, 'invalid-input');
  assert.match(result.notes, /initial-selection matches no workspace/);
});

test('the public Node scan returns CLI findings, partial coverage and invalid configuration', async (context) => {
  const directory = optedInProject(context, {
    'package.json': '{}',
    'tsconfig.json': '{"files":["entry.ts","broken.ts"],"compilerOptions":{"types":[]}}',
    'entry.ts': fs.readFileSync(packagePath('examples/slow.ts'), 'utf8'),
    'broken.ts': 'export function broken( {',
    'invalid.json': '{',
  });
  const partial = await scan({ directory, checkers: ['performance'] });
  const invalid = await scan({ directory, checkers: ['performance'], config: 'invalid.json' });
  const direct = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'check', '--json', '--only', 'perf'],
    {
      cwd: directory,
      encoding: 'utf8',
    },
  );
  assert.equal(direct.status, 2, direct.stderr);
  assert.equal(partial.status, 'incomplete');
  assert.equal(partial.exitCode, 2);
  assert.deepEqual(partial.report, JSON.parse(direct.stdout));
  assert.ok(partial.report?.performance?.findings.some(({ ruleId }) => ruleId === 'array-repeated-membership'));
  assert.equal(invalid.status, 'invalid-input');
  assert.equal(invalid.exitCode, 2);
  assert.match(invalid.notes, /invalid\.json/);
  assert.equal(fs.readFileSync(path.join(directory, 'broken.ts'), 'utf8'), 'export function broken( {');
});

test('the Node scan distinguishes a missing checker report from explicit non-applicability', async (context) => {
  const directory = optedInProject(context, { 'package.json': '{}' });
  const missing = await scan({ directory, checkers: ['performance'] });
  assert.equal(missing.status, 'incomplete');
  assert.equal(missing.report?.performance, null);
  const noFrontend = await scan({ directory, checkers: ['accessibility'] });
  assert.equal(noFrontend.status, 'complete');
  assert.equal(noFrontend.report._coverage?.accessibility?.status, 'not-applicable');
});
