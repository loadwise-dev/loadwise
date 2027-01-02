import assert from 'node:assert/strict';
import { constants } from 'node:buffer';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { buildScorecard, classifyStatus, formatCoverageSection, formatScorecard } from '../../scripts/scorecard.js';
import {
  MAX_OUTPUT_BYTES,
  createBoundedCapture,
  spawnCaptured,
  spawnWithBoundedOutput,
} from '../../scripts/bounded-spawn.js';
import { selectCorpusRepos } from '../../scripts/corpus-selection.js';
import {
  MINIMUM_LABELS_FOR_FLOOR,
  PRECISION_FLOOR,
  countDeltas,
  findBelowFloor,
  findBelowMinPrecision,
  findRegressions,
  findStaleLabelKeys,
  formatTimings,
  labelStates,
  main,
  normalizeFile,
  overallPrecision,
  parseArgs,
  parseCombinedScan,
  parseMinPrecision,
  parseScan,
  partitionRepos,
  scoreUnits,
} from '../../scripts/score-corpus.js';
import {
  createGitTimeoutDetector,
  readFromDirectory,
  runLoadwiseCombinedAsync,
  runLoadwisePillarAsync,
  runTiered,
  writeSavedReports,
} from '../../scripts/score-corpus-runner.js';
import { pickRules, selectRuleTargets } from '../../scripts/score-corpus-rules.js';
import { resolveUnitFile } from '../../scripts/score-corpus-metrics.js';
import { completedTimings, findSlowdowns, timingBaseline } from '../../scripts/score-corpus-timings.js';

type ScanUnit = Parameters<typeof scoreUnits>[0][number];
type ScoredFinding = ScanUnit['findings'][number];
type Label = Parameters<typeof scoreUnits>[1][string][number];
type RuleStats = ReturnType<typeof scoreUnits>['rules'][string];

const REPO = 'demo';
const label = (line: number, verdict: string, ruleId = 'floating-promise'): Label => ({
  pillar: 'perf',
  ruleId,
  file: 'src/a.ts',
  line,
  verdict,
  note: `line ${line}`,
});
const finding = (line: number, extra: Partial<ScoredFinding> = {}): ScoredFinding => ({
  ruleId: 'floating-promise',
  file: `../../loadwise-corpus/${REPO}/src/a.ts`,
  line,
  ...extra,
});
const score = (findings: ScoredFinding[], labels: Label[]) =>
  scoreUnits([{ repo: REPO, pillar: 'perf', findings }], { [REPO]: labels });

test('normalizeFile makes scan paths repo-relative with forward slashes', () => {
  assert.equal(normalizeFile('../../loadwise-corpus/demo/src/a.ts', 'demo'), 'src/a.ts');
  assert.equal(normalizeFile(['src', 'a.ts'].join(String.fromCharCode(92)), 'demo'), 'src/a.ts');
});

test('partial scoring preserves input path identity with known producer roots', () => {
  const posix = {
    repo: REPO,
    pillar: 'maint',
    workingDir: '/original/loadwise',
    repoDir: '/original/corpus/demo',
    legacyReplay: false,
  };
  assert.equal(resolveUnitFile('src\\broken.ts', posix), 'src\\broken.ts');
  assert.equal(resolveUnitFile('src/broken.ts', posix), 'src/broken.ts');
  assert.equal(resolveUnitFile('src\\broken.ts', { ...posix, legacyReplay: true }), undefined);

  const windows = {
    ...posix,
    pillar: 'rel',
    workingDir: 'D:\\original\\loadwise',
    repoDir: 'D:\\original\\corpus\\demo',
  };
  assert.equal(resolveUnitFile('..\\corpus\\demo\\src\\broken.ts', windows), 'src/broken.ts');
  assert.equal(
    resolveUnitFile('D:\\original\\loadwise-corpus\\demo\\src\\broken.ts', {
      ...posix,
      pillar: 'rel',
      legacyReplay: true,
    }),
    'src/broken.ts',
  );
});

test('scoreUnits counts TP, FP, missed, unlabelled and contextual findings per rule', () => {
  const labels = [label(1, 'tp'), label(2, 'fp'), label(3, 'missed'), label(4, 'tp')];
  const { rules } = score([finding(1), finding(2), finding(9), finding(4, { contextualReason: 'test' })], labels);
  assert.deepEqual(rules['perf/floating-promise'], {
    tp: 1,
    fp: 1,
    missed: 2,
    unlabelled: 1,
    findings: 3,
    contextual: 1,
    precision: 0.5,
    recall: 0.3333,
  });
});

test('a missed label that is now reported counts as a TP', () => {
  const { rules } = score([finding(3)], [label(3, 'missed')]);
  assert.equal(rules['perf/floating-promise']?.tp, 1);
  assert.equal(rules['perf/floating-promise']?.recall, 1);
});

test('findRegressions flags a vanished TP and a reappeared FP against the baseline state', () => {
  const labels = [label(1, 'tp'), label(2, 'fp'), label(5, 'fp'), label(6, 'tp')];
  const baseline = { rules: {}, labels: labelStates(score([finding(1), finding(5)], labels).labelResults) };
  const current = score([finding(2), finding(5)], labels);
  const regressions = findRegressions(current, baseline, { compareMetrics: false });
  assert.equal(regressions.length, 2);
  assert.match(regressions[0] ?? '', /labelled TP disappeared: demo perf\/floating-promise src\/a\.ts:1 \[tp\] line 1/);
  assert.match(regressions[1] ?? '', /labelled FP reappeared: demo perf\/floating-promise src\/a\.ts:2 \[fp\] line 2/);
});

test('findRegressions ignores labels the baseline has not seen', () => {
  const current = score([], [label(1, 'tp')]);
  assert.deepEqual(findRegressions(current, { rules: {}, labels: {} }, { compareMetrics: false }), []);
});

test('findRegressions reports a precision or recall drop below the baseline', () => {
  const labels = [label(1, 'tp'), label(2, 'fp')];
  const baseline = score([finding(1)], labels);
  const current = score([finding(1), finding(2)], labels);
  const regressions = findRegressions(current, baseline, { compareMetrics: true });
  assert.deepEqual(regressions, ['perf/floating-promise precision dropped 1 -> 0.5']);
  assert.deepEqual(findRegressions(baseline, current, { compareMetrics: true }), []);
});

test('findRegressions detects precision and recall declines hidden by four-place rounding', () => {
  const findings = Array.from({ length: 201 }, (_, index) => finding(index + 1));
  const labels = [label(1, 'fp'), ...findings.slice(1).map(({ line }) => label(line, 'tp')), label(202, 'missed')];
  const baseline = score(findings, labels);
  const current = score(
    findings.slice(0, -1),
    labels.filter(({ line }) => line !== 201),
  );
  const regressions = findRegressions(current, baseline, { compareMetrics: true });
  assert.deepEqual(regressions, [
    `perf/floating-promise precision dropped ${200 / 201} -> ${199 / 200}`,
    `perf/floating-promise recall dropped ${200 / 201} -> ${199 / 200}`,
  ]);
});

test('findRegressions skips the precision comparison for a reviewed corpus change but keeps label checks', () => {
  const labels = [label(1, 'tp'), label(2, 'fp'), label(6, 'tp')];
  const baseline = score([finding(1)], labels);
  const relabelled = score([finding(1), finding(2)], labels);
  assert.deepEqual(findRegressions(relabelled, baseline, { compareMetrics: false }), []);
  const lostTruePositive = score([finding(2)], labels);
  const baselineWithLabels = { ...baseline, labels: labelStates(baseline.labelResults) };
  assert.match(
    findRegressions(lostTruePositive, baselineWithLabels, { compareMetrics: false })[0] ?? '',
    /labelled TP disappeared/,
  );
});

test('countDeltas lists only rules whose default finding count changed', () => {
  const baseline = score([finding(1), finding(2)], []);
  const current = score([finding(1)], []);
  assert.deepEqual(countDeltas(current, baseline), [{ rule: 'perf/floating-promise', before: 2, after: 1, delta: -1 }]);
  assert.deepEqual(countDeltas(baseline, baseline), []);
});

