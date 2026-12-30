import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { PILLARS } from '../../scripts/scorecard.js';
import { main, parseArgs, parseScan } from '../../scripts/score-corpus.js';
import {
  compareLabelOutcomes,
  excludeUncoveredLabels,
  declaredWorkspacePatterns,
  readScopeExclusions,
  scopeComparisonProblems,
  selectLabelledScope,
  workspaceArguments,
} from '../../scripts/score-corpus-scope.js';
import type { Label, LabelResult } from '../../scripts/score-corpus-metrics.js';

test('invalid corpus report locations and skipped counts cannot be scored as complete', () => {
  const finding = { ruleId: 'example-rule', file: 'app/a.ts', line: 1 };
  const parse = (report: object) => parseScan(JSON.stringify({ performance: report }), 'perf');
  for (const skippedFiles of [undefined, 0, []]) {
    const checked = parse({ findings: [finding], skippedFiles });
    assert.deepEqual(checked?.findings, [finding]);
    assert.equal(checked?.incompleteReason, undefined);
  }
  for (const skippedFiles of [{}, -1, 1.5, '0']) {
    assert.match(parse({ findings: [], skippedFiles })?.incompleteReason ?? '', /invalid skipped/);
  }
  for (const invalid of [{ ruleId: '' }, { file: ' ' }, { line: 0 }, { line: 1.5 }, { line: -1 }]) {
    assert.match(parse({ findings: [{ ...finding, ...invalid }] })?.incompleteReason ?? '', /invalid checker findings/);
  }
  assert.match(
    parseScan('{"performance":{"skippedFiles":-1,"findings":[]}}', 'perf', 3)?.incompleteReason ?? '',
    /exit status 3/,
  );
});

test('rendering and scope comparisons reject conflicting score requests', () => {
  assert.deepEqual(parseArgs(['--scorecard']), { scorecard: true });
  for (const extra of [
    ['--repos', 'demo'],
    ['--rules', 'rule'],
    ['--from', 'dir'],
    ['--save-reports', 'dir'],
  ]) {
    assert.throws(() => parseArgs(['--scorecard', ...extra]), /separate rendering step/);
  }
  const compare = ['--compare-scope', 'full', '--from', 'scoped', '--json'];
  assert.equal(parseArgs(compare)['compare-scope'], 'full');
  for (const extra of [['--sample', '10'], ['--min-precision', '0.95'], ['--allow-partial']]) {
    assert.throws(() => parseArgs([...compare, ...extra]), /replay comparison/);
  }
});

test('matching partial reports cannot pass as two complete scope measurements', () => {
  const scopes = { demo: { mode: 'labelled' as const, workspaces: ['app'] } };
  const complete = { repo: 'demo', pillar: 'rel' };
  const full = { units: [complete], skipped: [] };
  assert.deepEqual(scopeComparisonProblems({ ...full, scopes }, full), []);
  for (const partial of [{ unparsedFiles: new Set(['app/a.ts']) }, { standaloneOnly: true }]) {
    const batch = { units: [{ ...complete, ...partial }], skipped: [] };
    assert.deepEqual(scopeComparisonProblems({ ...batch, scopes }, batch), [
      'The scoped batch is incomplete: demo.rel has partial coverage.',
      'The full batch is incomplete: demo.rel has partial coverage.',
    ]);
  }
});

function makeRepo(files: Record<string, string>): string {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'scope-'));
  for (const [name, content] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(directory, name)), { recursive: true });
    fs.writeFileSync(path.join(directory, name), content);
  }
  return directory;
}

const manifest = (name: string) => JSON.stringify({ name });

test('npm workspaces as an array map labelled files to their package directories', () => {
  const repo = makeRepo({
    'package.json': JSON.stringify({ workspaces: ['packages/*'] }),
    'packages/a/package.json': manifest('a'),
    'packages/b/package.json': manifest('b'),
    'packages/c/package.json': manifest('c'),
  });
  const scope = selectLabelledScope(repo, ['packages/b/src/x.ts', 'packages/a/y.ts', 'packages/b/z.ts'], false);
  assert.deepEqual(scope, { mode: 'labelled', workspaces: ['packages/a', 'packages/b'] });
  assert.deepEqual(workspaceArguments(scope), ['--workspace', './packages/a', '--workspace', './packages/b']);
});

test('npm workspaces as {packages} and negated patterns are honoured', () => {
  const repo = makeRepo({
    'package.json': JSON.stringify({ workspaces: { packages: ['apps/*', '!apps/legacy'] } }),
    'apps/web/package.json': manifest('web'),
    'apps/legacy/package.json': manifest('legacy'),
  });
  assert.deepEqual(selectLabelledScope(repo, ['apps/web/a.ts'], false), { mode: 'labelled', workspaces: ['apps/web'] });
  assert.equal(selectLabelledScope(repo, ['apps/legacy/a.ts'], false).mode, 'full');
});

