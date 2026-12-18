import assert from 'node:assert/strict';
import test from 'node:test';
import { cohensKappa, compareLabels, judgement } from '../../scripts/compare-labels.js';
import type { SampleLabel } from '../../scripts/compare-labels.js';

const label = (line: number, verdict: string, overrides: Partial<SampleLabel> = {}): SampleLabel => ({
  pillar: 'perf',
  ruleId: 'r',
  file: 'a.ts',
  line,
  verdict,
  ...overrides,
});

test('judgement folds missed into tp and separates low-value findings', () => {
  assert.equal(judgement({ verdict: 'tp' }), 'tp');
  assert.equal(judgement({ verdict: 'missed' }), 'tp');
  assert.equal(judgement({ verdict: 'tp', useful: false }), 'low-value');
  assert.equal(judgement({ verdict: 'fp', useful: false }), 'fp');
});

test('cohensKappa matches a worked example', () => {
  // 20 tp/tp, 5 tp/fp, 10 fp/tp, 15 fp/fp: po = 0.7, pe = 0.5 * 0.6 + 0.5 * 0.4 = 0.5, kappa = 0.4.
  const pairs = [
    ...Array<[string, string]>(20).fill(['tp', 'tp']),
    ...Array<[string, string]>(5).fill(['tp', 'fp']),
    ...Array<[string, string]>(10).fill(['fp', 'tp']),
    ...Array<[string, string]>(15).fill(['fp', 'fp']),
  ];
  assert.deepEqual(cohensKappa(pairs), { sites: 50, observedAgreement: 0.7, kappa: 0.4 });
});

test('cohensKappa is undefined without shared sites or when chance agreement is total', () => {
  assert.equal(cohensKappa([]).kappa, null);
  assert.equal(
    cohensKappa([
      ['tp', 'tp'],
      ['tp', 'tp'],
    ]).kappa,
    null,
  );
});

test('compareLabels reports kappa per pillar on overlapping sites only', () => {
  const first = [
    label(1, 'tp'),
    label(2, 'fp'),
    label(3, 'tp', { useful: false }),
    label(4, 'tp'),
    label(9, 'fp', { pillar: 'sec' }),
    label(10, 'tp', { pillar: 'sec' }),
  ];
  const second = [
    label(1, 'tp'),
    label(2, 'fp'),
    label(3, 'tp'),
    label(9, 'fp', { pillar: 'sec' }),
    label(10, 'tp', { pillar: 'sec' }),
  ];
  const comparison = compareLabels(first, second);
  assert.equal(comparison.sites, 6);
  assert.equal(comparison.agreed, 4);
  assert.equal(comparison.rawVerdictAgreementRate, 0.8333);
  assert.equal(comparison.kappa.overall.sites, 5);
  assert.equal(comparison.kappa.byPillar.sec.kappa, 1);
  assert.equal(comparison.kappa.byPillar.perf.sites, 3);
  assert.ok((comparison.kappa.byPillar.perf.kappa ?? 1) < 1);
});

test('the repo is part of the site key when labels carry one', () => {
  const comparison = compareLabels([label(1, 'tp', { repo: 'a' })], [label(1, 'tp', { repo: 'b' })]);
  assert.equal(comparison.sites, 2);
  assert.equal(comparison.kappa.overall.sites, 0);
});

test('disagreements and agreement use the same judgement as kappa', () => {
  const comparison = compareLabels(
    [label(1, 'tp', { useful: false }), label(2, 'missed'), label(3, 'fp')],
    [label(1, 'tp'), label(2, 'tp'), label(3, 'fp')],
  );
  assert.deepEqual(comparison.disagreements, [
    { site: 'perf/r a.ts:1', verdictA: 'tp', verdictB: 'tp', judgementA: 'low-value', judgementB: 'tp' },
  ]);
  assert.equal(comparison.agreementRate, 0.6667);
  assert.equal(comparison.rawVerdictAgreementRate, 0.6667);
  assert.equal(comparison.kappa.overall.observedAgreement, comparison.agreementRate);
});

test('single-category kappa stays null for sample sizes that drift in floating point', () => {
  for (const size of [7, 10, 97])
    assert.equal(cohensKappa(Array<[string, string]>(size).fill(['tp', 'tp'])).kappa, null, String(size));
});

test('two labels on one line are two sites for agreement and kappa alike', () => {
  const sameLine = [label(1, 'tp', { note: 'data: any' }), label(1, 'tp', { note: 'actionButtons: any' })];
  const self = compareLabels(sameLine, sameLine);
  assert.equal(self.sites, 2);
  assert.equal(self.kappa.overall.sites, 2);
  const split = compareLabels(sameLine, [label(1, 'tp'), label(1, 'fp')]);
  assert.equal(split.sites, 2);
  assert.equal(split.kappa.overall.sites, 2);
  assert.deepEqual(
    split.disagreements.map(({ site }) => site),
    ['perf/r a.ts:1#2'],
  );
});

test('an explicit occurrence pairs a later label of a shared line', () => {
  const comparison = compareLabels([label(1, 'tp'), label(1, 'fp')], [label(1, 'fp', { occurrence: 2 })]);
  assert.equal(comparison.kappa.overall.sites, 1);
  assert.equal(comparison.kappa.overall.observedAgreement, 1);
});