test('classifyStatus separates unmeasured, thin and measured rules by label count', () => {
  assert.equal(classifyStatus(0), 'unmeasured');
  assert.equal(classifyStatus(1), 'thin');
  assert.equal(classifyStatus(9), 'thin');
  assert.equal(classifyStatus(14, true, { tp: 14, fp: 0 }), 'measured');
  assert.equal(classifyStatus(10), 'provisional');
});

const floorStats = (tp: number, fp: number): RuleStats => ({
  tp,
  fp,
  missed: 0,
  unlabelled: 0,
  findings: tp + fp,
  contextual: 0,
  precision: tp / (tp + fp),
  recall: null,
});
const underFloorFp = Math.ceil(MINIMUM_LABELS_FOR_FLOOR * (1 - PRECISION_FLOOR)) + 1;

test('findBelowFloor fails a rule with enough labels and precision under the floor', () => {
  const rules = { 'perf/floating-promise': floorStats(MINIMUM_LABELS_FOR_FLOOR - underFloorFp, underFloorFp) };
  assert.deepEqual(findBelowFloor(rules, []), ['perf/floating-promise']);
});

test('findBelowFloor ignores rules with too few labels or precision at the floor', () => {
  const fewLabels = floorStats(0, MINIMUM_LABELS_FOR_FLOOR - 1);
  const atFloor = floorStats(
    MINIMUM_LABELS_FOR_FLOOR * PRECISION_FLOOR,
    MINIMUM_LABELS_FOR_FLOOR * (1 - PRECISION_FLOOR),
  );
  assert.deepEqual(findBelowFloor({ 'perf/a': fewLabels, 'perf/b': atFloor }, []), []);
});

test('findBelowFloor honours the exceptions list', () => {
  const rules = { 'perf/floating-promise': floorStats(0, MINIMUM_LABELS_FOR_FLOOR) };
  const exceptions = [{ rule: 'perf/floating-promise', reason: 'known' }];
  assert.deepEqual(findBelowFloor(rules, exceptions), []);
});

test('parseArgs and parseMinPrecision validate --min-precision in [0, 1]', async () => {
  assert.equal(parseMinPrecision(undefined), undefined);
  assert.equal(parseMinPrecision('0'), 0);
  assert.equal(parseMinPrecision('1'), 1);
  assert.equal(parseMinPrecision('0.85'), 0.85);
  assert.equal(parseArgs(['--min-precision', '0.9'])['min-precision'], '0.9');

  for (const invalid of ['', 'abc', '-0.1', '1.1', 'NaN', 'Infinity', true]) {
    assert.throws(() => parseMinPrecision(invalid), /--min-precision must be a finite number in \[0, 1\]/);
  }
  assert.equal(await main(['--min-precision', '1.5']), 1);
});

test('main rejects a --repos name the manifest does not list', async (context) => {
  const errors = context.mock.method(console, 'error', () => {});
  assert.equal(await main(['--repos', 'no-such-repository', '--json']), 1);
  assert.deepEqual(
    errors.mock.calls.map((call) => call.arguments),
    [['Unknown corpus repositories: "no-such-repository"']],
  );
});

test('selectCorpusRepos keeps the named repositories and rejects an unknown name or an empty segment', () => {
  const repos = [{ name: 'alpha' }, { name: 'beta' }];
  assert.deepEqual(selectCorpusRepos(repos, undefined), repos);
  assert.deepEqual(selectCorpusRepos(repos, 'beta'), [{ name: 'beta' }]);
  assert.throws(() => selectCorpusRepos(repos, 'alpha,gamma'), /Unknown corpus repositories: "gamma"/);
  assert.throws(() => selectCorpusRepos(repos, 'alpha,,beta'), /Unknown corpus repositories: ""/);
});

test('findBelowMinPrecision flags rules and overall precision below the threshold', () => {
  const rules = {
    'perf/a': floorStats(9, 1),
    'perf/b': floorStats(3, 1),
    'perf/unmeasured': {
      tp: 0,
      fp: 0,
      missed: 2,
      unlabelled: 0,
      findings: 0,
      contextual: 0,
      precision: null,
      recall: 0,
    },
  };
  assert.equal(overallPrecision(rules), 0.8571);
  assert.deepEqual(findBelowMinPrecision(rules, 0.75), []);
  assert.deepEqual(findBelowMinPrecision(rules, 0.8), ['perf/b']);
  assert.deepEqual(findBelowMinPrecision(rules, 0.88), ['perf/b', 'overall']);
});

test('minimum precision uses unrounded rule and overall counts on either side of the threshold', () => {
  const findings = [finding(1), finding(2), finding(3)];
  const twoThirds = score(findings, [label(1, 'tp'), label(2, 'tp'), label(3, 'fp')]);
  const oneThird = score(findings, [label(1, 'tp'), label(2, 'fp'), label(3, 'fp')]);
  assert.deepEqual(findBelowMinPrecision(twoThirds.rules, 0.6667), ['perf/floating-promise', 'overall']);
  assert.deepEqual(findBelowMinPrecision(oneThird.rules, 0.33332), []);
});

test('buildScorecard aligns active TP/FP/Missed with stored precision and marks not-scanned pillars', () => {
  const scorecard = buildScorecard(
    {
      perf: {
        ruleIds: ['reduce-copy-accumulator', 'unlabelled-rule'],
        impactByRule: { 'reduce-copy-accumulator': 'medium', 'unlabelled-rule': 'low' },
      },
      rel: { ruleIds: ['pg-transaction-on-pool'], impactByRule: { 'pg-transaction-on-pool': 'critical' } },
    },
    {
      'perf/reduce-copy-accumulator': { tp: 6, fp: 22, missed: 1 },
      'rel/pg-transaction-on-pool': { tp: 2, fp: 0, missed: 0 },
    },
    {
      'perf/reduce-copy-accumulator': { tp: 6, fp: 3, missed: 1, precision: 0.6667, recall: 0.8571 },
    },
    { perf: new Set(['reduce-copy-accumulator']), rel: new Set() },
    ['demo.perf'],
  );

  assert.deepEqual(scorecard.perf[0], {
    pillar: 'perf',
    ruleId: 'reduce-copy-accumulator',
    impact: 'medium',
    tp: 6,
    fp: 3,
    missed: 1,
    labels: 29,
    precision: 0.6667,
    recall: 0.8571,
    hasFix: true,
    status: 'provisional',
  });
  assert.equal(scorecard.perf[1]?.status, 'unmeasured');
  assert.equal(scorecard.rel[0]?.status, 'not-scanned');
  assert.equal(scorecard.rel[0]?.labels, 2);
  assert.equal(scorecard.rel[0]?.tp, 0);
});

test('formatCoverageSection reports all 5 checkers and skipped repos', () => {
  const lines = formatCoverageSection(
    ['repo-a', 'repo-b'],
    ['repo-a.perf', 'repo-a.maint', 'repo-b.maint', 'repo-a.sec', 'repo-b.sec'],
  );
  const text = lines.join('\n');
  assert.match(text, /\| perf \| 1\/2 \| repo-b \|/);
  assert.match(text, /\| rel \| 0\/2 \| all \(checker not scanned in stored scores\.json\) \|/);
  assert.match(text, /\| maint \| 2\/2 \| none \|/);
  assert.match(text, /\| sec \| 2\/2 \| none \|/);
  assert.match(text, /\| a11y \| 0\/2 \| all \(checker not scanned in stored scores\.json\) \|/);
});

