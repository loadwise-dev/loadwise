import assert from 'node:assert/strict';
import path from 'node:path';
import { test } from 'node:test';
import {
  classifyDocCommand,
  docCommandCoverage,
  documentedCommands,
  expectScan,
  extractDocCommands,
  loadDocSkips,
  longProjectPath,
  parseSmokeArguments,
  tokenizeCommand,
} from '../../scripts/pack-smoke-environments.js';

const FIXTURE_FILES = new Set(['src/orders.ts', 'src/avatar.tsx', 'src/load.py']);

test('the long path fixture stays in a separate child of an already deep temporary directory', () => {
  const minimumLength = 200;
  for (const length of [40, minimumLength - 1, minimumLength, minimumLength + 1]) {
    const root = 'r'.repeat(length);
    const project = longProjectPath(root);
    assert.equal(path.dirname(project), root);
    assert.equal(project.length, Math.max(minimumLength + 1, length + 2));
  }
});

test('smoke arguments accept a tarball and a version list', () => {
  assert.deepEqual(parseSmokeArguments(['a.tgz', '--previous-versions', '0.12.2,0.12.1']), {
    tarball: 'a.tgz',
    previousVersions: ['0.12.2', '0.12.1'],
  });
  assert.deepEqual(parseSmokeArguments([]), { previousVersions: [] });
  assert.deepEqual(parseSmokeArguments(['--previous-versions=0.12.2, 0.12.1-rc.1']), {
    previousVersions: ['0.12.2', '0.12.1-rc.1'],
  });
  assert.throws(() => parseSmokeArguments(['--previous-versions=latest']), /Not a version number/);
  assert.throws(() => parseSmokeArguments(['--bogus']), /Unknown package smoke argument/);
});

test('smoke arguments reject empty versions, including missing list entries', () => {
  for (const value of ['', ' ', ',', '0.12.2,', '0.12.2, ,0.12.1']) {
    assert.throws(() => parseSmokeArguments(['--previous-versions=' + value]), /comma-separated list/);
    assert.throws(() => parseSmokeArguments(['--previous-versions', value]), /comma-separated list/);
  }
});

test('tokenizeCommand honours quotes', () => {
  assert.deepEqual(tokenizeCommand(`npx loadwise check 'C:\\Work Projects\\api' --only perf`), [
    'npx',
    'loadwise',
    'check',
    'C:\\Work Projects\\api',
    '--only',
    'perf',
  ]);
});

test('extractDocCommands reads fenced commands without prompts, comments or redirects', () => {
  const markdown = [
    'npx loadwise check outside the fence',
    '```bash',
    '$ npx loadwise check --only perf',
    '  loadwise completion bash > out.bash   # save it',
    "npx loadwise check 'a # b' --json",
    'npm install loadwise',
    '```',
  ].join('\n');
  assert.deepEqual(extractDocCommands(markdown), [
    'npx loadwise check --only perf',
    'loadwise completion bash',
    "npx loadwise check 'a # b' --json",
  ]);
});

test('classifyDocCommand runs read-only commands and rejects the unsafe ones', () => {
  const preview = 'fix --only perf --rule prisma-query-in-loop --all --dry-run';
  assert.deepEqual(classifyDocCommand('npx loadwise ' + preview, FIXTURE_FILES), { args: preview.split(' ') });
  assert.deepEqual(classifyDocCommand('npx loadwise check --only perf', FIXTURE_FILES), {
    args: ['check', '--only', 'perf'],
  });
  assert.deepEqual(classifyDocCommand('npx loadwise check --only=perf', FIXTURE_FILES), {
    args: ['check', '--only=perf'],
  });
  assert.deepEqual(classifyDocCommand('npx loadwise sec src/orders.ts', FIXTURE_FILES), {
    args: ['sec', 'src/orders.ts'],
  });
  for (const command of [
    'npx loadwise fix --only perf',
    'npx loadwise fix --all -- --dry-run',
    'npx loadwise fix --apply --dry-run',
    'npx loadwise perf --fix --only abc',
    'npx loadwise sec deps --online',
    'npx loadwise check --staged',
    'npx loadwise check --write-baseline=base.json',
    'npx loadwise check --config=policy.json',
    'npx loadwise check --workspace=api',
    'npx loadwise a11y picture.tsx',
    'npx loadwise a11y --fix --only <id>',
  ]) {
    assert.ok('reason' in classifyDocCommand(command, FIXTURE_FILES), command);
  }
});

test('docCommandCoverage reports unlisted commands and stale skips', () => {
  const skips = new Map([
    ['npx loadwise fix', 'edits files'],
    ['npx loadwise gone', 'removed'],
  ]);
  const result = docCommandCoverage(
    ['npx loadwise check', 'npx loadwise fix', 'npx loadwise agent init'],
    skips,
    FIXTURE_FILES,
  );
  assert.deepEqual(result, {
    uncovered: ['npx loadwise agent init'],
    stale: ['npx loadwise gone'],
    runnable: ['npx loadwise check'],
  });
});

test('every documented command is run or skipped with a reason', () => {
  const { uncovered, stale } = docCommandCoverage(documentedCommands(), loadDocSkips(), FIXTURE_FILES);
  assert.deepEqual(uncovered, [], 'add these to scripts/doc-command-skips.json or make them runnable');
  assert.deepEqual(stale, [], 'remove these from scripts/doc-command-skips.json');
});

test('a crash or a package manager failure that exits 1 is not accepted as a scan with findings', () => {
  const run = (status: number, stdout: string, stderr = '') => ({
    pid: 1,
    output: [],
    signal: null,
    status,
    stdout,
    stderr,
  });
  const crash = 'Error: Cannot find module\n    at load (node:internal/modules/cjs/loader:1:1)';

  assert.doesNotThrow(() => expectScan(run(1, 'findings\n\nTotal: 3 findings.\n'), 'scan'));
  assert.doesNotThrow(() => expectScan(run(0, 'Total: 0 findings.\n'), 'scan'));
  assert.doesNotThrow(() => expectScan(run(1, '{}'), 'scan', true));
  assert.throws(() => expectScan(run(1, '', 'error Command "loadwise" not found.'), 'scan'), /no scan summary/);
  assert.throws(() => expectScan(run(1, '', crash), 'scan'), /stack trace/);
});
