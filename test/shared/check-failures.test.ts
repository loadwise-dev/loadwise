import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';

import { recommendedHeapMegabytes, userSetHeapLimit } from '../../lib/shared/system/heap-limit.js';
import { formatGithub } from '../../lib/shared/formats/github.js';
import { formatSarif } from '../../lib/shared/formats/sarif.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';

import type { ReportEntry } from '../../lib/shared/types/report-formats.js';
import { tempProject } from './temp-project.js';
import { withReviewFirstOptIn } from './show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const bytesPerGigabyte = 1024 ** 3;
const findingSource =
  'export function check(keys: string[], raw: string) { const ids: string[] = JSON.parse(raw); return keys.map(key => ids.includes(key)); }';

function project(context: TestContext, files: FileMap) {
  return optedInProject(context, files, { isolate: false, prefix: 'loadwise-check-failures-' });
}

function quietProject(context: TestContext) {
  return project(context, { 'a.ts': 'export const a = 1;\n', 'tsconfig.json': '{"include":["*.ts"]}' });
}

function skippedFileProject(context: TestContext) {
  return project(context, {
    'flag.ts': findingSource,
    'broken.ts': 'export const broken = ;',
    'tsconfig.json': '{"compilerOptions":{"target":"ES2022","strict":true},"files":["flag.ts","broken.ts"]}',
  });
}

function loadwise(root: string, args: readonly string[], env: NodeJS.ProcessEnv = {}) {
  const run = spawnSync(process.execPath, [cli, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1', ...env },
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

test('heap limit is a bounded fraction of memory and never below the default', () => {
  assert.equal(recommendedHeapMegabytes(64 * bytesPerGigabyte, 4144), 16384);
  assert.equal(recommendedHeapMegabytes(2 * bytesPerGigabyte, 4144), 4144);
  assert.equal(recommendedHeapMegabytes(16 * bytesPerGigabyte, 2048), Math.floor(16 * 1024 * 0.6));
  assert.equal(recommendedHeapMegabytes(4 * bytesPerGigabyte, 8192), 8192);
});

test('a heap limit the user set is never replaced', () => {
  assert.equal(userSetHeapLimit('--max-old-space-size=2048', []), true);
  assert.equal(userSetHeapLimit('--max_old_space_size=2048', []), true);
  assert.equal(userSetHeapLimit('', ['--max-old-space-size=2048']), true);
  assert.equal(userSetHeapLimit('--trace-warnings', []), false);
});

test('the checkers note shows a config file name without control characters', (context) => {
  const config = 'loadwise\u007f.json';
  const root = project(context, {
    'a.ts': 'export const a = 1;\n',
    'tsconfig.json': '{"include":["*.ts"]}',
    [config]: '{"checkers":["perf"]}',
  });
  const run = loadwise(root, ['check', '--config', config, '--json']);
  assert.equal(run.code, 0, run.stderr);
  assert.match(run.stderr, /Note: "checkers" in .*loadwise\uFFFD\.json lists perf but not rel/);
  assert.ok(!run.stderr.includes('\u007f'), run.stderr);
});

test('--fix on check points to the fix command', (context) => {
  for (const args of [['--fix'], ['check', '--fix']]) {
    const run = loadwise(quietProject(context), args);
    assert.equal(run.code, 2);
    assert.doesNotMatch(run.stderr, /Unexpected Loadwise error/);
    assert.match(run.stderr, /Run `loadwise fix` to preview automatic edits or `loadwise fix --apply` to apply them/);
  }
});

test('findings and skippedFiles survive an exit 2 for skipped files', (context) => {
  const root = skippedFileProject(context);
  const json = loadwise(root, ['check', '--only', 'perf,sec', '--json']);
  assert.equal(json.code, 2, json.stderr);
  const { performance, security, _coverage } = JSON.parse(json.stdout);
  assert.deepEqual(_coverage, {
    performance: { status: 'incomplete', exitCode: 2 },
    security: { status: 'incomplete', exitCode: 2 },
  });
  assert.ok(performance.findings.length >= 1);
  assert.equal(performance.skippedFiles.length, 1);
  assert.equal(performance.skippedFiles[0].file.endsWith('broken.ts'), true);
  assert.equal(security.skippedFiles.length, 1);
  assert.match(json.stderr, /broken\.ts/);
  const text = loadwise(root, ['check', '--only', 'perf,sec']);
  assert.equal(text.code, 2);
  assert.match(text.stdout, /flag\.ts/);
  assert.doesNotMatch(text.stdout, /No result/);
  assert.doesNotMatch(text.stdout, /Preview automatic fixes/);
});

test('sarif and github formats keep findings and list skipped files', (context) => {
  const root = skippedFileProject(context);
  const sarifRun = loadwise(root, ['check', '--only', 'perf', '--format', 'sarif']);
  assert.equal(sarifRun.code, 2, sarifRun.stderr);
  const [performanceRun] = JSON.parse(sarifRun.stdout).runs;
  assert.ok(performanceRun.results.length >= 1);
  assert.equal(performanceRun.invocations[0].executionSuccessful, false);
  const notifications = performanceRun.invocations[0].toolExecutionNotifications;
  assert.match(notifications[0].message.text, /broken\.ts/);
  assert.equal(notifications.at(-1).message.text, 'Incomplete checker run (exit 2).');
  const github = loadwise(root, ['check', '--only', 'perf', '--format', 'github']);
  assert.equal(github.code, 2);
  assert.match(github.stdout, /::(warning|error|notice) file=flag\.ts/);
  assert.match(github.stdout, /::warning file=broken\.ts,title=skipped-file::/);
});

test('format helpers add skipped files only when a report has them', () => {
  const entry: ReportEntry = { pillar: 'performance', root: '.', repositoryDirectory: '.', report: { findings: [] } };
  assert.equal(formatGithub([entry]), '');
  assert.equal(JSON.parse(formatSarif([entry])).runs[0].invocations, undefined);
});
