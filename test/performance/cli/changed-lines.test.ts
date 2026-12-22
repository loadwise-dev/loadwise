import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { collectChangedLines, keepChangedFindings, fileKey } from '../../../lib/shared/reporting/changed-findings.js';
import { parseReport } from '../../types/cli-report.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { fixAllCommand } from '../../../lib/shared/fix/fix-command.js';
import { reviewFirstOptInConfig } from '../../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const slowExample = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
const directory = path.resolve('project');

function inDirectory(relative: string) {
  return fileKey(path.join(directory, relative));
}

test('findings are kept only when their line range overlaps a changed range', () => {
  const changedLines = new Map<string, [number, number][]>([[inDirectory('a.ts'), [[10, 12]]]]);
  const findings = [
    { file: 'a.ts', line: 9, ruleId: 'rule', message: 'finding' },
    { file: 'a.ts', line: 11, ruleId: 'rule', message: 'finding' },
    { file: 'a.ts', line: 8, endLine: 10, ruleId: 'rule', message: 'finding' },
    { file: 'a.ts', line: 13, endLine: 20, ruleId: 'rule', message: 'finding' },
    { file: 'b.ts', line: 11, ruleId: 'rule', message: 'finding' },
  ];
  const kept = keepChangedFindings(findings, changedLines, directory);
  assert.deepEqual(kept, [findings[1], findings[2]]);
});

function gitRepository(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-changed-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  const git = (...args: string[]) =>
    spawnSync('git', ['-c', 'user.email=t@example.com', '-c', 'user.name=t', ...args], { cwd: root, encoding: 'utf8' });
  git('init', '-q');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(
    path.join(root, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] }),
  );
  fs.writeFileSync(path.join(root, 'other.ts'), 'export const value = 1;\n');
  fs.writeFileSync(path.join(root, 'slow.ts'), slowExample);
  git('add', '.');
  git('commit', '-q', '-m', 'base');
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [bin, 'perf', ...args], { cwd: root, encoding: 'utf8' });
  return { root, git, run };
}

test('source-only changed ranges include Vue and Svelte scripts', (context) => {
  const { root, git } = gitRepository(context);
  for (const file of ['app.vue', 'other.svelte', 'plain.html'])
    fs.writeFileSync(path.join(root, file), '<script>run()</script>\n');
  assert.equal(git('add', '.').status, 0);
  for (const selection of [{ staged: true }, { ref: 'HEAD' }]) {
    const changed = collectChangedLines(selection, root);
    assert.equal(changed.size, 2);
    for (const file of ['app.vue', 'other.svelte']) assert.ok(changed.has(fileKey(path.join(root, file))));
  }
});

