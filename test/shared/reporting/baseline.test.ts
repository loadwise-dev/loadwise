import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import os from 'node:os';
import { extractBaselineFlags } from '../../../lib/shared/reporting/baseline-flags.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../../types/project-files.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { showReviewFirst } from '../show-review-first.js';

const cli = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const slowSource = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
const tsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] });
const complexFunction = (name: string) =>
  [
    `export function ${name}(value) {`,
    ...Array.from({ length: 16 }, (_, index) => `if (value === ${index}) console.log(${index});`),
    '}',
    '',
  ].join('\n');

function project(context: TestContext, files: FileMap) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-baseline-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  for (const [name, text] of Object.entries(files)) fs.writeFileSync(path.join(root, name), text);
  return root;
}

function loadwise(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...showReviewFirst([...args])], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

const maint = (root: string, ...args: string[]) => loadwise(root, 'maint', '--fail-on', 'all', ...args);
const maintJson = (root: string, ...args: string[]) => JSON.parse(maint(root, '--json', ...args).stdout);
const complexityFindings = (report: { findings: Finding[] }) =>
  report.findings.filter(({ ruleId }: Finding) => ruleId === 'high-branch-complexity');
const readBaseline = (root: string) => JSON.parse(fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8'));

test('a workspace baseline refresh preserves findings in a workspace pruned by the scan boundary', (context) => {
  const root = project(context, { 'package.json': '{"workspaces":["packages/*","web"]}' });
  const app = path.join(root, 'packages', 'app');
  fs.mkdirSync(app, { recursive: true });
  fs.writeFileSync(path.join(app, 'package.json'), '{"name":"web"}');
  fs.writeFileSync(path.join(app, 'tsconfig.json'), tsconfig);
  fs.writeFileSync(path.join(app, 'orders.ts'), slowSource);
  const outside = project(context, { 'package.json': '{"name":"outside"}', 'tsconfig.json': tsconfig });
  fs.symlinkSync(outside, path.join(root, 'web'), process.platform === 'win32' ? 'junction' : 'dir');

  const previous = { file: 'web/orders.ts', ruleId: 'array-repeated-find', fingerprint: 'recorded', count: 1 };
  fs.writeFileSync(
    path.join(root, 'loadwise-baseline.json'),
    JSON.stringify({ version: 1, pillars: { performance: { findings: [previous] } } }),
  );
  const refresh = loadwise(root, 'check', '--only', 'perf', '--workspace', 'web', '--write-baseline', '--json');
  assert.equal(refresh.code, 0, refresh.stderr);
  const entries = readBaseline(root).pillars.performance.findings;
  assert.ok(entries.some(({ file }: Finding) => file === 'packages/app/orders.ts'));
  assert.deepEqual(
    entries.find(({ file }: Finding) => file === previous.file),
    previous,
  );
});

test('a refresh preserves a skipped file until a clean scan can confirm its findings were fixed', (context) => {
  const source = complexFunction('orders');
  const root = project(context, { 'tsconfig.json': tsconfig, 'orders.ts': source });
  const refresh = () => loadwise(root, 'check', '.', '--only', 'maint', '--write-baseline', '--json');
  assert.equal(refresh().code, 0);
  const baseline = readBaseline(root);
  assert.ok(baseline.pillars.maintainability.findings.some((entry: Finding) => entry.file === 'orders.ts'));
  baseline.pillars.performance = { findings: [] };
  const saved = JSON.stringify(baseline);
  const filename = path.join(root, 'loadwise-baseline.json');
  fs.writeFileSync(filename, saved);
  const orders = path.join(root, 'orders.ts');
  fs.writeFileSync(orders, 'export function { , ;');
  const partial = refresh();
  assert.equal(partial.code, 2, partial.stderr);
  assert.match(partial.stderr, /Cannot refresh the maintainability baseline.*orders\.ts/);
  assert.equal(fs.readFileSync(filename, 'utf8'), saved);
  assert.equal(maintJson(root, '--baseline').baselineStale, null);

  fs.writeFileSync(orders, source);
  assert.equal(complexityFindings(maintJson(root, '--baseline')).length, 0);
  fs.writeFileSync(orders, 'export const orders = [];\n');
  assert.equal(refresh().code, 0);
  assert.deepEqual(readBaseline(root).pillars, { maintainability: { findings: [] }, performance: { findings: [] } });
  fs.writeFileSync(orders, source);
  assert.ok(complexityFindings(maintJson(root, '--baseline')).length);
});

test('extractBaselineFlags takes an optional .json file and leaves other arguments alone', () => {
  assert.deepEqual(extractBaselineFlags(['src', '--baseline', 'src', '--json']), {
    args: ['src', 'src', '--json'],
    baseline: {},
  });
  assert.deepEqual(extractBaselineFlags(['--write-baseline', 'out/b.json', '-p', 'tsconfig.json']), {
    args: ['-p', 'tsconfig.json'],
    writeBaseline: { file: 'out/b.json' },
  });
  assert.deepEqual(extractBaselineFlags(['--baseline=x.json']), { args: [], baseline: { file: 'x.json' } });
});

test('maint --write-baseline then --baseline hides every finding', (context) => {
  const root = project(context, { 'a.ts': complexFunction('dispatch') });
  assert.equal(maint(root).code, 1);
  const written = maint(root, '--write-baseline');
  assert.equal(written.code, 0);
  assert.match(written.stdout, /Wrote 1 finding\(s\) to loadwise-baseline\.json\./);
  const hidden = maint(root, '--baseline');
  assert.equal(hidden.code, 0, hidden.stderr);
  assert.match(hidden.stdout, /^1 baseline findings hidden\.$/m);
  const report = maintJson(root, '--baseline');
  assert.deepEqual([report.findings.length, report.baselineHidden, report.baselineStale], [0, 1, 0]);
});

test('a new finding is reported while the baselined one stays hidden', (context) => {
  const root = project(context, { 'a.ts': complexFunction('dispatch') });
  maint(root, '--write-baseline');
  fs.writeFileSync(path.join(root, 'b.ts'), complexFunction('route'));
  const report = maintJson(root, '--baseline');
  assert.equal(maint(root, '--baseline').code, 1);
  assert.deepEqual(
    complexityFindings(report).map(({ file }: Finding) => file),
    ['b.ts'],
  );
});

test('moving the flagged code down ten lines still matches', (context) => {
  const root = project(context, { 'a.ts': complexFunction('dispatch') });
  maint(root, '--write-baseline');
  fs.writeFileSync(path.join(root, 'a.ts'), '// spacer\n'.repeat(10) + complexFunction('dispatch'));
  const report = maintJson(root, '--baseline');
  assert.deepEqual([report.findings.length, report.baselineHidden], [0, 1]);
});

test('duplicate copies are counted: N baselined copies allow N findings', (context) => {
  const root = project(context, { 'a.ts': complexFunction('dispatch') + complexFunction('dispatch') });
  maint(root, '--write-baseline');
  const copiesEntry = readBaseline(root).pillars.maintainability.findings.find(
    ({ ruleId }: Finding) => ruleId === 'high-branch-complexity',
  );
  assert.equal(copiesEntry.count, 2);
  fs.appendFileSync(path.join(root, 'a.ts'), complexFunction('dispatch'));
  const newCopies = complexityFindings(maintJson(root, '--baseline'));
  assert.equal(newCopies.length, 1);
});

test('fixed findings are reported as stale and leave the file only on the next --write-baseline', (context) => {
  const root = project(context, { 'a.ts': complexFunction('dispatch') });
  maint(root, '--write-baseline');
  fs.writeFileSync(path.join(root, 'a.ts'), 'export const fine = 1;\n');
  const report = maintJson(root, '--baseline');
  assert.deepEqual([report.findings.length, report.baselineHidden, report.baselineStale], [0, 0, 1]);
  assert.match(maint(root, '--baseline').stdout, /1 stale baseline entries/);
  assert.equal(readBaseline(root).pillars.maintainability.findings.length, 1);
  maint(root, '--write-baseline');
  assert.deepEqual(readBaseline(root).pillars.maintainability.findings, []);
});

test('--baseline without a file exits 2, and an explicit file is used as given', (context) => {
  const root = project(context, { 'a.ts': complexFunction('dispatch') });
  const missing = maint(root, '--baseline');
  assert.equal(missing.code, 2);
  assert.match(missing.stderr, /Baseline not found/);
  const belowAFile = maint(root, '--baseline', 'a.ts/accepted.json');
  assert.equal(belowAFile.code, 2);
  assert.match(belowAFile.stderr, /Baseline not found/);
  assert.equal(maint(root, '--write-baseline', 'accepted.json').code, 0);
  assert.equal(maint(root, '--baseline', 'accepted.json').code, 0);
  assert.equal(fs.existsSync(path.join(root, 'loadwise-baseline.json')), false);
});

test('check writes one section per pillar and reads them back', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'a.ts': slowSource,
    'b.ts': complexFunction('dispatch'),
  });
  const written = loadwise(root, 'check', '--write-baseline');
  assert.equal(written.code, 0, written.stderr);
  assert.doesNotMatch(written.stdout, /^Total:/m);
  const { version, pillars } = readBaseline(root);
  assert.equal(version, 1);
  assert.deepEqual(Object.keys(pillars), ['maintainability', 'performance', 'reliability', 'security']);
  assert.equal(
    pillars.performance.findings.reduce((total: number, { count }: { count: number }) => total + count, 0),
    3,
  );
  assert.equal(pillars.maintainability.findings.length, 1);
  const read = loadwise(root, 'check', '--baseline', '--fail-on', 'all');
  assert.equal(read.code, 0, read.stderr);
  assert.match(read.stdout, /\nTotal: 0 findings\.\n$/);
  const report = JSON.parse(loadwise(root, 'check', '--baseline', '--json').stdout);
  assert.deepEqual([report.performance.baselineHidden, report.maintainability.baselineHidden], [3, 1]);
});