test('main skips missing repos and wrong-commit checkouts in json mode', async () => {
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-score-test-'));
  const oldLog = console.log;
  let captured = '';
  console.log = (msg: unknown) => {
    captured += String(msg);
  };
  try {
    const code = await main(['--corpus', tmpDir, '--repos', 'cal.com', '--json']);
    assert.equal(code, 1);
    const parsed = JSON.parse(captured);
    assert.deepEqual(parsed.scanned, []);
    assert.match(parsed.skipped[0] ?? '', /cal\.com: HEAD unavailable differs from pin/);
  } finally {
    console.log = oldLog;
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
});

async function assertRejectedPromotion(reports: string, args: string[], baseline = '{"scanned":[],"rules":{}}') {
  const scores = path.join(reports, 'scores.json');
  fs.writeFileSync(scores, baseline);
  assert.equal(await main(args, scores), 1);
  assert.equal(fs.readFileSync(scores, 'utf8'), baseline);
}

test('empty corpus input preserves scores and cannot pass an explicit precision gate', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-score-test-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  const args = ['--from', reports, '--json'];
  const output = context.mock.method(console, 'log', () => {});
  const errors = context.mock.method(console, 'error', () => {});
  assert.equal(await main(args), 1);
  assert.equal(await main([...args, '--min-precision', '0']), 1);
  const report = JSON.parse(output.mock.calls.at(-1)?.arguments[0]);
  assert.deepEqual(report.scanned, []);
  assert.equal(report.insufficientPrecisionEvidence, true);
  assert.match(errors.mock.calls.at(-1)?.arguments[0], /no labelled TP or FP/);
  await assertRejectedPromotion(reports, [...args, '--write-scores']);
  assert.match(errors.mock.calls.at(-1)?.arguments[0], /no corpus units were scanned/);
});

test('partial refresh cannot promote even a perfect subset', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-score-test-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  const repo = 'cal.com';
  const labels: Label[] = JSON.parse(fs.readFileSync(packagePath('bench/corpus/labels/cal.com.json'), 'utf8'));
  const truePositive = labels.find(({ pillar, verdict }) => pillar === 'maint' && verdict === 'tp');
  assert.ok(truePositive);
  const reportPath = path.join(reports, repo + '.maint.json');
  const args = ['--from', reports, '--repos', repo, '--min-precision', '1', '--write-scores', '--allow-partial'];
  context.mock.method(console, 'log', () => {});
  context.mock.method(console, 'error', () => {});
  fs.writeFileSync(reportPath, JSON.stringify({ maintainability: { findings: [] } }));
  await assertRejectedPromotion(reports, args);
  fs.writeFileSync(reportPath, JSON.stringify({ maintainability: { findings: [truePositive] } }));
  await assertRejectedPromotion(reports, args);
});

test('scorecard displays active denominators and exact one-sided lower confidence bounds', () => {
  const row = (ruleId: string, tp: number, fp: number, missed: number) => ({
    pillar: 'perf',
    ruleId,
    impact: 'medium',
    tp,
    fp,
    missed,
    labels: 60,
    precision: tp + fp ? tp / (tp + fp) : null,
    recall: tp + missed ? tp / (tp + missed) : null,
    hasFix: false,
    status: 'measured' as const,
  });
  const markdown = formatScorecard({
    perf: [row('small', 10, 0, 10), row('larger', 59, 0, 0), row('all-fp', 0, 3, 0), row('empty', 0, 0, 0)],
  });
  assert.match(markdown, /small .*\| 100% \(10\) \| 74% \| 50% \(20\) \| 30% \|/);
  assert.match(markdown, /larger .*\| 100% \(59\) \| 95% \| 100% \(59\) \| 95% \|/);
  assert.match(markdown, /all-fp .*\| 0% \(3\) \| 0% \| - \| - \|/);
  assert.match(markdown, /empty .*\| - \| - \| - \| - \|/);
});

test('the default output cap fits in one string, so oversized output is reported instead of crashing', () => {
  assert.ok(MAX_OUTPUT_BYTES <= constants.MAX_STRING_LENGTH);
});

test('a per-step deadline stops a long-running benchmark command', async () => {
  const deadlineMs = 50;
  await assert.rejects(
    spawnCaptured(process.execPath, ['-e', 'setTimeout(() => {}, 5000)'], process.cwd(), 'fixture', {
      timeoutMs: deadlineMs,
    }),
    /fixture: timed out/,
  );
});

test('bounded capture enforces UTF-8 byte limits and exposes overflow and stderr on child failures', async () => {
  const capture = createBoundedCapture(6);
  capture.push(Buffer.from('€€', 'utf8'));
  assert.equal(capture.truncated, false);
  assert.equal(capture.bytes, 6);
  capture.push('a');
  assert.equal(capture.truncated, true);
  assert.equal(capture.text(), '€€');

  const oversized = createBoundedCapture(5);
  oversized.push(Buffer.from('a€€', 'utf8'));
  oversized.push('later');
  assert.equal(oversized.truncated, true);
  assert.equal(oversized.bytes, 5);
  assert.equal(oversized.text(), 'a€');

  const splitCharacter = createBoundedCapture(5);
  splitCharacter.push(Buffer.concat([Buffer.from('€', 'utf8'), Buffer.from([0xe2, 0x82])]));
  splitCharacter.push('x');
  assert.equal(splitCharacter.truncated, true);
  assert.equal(splitCharacter.text(), '€');

  const splitAcrossPushes = createBoundedCapture(3);
  splitAcrossPushes.push(Buffer.from([0xe2]));
  splitAcrossPushes.push(Buffer.from([0x82, 0xac, 0x78]));
  assert.equal(splitAcrossPushes.truncated, true);
  assert.equal(splitAcrossPushes.bytes, 3);
  assert.equal(splitAcrossPushes.text(), '€');

  const valid = await spawnWithBoundedOutput(
    process.execPath,
    ['-e', 'process.stdout.write(JSON.stringify({ ok: true }))'],
    process.cwd(),
    'valid-case',
    128,
  );
  assert.deepEqual(JSON.parse(valid), { ok: true });

  await assert.rejects(
    () =>
      spawnWithBoundedOutput(
        process.execPath,
        ['-e', 'process.stdout.write("x".repeat(64))'],
        process.cwd(),
        'overflow-repo',
        16,
      ),
    /overflow-repo: stdout exceeded 16 bytes \(truncated\)/,
  );

  await assert.rejects(
    () =>
      spawnWithBoundedOutput(
        process.execPath,
        ['-e', 'process.stderr.write("diag"); process.stdout.write("x".repeat(64))'],
        process.cwd(),
        'overflow-diag',
        16,
      ),
    /overflow-diag: stdout exceeded 16 bytes \(truncated\): diag/,
  );

  await assert.rejects(
    () =>
      spawnWithBoundedOutput(
        process.execPath,
        ['-e', 'process.stderr.write("bad input"); process.exit(2)'],
        process.cwd(),
        'failing-repo',
        128,
      ),
    /failing-repo: exited with code 2: bad input/,
  );
});

test('a signal invalidates even parseable child output', { skip: process.platform === 'win32' }, async () => {
  await assert.rejects(
    spawnWithBoundedOutput(
      process.execPath,
      ['-e', 'process.stdout.write("{}", () => process.kill(process.pid, "SIGTERM"))'],
      process.cwd(),
      'interrupted',
    ),
    /interrupted: terminated by SIGTERM/,
  );
});

test('scorecard registry includes newly registered unmeasured rules and matches bench/corpus/scorecard.md', async () => {
  const { registeredRules } = await import('../../scripts/scorecard.js');
  const { rulesByPillar } = await import('../../lib/shared/rule-registry.js');
  const registry = registeredRules();
  assert.deepEqual(new Set(registry.sec.ruleIds), rulesByPillar.security.knownRules);
  const extended = {
    ...registry,
    maint: {
      ruleIds: [...registry.maint.ruleIds, 'synthetic-new-rule'],
      impactByRule: { ...registry.maint.impactByRule, 'synthetic-new-rule': 'medium' },
    },
  };
  const emptyFixes = Object.fromEntries(Object.keys(extended).map((pillar) => [pillar, new Set<string>()]));
  const card = buildScorecard(extended, {}, {}, emptyFixes);
  const syntheticRow = card.maint.find((row) => row.ruleId === 'synthetic-new-rule');
  assert.deepEqual(syntheticRow, {
    pillar: 'maint',
    ruleId: 'synthetic-new-rule',
    impact: 'medium',
    tp: 0,
    fp: 0,
    missed: 0,
    labels: 0,
    precision: null,
    recall: null,
    hasFix: false,
    status: 'unmeasured',
  });

  const scorecardText = fs.readFileSync(packagePath('bench/corpus/scorecard.md'), 'utf8');
  for (const { ruleIds } of Object.values(registry)) {
    for (const ruleId of ruleIds) {
      assert.match(scorecardText, new RegExp(`\\|\\s+${ruleId}\\s+\\|`));
    }
  }
});