test('pnpm-workspace.yaml packages, including quoted, commented and top-level entries', () => {
  const repo = makeRepo({
    'package.json': manifest('root'),
    'pnpm-workspace.yaml': [
      'packages:',
      '  - "packages/**"',
      "  - 'docs' # site",
      '  - server',
      'allowBuilds:',
      '  - ignored/*',
      '',
    ].join('\n'),
    'packages/deep/inner/package.json': manifest('inner'),
    'docs/package.json': manifest('docs'),
    'server/package.json': manifest('server'),
  });
  assert.deepEqual(declaredWorkspacePatterns(repo), ['packages/**', 'docs', 'server']);
  const scope = selectLabelledScope(repo, ['packages/deep/inner/a.ts', 'docs/a.md.ts', 'server/src/b.ts'], false);
  assert.deepEqual(scope, { mode: 'labelled', workspaces: ['docs', 'packages/deep/inner', 'server'] });
  assert.deepEqual(workspaceArguments(scope).slice(0, 2), ['--workspace', './docs']);
});

test('a few labels outside every workspace are listed as uncovered, many make the repo scan fully', () => {
  const repo = makeRepo({
    'package.json': JSON.stringify({ workspaces: ['packages/*'] }),
    'packages/a/package.json': manifest('a'),
    'docker-compose.yml': 'services: {}',
  });
  const inside = Array.from({ length: 9 }, (_, index) => `packages/a/f${index}.ts`);
  // 1 of 10 labels (10%) is outside.
  assert.deepEqual(selectLabelledScope(repo, [...inside, 'docker-compose.yml'], false), {
    mode: 'labelled',
    workspaces: ['packages/a'],
    uncoveredFiles: ['docker-compose.yml'],
  });
  // 1 of 2 labels (50%) is outside.
  const share = selectLabelledScope(repo, ['packages/a/x.ts', 'index.js'], false);
  assert.equal(share.mode, 'full');
  assert.deepEqual(workspaceArguments(share), []);
  // 11 of 100 labels (11%) is under the share but over the count limit.
  const many = [...Array.from({ length: 89 }, () => 'packages/a/x.ts'), ...Array.from({ length: 11 }, () => 'root.ts')];
  assert.equal(selectLabelledScope(repo, many, false).mode, 'full');
  assert.equal(selectLabelledScope(repo, many.slice(0, 99), false).mode, 'labelled');
});

test('uncovered labels are excluded from scoring and reported', () => {
  const labels = {
    demo: [
      { file: 'a.ts', n: 1 },
      { file: 'root.ts', n: 2 },
    ],
  };
  const scopes = { demo: { mode: 'labelled' as const, workspaces: ['pkg'], uncoveredFiles: ['root.ts'] } };
  const { scoredLabels, uncoveredLabels } = excludeUncoveredLabels(
    labels,
    scopes,
    (repo, label) => `${repo}:${label.n}`,
  );
  assert.deepEqual(scoredLabels.demo, [{ file: 'a.ts', n: 1 }]);
  assert.deepEqual(uncoveredLabels, ['demo:2']);
});

test('the nearest enclosing declared workspace wins for a nested package', () => {
  const repo = makeRepo({
    'package.json': JSON.stringify({ workspaces: ['packages/*', 'packages/*/plugins/*'] }),
    'packages/core/package.json': manifest('core'),
    'packages/core/plugins/auth/package.json': manifest('auth'),
    'packages/core/fixtures/package.json': manifest('not declared'),
  });
  assert.deepEqual(selectLabelledScope(repo, ['packages/core/plugins/auth/src/a.ts'], false), {
    mode: 'labelled',
    workspaces: ['packages/core/plugins/auth'],
  });
  // An undeclared package.json in between is skipped, so the declared parent owns the file.
  assert.deepEqual(selectLabelledScope(repo, ['packages/core/fixtures/a.ts'], false), {
    mode: 'labelled',
    workspaces: ['packages/core'],
  });
});

test('repos without workspaces, without labels or on the exclusion list scan fully', () => {
  const plain = makeRepo({ 'package.json': manifest('plain') });
  assert.equal(selectLabelledScope(plain, ['a.ts'], false).mode, 'full');
  const repo = makeRepo({
    'package.json': JSON.stringify({ workspaces: ['packages/*'] }),
    'packages/a/package.json': manifest('a'),
  });
  assert.equal(selectLabelledScope(repo, [], false).mode, 'full');
  assert.deepEqual(selectLabelledScope(repo, ['packages/a/x.ts'], true), {
    mode: 'full',
    reason: 'listed in scope-exclusions.json',
  });
});

