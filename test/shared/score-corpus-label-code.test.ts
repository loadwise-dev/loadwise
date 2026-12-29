import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { unprovenRuleReason } from '../../lib/shared/review-first-rules.js';
import { addCodesToLabelText } from '../../scripts/backfill-label-hashes.js';
import { compareLabels } from '../../scripts/compare-labels.js';
import { hashLabelLine, normalizeLabelLine } from '../../scripts/score-corpus-label-code.js';
import { scoreUnits } from '../../scripts/score-corpus-metrics.js';
import { sampleWarnings } from '../../scripts/score-corpus-sample.js';
import { computeLabelDigest } from '../../scripts/score-corpus.js';
import type { Label, ScanUnit } from '../../scripts/score-corpus-metrics.js';
import { removeTempDirectory, type CleanupContext } from './temp-project.js';

const SOURCE = ['const a = 1;', '  await risky( x );', 'done();'].join('\n');

function makeRepo(context: CleanupContext, source: string): string {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'label-code-'));
  context.after(() => removeTempDirectory(directory));
  fs.writeFileSync(path.join(directory, 'a.ts'), source);
  return directory;
}

const label = (overrides: Partial<Label> = {}): Label => ({
  pillar: 'rel',
  ruleId: 'rule-x',
  file: 'a.ts',
  line: 10,
  verdict: 'tp',
  note: '',
  code: hashLabelLine('await risky( x );'),
  ...overrides,
});

const finding = (line: number, ruleId = 'rule-x') => ({ ruleId, file: 'a.ts', line });

function score(labels: Label[], findings: ReturnType<typeof finding>[], sourceDir: string) {
  const unit: ScanUnit = { repo: 'r', pillar: 'rel', findings, sourceDir };
  return scoreUnits([unit], { r: labels });
}

test('hash normalization trims and collapses whitespace', () => {
  assert.equal(normalizeLabelLine('  a \t  b\n'), 'a b');
  assert.equal(hashLabelLine('\tfoo(  1 )'), hashLabelLine('foo( 1 )'));
  assert.match(hashLabelLine('x'), /^[0-9a-f]{12}$/);
  assert.notEqual(hashLabelLine('x'), hashLabelLine('y'));
});

test('a shifted line matches by hash and is reported', (context) => {
  const result = score([label()], [finding(2)], makeRepo(context, SOURCE));
  assert.equal(result.rules['rel/rule-x'].tp, 1);
  assert.equal(result.rules['rel/rule-x'].unlabelled, 0);
  assert.equal(result.labelResults[0].viaHash, true);
});

test('an exact line match does not use the hash', (context) => {
  const result = score([label({ line: 2 })], [finding(2)], makeRepo(context, SOURCE));
  assert.equal(result.rules['rel/rule-x'].tp, 1);
  assert.equal(result.labelResults[0].viaHash, undefined);
});

test('a different rule or different line text does not match', (context) => {
  const repo = makeRepo(context, SOURCE);
  assert.equal(score([label()], [finding(2, 'other-rule')], repo).rules['rel/rule-x'].missed, 1);
  assert.equal(score([label()], [finding(1)], repo).rules['rel/rule-x'].missed, 1);
});

test('one finding cannot satisfy two labels', (context) => {
  const result = score([label({ line: 10 }), label({ line: 30 })], [finding(2)], makeRepo(context, SOURCE));
  assert.equal(result.rules['rel/rule-x'].tp, 1);
  assert.equal(result.rules['rel/rule-x'].missed, 1);
});

test('the nearest identical line wins', (context) => {
  const repo = makeRepo(context, ['dup();', 'dup();', 'x', 'x', 'dup();'].join('\n'));
  const result = score([label({ line: 4, code: hashLabelLine('dup();') })], [finding(1), finding(5)], repo);
  assert.equal(result.rules['rel/rule-x'].tp, 1);
  assert.equal(result.rules['rel/rule-x'].unlabelled, 1);
});