test('parseArgs and main reject unknown, misspelled, or malformed options before scanning or writing', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-score-opts-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  context.mock.method(console, 'log', () => {});
  context.mock.method(console, 'error', () => {});
  assert.equal(parseArgs(['--min-precision=0.9', '--json'])['min-precision'], '0.9');
  assert.throws(() => parseArgs(['--min-precsion']), /Unknown option: --min-precsion/);
  assert.throws(() => parseArgs(['--min-precision']), /Missing value for --min-precision/);
  assert.throws(() => parseArgs(['--json=true']), /does not take a value/);

  assert.equal(await main(['--from', reports, '--min-precision=2', '--json']), 1);
  assert.equal(await main(['--from', reports, '--min-precision', '2']), 1);
  await assertRejectedPromotion(reports, ['--from', reports, '--min-precsion', '--write-scores']);
});

test('corpus scans with unknown coverage are excluded from precision and recall', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-score-incomplete-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  const repo = 'cal.com';
  const incompleteJson = JSON.stringify({
    maintainability: {
      findings: [],
      skippedFiles: [{ file: 'src/broken.ts', reason: 'parse error' }],
    },
  });
  const parsed = parseScan(incompleteJson, 'maint', 2);
  assert.equal(parsed?.skippedFiles, 1);
  assert.match(parsed?.incompleteReason ?? '', /1 skipped file/);
  assert.match(
    parseScan(JSON.stringify({ maintainability: { findings: [] } }), 'maint', 2)?.incompleteReason ?? '',
    /exit status 2/,
  );
  assert.equal(
    parseScan(JSON.stringify({ maintainability: { findings: [] } }), 'maint', 0)?.incompleteReason,
    undefined,
  );
  assert.match(
    parseScan(JSON.stringify({ maintainability: { findings: [] } }), 'maint', null)?.incompleteReason ?? '',
    /signal/,
  );
  assert.match(
    parseScan(
      JSON.stringify({ maintainability: { findings: [] }, _coverage: { maintainability: { status: 'incomplete' } } }),
      'maint',
    )?.incompleteReason ?? '',
    /coverage marked incomplete/,
  );

  fs.writeFileSync(path.join(reports, `${repo}.maint.json`), incompleteJson);
  const output = context.mock.method(console, 'log', () => {});
  const errors = context.mock.method(console, 'error', () => {});
  assert.equal(await main(['--from', reports, '--repos', repo, '--json']), 1);
  assert.equal(await main(['--from', reports, '--repos', repo, '--json', '--allow-partial']), 1);
  const report = JSON.parse(output.mock.calls.at(-1)?.arguments[0]);
  assert.deepEqual(report.scanned, []);
  assert.ok(report.skipped.some((entry: string) => /cal\.com\.maint: incomplete scan \(1 skipped file\)/.test(entry)));
  fs.renameSync(path.join(reports, repo + '.maint.json'), path.join(reports, repo + '.maint.failed.json'));
  assert.equal(await main(['--from', reports, '--repos', repo, '--json']), 1);
  assert.equal(await main(['--from', reports, '--repos', repo, '--min-precision', '0', '--json']), 1);
  await assertRejectedPromotion(reports, ['--from', reports, '--repos', repo, '--write-scores']);
  assert.ok(errors.mock.calls.length > 0);
});

test('saved parse skips exclude only the affected files from scores and baselines', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-score-partial-files-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  const repo = 'cal.com';
  const labels: Label[] = JSON.parse(fs.readFileSync(packagePath(`bench/corpus/labels/${repo}.json`), 'utf8'));
  const measured = labels.find(
    ({ pillar, verdict, ruleId }) => pillar === 'maint' && verdict === 'tp' && ruleId !== 'duplicate-implementation',
  );
  assert.ok(measured);
  const skipped = labels.find(
    ({ pillar, file, verdict }) => pillar === 'maint' && verdict === 'tp' && file !== measured.file,
  );
  assert.ok(skipped);
  const crossFile = labels.find(({ ruleId, file }) => ruleId === 'duplicate-implementation' && file !== skipped.file);
  assert.ok(crossFile);
  const unit = `${repo}.maint`;
  const report = JSON.stringify({
    maintainability: {
      scannedFiles: 2,
      findings: [measured, skipped, crossFile],
      skippedFiles: [{ file: `../loadwise-corpus/${repo}/${skipped.file}`, reason: '1:2 Expression expected.' }],
    },
    _coverage: { maintainability: { status: 'incomplete', exitCode: 2 } },
  });
  writeSavedReports(reports, repo, report, { onlyPillar: 'maint', status: 2 });
  const output = context.mock.method(console, 'log', () => {});
  context.mock.method(console, 'error', () => {});
  const args = ['--from', reports, '--repos', repo];

  await main([...args, '--json']);
  const result = JSON.parse(output.mock.calls.at(-1)?.arguments[0]);
  assert.deepEqual(result.scanned, [unit]);
  assert.deepEqual(result.partial, { [unit]: [skipped.file] });
  assert.ok(!result.skipped.some((note: string) => note.startsWith(unit)));
  const rules: Record<string, RuleStats> = result.rules;
  assert.equal(rules[`maint/${measured.ruleId}`].tp, 1);
  assert.equal(
    Object.values(rules).reduce((sum, rule) => sum + rule.findings, 0),
    1,
  );
  assert.match(
    formatCoverageSection([repo], result.scanned, result.partial).join('\n'),
    /cal\.com\.maint skipped 1 file\./,
  );

  await assertRejectedPromotion(reports, [...args, '--write-scores']);
  await assertRejectedPromotion(reports, [...args, '--write-scores', '--allow-partial']);
});

test('skipped checker reasons survive combined scans and saved placeholders without becoming scoreable', () => {
  const coverage = {
    accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' },
    reliability: { status: 'incomplete', reason: 'no-source-config' },
  };
  const report = JSON.stringify({ accessibility: null, reliability: null, _coverage: coverage });
  const combined = parseCombinedScan(report, 2);
  assert.equal(combined.a11y?.incompleteReason, 'not applicable (no frontend sources)');
  assert.equal(combined.rel?.incompleteReason, 'incomplete scan (no source configuration)');
  assert.match(parseCombinedScan(report, null).a11y?.incompleteReason ?? '', /signal/);
  const saved = (reason: string) =>
    JSON.stringify({ reliability: { findings: [] }, _coverage: coverage, _corpusIncompleteReason: reason });
  for (const reason of ['incomplete scan (invalid checker findings)', 'incomplete scan (exit status 2)'])
    assert.equal(parseScan(saved(reason), 'rel')?.incompleteReason, combined.rel?.incompleteReason);
  assert.equal(parseScan(saved('interrupted'), 'rel')?.incompleteReason, 'interrupted');
  const failed = {
    performance: { findings: [] },
    _coverage: { performance: { status: 'incomplete', exitCode: 2 } },
    _corpusIncompleteReason: 'incomplete scan (exit status 2)',
  };
  assert.equal(parseScan(JSON.stringify(failed), 'perf')?.incompleteReason, failed._corpusIncompleteReason);
});

test('a known parse skip does not make an interrupted scan scoreable', () => {
  const report = {
    reliability: {
      scannedFiles: 1,
      findings: [],
      skippedFiles: [{ file: 'src/broken.ts', reason: 'src/broken.ts(1,2) Expression expected.' }],
    },
    _coverage: { reliability: { status: 'incomplete', exitCode: 2 } },
  };
  const partial = JSON.stringify(report);
  assert.equal(parseCombinedScan(partial, 2).rel?.incompleteReason, undefined);
  assert.match(parseCombinedScan(partial, null).rel?.incompleteReason ?? '', /signal/);
  assert.match(parseCombinedScan(partial, 3).rel?.incompleteReason ?? '', /exit status 3/);
  report._coverage.reliability.exitCode = 3;
  assert.ok(parseCombinedScan(JSON.stringify(report), 2).rel?.incompleteReason);
  report._coverage.reliability.exitCode = 2;
  report.reliability.skippedFiles.push({ file: '.', reason: 'No project could be loaded.' });
  assert.equal(parseCombinedScan(JSON.stringify(report), 2).rel?.unparsedFiles, undefined);
});