test('scope-exclusions.json is read as a list of repository names', () => {
  const directory = makeRepo({ 'ok.json': '["n8n"]', 'bad.json': '{"n8n":true}' });
  assert.deepEqual([...readScopeExclusions(path.join(directory, 'ok.json'))], ['n8n']);
  assert.throws(() => readScopeExclusions(path.join(directory, 'bad.json')));
  assert.equal(readScopeExclusions(path.join(directory, 'missing.json')).size, 0);
});

test('the checked-in exclusion list is a JSON array', () => {
  const file = path.join(import.meta.dirname, '..', '..', '..', 'bench', 'corpus', 'scope-exclusions.json');
  const exclusions = readScopeExclusions(
    fs.existsSync(file) ? file : path.resolve('bench/corpus/scope-exclusions.json'),
  );
  assert.ok(exclusions instanceof Set);
});

test('a scoped run cannot be combined with promotion flags', () => {
  for (const flag of ['--strict', '--write-scores', '--scorecard'])
    assert.throws(() => parseArgs(['--labelled-scope', flag]), /not comparable with full scans/, flag);
  assert.throws(() => parseArgs(['--labelled-scope', '--from', 'x']), /--labelled-scope/);
  assert.throws(() => parseArgs(['--compare-scope', 'full']), /requires --from/);
  assert.throws(() => parseArgs(['--from', 's', '--compare-scope', 'f', '--strict']), /replay comparison/);
  assert.equal(parseArgs(['--labelled-scope', '--repos', 'NodeGoat'])['labelled-scope'], true);
});

function savedReports(scope: unknown): string {
  const directory = makeRepo({});
  const key = PILLARS.perf;
  fs.writeFileSync(
    path.join(directory, 'NodeGoat.perf.json'),
    JSON.stringify({ [key]: { findings: [] }, _corpusScope: scope }),
  );
  return directory;
}

test('replaying a scoped report directory refuses --strict', async () => {
  const directory = savedReports({ mode: 'labelled', workspaces: ['app'] });
  const errors: string[] = [];
  const original = console.error;
  console.error = (message: string) => errors.push(String(message));
  try {
    assert.equal(await main(['--from', directory, '--repos', 'NodeGoat', '--strict', '--json']), 1);
  } finally {
    console.error = original;
  }
  assert.ok(errors.some((message) => message.includes('not comparable with full scans')));
});

test('a scoped replay reports its scope and skips timing and delta comparisons', async () => {
  const directory = savedReports({ mode: 'labelled', workspaces: ['app'] });
  const lines: string[] = [];
  const original = console.log;
  console.log = (message: string) => lines.push(String(message));
  try {
    await main(['--from', directory, '--repos', 'NodeGoat', '--json']);
  } finally {
    console.log = original;
  }
  const report = JSON.parse(lines.join('\n'));
  assert.equal(report.scoped, true);
  assert.deepEqual(report.scope, { NodeGoat: { mode: 'labelled', workspaces: ['app'] } });
  assert.deepEqual(report.deltas, []);
  assert.deepEqual(report.slowdowns, []);
});

const result = (line: number, present: boolean, repo = 'demo'): LabelResult => ({
  key: `${repo}:${line}`,
  repo,
  present,
  label: { pillar: 'perf', ruleId: 'rule', file: 'a.ts', line, verdict: 'tp', note: '' },
});

test('compare lists labels whose outcome differs and labels one side did not score', () => {
  const scoped = [result(1, true), result(2, false), result(3, true), result(5, true)];
  const full = [result(1, true), result(2, true), result(4, false), result(5, true)];
  const differences = compareLabelOutcomes(scoped, full);
  assert.deepEqual(
    differences.map(({ label, scoped: left, full: right }) => [label, left, right]),
    [
      ['perf/rule a.ts:2 [tp]', 'absent', 'present'],
      ['perf/rule a.ts:3 [tp]', 'present', 'not scored'],
      ['perf/rule a.ts:4 [tp]', 'not scored', 'absent'],
    ],
  );
  assert.deepEqual(compareLabelOutcomes(full, full), []);
});

test('a scoped ambiguity differs from a confirmed absence in the full scan', () => {
  const absent = result(1, false);
  const differences = compareLabelOutcomes([{ ...absent, ambiguous: true }], [absent]);
  assert.deepEqual(
    differences.map(({ scoped, full }) => [scoped, full]),
    [['ambiguous', 'absent']],
  );
});

const SCOPED = { mode: 'labelled', workspaces: ['app'] };