test('a label whose line still holds its code is not moved to an identical line elsewhere', (context) => {
  const repo = makeRepo(context, ['dup();', 'x', 'dup();'].join('\n'));
  const result = score([label({ line: 3, verdict: 'fp', code: hashLabelLine('dup();') })], [finding(1)], repo);
  assert.equal(result.rules['rel/rule-x'].fp, 0);
  assert.equal(result.rules['rel/rule-x'].unlabelled, 1);
  assert.equal(result.labelResults[0].present, false);
});

test('addCodesToLabelText preserves CRLF, formatting and key order', () => {
  const text = '[\r\n  {\r\n    "line": 2,\r\n    "verdict": "tp"\r\n  }\r\n]\r\n';
  const result = addCodesToLabelText(text, [{ file: 'a.ts', line: 2 }], () => 'abc123abc123');
  assert.equal(
    result?.text,
    '[\r\n  {\r\n    "line": 2,\r\n    "code": "abc123abc123",\r\n    "verdict": "tp"\r\n  }\r\n]\r\n',
  );
  assert.equal(
    addCodesToLabelText(text, [], () => 'x'),
    undefined,
  );
});

test('compareLabels reports agreement and disagreements', () => {
  const site = { pillar: 'sec', ruleId: 'r', file: 'f.ts', line: 1 };
  const comparison = compareLabels(
    [
      { ...site, verdict: 'tp' },
      { ...site, line: 2, verdict: 'fp' },
      { ...site, line: 3, verdict: 'tp' },
    ],
    [
      { ...site, verdict: 'tp' },
      { ...site, line: 2, verdict: 'tp' },
    ],
  );
  assert.equal(comparison.sites, 3);
  assert.equal(comparison.agreed, 1);
  assert.equal(comparison.agreementRate, 0.3333);
  assert.deepEqual(
    comparison.disagreements.map(({ site: key, verdictA, verdictB }) => [key, verdictA, verdictB]),
    [
      ['sec/r f.ts:2', 'fp', 'tp'],
      ['sec/r f.ts:3', 'tp', null],
    ],
  );
});

test('exact-line labels consume findings one-to-one', (context) => {
  const repo = makeRepo(context, SOURCE);
  const first = label({ line: 2, note: 'Icon' });
  const second = label({ line: 2, note: 'Text' });
  const one = score([first, second], [finding(2)], repo);
  assert.equal(one.rules['rel/rule-x'].tp, 1);
  assert.equal(one.rules['rel/rule-x'].missed, 1);
  assert.deepEqual(
    one.labelResults.map(({ key }) => key),
    ['r rel/rule-x a.ts:2', 'r rel/rule-x a.ts:2#2'],
  );
  const two = score([first, second], [finding(2), finding(2)], repo);
  assert.equal(two.rules['rel/rule-x'].tp, 2);
  assert.equal(two.rules['rel/rule-x'].unlabelled, 0);
});

test('a second finding on a labelled line is unlabelled', (context) => {
  const result = score([label({ line: 2 })], [finding(2), finding(2)], makeRepo(context, SOURCE));
  assert.equal(result.rules['rel/rule-x'].tp, 1);
  assert.equal(result.rules['rel/rule-x'].unlabelled, 1);
});

test('hash matching picks the nearest label whatever the label order', (context) => {
  // The labelled lines 10 and 20 changed, so both labels moved and the hash fallback applies.
  const repo = makeRepo(
    context,
    Array.from({ length: 30 }, (_, index) => (index === 9 || index === 19 ? 'moved();' : 'dup();')).join('\n'),
  );
  const code = hashLabelLine('dup();');
  const truePositive = label({ line: 10, code, verdict: 'tp' });
  const falsePositive = label({ line: 20, code, verdict: 'fp' });
  for (const labels of [
    [truePositive, falsePositive],
    [falsePositive, truePositive],
  ]) {
    const result = score(labels, [finding(13)], repo);
    assert.equal(result.rules['rel/rule-x'].tp, 1);
    assert.equal(result.rules['rel/rule-x'].fp, 0);
    assert.equal(result.rules['rel/rule-x'].precision, 1);
  }
});