test('the scorer recognizes the Git timeout notice at any output boundary', () => {
  const suffix = 'The scan is incomplete, so findings may be missing. Run it again.';
  const message = Buffer.from(`Git timed out: it gave no answer within 30s. ${suffix}`);
  for (let split = 1; split < message.length; split++) {
    const detect = createGitTimeoutDetector();
    assert.equal(detect(message.subarray(0, split)), undefined);
    assert.equal(detect(message.subarray(split)), 'incomplete scan (Git timed out)');
  }
  assert.equal(createGitTimeoutDetector()(Buffer.from(suffix)), undefined);
  for (const lineEnd of ['\n', '\r\n']) {
    const detect = createGitTimeoutDetector();
    assert.equal(detect(Buffer.from(`Git timed out: another operation.${lineEnd}`)), undefined);
    assert.equal(detect(Buffer.from(suffix)), undefined);
  }
});

test('the Git timeout detector keeps a complete notice across many short writes', () => {
  const detect = createGitTimeoutDetector();
  const notice = Buffer.from(
    'Git timed out: it gave no answer within 30s. The scan is incomplete, so findings may be missing. Run it again.',
  );
  assert.equal(detect(Buffer.from('unrelated output\r\n'.repeat(100))), undefined);
  for (const byte of notice.subarray(0, -1)) {
    assert.equal(detect(Buffer.from([byte])), undefined);
  }
  assert.equal(detect(notice.subarray(-1)), 'incomplete scan (Git timed out)');
});

test('failed captures save the timeout cause without the stderr preamble', async () => {
  for (const stdout of ['', 'too long']) {
    const child = `console.error('local note\\nGit timed out: it gave no answer within 30s. The scan is incomplete, so findings may be missing. Run it again.');
      process.stdout.write(${JSON.stringify(stdout)}); process.exitCode = 2;`;
    await assert.rejects(
      spawnCaptured(process.execPath, ['-e', child], process.cwd(), 'fixture', {
        detectNotice: createGitTimeoutDetector(),
        maxOutputBytes: 2,
      }),
      (error: Error) => {
        assert.match(error.message, /incomplete scan \(Git timed out\)/);
        assert.doesNotMatch(error.message, /local note/);
        return true;
      },
    );
  }
});

test('a shared Git timeout overrides a recoverable parse skip in live and replayed scores', async (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-corpus-git-timeout-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const reports = path.join(root, 'reports');
  const cli = path.join(root, 'dist', 'bin', 'loadwise.js');
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  const report = {
    performance: { findings: [{ file: 'ok.ts', line: 1, ruleId: 'query-in-loop' }] },
    reliability: {
      scannedFiles: 1,
      findings: [],
      skippedFiles: [{ file: 'src/broken.ts', reason: 'src/broken.ts(1,2) Expression expected.' }],
    },
    _coverage: {
      performance: { status: 'incomplete', exitCode: 2 },
      reliability: { status: 'incomplete', exitCode: 2 },
    },
  };
  const run = async (note: string) => {
    const output = JSON.stringify(report);
    fs.writeFileSync(
      cli,
      `console.error(${JSON.stringify(note)}); console.log(${JSON.stringify(output)}); process.exitCode = 2;`,
    );
    const { outputs } = await runLoadwiseCombinedAsync({
      loadwiseDir: root,
      repoDir: root,
      repoName: 'example',
      pillars: ['perf', 'rel'],
      saveReportsDir: reports,
    });
    return outputs;
  };
  const preamble = 'local note\n'.repeat(500);
  for (const cause of ['it gave no answer within 30s', 'it ended, but its output was still open 1s later']) {
    const timedOut = await run(
      `${preamble}Git timed out: ${cause}. The scan is incomplete, so findings may be missing. Run it again.`,
    );
    assert.equal(timedOut[0].scan?.findings.length, 1);
    assert.equal(timedOut[1].scan?.skippedFiles, 1);
    for (const { pillar, scan } of timedOut) {
      assert.equal(scan?.incompleteReason, 'incomplete scan (Git timed out)');
      assert.deepEqual(readFromDirectory(reports, 'example', pillar), scan);
      const saved = fs.readFileSync(path.join(reports, `example.${pillar}.failed.json`), 'utf8');
      assert.doesNotMatch(saved, /local note/);
    }
  }
  const repeated = await run('Git timed out: unrelated example without the incomplete scan notice');
  assert.equal(repeated[1].scan?.incompleteReason, undefined);
  assert.deepEqual(readFromDirectory(reports, 'example', 'rel')?.unparsedFiles, ['src/broken.ts']);
});

test('a failed corpus child preserves evidence and does not reject the pool', async (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-failed-corpus-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const cli = path.join(root, 'dist', 'bin', 'loadwise.js');
  const reports = path.join(root, 'reports');
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  fs.writeFileSync(cli, 'process.stderr.write("fixture scan failed"); process.exitCode = 2;');
  const { outputs, timing } = await runLoadwiseCombinedAsync({
    loadwiseDir: root,
    repoDir: root,
    repoName: 'example',
    pillars: ['perf', 'rel'],
    saveReportsDir: reports,
  });
  assert.equal(timing.pillar, 'combined');
  assert.deepEqual(
    outputs.map(({ pillar }) => pillar),
    ['perf', 'rel'],
  );
  for (const { pillar, scan } of outputs) {
    assert.match(scan?.incompleteReason ?? '', /fixture scan failed/);
    assert.deepEqual(readFromDirectory(reports, 'example', pillar), scan);
  }
});

test('a maintainability inventory with only unparsed inputs provides no scoring evidence', () => {
  const report = {
    maintainability: {
      mode: 'source',
      scannedFiles: 2,
      findings: [],
      skippedFiles: [
        { file: 'src/a.ts', reason: '1:2 Expression expected.' },
        { file: 'src/b.go', reason: '1:2 The parser encountered invalid or unsupported syntax.' },
      ],
    },
    _coverage: { maintainability: { status: 'incomplete', exitCode: 2 } },
  };
  assert.ok(parseCombinedScan(JSON.stringify(report), 2).maint?.incompleteReason);
  report.maintainability.scannedFiles += 1;
  report.maintainability.skippedFiles.push({ file: 'src/a.ts', reason: '1:4 Identifier expected.' });
  assert.equal(parseCombinedScan(JSON.stringify(report), 2).maint?.incompleteReason, undefined);
});

test('per-pillar corpus scans preserve file-local parser coverage when replayed', async (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-partial-pillar-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const reports = path.join(root, 'reports');
  const cli = path.join(root, 'dist', 'bin', 'loadwise.js');
  const file = 'repo/src/broken.ts';
  const report = JSON.stringify({
    reliability: {
      scannedFiles: 1,
      findings: [],
      skippedFiles: [{ file, reason: `${file}(1,2): Expression expected.` }],
    },
    _coverage: { reliability: { status: 'incomplete', exitCode: 2 } },
  });
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  fs.writeFileSync(cli, `process.stdout.write(${JSON.stringify(report)}); process.exitCode = 2;`);
  const { output } = await runLoadwisePillarAsync({
    loadwiseDir: root,
    repoDir: path.join(root, 'repo'),
    repoName: 'demo',
    pillar: 'rel',
    saveReportsDir: reports,
  });
  assert.deepEqual(output.scan?.unparsedFiles, [file]);
  assert.deepEqual(readFromDirectory(reports, 'demo', 'rel'), {
    ...output.scan,
    savedPaths: { workingDir: root, repoDir: path.join(root, 'repo') },
  });
});

