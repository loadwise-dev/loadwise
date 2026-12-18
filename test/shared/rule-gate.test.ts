import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { packageRoot } from '../../lib/shared/package-root.js';
import { isRuleHiddenByDefault, unprovenRuleReason } from '../../lib/shared/review-first-rules.js';
import { PILLARS } from '../../scripts/scorecard.js';
import type { Label } from '../../scripts/score-corpus-metrics.js';
import { RULE_ADMISSION_FILE } from '../../scripts/rule-admission.js';
import type { RuleAdmissionReport } from '../../scripts/rule-admission.js';
import {
  decideRules,
  EVIDENCE_FAILURE_EXIT,
  EvidenceError,
  main,
  MIN_LABELLED_SITES,
  mergeCounts,
  sourcesWithoutSites,
  readScorerReport,
  repoCountsFromReport,
  SCORER_STDIO,
  scorerArguments,
} from '../../scripts/rule-gate.js';
import type { RepoCounts, RuleDecision } from '../../scripts/rule-gate.js';
import { tempDirectory } from './temp-project.js';

const spread = (repos: number, tp: number, fp: number): RepoCounts =>
  Object.fromEntries(Array.from({ length: repos }, (_, index) => [`repo${index}`, { tp, fp }]));

test('decideRules gates on the admission criterion over pooled sites, not the point estimate', () => {
  const counts = {
    'perf/all-fp': spread(4, 0, 4),
    'perf/low-but-uncertain': { only: { tp: 1, fp: 8 } },
    'perf/few': { only: { tp: 0, fp: 7 } },
    'perf/fine': spread(2, 3, 2),
    'perf/unlabelled': {},
    'sec/hidden-strong': spread(5, 2, 0),
    'sec/hidden-borderline': { only: { tp: 6, fp: 4 } },
    'sec/hidden-bad': { only: { tp: 1, fp: 9 } },
    'sec/hidden-one-repo': { only: { tp: 8, fp: 0 } },
    'sec/hidden-dominant-repo': { big: { tp: 50, fp: 0 }, small: { tp: 1, fp: 0 } },
    'sec/hidden-shown-bad': spread(3, 1, 3),
    'sec/hidden-precise-but-uncertain': { a: { tp: 3, fp: 1 }, b: { tp: 2, fp: 2 } },
  };
  const hidden = new Set([
    'hidden-strong',
    'hidden-borderline',
    'hidden-bad',
    'hidden-one-repo',
    'hidden-dominant-repo',
    'hidden-shown-bad',
    'hidden-precise-but-uncertain',
  ]);
  const actions = Object.fromEntries(decideRules(counts, hidden).map(({ rule, action }) => [rule, action]));
  assert.deepEqual(actions, {
    'perf/all-fp': 'hide',
    'perf/few': 'insufficient-evidence',
    'perf/fine': 'keep',
    'perf/low-but-uncertain': 'insufficient-evidence',
    'perf/unlabelled': 'keep',
    'sec/hidden-bad': 'insufficient-evidence',
    'sec/hidden-borderline': 'insufficient-evidence',
    // Rule admission pools the sites; the clustered interval is reported but does not decide.
    'sec/hidden-dominant-repo': 'show',
    'sec/hidden-one-repo': 'insufficient-evidence',
    'sec/hidden-precise-but-uncertain': 'insufficient-evidence',
    'sec/hidden-shown-bad': 'keep',
    'sec/hidden-strong': 'show',
  });
});

test('decideRules reports totals, the Wilson interval and the clustered interval', () => {
  const [decision] = decideRules({ 'perf/x': { a: { tp: 3, fp: 1 }, b: { tp: 1, fp: 1 } } }, new Set());
  assert.equal(decision.tp, 4);
  assert.equal(decision.fp, 2);
  assert.equal(decision.n, 6);
  assert.equal(decision.repos, 2);
  assert.ok(decision.wilson && decision.wilson.lower < 4 / 6 && decision.wilson.upper > 4 / 6);
  assert.equal(decision.interval?.clusters, 2);
});

test('the gate suggests showing exactly the rules that rule admission admits', () => {
  const report: RuleAdmissionReport = JSON.parse(fs.readFileSync(path.join(packageRoot, RULE_ADMISSION_FILE), 'utf8'));
  // Spread each rule's committed sites over its repos; plain Wilson over pooled sites ignores the split.
  const counts = Object.fromEntries(
    report.rules.map(({ pillar, rule, tp, n, repos }) => {
      const byRepo: RepoCounts = {};
      for (let site = 0; site < n; site++) {
        const counts = (byRepo[`repo${site % repos}`] ??= { tp: 0, fp: 0 });
        if (site < tp) counts.tp++;
        else counts.fp++;
      }
      return [`${pillar}/${rule}`, byRepo];
    }),
  );
  const hidden = new Set(report.rules.map(({ rule }) => rule));
  const shown = decideRules(counts, hidden, report.criteria)
    .filter(({ action }) => action === 'show')
    .map(({ rule }) => rule.slice(rule.indexOf('/') + 1));
  assert.deepEqual(
    shown.sort(),
    report.rules
      .filter(({ admitted }) => admitted)
      .map(({ rule }) => rule)
      .sort(),
  );
});