test('an equidistant match between opposite verdicts is left unresolved for review', (context) => {
  // The labelled lines 10 and 20 changed, so both labels moved and the hash fallback applies.
  const repo = makeRepo(
    context,
    Array.from({ length: 30 }, (_, index) => (index === 9 || index === 19 ? 'moved();' : 'dup();')).join('\n'),
  );
  const code = hashLabelLine('dup();');
  for (const labels of [
    [label({ line: 10, code }), label({ line: 20, code, verdict: 'fp' })],
    [label({ line: 20, code, verdict: 'fp' }), label({ line: 10, code })],
  ]) {
    const result = score(labels, [finding(15)], repo);
    const stats = result.rules['rel/rule-x'];
    assert.deepEqual([stats.tp, stats.fp, stats.missed, stats.unlabelled], [0, 0, 0, 1]);
    assert.ok(result.labelResults.every(({ ambiguous, present }) => ambiguous && !present));
  }
});

test('the hash fallback reads the pinned commit, not uncommitted edits', (context) => {
  const repo = makeRepo(context, SOURCE);
  const git = (...args: string[]) => execFileSync('git', args, { cwd: repo, encoding: 'utf8' }).trim();
  git('init', '-q');
  git('add', 'a.ts');
  git('-c', 'user.name=t', '-c', 'user.email=t@example.invalid', 'commit', '-q', '-m', 'pin');
  const commit = git('rev-parse', 'HEAD');
  fs.writeFileSync(path.join(repo, 'a.ts'), ['const a = 1;', 'edited();', 'done();'].join('\n'));
  const unit: ScanUnit = { repo: 'r', pillar: 'rel', findings: [finding(2)], sourceDir: repo, sourceCommit: commit };
  assert.equal(scoreUnits([unit], { r: [label()] }).rules['rel/rule-x'].tp, 1);
  assert.equal(score([label()], [finding(2)], repo).rules['rel/rule-x'].tp, 0);
});

test('findings hidden only by the visibility policy count when policy-hidden scoring is requested', () => {
  const hiddenByPolicy = { ...finding(2), contextualReason: unprovenRuleReason };
  const hiddenByAnalyzer = { ...finding(3), contextualReason: 'The value is a placeholder.' };
  const unit: ScanUnit = { repo: 'r', pillar: 'rel', findings: [hiddenByPolicy, hiddenByAnalyzer] };
  const labels = { r: [label({ line: 2 }), label({ line: 3, verdict: 'fp' })] };
  const shown = scoreUnits([unit], labels).rules['rel/rule-x'];
  assert.deepEqual([shown.tp, shown.fp, shown.contextual], [0, 0, 2]);
  const candidate = scoreUnits([unit], labels, { includePolicyHidden: true }).rules['rel/rule-x'];
  assert.deepEqual([candidate.tp, candidate.fp, candidate.contextual], [1, 0, 1]);
});

test('a finding a label claimed by hash is not sampled again as unreviewed', (context) => {
  const repo = makeRepo(context, SOURCE);
  const unit: ScanUnit = { repo: 'r', pillar: 'rel', findings: [finding(2)], sourceDir: repo };
  const labels = { r: [label()] };
  const { labelResults, rules } = scoreUnits([unit], labels);
  assert.equal(rules['rel/rule-x'].unlabelled, 0);
  assert.deepEqual(sampleWarnings([unit], labels, 10, undefined, labelResults).rel, []);
});

test('the label digest covers the line hash and every label at a shared line', () => {
  const labels = [label({ line: 2 }), label({ line: 2, note: 'second finding' })];
  const base = computeLabelDigest({ r: labels }, ['r']);
  assert.notEqual(computeLabelDigest({ r: [labels[0], { ...labels[1], code: undefined }] }, ['r']), base);
  assert.notEqual(computeLabelDigest({ r: [labels[0]] }, ['r']), base);
  assert.equal(computeLabelDigest({ r: [{ ...labels[0], note: 'reworded' }, labels[1]] }, ['r']), base);
});
