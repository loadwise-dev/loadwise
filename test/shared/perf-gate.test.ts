import assert from 'node:assert/strict';
import test from 'node:test';
import {
  assertFixtureReport,
  compareAll,
  compareScenario,
  defaultThresholds,
  hasRegression,
  median,
  scenarioNames,
  type Measurements,
} from '../../bench/perf-gate.js';

const baseline = { medianMs: 2000, peakRssMiB: 400 };

const uniformMeasurements = (measurement: Measurements['cold']): Measurements => ({
  cold: measurement,
  warm: measurement,
  incremental: measurement,
  'changed-since': measurement,
  uncommitted: measurement,
});

test('the fixture requires complete checker runs even when a changed-line scope has no findings', () => {
  const empty = { findings: [], scannedFiles: 0 };
  const report = {
    performance: { ...empty, skippedFiles: 0 },
    reliability: { ...empty, skippedFiles: [] },
    maintainability: empty,
    security: empty,
    accessibility: empty,
  };
  assertFixtureReport(0, JSON.stringify(report));
  const findings = [{ ruleId: 'array-repeated-membership', message: 'Repeated membership lookup' }];
  assertFixtureReport(1, JSON.stringify({ ...report, performance: { findings } }));
  for (const invalid of [
    {},
    { ...report, performance: undefined },
    {
      ...report,
      accessibility: null,
      _coverage: { accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' } },
    },
    { ...report, _coverage: { reliability: { status: 'incomplete', reason: 'no-source-config' } } },
    { ...report, security: { ...empty, skippedFiles: 1 } },
    { ...report, maintainability: { ...empty, skippedFiles: [{ file: 'module.ts', reason: 'parse failed' }] } },
  ]) {
    assert.throws(() => assertFixtureReport(0, JSON.stringify(invalid)), /fixture/);
  }
});

test('median handles odd, even and unsorted input', () => {
  assert.equal(median([5, 1, 3]), 3);
  assert.equal(median([4, 1, 3, 2]), 2.5);
  assert.throws(() => median([]));
});

test('a time regression needs both the ratio and the absolute slack', () => {
  assert.equal(compareScenario('cold', { medianMs: 2500, peakRssMiB: 400 }, baseline).timeRegressed, false);
  assert.equal(compareScenario('cold', { medianMs: 2501, peakRssMiB: 400 }, baseline).timeRegressed, true);
  // 100 ms to 200 ms doubles but stays inside the 500 ms slack.
  const fast = { medianMs: 100, peakRssMiB: 100 };
  assert.equal(compareScenario('warm', { medianMs: 200, peakRssMiB: 100 }, fast).timeRegressed, false);
  assert.equal(compareScenario('warm', { medianMs: 700, peakRssMiB: 100 }, fast).timeRegressed, true);
});

test('peak RSS regresses above the ratio only', () => {
  assert.equal(compareScenario('cold', { medianMs: 2000, peakRssMiB: 520 }, baseline).rssRegressed, false);
  assert.equal(compareScenario('cold', { medianMs: 2000, peakRssMiB: 521 }, baseline).rssRegressed, true);
});

test('faster and smaller results never regress', () => {
  const comparison = compareScenario('cold', { medianMs: 500, peakRssMiB: 100 }, baseline);
  assert.equal(comparison.timeRegressed || comparison.rssRegressed, false);
});

test('a missing baseline never regresses', () => {
  const comparison = compareScenario('cold', { medianMs: 99999, peakRssMiB: 99999 }, undefined);
  assert.equal(comparison.timeRegressed || comparison.rssRegressed, false);
});

test('custom thresholds apply and compareAll covers every scenario', () => {
  const measured = uniformMeasurements({ medianMs: 2600, peakRssMiB: 400 });
  const base = uniformMeasurements(baseline);
  assert.equal(compareAll(measured, base).length, scenarioNames.length);
  assert.equal(hasRegression(compareAll(measured, base)), true);
  assert.equal(hasRegression(compareAll(measured, base, { ...defaultThresholds, timeRatio: 1.5 })), false);
  assert.equal(hasRegression(compareAll(measured, undefined)), false);
});
