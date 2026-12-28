import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import os from 'node:os';
import { applyBaselineOptions, extractBaselineFlags } from '../../../lib/shared/reporting/baseline.js';
import { assignFindingIds } from '../../../lib/shared/reporting/declared-finding-ids.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { BaselineRunOptions } from '../../../lib/shared/types/baseline.js';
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
const sha1 = (parts: string[]) => crypto.createHash('sha1').update(parts.join('\0')).digest('hex').slice(0, 12);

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

test('counts per key allow N copies, report stale entries, and write deterministic sections', (context) => {
  const root = project(context, { 'a.ts': 'a()\n', 'b.ts': 'b()\n' });
  const finding = (id: string, file = 'a.ts'): Finding => ({ ruleId: 'rule', message: 'rule', file, line: 1, id });
  const apply = (options: BaselineRunOptions, findings: Finding[]) =>
    applyBaselineOptions({
      options,
      pillar: 'performance',
      findings,
      projectRoot: root,
      absoluteFileOf: (item) => path.join(root, item.file ?? ''),
    });
  const applyFiltered = (options: BaselineRunOptions, findings: Finding[]) => {
    const result = apply(options, findings);
    assert.ok(result && 'hidden' in result);
    return result;
  };
  apply({ writeBaseline: {} }, [finding('aaa'), finding('aaa-2'), finding('bbb', 'b.ts')]);
  const text = fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8');
  assert.equal(text, JSON.stringify(JSON.parse(text), null, 2) + '\n');
  const entries = readBaseline(root).pillars.performance.findings;
  assert.deepEqual(
    // Entries also carry the distinct statement context fingerprints of their occurrences, the fallback for reformatted lines.
    entries.map(({ fingerprint, contexts, ...entry }: Record<string, unknown>) => {
      assert.match(String(fingerprint), /^[a-f0-9]{12}$/);
      assert.ok(Array.isArray(contexts) && contexts.length >= 1 && contexts.length <= Number(entry.count));
      for (const context of contexts) assert.match(String(context), /^[a-f0-9]{12}$/);
      return entry;
    }),
    [
      { ruleId: 'rule', file: 'a.ts', count: 2 },
      { ruleId: 'rule', file: 'b.ts', count: 1 },
    ],
  );
  const grown = applyFiltered({ baseline: {} }, [
    finding('aaa'),
    finding('aaa-2'),
    finding('aaa-3'),
    finding('bbb', 'b.ts'),
  ]);
  assert.deepEqual([grown.hidden, grown.findings.map(({ id }: Finding) => id), grown.stale], [3, ['aaa-3'], 0]);
  const fixed = applyFiltered({ baseline: {} }, [finding('aaa')]);
  assert.deepEqual([fixed.hidden, fixed.findings.length, fixed.stale], [1, 0, 2]);
});

test('writing a baseline creates missing parent directories', (context) => {
  const root = project(context, {});
  const file = path.join(root, 'reports', 'nested', 'baseline.json');
  applyBaselineOptions({
    options: { writeBaseline: { file } },
    pillar: 'performance',
    findings: [],
    projectRoot: root,
    absoluteFileOf: () => root,
  });
  assert.deepEqual(JSON.parse(fs.readFileSync(file, 'utf8')).pillars.performance.findings, []);
});

test('baseline entries are written in code-point order whatever the locale', (context) => {
  const files = ['ä.ts', 'api-client.ts', 'Api.ts'];
  const root = project(context, Object.fromEntries(files.map((file) => [file, 'call()\n'])));
  applyBaselineOptions({
    options: { writeBaseline: {} },
    pillar: 'performance',
    findings: files.map((file, index) => ({ ruleId: 'rule', message: 'rule', file, line: 1, id: `id${index}` })),
    projectRoot: root,
    absoluteFileOf: (finding: Finding) => path.join(root, finding.file ?? ''),
  });
  const written = readBaseline(root).pillars.performance.findings.map(({ file }: Finding) => file);
  assert.deepEqual(written, ['Api.ts', 'api-client.ts', 'ä.ts']);
});

test('a malformed baseline section names the baseline file when reading and when writing', (context) => {
  const root = project(context, { 'a.ts': 'a()\n' });
  const baselineFile = path.join(root, 'loadwise-baseline.json');
  const finding: Finding = { ruleId: 'rule', message: 'rule', file: 'a.ts', line: 1, id: 'aaa' };
  const malformedSections = [{ findings: {} }, { findings: [null] }, { findings: [{ ruleId: 'rule', count: 1 }] }];
  for (const section of malformedSections) {
    fs.writeFileSync(baselineFile, JSON.stringify({ version: 1, pillars: { performance: section } }));
    for (const options of [{ baseline: {} }, { writeBaseline: {} }]) {
      assert.throws(
        () =>
          applyBaselineOptions({
            options,
            pillar: 'performance',
            findings: [finding],
            projectRoot: root,
            absoluteFileOf: (item: Finding) => path.join(root, item.file ?? ''),
          }),
        {
          message: `Baseline must be { "version": 1, "pillars": { ... } }: ${baselineFile}. Fix the file, or delete it and record a new one with --write-baseline.`,
        },
        JSON.stringify(section),
      );
    }
  }
});