test('mergeCounts keeps dev and holdout repos as separate clusters', () => {
  assert.deepEqual(
    mergeCounts(
      { prefix: 'dev', clusters: { 'a/b': { Ghost: { tp: 1, fp: 2 } } } },
      { prefix: 'holdout', clusters: { 'a/b': { Ghost: { tp: 3, fp: 0 } } } },
    ),
    { 'a/b': { 'dev:Ghost': { tp: 1, fp: 2 }, 'holdout:Ghost': { tp: 3, fp: 0 } } },
  );
});

test('repoCountsFromReport reads ruleClusters and falls back to one cluster per rule', () => {
  const rules = { 'a/b': { tp: 4, fp: 1 } };
  assert.deepEqual(repoCountsFromReport({ rules }), { 'a/b': { all: { tp: 4, fp: 1 } } });
  assert.deepEqual(repoCountsFromReport({ rules, ruleClusters: { 'a/b': { x: { tp: 4, fp: 1, missed: 2 } } } }), {
    'a/b': { x: { tp: 4, fp: 1 } },
  });
});

test('the gate refuses to consult the holdout without an explicit purpose', () => {
  assert.throws(() => main(['--from', 'dev', '--holdout-from', 'holdout']), /--holdout-purpose/);
  assert.throws(
    () => main(['--from', 'dev', '--holdout-from', 'holdout', '--holdout-purpose', ' ']),
    /--holdout-purpose/,
  );
});

test('an empty holdout directory is refused instead of silently deciding on development evidence alone', () => {
  assert.throws(
    () => main(['--from', 'dev', '--holdout-from', '', '--holdout-purpose', 'release check']),
    /--holdout-from needs a reports directory/,
  );
});

test('the scorer replay passes the purpose and keeps the scorer stderr visible', (context) => {
  const reports = tempDirectory(context, 'rule-gate-replay-');
  const args = scorerArguments(reports, 'release 0.13 visibility');
  assert.equal(args[1], `--from=${path.resolve(reports)}`);
  assert.deepEqual(args.slice(-2), ['--holdout', '--holdout-purpose=release 0.13 visibility']);
  assert.throws(() => scorerArguments(reports, '--write-scores'), /plain text/);
  assert.throws(() => scorerArguments(path.join(reports, 'missing')), /not a reports directory/);
  assert.equal(scorerArguments(reports).includes('--holdout'), false);
  assert.equal(SCORER_STDIO[2], 'inherit');
});

const GATE_SCRIPT = path.join(packageRoot, 'dist', 'scripts', 'rule-gate.js');

function runGate(args: readonly string[]): { status: number | null; stdout: string; stderr: string } {
  const result = spawnSync(process.execPath, [GATE_SCRIPT, ...args], { encoding: 'utf8', timeout: 5 * 60 * 1000 });
  return { status: result.status, stdout: result.stdout, stderr: result.stderr };
}

test('the gate rejects unrecognised arguments', () => {
  assert.throws(() => main(['--from', 'dev', '--jsonn']), /--jsonn/);
});

test('a usage error exits 2, never the 1 that means a rule needs a visibility change', () => {
  for (const args of [['--from', 'dev', '--jsonn'], ['--from'], []]) {
    const { status, stderr } = runGate(args);
    assert.equal(status, EVIDENCE_FAILURE_EXIT, args.join(' '));
    assert.match(stderr, /No decision/);
  }
});

test('the gate refuses to decide from a directory without reports', (context) => {
  const empty = tempDirectory(context, 'rule-gate-empty-');
  const { status, stderr } = runGate(['--from', empty, '--json']);
  assert.equal(status, EVIDENCE_FAILURE_EXIT);
  assert.match(stderr, /No decision/);
});

test('readScorerReport rejects scorer failures, empty scans and skipped checker runs', () => {
  const complete = { rules: {}, scanned: ['a.perf'], skipped: [], partial: { 'a.maint': ['x.vue'] } };
  assert.deepEqual(readScorerReport(JSON.stringify(complete), 'dir').coverage.partial, { 'a.maint': ['x.vue'] });
  assert.throws(() => readScorerReport('', 'dir'), EvidenceError);
  assert.throws(() => readScorerReport(JSON.stringify({ ...complete, scanned: [] }), 'dir'), /no scorable reports/);
  assert.throws(
    () => readScorerReport(JSON.stringify({ ...complete, skipped: ['a.sec: no scan output'] }), 'dir'),
    /incomplete:\n {2}a\.sec: no scan output/,
  );
});

test('readScorerReport rejects malformed coverage fields', () => {
  const complete = { rules: {}, scanned: ['a.perf'], skipped: [] };
  for (const malformed of [{ scanned: 'x' }, { skipped: 'x' }, { skipped: [1] }, { partial: { a: 'x' } }])
    assert.throws(() => readScorerReport(JSON.stringify({ ...complete, ...malformed }), 'dir'), EvidenceError);
});

