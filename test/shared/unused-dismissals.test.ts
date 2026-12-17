import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { listReviewDirectives } from '../../lib/maintainability/cli/review-directive.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const tsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] });
const staleComment = '// loadwise-reviewed swallowed-error -- the guard below was removed';
const usedComment = '// loadwise-reviewed swallowed-error -- parse failures are expected here';
const swallowing = 'export function read(text: string) { try { return JSON.parse(text); } catch {} }';
const source = [usedComment, swallowing, staleComment, 'export const answer = 42;', ''].join('\n');

function project(context: TestContext, files: Record<string, string>) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-dismissals-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  for (const [name, text] of Object.entries({ 'tsconfig.json': tsconfig, ...files }))
    fs.writeFileSync(path.join(root, name), text);
  return root;
}

function loadwise(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

test('listReviewDirectives reads real line comments only', () => {
  const text = [
    '// loadwise-reviewed swallowed-error -- first',
    'const template = `',
    '// loadwise-reviewed swallowed-error -- inside a template',
    '`;',
    '/*',
    '// loadwise-reviewed swallowed-error -- inside a block comment',
    '*/',
    '',
  ].join('\n');
  assert.deepEqual(listReviewDirectives('a.ts', text), [{ ruleId: 'swallowed-error', reason: 'first', line: 1 }]);
  assert.deepEqual(listReviewDirectives('a.md', text), []);
});

test('--report-unused-dismissals reports only the comment that dismisses nothing', (context) => {
  const root = project(context, { 'index.ts': source });
  const quiet = loadwise(root, 'check', '--only', 'rel');
  assert.doesNotMatch(quiet.stdout + quiet.stderr, /unused-dismissal/);
  const run = loadwise(root, 'check', '--only', 'rel', '--report-unused-dismissals');
  assert.equal(run.code, 1, run.stderr);
  assert.match(run.stdout, /index\.ts:3 {2}unused-dismissal/);
  assert.doesNotMatch(run.stdout, /index\.ts:1 {2}unused-dismissal/);
});

test('unused dismissals are a key in JSON output', (context) => {
  const root = project(context, { 'index.ts': source });
  const run = loadwise(root, 'check', '--only', 'rel', '--report-unused-dismissals', '--json');
  const report = JSON.parse(run.stdout);
  assert.equal(report.unusedDismissals.length, 1);
  assert.equal(report.unusedDismissals[0].ruleId, 'unused-dismissal');
  assert.equal(report.unusedDismissals[0].dismissedRule, 'swallowed-error');
  assert.equal(report.unusedDismissals[0].line, 3);
});

test('a comment is judged only when its rule ran in this scan', (context) => {
  const root = project(context, {
    'index.ts': source,
    'off.json': JSON.stringify({ rules: { 'swallowed-error': 'off' } }),
  });
  const notSelected = loadwise(root, 'check', '--only', 'perf', '--report-unused-dismissals');
  assert.equal(notSelected.code, 0, notSelected.stdout + notSelected.stderr);
  assert.doesNotMatch(notSelected.stdout, /unused-dismissal/);
  const ignored = loadwise(root, 'check', '--only', 'rel', '--ignore', 'swallowed-error', '--report-unused-dismissals');
  assert.doesNotMatch(ignored.stdout, /unused-dismissal/);
  const disabled = loadwise(root, 'check', '--only', 'rel', '--config', 'off.json', '--report-unused-dismissals');
  assert.doesNotMatch(disabled.stdout, /unused-dismissal/);
});

test('a comment with a typo in its rule id is left alone, and a clean file reports nothing', (context) => {
  const root = project(context, {
    'index.ts': '// loadwise-reviewed not-a-rule -- typo\nexport const answer = 42;\n',
  });
  const run = loadwise(root, 'check', '--only', 'rel', '--report-unused-dismissals');
  assert.equal(run.code, 0, run.stdout + run.stderr);
  assert.doesNotMatch(run.stdout, /unused-dismissal/);
});

test('--report-unused-dismissals refuses a partial scan', (context) => {
  const root = project(context, { 'index.ts': source });
  for (const narrowing of ['--staged', '--min-impact=high', '--changed-since=HEAD']) {
    const run = loadwise(root, 'check', '--report-unused-dismissals', narrowing);
    assert.equal(run.code, 2, narrowing);
    assert.match(run.stderr, /--report-unused-dismissals needs a full scan/);
  }
});

test('--report-unused-dismissals refuses a scan whose checker did not complete', (context) => {
  const root = project(context, { 'index.ts': source, 'broken.ts': 'export const = ;\n' });
  const run = loadwise(root, 'check', '--only', 'rel', '--report-unused-dismissals');
  assert.equal(run.code, 2, run.stdout + run.stderr);
  assert.match(run.stderr, /scan did not complete/);
  assert.doesNotMatch(run.stdout, /unused-dismissal/);
});

test('--report-unused-dismissals leaves out a file Git records as a symbolic link', (context) => {
  const linkSource = [staleComment, 'export const answer = 42;', ''].join('\n');
  const root = project(context, { 'index.ts': source, 'link.ts': linkSource });
  const git = (...args: string[]) =>
    spawnSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@example.com', ...args], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
    });
  git('init', '-q');
  // A checkout without symlink support writes the link as a plain file holding its target.
  const blob = git('hash-object', '-w', 'link.ts').stdout.trim();
  git('update-index', '--add', '--cacheinfo', `120000,${blob},link.ts`);
  const run = loadwise(root, 'check', '--only', 'rel', '--report-unused-dismissals');
  assert.match(run.stdout, /index\.ts:3 {2}unused-dismissal/);
  assert.doesNotMatch(run.stdout, /link\.ts:\d+ {2}unused-dismissal/);
});

test('a comment in a file whose rule an override turns off is left alone', (context) => {
  const root = project(context, {
    'index.ts': source,
    'override.json': JSON.stringify({ overrides: [{ files: ['index.ts'], rules: { 'swallowed-error': 'off' } }] }),
  });
  const run = loadwise(root, 'check', '--only', 'rel', '--config', 'override.json', '--report-unused-dismissals');
  assert.equal(run.code, 0, run.stdout + run.stderr);
  assert.doesNotMatch(run.stdout, /unused-dismissal/);
});
