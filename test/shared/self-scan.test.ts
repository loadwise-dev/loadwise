import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pillarOrder } from '../../lib/shared/reporting/checker-names.js';
import { scanResponse } from '../../lib/shared/reporting/scan-response.js';
import type { ScanReport } from '../../types/scan.js';
import type { BaselineDocument } from '../../lib/shared/types/baseline.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { tempProject } from './temp-project.js';

const repoRoot = packageRoot;
const cli = path.join(repoRoot, 'dist/bin/loadwise.js');
const configFile = 'scripts/self-scan/loadwise.config.json';
const baselineFile = 'scripts/self-scan/loadwise-baseline.json';
// An uncached scan of the whole repository is the largest scan in the suite: about 90 s on an idle
// macOS runner and 170 s under the stress workflow's load, so a 180 s bound cut off passing scans.
const SCAN_TIMEOUT_MS = 300_000;

function completeReport(stdout: string): ScanReport {
  const result = scanResponse(0, stdout, '', pillarOrder);
  assert.equal(result.status, 'complete', 'Self-scan must return complete reports for all checkers');
  for (const pillar of pillarOrder) assert.ok(result.report[pillar], `Missing self-scan report for ${pillar}`);
  return result.report;
}

test('self-scan rejects missing or incomplete checker reports', () => {
  const reports = Object.fromEntries(pillarOrder.map((pillar) => [pillar, { findings: [], baselineStale: 0 }]));
  assert.deepEqual(completeReport(JSON.stringify(reports)), reports);
  assert.throws(() => completeReport('{}'));
  assert.throws(() => completeReport(JSON.stringify({ ...reports, security: undefined })));
  assert.throws(() =>
    completeReport(JSON.stringify({ ...reports, _coverage: { security: { status: 'incomplete', exitCode: 2 } } })),
  );
});

function newFindings(report: ScanReport): string[] {
  return pillarOrder.flatMap((pillar) =>
    (report[pillar]?.findings ?? []).map(
      ({ ruleId, file, line, message }) =>
        `${pillar} ${ruleId} ${String(file).replaceAll('\\', '/')}:${line} ${message}`,
    ),
  );
}

// A fixed finding left in the baseline would let a later regression with the same fingerprint back in unreported.
function staleBaselineSections(report: ScanReport): string[] {
  return pillarOrder.flatMap((pillar) =>
    report[pillar]?.baselineStale === 0 ? [] : [`${pillar}: ${String(report[pillar]?.baselineStale)}`],
  );
}

function missingBaselineTargets(filename: string): string[] {
  const document: BaselineDocument = JSON.parse(fs.readFileSync(filename, 'utf8'));
  const base = path.dirname(filename);
  return Object.entries(document.pillars).flatMap(([pillar, section]) =>
    (section?.findings ?? []).flatMap(({ ruleId, file }) => {
      const target = path.resolve(base, file);
      return fs.statSync(target, { throwIfNoEntry: false })?.isFile() ? [] : [`${pillar} ${ruleId} ${file}`];
    }),
  );
}

test('the committed self-scan baseline references existing files', () => {
  const missing = missingBaselineTargets(path.join(repoRoot, baselineFile));
  assert.equal(
    missing.length,
    0,
    `Missing self-scan baseline files:\n${missing.join('\n')}\nRemove the stale entries or run npm run selfscan:baseline.`,
  );
});

test('self-scan baseline paths resolve relative to the baseline and identify deleted files', (context) => {
  const file = '../../lib/sample.ts';
  const document: BaselineDocument = {
    version: 1,
    pillars: {
      maintainability: { findings: [{ ruleId: 'deep-control-flow', file, fingerprint: 'example', count: 1 }] },
    },
  };
  const root = tempProject(context, {
    [baselineFile]: JSON.stringify(document),
    'lib/sample.ts': 'export const example = 1;',
  });
  const filename = path.join(root, baselineFile);
  assert.deepEqual(missingBaselineTargets(filename), []);
  fs.unlinkSync(path.join(root, 'lib/sample.ts'));
  assert.deepEqual(missingBaselineTargets(filename), ['maintainability deep-control-flow ../../lib/sample.ts']);
});

// Loadwise checks its own lib/, bin/ and scripts/ against the baseline in scripts/self-scan/ (scope
// in its config). After an intended fix or a deliberate new finding, refresh it with:
//   npm run selfscan:baseline
test(
  'loadwise reports no findings in its own source beyond the committed baseline',
  { timeout: SCAN_TIMEOUT_MS },
  (context) => {
    // A local review verdict can hide a finding before the committed baseline gets to match it.
    const state = tempProject(context, {});
    const run = spawnSync(
      process.execPath,
      [cli, 'check', '.', '--config', configFile, '--baseline', baselineFile, '--fail-on', 'all', '--json'],
      {
        cwd: repoRoot,
        encoding: 'utf8',
        windowsHide: true,
        maxBuffer: 64 * 1024 * 1024,
        timeout: SCAN_TIMEOUT_MS,
        env: { ...process.env, LOADWISE_NO_CACHE: '1', LOCALAPPDATA: state, XDG_STATE_HOME: state },
      },
    );
    assert.ifError(run.error);
    assert.notEqual(run.status, 2, `scan failed to run:\n${run.stderr}`);
    const report = completeReport(run.stdout);
    assert.equal(
      run.status,
      0,
      `New findings not in the self-scan baseline:\n${newFindings(report).join('\n')}\nFix them, or regenerate the baseline.`,
    );
    assert.deepEqual(
      staleBaselineSections(report),
      [],
      'Stale self-scan baseline entries (pillar: count); run npm run selfscan:baseline.',
    );
  },
);