test('a changed-line fix command cannot turn an explicit root config into a workspace scan', (context) => {
  const root = tempDirectory(context, 'loadwise-changed-workspaces-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  const config = path.join(root, 'tsconfig.json');
  fs.writeFileSync(config, '{"include":["*.ts"]}');
  fs.writeFileSync(path.join(root, 'package.json'), '{"workspaces":["packages/*"]}');
  const values = { staged: true, workspace: [], engine: 'js' };
  assert.equal(fixAllCommand('perf', config, [], values), undefined);
  assert.match(fixAllCommand('perf', root, [], values) ?? '', /--staged$/);
});

test('a changed-line fix command cannot widen an explicit config to include its companion', (context) => {
  const root = tempDirectory(context, 'loadwise-changed-companion-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  const configs = ['tsconfig.json', 'jsconfig.json'].map((name) => path.join(root, name));
  for (const config of configs) fs.writeFileSync(config, '{}');
  const values = { 'changed-since': 'HEAD', workspace: [], engine: 'js' };
  for (const config of configs) assert.equal(fixAllCommand('perf', config, [], values), undefined);
  assert.match(fixAllCommand('perf', root, [], values) ?? '', /--changed-since HEAD$/);
});

test('--staged exits before loading TypeScript when nothing is staged', (context) => {
  const { run } = gitRepository(context);
  const result = run('--staged', '--json');
  assert.equal(result.status, 0);
  assert.deepEqual(JSON.parse(result.stdout), { scannedFiles: 0, findings: [] });
  assert.equal(run('--staged').stdout.trim(), 'No changed files to check.');
  assert.equal(run('--staged', '--engine', 'unknown').status, 2);
  assert.equal(run('--staged', '--with', 'unknown').status, 2);
});

test('combined changed scans return one correctly formatted report for each selected checker', (context) => {
  const { root, git, run } = gitRepository(context);
  const empty = run('--staged', '--with=sec', '--json');
  assert.equal(empty.status, 0, empty.stderr);
  const expected = { code: 0, stdout: '{"scannedFiles":0,"findings":[]}\n' };
  assert.deepEqual(JSON.parse(empty.stdout), { performance: expected, security: expected });
  for (const staged of [false, true]) {
    if (staged) {
      fs.appendFileSync(path.join(root, 'other.ts'), 'export const next = 2;\n');
      git('add', 'other.ts');
    }
    const result = run('--staged', '--with=sec', '--format', 'sarif');
    assert.equal(result.status, 0, result.stderr);
    const reports = JSON.parse(result.stdout);
    for (const report of [reports.performance, reports.security]) {
      assert.equal(report.code, 0);
      assert.equal(JSON.parse(report.stdout).version, '2.1.0');
    }
  }
});

test('--staged ignores findings on unchanged lines and prints fix and dismiss commands for changed ones', (context) => {
  const { root, git, run } = gitRepository(context);
  fs.appendFileSync(path.join(root, 'other.ts'), 'export const next = 2;\n');
  git('add', 'other.ts');
  const quiet = run('--staged', '-p', 'tsconfig.json', '--engine', 'js');
  assert.equal(quiet.status, 0);
  assert.match(quiet.stdout, /No new findings in changed lines/);

  const slowFile = path.join(root, 'slow.ts');
  fs.writeFileSync(
    slowFile,
    slowExample.replace('allowed.includes(order.customerId)', 'allowed.includes(order.customerId) || false'),
  );
  git('add', 'slow.ts');
  const noisy = run('--staged', '-p', 'tsconfig.json', '--engine', 'js');
  assert.equal(noisy.status, 1);
  assert.match(noisy.stdout, /^slow\.ts:\d+ \[[a-z-]+ #[0-9a-f]{12}\] /m);
  assert.match(noisy.stdout, /fix: +npx loadwise fix --only perf --staged --id [0-9a-f]+/);
  assert.doesNotMatch(noisy.stdout, /--fix --only/);
  assert.match(noisy.stdout, /dismiss: \/\/ loadwise-reviewed [a-z-]+ -- <reason>/);
  assert.match(
    noisy.stdout,
    /\d+ new finding\(s\) in changed lines\. Apply fixes, then `git add` the files and commit again\./,
  );
  const json = parseReport(run('--staged', '-p', 'tsconfig.json', '--engine', 'js', '--json').stdout);
  assert.ok(json.findings.length > 0);
  assert.ok(json.findings.every(({ file }) => file === 'slow.ts'));
});

test('--changed-since compares the working tree with a ref', (context) => {
  const { root, git, run } = gitRepository(context);
  fs.writeFileSync(path.join(root, 'fresh.ts'), slowExample);
  const result = run('--changed-since', 'HEAD', '-p', 'tsconfig.json', '--engine', 'js', '--json');
  assert.equal(result.status, 1);
  const files = new Set(parseReport(result.stdout).findings.map(({ file }) => file));
  assert.deepEqual([...files], ['fresh.ts']);
  assert.equal(git('status', '--short').stdout.includes('fresh.ts'), true);
});

test('a staged Prisma schema is checked for foreign keys even when no TypeScript changed', (context) => {
  const { root, git, run } = gitRepository(context);
  const schema = path.join(root, 'schema.prisma');
  fs.copyFileSync(packagePath('test/performance/fixtures/schema/prisma-shop/prisma/schema.prisma'), schema);
  git('add', 'schema.prisma');
  const staged = run('--staged', '--json');
  assert.equal(staged.status, 1, staged.stderr);
  const [finding] = JSON.parse(staged.stdout).findings;
  assert.equal(finding.ruleId, 'index-missing-foreign-key');
  assert.equal(finding.file, 'schema.prisma');
  const fix = run('--fix', '--only', finding.id);
  assert.equal(fix.status, 0, fix.stdout + fix.stderr);
  git('add', 'schema.prisma');
  assert.equal(run('--staged', '--json').status, 0);
});

test('--staged rejects explicit files and a missing git repository', (context) => {
  const { root, run } = gitRepository(context);
  assert.equal(run('--staged', 'slow.ts').status, 2);
  assert.equal(run('--staged', '--changed-since', 'HEAD').status, 2);
  fs.rmSync(path.join(root, '.git'), { recursive: true, force: true });
  assert.equal(run('--staged').status, 2);
});