test('readScorerReport rejects a --labelled-scope report but accepts a full one', () => {
  const full = { rules: {}, scanned: ['a.perf'], skipped: [] };
  assert.doesNotThrow(() => readScorerReport(JSON.stringify(full), 'dir'));
  assert.throws(() => readScorerReport(JSON.stringify({ ...full, scoped: true }), 'dir'), EvidenceError);
});

test('readScorerReport rejects parser omissions the reviewed coverage does not accept', () => {
  const report = {
    rules: {},
    scanned: ['a.perf'],
    skipped: [],
    partial: { 'a.maint': ['x.vue'] },
    partialStandalone: ['a.rel'],
  };
  const text = JSON.stringify(report);
  const reviewed = { partial: { 'a.maint': ['x.vue'] }, partialStandalone: ['a.rel'] };
  assert.doesNotThrow(() => readScorerReport(text, 'dir', reviewed));
  assert.throws(() => readScorerReport(text, 'dir', { ...reviewed, partial: {} }), /a\.maint: parser-skipped files/);
  assert.throws(
    () => readScorerReport(text, 'dir', { ...reviewed, partialStandalone: [] }),
    /a\.rel: standalone-only coverage/,
  );
});

test('repoCountsFromReport prefers the candidate measurement that includes policy-hidden findings', () => {
  const report = {
    rules: {},
    ruleClusters: { 'sec/x': { a: { tp: 0, fp: 0, missed: 3 } } },
    candidateRuleClusters: { 'sec/x': { a: { tp: 3, fp: 0, missed: 0 } } },
  };
  assert.deepEqual(repoCountsFromReport(report), { 'sec/x': { a: { tp: 3, fp: 0 } } });
});

/** A hidden rule with at least `sites` TP labels spread over two or more dev repos. */
function hiddenRuleWithTruePositives(sites: number) {
  const manifest: { repos: { name: string }[] } = JSON.parse(
    fs.readFileSync(path.join(packageRoot, 'bench', 'corpus', 'manifest.json'), 'utf8'),
  );
  const byRule = new Map<string, { repo: string; label: Label }[]>();
  for (const { name } of manifest.repos) {
    const file = path.join(packageRoot, 'bench', 'corpus', 'labels', `${name}.json`);
    if (!fs.statSync(file, { throwIfNoEntry: false })) continue;
    const labels: Label[] = JSON.parse(fs.readFileSync(file, 'utf8'));
    for (const label of labels) {
      if (label.verdict !== 'tp' || !['perf', 'rel', 'sec'].includes(label.pillar)) continue;
      if (!isRuleHiddenByDefault(label.ruleId)) continue;
      const key = `${label.pillar}/${label.ruleId}`;
      byRule.set(key, [...(byRule.get(key) ?? []), { repo: name, label }]);
    }
  }
  const found = [...byRule].find(
    ([, entries]) => entries.length >= sites && new Set(entries.map(({ repo }) => repo)).size >= 2,
  );
  assert.ok(found, 'the dev corpus needs a hidden rule with enough TP labels');
  return { rule: found[0], entries: found[1], repos: manifest.repos.map(({ name }) => name) };
}

test('a hidden rule earns default output from policy-hidden findings through the scorer replay', (context) => {
  const { rule, entries, repos } = hiddenRuleWithTruePositives(MIN_LABELLED_SITES);
  const directory = tempDirectory(context, 'rule-gate-hidden-');
  for (const repo of repos)
    for (const [pillar, section] of Object.entries(PILLARS)) {
      const findings = entries
        .filter((entry) => entry.repo === repo && entry.label.pillar === pillar)
        .map(({ label }) => ({
          ruleId: label.ruleId,
          file: label.file,
          line: label.line,
          contextualReason: unprovenRuleReason,
        }));
      fs.writeFileSync(path.join(directory, `${repo}.${pillar}.json`), JSON.stringify({ [section]: { findings } }));
    }
  const { status, stdout, stderr } = runGate(['--from', directory, '--json']);
  assert.notEqual(status, EVIDENCE_FAILURE_EXIT, stderr);
  const decisions: RuleDecision[] = JSON.parse(stdout).decisions;
  const decision = decisions.find((entry) => entry.rule === rule);
  assert.ok(decision);
  assert.equal(decision.hiddenByDefault, true);
  assert.equal(decision.tp, entries.length);
  assert.equal(decision.fp, 0);
  assert.equal(decision.action, 'show');
});

test('a source without labelled sites, such as an empty holdout, is named so the gate makes no decision from it', () => {
  const labelled: Record<string, RepoCounts> = { 'perf/rule': { repo: { tp: 1, fp: 0 } } };
  const unlabelled: Record<string, RepoCounts> = { 'perf/rule': { repo: { tp: 0, fp: 0 } } };
  assert.deepEqual(
    sourcesWithoutSites([
      { prefix: 'dev', clusters: labelled },
      { prefix: 'holdout', clusters: unlabelled },
    ]),
    ['holdout'],
  );
  assert.deepEqual(sourcesWithoutSites([{ prefix: 'holdout', clusters: {} }]), ['holdout']);
  assert.deepEqual(sourcesWithoutSites([{ prefix: 'dev', clusters: labelled }]), []);
});