test('saved complete scans score labels from custom corpus roots', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-complete-reports-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  const repo = 'cal.com';
  const labels: Label[] = JSON.parse(fs.readFileSync(packagePath(`bench/corpus/labels/${repo}.json`), 'utf8'));
  const measured = labels.find(({ pillar, verdict }) => pillar === 'perf' && verdict === 'tp');
  assert.ok(measured);
  const workingDir = 'Z:/original/loadwise';
  const repoDir = 'Z:/original/custom-checkouts/cal.com';
  const finding = { ...measured, file: '../custom-checkouts/cal.com/' + measured.file };
  writeSavedReports(reports, repo, JSON.stringify({ performance: { findings: [finding] } }), {
    onlyPillar: 'perf',
    paths: { workingDir, repoDir },
  });
  const output = context.mock.method(console, 'log', () => {});
  await main(['--from', reports, '--repos', repo, '--json']);
  const result = JSON.parse(output.mock.calls.at(-1)?.arguments[0]);
  assert.equal(result.rules[`perf/${measured.ruleId}`].tp, 1);
});

test('saved standalone reliability coverage survives changes to custom roots', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-portable-reports-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  const repo = 'juice-shop';
  const labels: Label[] = JSON.parse(fs.readFileSync(packagePath(`bench/corpus/labels/${repo}.json`), 'utf8'));
  const measured = labels.find(({ ruleId, verdict }) => ruleId === 'swallowed-error' && verdict === 'tp');
  assert.ok(measured);
  const skipped = 'src/broken.ts';
  const workingDir = 'Z:/original/loadwise';
  const repoDir = 'Z:/original/custom-checkouts/juice-shop';
  const relPath = '../custom-checkouts/juice-shop/';
  const data = JSON.stringify({
    reliability: {
      scannedFiles: 0,
      findings: [{ ...measured, file: relPath + measured.file }],
      skippedFiles: [{ file: relPath + skipped, reason: `${relPath}${skipped}(1,2) Expression expected.` }],
    },
    _coverage: { reliability: { status: 'incomplete', exitCode: 2 } },
    _corpusPaths: { workingDir, repoDir },
  });
  fs.writeFileSync(path.join(reports, `${repo}.rel.json`), data);
  const output = context.mock.method(console, 'log', () => {});
  await main(['--from', reports, '--repos', repo, '--json']);
  const result = JSON.parse(output.mock.calls.at(-1)?.arguments[0]);
  assert.deepEqual(result.scanned, [`${repo}.rel`]);
  assert.deepEqual(result.partial, { [`${repo}.rel`]: [skipped] });
  assert.deepEqual(result.partialStandalone, [`${repo}.rel`]);
  assert.equal(result.rules['rel/swallowed-error'].tp, 1);
  assert.equal(result.rules['rel/floating-promise'], undefined);
});

test('formatTimings prints one row per repo with each pillar and the summed scan time', () => {
  const text = formatTimings([
    { repo: 'medusa', pillar: 'perf', ms: 1200 },
    { repo: 'cal.com', pillar: 'sec', ms: 40 },
    { repo: 'medusa', pillar: 'rel', ms: 300 },
  ]);
  const [header, first, second] = text.split('\n');
  assert.match(header, /^wall ms\s+perf\s+rel\s+maint\s+sec\s+a11y\s+sum$/);
  assert.match(first, /^cal\.com\s+-\s+-\s+-\s+40\s+-\s+40$/);
  assert.match(second, /^medusa\s+1200\s+300\s+-\s+-\s+-\s+1500$/);
});

test('main reports no timings for saved reports', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-score-timing-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  fs.writeFileSync(path.join(reports, 'cal.com.maint.json'), JSON.stringify({ maintainability: { findings: [] } }));
  const output = context.mock.method(console, 'log', () => {});
  await main(['--from', reports, '--repos', 'cal.com', '--json']);
  assert.deepEqual(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).timings, []);
});

test('--write-scores rejects missing units and findStaleLabelKeys flags drift', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-score-partial-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  const repo = 'cal.com';
  const labels: Label[] = JSON.parse(fs.readFileSync(packagePath('bench/corpus/labels/cal.com.json'), 'utf8'));
  const truePositive = labels.find(({ pillar, verdict }) => pillar === 'maint' && verdict === 'tp');
  assert.ok(truePositive);
  fs.writeFileSync(
    path.join(reports, `${repo}.maint.json`),
    JSON.stringify({ maintainability: { findings: [truePositive] } }),
  );
  context.mock.method(console, 'log', () => {});
  const errors = context.mock.method(console, 'error', () => {});
  await assertRejectedPromotion(reports, ['--from', reports, '--repos', repo, '--write-scores']);
  const errorText = errors.mock.calls.map(({ arguments: [msg] }) => String(msg)).join('\n');
  assert.match(errorText, /skipped cal\.com\.perf: no scan output/);
  assert.match(errorText, /partial scan \(1\/\d+ units scanned, 4 skipped\)/);

  assert.deepEqual(findStaleLabelKeys(['a', 'b'], { b: true, c: false }), { missing: ['a'], extra: ['c'] });
  assert.deepEqual(findStaleLabelKeys(['a', 'b'], { a: true, b: false }), { missing: [], extra: [] });
});

test('corpus runner supports --per-pillar/--save-reports, partitions heavy repos, and splits combined JSON', async (context) => {
  const args = parseArgs(['--per-pillar', '--save-reports', 'tmp/reports', '--heavy-concurrency', '2']);
  assert.equal(args['per-pillar'], true);
  assert.equal(args['save-reports'], 'tmp/reports');
  assert.equal(args['heavy-concurrency'], '2');

  const { light, heavy } = partitionRepos([
    { name: 'medusa', commit: '1' },
    { name: 'outline', commit: '2' },
    { name: 'n8n', commit: '3' },
  ]);
  assert.deepEqual(
    light.map((r) => r.name),
    ['outline'],
  );
  // The slowest heavy repository starts first.
  assert.deepEqual(
    heavy.map((r) => r.name),
    ['n8n', 'medusa'],
  );

  const combined = JSON.stringify({
    performance: { findings: [{ ruleId: 'p1', file: 'a.ts', line: 1 }] },
    reliability: { findings: [] },
    maintainability: { findings: [] },
    security: { findings: [{ ruleId: 's1', file: 'b.ts', line: 2 }] },
    accessibility: { findings: [] },
    _coverage: {
      maintainability: { status: 'incomplete' },
    },
  });
  // Aggregate exit code 2 must not invalidate sibling pillars without a _coverage entry.
  const parsed = parseCombinedScan(combined, 2);
  assert.equal(parsed.perf?.findings.length, 1);
  assert.equal(parsed.perf?.incompleteReason, undefined);
  assert.equal(parsed.sec?.findings.length, 1);
  assert.equal(parsed.sec?.incompleteReason, undefined);
  assert.equal(parsed.maint?.incompleteReason, 'incomplete scan (coverage marked incomplete)');
  assert.equal(parseCombinedScan(combined, null).perf?.incompleteReason, 'incomplete scan (exit status signal)');
  assert.equal(parseCombinedScan(combined, 3).perf?.incompleteReason, 'incomplete scan (exit status 3)');

  const savedDir = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-save-reports-'));
  context.after(() => fs.rmSync(savedDir, { recursive: true, force: true }));
  fs.writeFileSync(path.join(savedDir, 'demo.a11y.json'), '{"accessibility":{"findings":[]}}');
  writeSavedReports(savedDir, 'demo', JSON.stringify({ performance: { findings: [] } }));
  assert.equal(fs.existsSync(path.join(savedDir, 'demo.perf.json')), true);
  assert.equal(fs.existsSync(path.join(savedDir, 'demo.a11y.json')), false);

  assert.equal(
    formatTimings([{ repo: 'outline', pillar: 'combined', ms: 1234 }]),
    'wall ms          combined\noutline              1234',
  );
});

test('runTiered keeps heavy scans after light ones by default and overlaps them when asked', async () => {
  const started: string[] = [];
  let releaseLight: () => void = () => {};
  const lightGate = new Promise<void>((resolve) => {
    releaseLight = resolve;
  });
  const task = (name: string, gate?: Promise<void>) => async () => {
    started.push(name);
    await gate;
    return name;
  };

  const sequential = runTiered([task('light', lightGate)], [task('heavy')], 1, undefined);
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(started, ['light']);
  releaseLight();
  assert.deepEqual(await sequential, ['light', 'heavy']);

  started.length = 0;
  let releaseOverlap: () => void = () => {};
  const overlapGate = new Promise<void>((resolve) => {
    releaseOverlap = resolve;
  });
  const overlapped = runTiered([task('light', overlapGate)], [task('heavy-1'), task('heavy-2')], 1, 2);
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(started, ['light', 'heavy-1', 'heavy-2']);
  releaseOverlap();
  assert.deepEqual(await overlapped, ['light', 'heavy-1', 'heavy-2']);
});

