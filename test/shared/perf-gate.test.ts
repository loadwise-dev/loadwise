import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import {
  assertFixtureReport,
  compareAll,
  compareScenario,
  defaultThresholds,
  hasRegression,
  median,
  peakNodeMiB,
  readBaselineFile,
  scenarioNames,
  summarize,
  type Measurements,
} from '../../bench/perf-gate.js';
import { tempDirectory } from './temp-project.js';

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
  const fileCount = 3;
  const complete = Object.fromEntries(
    Object.keys(report).map((checker) => [checker, { findings: [], scannedFiles: fileCount }]),
  );
  assertFixtureReport(0, JSON.stringify(complete), fileCount);
  assertFixtureReport(0, JSON.stringify(complete), fileCount - 1);
  for (const scannedFiles of [undefined, 0, fileCount - 1]) {
    const incomplete = { ...complete, performance: { findings: [], scannedFiles } };
    assert.throws(() => assertFixtureReport(0, JSON.stringify(incomplete), fileCount), /performance.*fixture/);
  }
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

test('a smaller final sample does not replace the process peak in a shared RSS window', (context) => {
  const directory = tempDirectory(context);
  const mib = 1024 * 1024;
  fs.writeFileSync(
    path.join(directory, 'parent.rss.json'),
    JSON.stringify({
      samples: [
        [100, 120 * mib],
        [109, 40 * mib],
        [125, 50 * mib],
      ],
    }),
  );
  const child = path.join(directory, 'child.rss.json');
  fs.writeFileSync(
    child,
    JSON.stringify({
      samples: [
        [108, 20 * mib],
        [125, 75 * mib],
      ],
    }),
  );
  assert.equal(peakNodeMiB(directory), 140);
  for (const samples of [[], [[100, null]], [[100, -1]], [[null, 100]]]) {
    fs.writeFileSync(child, JSON.stringify({ samples }));
    assert.throws(() => peakNodeMiB(directory), /RSS/);
  }
});

test('baseline comparisons distinguish missing platforms, partial scenarios and invalid measurements', (context) => {
  const file = path.join(tempDirectory(context), 'baseline.json');
  const platform = 'fixture-x64';
  const save = (scenarios: unknown) => {
    const platforms = { [platform]: { node: process.version, runs: 3, scenarios } };
    fs.writeFileSync(file, JSON.stringify({ schema: 1, platforms }));
  };
  const complete = uniformMeasurements(baseline);
  save(complete);
  assert.deepEqual(readBaselineFile(file, platform).platforms[platform].scenarios, complete);
  assert.throws(() => readBaselineFile(file, 'missing-platform'), /No baseline/);
  save({ cold: baseline });
  assert.deepEqual(readBaselineFile(file).platforms[platform].scenarios.cold, baseline);
  assert.throws(() => readBaselineFile(file, platform), /warm/);
  for (const cold of [null, {}, { ...baseline, medianMs: '0' }, { ...baseline, peakRssMiB: -1 }]) {
    save({ ...complete, cold });
    assert.throws(() => readBaselineFile(file), /cold/);
  }
  save({});
  assert.throws(() => readBaselineFile(file), /scenario/);
});

test('a time regression needs both the ratio and the absolute slack', () => {
  assert.equal(compareScenario('cold', { medianMs: 2500, peakRssMiB: 400 }, baseline).timeRegressed, false);
  assert.equal(compareScenario('cold', { medianMs: 2501, peakRssMiB: 400 }, baseline).timeRegressed, true);
  // 100 ms to 200 ms doubles but stays inside the 500 ms slack.
  const fast = { medianMs: 100, peakRssMiB: 100 };
  assert.equal(compareScenario('warm', { medianMs: 200, peakRssMiB: 100 }, fast).timeRegressed, false);
  assert.equal(compareScenario('warm', { medianMs: 700, peakRssMiB: 100 }, fast).timeRegressed, true);
});

test('the gate compares unrounded time and RSS medians near regression boundaries', () => {
  const measured = summarize([
    { ms: 2500, peakRssMiB: 520 },
    { ms: 2500.5, peakRssMiB: 520.0625 },
  ]);
  const comparison = compareScenario('cold', measured, baseline);
  assert.equal(comparison.timeRegressed, true);
  assert.equal(comparison.rssRegressed, true);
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