test('perf reads and writes only its own section', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  assert.equal(loadwise(root, 'perf', '--write-baseline').code, 0);
  assert.deepEqual(Object.keys(readBaseline(root).pillars), ['performance']);
  const run = loadwise(root, 'perf', '--baseline');
  assert.equal(run.code, 0, run.stderr);
  assert.match(run.stdout, /3 baseline findings hidden\./);
});

test('an explicit file scan still hides accepted findings and leaves stale counts unknown', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource, 'b.ts': slowSource });
  const written = loadwise(root, 'perf', '--write-baseline');
  assert.equal(written.code, 0, written.stderr);
  const partial = loadwise(root, 'perf', 'a.ts', '--baseline', '--json');
  assert.equal(partial.code, 0, partial.stderr);
  const report = JSON.parse(partial.stdout);
  assert.equal(report.baselineHidden, 3);
  assert.equal(report.baselineStale, null);
  const text = loadwise(root, 'perf', 'a.ts', '--baseline').stdout;
  assert.doesNotMatch(text, /fixed findings|run --write-baseline/i);
});

function commitFixture(root: string) {
  function git(...args: string[]) {
    const run = spawnSync('git', args, { cwd: root, encoding: 'utf8', windowsHide: true });
    assert.equal(run.status, 0, run.stderr);
  }
  git('init', '--quiet');
  git('add', '.');
  git(
    '-c',
    'user.name=fixture',
    '-c',
    'user.email=fixture@example.test',
    '-c',
    'commit.gpgSign=false',
    'commit',
    '-qm',
    'fixture',
  );
  return git;
}