test('identical lines told apart by their functions still match the entry older versions wrote', (context) => {
  const call = 'return await fetch(u);';
  const source = ['function a(u) {', call, '}', 'function b(u) {', call, '}'].join('\n');
  const root = project(context, { 'a.ts': source });
  const fingerprint = sha1(['rule', 'a.ts', call]);
  fs.writeFileSync(
    path.join(root, 'loadwise-baseline.json'),
    JSON.stringify({
      version: 1,
      pillars: { performance: { findings: [{ ruleId: 'rule', file: 'a.ts', fingerprint, count: 2 }] } },
    }),
  );
  const findings = assignFindingIds(
    [2, 5].map((line: number): Finding => ({ ruleId: 'rule', message: 'rule', file: path.join(root, 'a.ts'), line })),
    root,
  );
  assert.ok(findings.every(({ id }: Finding) => id !== fingerprint));
  const result = applyBaselineOptions({
    options: { baseline: {} },
    pillar: 'performance',
    findings,
    projectRoot: root,
    absoluteFileOf: (finding: Finding) => path.resolve(finding.file ?? ''),
    idRoot: root,
  });
  assert.ok(result && 'hidden' in result);
  assert.deepEqual([result.hidden, result.findings.length, result.stale], [2, 0, 0]);
});

test('a refreshed baseline tolerates formatting but keeps literal changes visible', (context) => {
  const original = [
    "consume(  'keep  these spaces'  );",
    'consumeRegex( /a  b/ );',
    "consumeText( 'a  b' );",
    'consumeTemplate( `a  b` );',
  ].join('\n');
  const root = project(context, { 'a.ts': original });
  const file = path.join(root, 'a.ts');
  const apply = (options: BaselineRunOptions) => {
    const findings = assignFindingIds(
      [1, 2, 3, 4].map((line): Finding => ({ ruleId: 'rule', message: 'rule', file, line })),
      root,
    );
    assert.equal(findings[0].id, sha1(['rule', 'a.ts', fs.readFileSync(file, 'utf8').split('\n')[0]]));
    return applyBaselineOptions({
      options,
      pillar: 'performance',
      findings,
      projectRoot: root,
      absoluteFileOf: (finding) => finding.file ?? root,
      idRoot: root,
    });
  };
  apply({ writeBaseline: {} });
  fs.writeFileSync(
    file,
    ["consume('keep  these spaces')", 'consumeRegex(/a b/)', "consumeText('a b')", 'consumeTemplate(`a b`)'].join('\n'),
  );
  const result = apply({ baseline: {} });
  assert.ok(result && 'hidden' in result);
  assert.deepEqual([result.hidden, result.stale, result.findings.map(({ line }) => line)], [1, 3, [2, 3, 4]]);
});

test('removing a semicolon that joins two statements does not preserve the fingerprint', (context) => {
  const root = project(context, { 'a.ts': "consume('x');\n[1].forEach(report)\n" });
  const file = path.join(root, 'a.ts');
  const apply = (options: BaselineRunOptions) =>
    applyBaselineOptions({
      options,
      pillar: 'performance',
      findings: assignFindingIds([{ ruleId: 'rule', message: 'rule', file, line: 1 }], root),
      projectRoot: root,
      absoluteFileOf: () => file,
      idRoot: root,
    });
  apply({ writeBaseline: {} });
  fs.writeFileSync(file, "consume('x')\n[1].forEach(report)\n");
  const result = apply({ baseline: {} });
  assert.ok(result && 'hidden' in result);
  assert.deepEqual([result.hidden, result.stale, result.findings.length], [0, 1, 1]);
});

test('file-level baselines distinguish reported ids without source lines', (context) => {
  const root = project(context, { 'a.ts': 'export {};\n' });
  const file = path.join(root, 'a.ts');
  const apply = (options: BaselineRunOptions, id: string) =>
    applyBaselineOptions({
      options,
      pillar: 'performance',
      findings: [{ ruleId: 'rule', message: 'rule', file, id }],
      projectRoot: root,
      absoluteFileOf: () => file,
      idRoot: root,
    });
  apply({ writeBaseline: {} }, 'first-id');
  const original = apply({ baseline: {} }, 'first-id');
  assert.ok(original && 'hidden' in original);
  assert.equal(original.hidden, 1);
  const changed = apply({ baseline: {} }, 'new-id');
  assert.ok(changed && 'hidden' in changed);
  assert.deepEqual([changed.hidden, changed.stale, changed.findings[0].id], [0, 1, 'new-id']);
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

test('changed-line scans leave stale counts unknown for every checker', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'a.ts': slowSource,
    'b.ts': complexFunction('dispatch'),
    Dockerfile: 'FROM node:22\n',
  });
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