/** A report for every checker of NodeGoat; `findings` go into the perf report. */
function nodeGoatReports(scope: unknown, findings: unknown[] = []): string {
  const directory = makeRepo({});
  for (const [pillar, key] of Object.entries(PILLARS))
    fs.writeFileSync(
      path.join(directory, `NodeGoat.${pillar}.json`),
      JSON.stringify({
        [key]: { findings: pillar === 'perf' ? findings : [] },
        ...(scope ? { _corpusScope: scope } : {}),
      }),
    );
  return directory;
}

interface ComparisonReport {
  problems: string[];
  differences: unknown[];
}

async function compareQuietly(argv: string[]): Promise<{ code: number; report: ComparisonReport }> {
  const lines: string[] = [];
  const original = console.log;
  console.log = (message: string) => lines.push(String(message));
  try {
    const code = await main([...argv, '--json']);
    const report: ComparisonReport = JSON.parse(lines.join('\n'));
    return { code, report };
  } finally {
    console.log = original;
  }
}

function labelledPerfTp(): Label {
  const nodeGoatLabels: Label[] = JSON.parse(fs.readFileSync('bench/corpus/labels/NodeGoat.json', 'utf8'));
  const labelled = nodeGoatLabels.find(({ pillar, verdict }) => pillar === 'perf' && verdict === 'tp');
  assert.ok(labelled);
  return labelled;
}

test('--compare-scope exits 1 when outcomes differ and 0 when they match', async () => {
  const labelled = labelledPerfTp();
  const withFinding = nodeGoatReports(undefined, [
    { ruleId: labelled.ruleId, file: labelled.file, line: labelled.line },
  ]);
  const scoped = nodeGoatReports(SCOPED);
  const full = nodeGoatReports(undefined);
  assert.equal((await compareQuietly(['--from', scoped, '--compare-scope', full, '--repos', 'NodeGoat'])).code, 0);
  const differing = await compareQuietly(['--from', scoped, '--compare-scope', withFinding, '--repos', 'NodeGoat']);
  assert.equal(differing.code, 1);
  assert.deepEqual(differing.report.problems, []);
});

test('--compare-scope fails without usable reports on both sides or with the wrong batch roles', async () => {
  const missing = path.join(makeRepo({}), 'absent');
  const none = await compareQuietly(['--from', missing, '--compare-scope', missing, '--repos', 'NodeGoat']);
  assert.equal(none.code, 1);
  assert.ok(none.report.problems.some((problem) => problem.includes('no usable reports')));
  const full = nodeGoatReports(undefined);
  const unscoped = await compareQuietly(['--from', full, '--compare-scope', full, '--repos', 'NodeGoat']);
  assert.equal(unscoped.code, 1);
  assert.ok(unscoped.report.problems.some((problem) => problem.includes('not a --labelled-scope run')));
  const scoped = nodeGoatReports(SCOPED);
  const bothScoped = await compareQuietly(['--from', scoped, '--compare-scope', scoped, '--repos', 'NodeGoat']);
  assert.ok(bothScoped.report.problems.some((problem) => problem.includes('must be a full scan')));
  const partialFull = nodeGoatReports(undefined);
  fs.rmSync(path.join(partialFull, 'NodeGoat.sec.json'));
  const incomplete = await compareQuietly(['--from', scoped, '--compare-scope', partialFull, '--repos', 'NodeGoat']);
  assert.equal(incomplete.code, 1);
  assert.ok(incomplete.report.problems.some((problem) => problem.includes('full batch is incomplete')));
});

test('--compare-scope with --rules compares only the requested rules and their checkers', async () => {
  const labelled = labelledPerfTp();
  const nodeGoatLabels: Label[] = JSON.parse(fs.readFileSync('bench/corpus/labels/NodeGoat.json', 'utf8'));
  const otherRule = nodeGoatLabels.find(({ pillar, ruleId }) => pillar === 'perf' && ruleId !== labelled.ruleId);
  assert.ok(otherRule, 'NodeGoat needs a second labelled perf rule');
  const scoped = nodeGoatReports(SCOPED);
  // Only the perf report exists: the other checkers are not part of a perf-only rule comparison.
  for (const pillar of Object.keys(PILLARS))
    if (pillar !== 'perf') fs.rmSync(path.join(scoped, `NodeGoat.${pillar}.json`));
  const otherFinding = nodeGoatReports(undefined, [
    { ruleId: otherRule.ruleId, file: otherRule.file, line: otherRule.line },
  ]);
  const { code, report } = await compareQuietly([
    '--from',
    scoped,
    '--compare-scope',
    otherFinding,
    '--repos',
    'NodeGoat',
    '--rules',
    `perf/${labelled.ruleId}`,
  ]);
  assert.deepEqual(report.problems, []);
  assert.deepEqual(report.differences, []);
  assert.equal(code, 0);
});