test('changed-line baselines reserve unchanged copies before matching new ones', (context) => {
  const copy = complexFunction('dispatch');
  const original = '// start\n' + copy + '// end\n';
  const root = project(context, { 'a.ts': original });
  const git = commitFixture(root);
  const written = maint(root, '--write-baseline');
  assert.equal(written.code, 0, written.stderr);
  for (const source of [original + copy, copy + original]) {
    fs.writeFileSync(path.join(root, 'a.ts'), source);
    const scan = maint(root, '--baseline', '--changed-since', 'HEAD', '--json');
    assert.equal(scan.code, 1, scan.stderr);
    const report = JSON.parse(scan.stdout);
    const expectedLine = source.startsWith('// start') ? original.split('\n').length : 1;
    assert.deepEqual(
      complexityFindings(report).map((finding) => finding.line),
      [expectedLine],
    );
    assert.equal(report.baselineHidden, 0);
    assert.equal(report.baselineStale, null);
  }
  fs.writeFileSync(path.join(root, 'a.ts'), original.replace('console.log(0)', 'console.log(42)'));
  git('add', 'a.ts');
  const scoped = maintJson(root, '--baseline', '--staged');
  assert.deepEqual([complexityFindings(scoped).length, scoped.baselineHidden, scoped.baselineStale], [0, 1, null]);
});

test('changed-line scans leave stale counts unknown for every checker', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'a.ts': slowSource,
    'b.ts': complexFunction('dispatch'),
    Dockerfile: 'FROM node:22\n',
  });
  const git = commitFixture(root);
  const written = loadwise(root, 'check', '--write-baseline');
  assert.equal(written.code, 0, written.stderr);
  fs.appendFileSync(path.join(root, 'a.ts'), '\n// A change outside the recorded findings.\n');
  git('add', 'a.ts');
  for (const scope of [['--staged'], ['--changed-since', 'HEAD'], ['--uncommitted']]) {
    const scan = loadwise(root, 'check', '--baseline', '--json', ...scope);
    assert.equal(scan.code, 0, scan.stderr);
    const reports: Record<string, { baselineHidden: number; baselineStale: number | null } | null> = JSON.parse(
      scan.stdout,
    );
    // Accessibility skips a project without frontend sources, which leaves its report null.
    for (const [checker, report] of Object.entries(reports)) {
      if (checker === '_coverage' || !report) continue;
      assert.equal(report.baselineHidden, 0);
      assert.equal(report.baselineStale, null);
    }
  }
});

test('scanning one workspace keeps findings in the other workspace out of the stale count', (context) => {
  const root = project(context, { 'package.json': JSON.stringify({ workspaces: ['packages/*'] }) });
  for (const name of ['first', 'second']) {
    const directory = path.join(root, 'packages', name);
    fs.mkdirSync(directory, { recursive: true });
    fs.writeFileSync(path.join(directory, 'package.json'), JSON.stringify({ name }));
    fs.writeFileSync(path.join(directory, 'tsconfig.json'), tsconfig);
    fs.writeFileSync(path.join(directory, 'index.ts'), slowSource);
  }
  const written = loadwise(root, 'check', '--only', 'perf', '--write-baseline');
  assert.equal(written.code, 0, written.stderr);
  const partial = loadwise(root, 'check', '--only', 'perf', '--workspace', 'first', '--baseline', '--json');
  assert.equal(partial.code, 0, partial.stderr);
  const { performance } = JSON.parse(partial.stdout);
  assert.equal(performance.baselineHidden, 3);
  assert.equal(performance.baselineStale, null);
});