test('replaying saved corpus reports preserves aborted and per-pillar scan outcomes', async (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-save-exit-status-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const reports = path.join(root, 'reports');
  const cli = path.join(root, 'dist', 'bin', 'loadwise.js');
  const report = JSON.stringify({ performance: { findings: [] }, reliability: { findings: [] } });
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  fs.writeFileSync(cli, `process.stdout.write(${JSON.stringify(report)}); process.exitCode = 3;`);
  const { outputs } = await runLoadwiseCombinedAsync({
    loadwiseDir: root,
    repoDir: root,
    repoName: 'failed',
    saveReportsDir: reports,
  });
  const livePerformance = outputs.find(({ pillar }) => pillar === 'perf')?.scan;
  assert.equal(livePerformance?.incompleteReason, 'incomplete scan (exit status 3)');
  assert.deepEqual(readFromDirectory(reports, 'failed', 'perf'), livePerformance);

  writeSavedReports(reports, 'signal', report, { status: null });
  assert.deepEqual(readFromDirectory(reports, 'signal', 'perf'), parseCombinedScan(report, null).perf);

  writeSavedReports(reports, 'standalone', report, { onlyPillar: 'perf', status: 2 });
  assert.deepEqual(readFromDirectory(reports, 'standalone', 'perf'), parseScan(report, 'perf', 2));

  const combined = JSON.stringify({
    performance: { findings: [] },
    reliability: { findings: [] },
    _coverage: { reliability: { status: 'incomplete', exitCode: 2 } },
  });
  writeSavedReports(reports, 'aggregated', combined, { status: 2 });
  const expected = parseCombinedScan(combined, 2);
  assert.deepEqual(readFromDirectory(reports, 'aggregated', 'perf'), expected.perf);
  assert.deepEqual(readFromDirectory(reports, 'aggregated', 'rel'), expected.rel);

  fs.writeFileSync(
    path.join(reports, 'invalid.perf.json'),
    JSON.stringify({ performance: { findings: [] }, _corpusIncompleteReason: null }),
  );
  assert.ok(readFromDirectory(reports, 'invalid', 'perf')?.incompleteReason);

  fs.writeFileSync(path.join(reports, 'historical.perf.json'), report);
  assert.deepEqual(readFromDirectory(reports, 'historical', 'perf'), parseScan(report, 'perf'));
});

test('a malformed child report is journaled separately and never replays stale successful findings', async (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-malformed-report-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const cli = path.join(root, 'dist', 'bin', 'loadwise.js');
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  fs.writeFileSync(cli, "process.stdout.write('{invalid report'); process.exitCode = 2;");
  const previous = JSON.stringify({ performance: { findings: [{ ruleId: 'p1', file: 'src/main.ts', line: 2 }] } });
  writeSavedReports(root, 'demo', previous, { onlyPillar: 'perf' });
  const oldFile = path.join(root, 'demo.perf.json');
  const earlierBytes = fs.readFileSync(oldFile, 'utf8');
  const { outputs } = await runLoadwiseCombinedAsync({
    loadwiseDir: root,
    repoDir: root,
    repoName: 'demo',
    saveReportsDir: root,
    pillars: ['perf'],
  });
  assert.match(outputs[0]?.scan?.incompleteReason ?? '', /JSON|property name/);
  assert.equal(fs.readFileSync(oldFile, 'utf8'), earlierBytes);
  assert.deepEqual(readFromDirectory(root, 'demo', 'perf'), outputs[0]?.scan);
  writeSavedReports(root, 'demo', previous, { onlyPillar: 'perf' });
  assert.equal(fs.existsSync(path.join(root, 'demo.perf.failed.json')), false);
  assert.deepEqual(readFromDirectory(root, 'demo', 'perf')?.findings, JSON.parse(previous).performance.findings);
});

test('a saved exit status survives even when a crashed checker omitted its findings array', () => {
  assert.match(parseScan(JSON.stringify({ performance: {} }), 'perf', 3)?.incompleteReason ?? '', /exit status 3/);
  assert.match(parseCombinedScan('{}', 2).perf?.incompleteReason ?? '', /exit status 2/);
  assert.equal(parseCombinedScan('{}', 0).perf, null);
});

test('a fresh corpus validation exits nonzero when an attempted checker fails', async (context) => {
  const corpus = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-fresh-incomplete-'));
  context.after(() => fs.rmSync(corpus, { recursive: true, force: true }));
  const repo = 'cal.com';
  const checkout = path.join(corpus, repo);
  fs.mkdirSync(checkout);
  execFileSync('git', ['init', '--quiet'], { cwd: checkout });
  const tracked = path.join(checkout, 'tracked.ts');
  fs.writeFileSync(tracked, 'export const value = 1;');
  execFileSync('git', ['add', '--', 'tracked.ts'], { cwd: checkout });
  execFileSync(
    'git',
    [
      '-c',
      'user.name=Fixture',
      '-c',
      'user.email=fixture@example.com',
      'commit',
      '--quiet',
      '--allow-empty',
      '-m',
      'Fixture',
    ],
    { cwd: checkout },
  );
  const commit = execFileSync('git', ['rev-parse', 'HEAD'], { cwd: checkout, encoding: 'utf8' }).trim();
  const reader = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (filename: fs.PathOrFileDescriptor, options: Parameters<typeof reader>[1]) =>
    filename === packagePath('bench/corpus/manifest.json')
      ? JSON.stringify({ repos: [{ name: repo, commit }] })
      : reader(filename, options),
  );
  const cli = path.join(corpus, 'dist', 'bin', 'loadwise.js');
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  fs.writeFileSync(cli, 'process.exitCode = 3;');
  const output = context.mock.method(console, 'log', () => {});
  context.mock.method(console, 'error', () => {});
  const options = ['--corpus', corpus, '--loadwise', corpus, '--repos', repo, '--json'];
  assert.equal(await main(options), 1);
  assert.match(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).skipped[0], /exited with code 3/);
  assert.equal(await main([...options, '--allow-partial']), 1);
  assert.equal(await main([...options, '--strict']), 1);
  assert.match(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).skipped[0], /exited with code 3/);
  const untracked = path.join(checkout, 'extra.ts');
  fs.writeFileSync(cli, "require('node:fs').writeFileSync('cal.com/extra.ts', 'changed');");
  const changed = path.join(corpus, 'changed');
  await assert.rejects(main([...options, '--save-reports', changed]), /checkout changed during scanning/);
  assert.equal(fs.existsSync(path.join(changed, 'corpus-run.json')), false);
  fs.writeFileSync(untracked, 'export const extra = true;');
  assert.equal(await main([...options, '--strict']), 1);
  assert.match(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).skipped[0], /untracked files/);
  fs.unlinkSync(untracked);
  fs.writeFileSync(path.join(checkout, '.git/info/exclude'), 'ignored.ts\n');
  const ignored = path.join(checkout, 'ignored.ts');
  fs.writeFileSync(ignored, 'export const ignored = true;');
  assert.equal(await main([...options, '--strict']), 1);
  assert.match(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).skipped[0], /ignored files/);
  fs.unlinkSync(ignored);
  fs.writeFileSync(tracked, 'export const value = 2;');
  assert.equal(await main([...options, '--strict']), 1);
  assert.match(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).skipped[0], /modified/);
  const candidate = path.join(corpus, 'candidate');
  await main([...options, '--save-reports', candidate]);
  assert.deepEqual(JSON.parse(fs.readFileSync(path.join(candidate, 'corpus-run.json'), 'utf8')).pins, {});
  await assert.rejects(main([...options, '--save-reports', candidate]), { code: 'EEXIST' });

  fs.writeFileSync(tracked, 'export const value = 1;');
  fs.writeFileSync(cli, "require('node:fs').renameSync('cal.com', 'unavailable-checkout');");
  const unverifiable = path.join(corpus, 'unverifiable');
  await assert.rejects(main([...options, '--save-reports', unverifiable]), /could not verify.*HEAD.*cal\.com/i);
  assert.equal(fs.existsSync(path.join(unverifiable, 'corpus-run.json')), false);
});

