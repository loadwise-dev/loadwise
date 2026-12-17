import assert from 'node:assert/strict';
import test from 'node:test';
import { agentLabelsFor, drawSample, validateAdjudications } from '../../scripts/gold-sample.js';
import type { Adjudication, GoldSample } from '../../scripts/gold-sample.js';
import type { Label } from '../../scripts/score-corpus-metrics.js';

const labels = (ruleId: string, count: number, verdict = 'tp'): Label[] =>
  Array.from({ length: count }, (_, index) => ({
    pillar: 'perf',
    ruleId,
    file: `src/${ruleId}.ts`,
    line: index + 1,
    verdict,
    note: 'agent note',
    code: 'abcdefabcdef',
  }));

const corpus = { repoA: [...labels('big', 40), ...labels('rare', 2, 'fp')], repoB: labels('big', 60) };

test('drawSample stratifies by rule with at least one site per rule', () => {
  const sites = drawSample(corpus, 0.1, 'seed');
  assert.equal(sites.filter(({ ruleId }) => ruleId === 'big').length, 10);
  assert.equal(sites.filter(({ ruleId }) => ruleId === 'rare').length, 1);
});

test('drawSample is deterministic for a seed and blind to verdicts and notes', () => {
  const first = drawSample(corpus, 0.12, 'seed');
  assert.deepEqual(drawSample(corpus, 0.12, 'seed'), first);
  assert.notDeepEqual(drawSample(corpus, 0.12, 'other seed'), first);
  for (const site of first) {
    assert.equal('verdict' in site, false);
    assert.equal('note' in site, false);
  }
});

const sample: GoldSample = {
  seed: 's',
  fraction: 0.1,
  labelDigest: 'd',
  sites: [{ repo: 'repoA', pillar: 'perf', ruleId: 'rare', file: 'src/rare.ts', line: 1 }],
};

const adjudication = (overrides: Partial<Adjudication> = {}): Adjudication => ({
  ...sample.sites[0],
  verdict: 'fp',
  adjudicator: 'A. Person',
  date: '2026-12-16',
  note: 'read the code',
  ...overrides,
});

test('validateAdjudications accepts a well-formed entry', () => {
  assert.deepEqual(validateAdjudications([adjudication()], sample), []);
});

test('validateAdjudications rejects unsampled, duplicate and incomplete entries', () => {
  const problems = validateAdjudications(
    [
      adjudication({ line: 99 }),
      adjudication(),
      adjudication({ adjudicator: ' ' }),
      Object.assign(adjudication({ date: 'yesterday' }), { verdict: 'maybe' }),
    ],
    sample,
  );
  assert.ok(problems.some((problem) => problem.startsWith('not in the gold sample')));
  assert.ok(problems.some((problem) => problem.startsWith('adjudicated twice')));
  assert.ok(problems.some((problem) => problem.startsWith('missing adjudicator')));
  assert.ok(problems.some((problem) => problem.startsWith('verdict must be')));
  assert.ok(problems.some((problem) => problem.startsWith('date must be')));
});

test('agentLabelsFor returns the sampled agent verdicts with their repo', () => {
  assert.deepEqual(agentLabelsFor(sample, corpus), [
    { repo: 'repoA', pillar: 'perf', ruleId: 'rare', file: 'src/rare.ts', line: 1, verdict: 'fp' },
  ]);
});

test('labels sharing a line are distinct gold sites that can each be adjudicated once', () => {
  const shared: Label = { ...labels('pair', 1)[0], note: 'first finding' };
  const pairCorpus = { repoA: [shared, { ...shared, verdict: 'fp', note: 'second finding' }] };
  const sites = drawSample(pairCorpus, 1, 'seed');
  assert.deepEqual(
    sites.map(({ occurrence }) => occurrence),
    [undefined, 2],
  );
  const pairSample: GoldSample = { ...sample, sites };
  const entries = sites.map((site) => adjudication({ ...site, verdict: 'tp' }));
  assert.deepEqual(validateAdjudications(entries, pairSample), []);
  assert.deepEqual(
    agentLabelsFor(pairSample, pairCorpus).map(({ occurrence, verdict }) => [occurrence, verdict]),
    [
      [undefined, 'tp'],
      [2, 'fp'],
    ],
  );
});