test('--rules selects only the repositories and checkers that hold labels for the rules', () => {
  const labels = {
    Ghost: [
      { pillar: 'perf', ruleId: 'reduce-copy-accumulator' },
      { pillar: 'sec', ruleId: 'path-traversal' },
    ],
    novu: [{ pillar: 'perf', ruleId: 'reduce-copy-accumulator' }],
    outline: [{ pillar: 'rel', ruleId: 'floating-promise' }],
  };
  const targets = selectRuleTargets('reduce-copy-accumulator, sec/path-traversal', labels);
  assert.deepEqual([...targets.repos].sort(), ['Ghost', 'novu']);
  assert.deepEqual([...targets.pillars].sort(), ['perf', 'sec']);
  assert.deepEqual([...targets.ruleKeys].sort(), ['perf/reduce-copy-accumulator', 'sec/path-traversal']);
  assert.throws(() => selectRuleTargets('perf/path-traversal', labels), /No corpus labels for: perf\/path-traversal/);
  assert.throws(() => selectRuleTargets(' , ', labels), /at least one rule/);
  assert.deepEqual(pickRules({ 'perf/a': 1, 'perf/b': 2 }, new Set(['perf/b'])), { 'perf/b': 2 });
});

test('targeted corpus checks scope label and metric regressions to requested rules', async (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-targeted-regressions-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const repo = 'novu';
  const rule = 'perf/reduce-copy-accumulator';
  const labels: Label[] = JSON.parse(fs.readFileSync(packagePath(`bench/corpus/labels/${repo}.json`), 'utf8'));
  const selected = labels.find(({ pillar, ruleId, verdict }) => `${pillar}/${ruleId}` === rule && verdict === 'tp');
  const unrelated = labels.find(
    ({ pillar, ruleId, verdict }) => pillar === 'perf' && `${pillar}/${ruleId}` !== rule && verdict === 'tp',
  );
  assert.ok(selected && unrelated);
  fs.writeFileSync(path.join(root, `${repo}.perf.json`), JSON.stringify({ performance: { findings: [selected] } }));
  const read = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (filename: fs.PathOrFileDescriptor, options: Parameters<typeof read>[1]) =>
    filename === packagePath('bench/corpus/scores.json')
      ? JSON.stringify({
          scanned: [`${repo}.perf`],
          labels: { [`${repo} ${unrelated.pillar}/${unrelated.ruleId} ${unrelated.file}:${unrelated.line}`]: true },
          rules: { [`perf/${unrelated.ruleId}`]: floorStats(1, 0) },
        })
      : read(filename, options),
  );
  const output = context.mock.method(console, 'log', () => {});
  const errors = context.mock.method(console, 'error', () => {});
  assert.equal(await main(['--from', root, '--repos', repo, '--rules', rule, '--json']), 0);
  assert.deepEqual(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).regressions, []);
  assert.equal(await main(['--from', root, '--repos', 'fake-repo', '--rules', rule, '--json']), 1);
  assert.match(errors.mock.calls.at(-1)?.arguments[0], /Unknown corpus repositories: "fake-repo"/);
});

test('malformed concurrency fails before scanning', async (context) => {
  const errors = context.mock.method(console, 'error', () => {});
  context.mock.method(console, 'log', () => {});
  for (const flag of ['--concurrency', '--heavy-concurrency']) {
    assert.equal(parseArgs([flag, '2'])[flag.slice(2)], '2');
    for (const count of ['0', '-1', '1.5', 'Infinity', 'nope']) {
      assert.equal(await main(['--from', 'unused', flag, count]), 1);
      assert.equal(errors.mock.calls.at(-1)?.arguments[0], `${flag} must be a positive integer.`);
    }
  }
});

test('combined targeted scans replace only the requested saved reports', async (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-targeted-reports-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const cli = path.join(root, 'dist', 'bin', 'loadwise.js');
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  const report = JSON.stringify({ performance: { findings: [] } });
  fs.writeFileSync(cli, `process.stdout.write(${JSON.stringify(report)});`);
  const repoName = 'demo';
  const oldReliability = path.join(root, `${repoName}.rel.json`);
  const oldSecurity = path.join(root, `${repoName}.sec.json`);
  const previous = '{"security":{"findings":[]}}';
  fs.writeFileSync(oldReliability, '{"reliability":{"findings":[]}}');
  fs.writeFileSync(oldSecurity, previous);

  await runLoadwiseCombinedAsync({
    loadwiseDir: root,
    repoDir: root,
    repoName,
    saveReportsDir: root,
    pillars: ['perf', 'rel'],
  });
  assert.equal(fs.readFileSync(oldSecurity, 'utf8'), previous);
  assert.equal(fs.existsSync(oldReliability), false);
  assert.deepEqual(readFromDirectory(root, repoName, 'perf')?.findings, []);
});

test('full corpus runs warn when a scan slows well past its recorded time', () => {
  const schedule = 'concurrency 4, heavy after the others';
  const baseline = timingBaseline(
    [
      { repo: 'n8n', pillar: 'combined', ms: 300_000 },
      { repo: 'NodeGoat', pillar: 'combined', ms: 4_000 },
    ],
    schedule,
  );
  const slower = [
    { repo: 'n8n', pillar: 'combined', ms: 796_000 },
    // Twice as slow, but only by 6 s: noise on a small repository.
    { repo: 'NodeGoat', pillar: 'combined', ms: 10_000 },
  ];
  assert.deepEqual(findSlowdowns(slower, baseline, schedule), ['n8n/combined took 796 s, up from 300 s.']);
  assert.deepEqual(findSlowdowns(slower, undefined, schedule), []);
  assert.deepEqual(findSlowdowns(slower, baseline, 'concurrency 6, heavy 2'), []);
});

test('a partial or saved-report run keeps the recorded times it did not measure', () => {
  const schedule = 'concurrency 6, heavy 2';
  const stored = { schedule, ms: { 'n8n/combined': 300_000, 'NodeGoat/combined': 4_000 } };
  assert.deepEqual(timingBaseline([{ repo: 'NodeGoat', pillar: 'combined', ms: 5_000 }], schedule, stored), {
    schedule,
    ms: { 'n8n/combined': 300_000, 'NodeGoat/combined': 5_000 },
  });
  assert.equal(timingBaseline([], schedule, stored), stored);
  assert.deepEqual(timingBaseline([{ repo: 'NodeGoat', pillar: 'combined', ms: 5_000 }], 'concurrency 4', stored), {
    schedule: 'concurrency 4',
    ms: { 'NodeGoat/combined': 5_000 },
  });
});

test('only completed checker runs can update or compare timing measurements', () => {
  const combined = { repo: 'complete', pillar: 'combined', ms: 300_000 };
  const perf = { repo: 'incomplete', pillar: 'perf', ms: 150_000 };
  const timings = [combined, perf, { repo: 'incomplete', pillar: 'rel', ms: 10_000 }];
  const covered = new Set(['complete.perf', 'complete.rel', 'incomplete.perf']);
  assert.deepEqual(completedTimings(timings, covered, ['perf', 'rel']), [combined, perf]);
  assert.deepEqual(completedTimings(timings, covered, ['perf', 'rel', 'maint']), [perf]);
});

test('--write-scores preserves an unreadable baseline for investigation', async (context) => {
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-score-recovery-'));
  context.after(() => fs.rmSync(reports, { recursive: true, force: true }));
  fs.writeFileSync(path.join(reports, 'cal.com.perf.json'), JSON.stringify({ performance: { findings: [] } }));
  const errors = context.mock.method(console, 'error', () => {});
  context.mock.method(console, 'log', () => {});
  await assertRejectedPromotion(
    reports,
    ['--from', reports, '--repos', 'cal.com', '--write-scores', '--allow-partial'],
    '{ invalid JSON',
  );
  assert.match(errors.mock.calls.at(-1)?.arguments[0], /existing score snapshot is invalid JSON/);
});
