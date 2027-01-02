import { isolatedCliEnvironment } from './test-environment.js';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { scan } from '../../lib/shared/node-scan.js';
import type { ScanResult } from '../../types/scan.js';
import { scanResponse } from '../../lib/shared/reporting/scan-response.js';
import { tempProject } from './temp-project.js';
import { withReviewFirstOptIn } from './show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const reportOf = (result: ScanResult) => ('report' in result ? result.report : null);
const incompleteOf = (result: ScanResult) => ('incompleteCheckers' in result ? result.incompleteCheckers : undefined);
const slowSource = () => fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');

test('incompleteCheckers lists each checker that did not complete with its coverage reason', () => {
  const stdout = JSON.stringify({
    performance: { findings: [] },
    reliability: null,
    security: { findings: [] },
    _coverage: {
      reliability: { status: 'incomplete', exitCode: 2 },
      security: { status: 'incomplete', reason: 'no-source-config' },
    },
  });
  const result = scanResponse(0, stdout, '');
  assert.equal(result.status, 'incomplete');
  assert.deepEqual(incompleteOf(result), [
    { checker: 'reliability', reason: 'exit-code-2' },
    { checker: 'security', reason: 'no-source-config' },
  ]);
  const requestedWithoutReport = scanResponse(0, JSON.stringify({ performance: { findings: [] } }), '', [
    'rel',
    'perf',
  ]);
  assert.deepEqual(incompleteOf(requestedWithoutReport), [{ checker: 'reliability', reason: 'no-report' }]);
  const complete = scanResponse(0, JSON.stringify({ performance: { findings: [] } }), '', ['perf']);
  assert.equal(complete.status, 'complete');
  assert.deepEqual(incompleteOf(complete), []);
});

test('the Node scan applies the same option validation as the CLI', async (context) => {
  const directory = optedInProject(context, { 'package.json': '{}' });
  const invalidOptions = [
    { checkers: ['performance'], skip: ['security'] },
    { minImpact: 'severe' },
    { baseline: '' },
    { ignore: [1] },
    { skip: 'security' },
    { online: 'yes' },
    { reportUnusedDismissals: 'yes' },
    { failOn: 'none' },
    { reportUnusedDismissals: true, staged: true },
    { signal: {} },
  ];
  for (const options of invalidOptions) {
    // oxlint-disable-next-line typescript/consistent-type-assertions -- the invalid options are the input under test
    const result = await scan({ directory, ...options } as never);
    assert.equal(result.status, 'invalid-input', JSON.stringify(options));
    assert.equal(result.exitCode, 2);
  }
  // oxlint-disable-next-line typescript/consistent-type-assertions -- the invalid options are the input under test
  const skipped = await scan({ directory, skip: ['unknown'] as never });
  assert.equal(skipped.status, 'invalid-input');
  assert.match(skipped.notes, /Unknown --skip name/);
});

test('minImpact, ignore and skip reach the checker', async (context) => {
  const directory = optedInProject(context, { 'package.json': '{}', 'entry.ts': slowSource() });
  const baseline = await scan({ directory, checkers: ['performance'] });
  const ruleId = 'array-repeated-membership';
  assert.ok(reportOf(baseline)?.performance?.findings.some((finding) => finding.ruleId === ruleId));
  const ignored = await scan({ directory, checkers: ['performance'], ignore: [ruleId] });
  assert.ok(!reportOf(ignored)?.performance?.findings.some((finding) => finding.ruleId === ruleId));
  const critical = await scan({ directory, checkers: ['performance'], minImpact: 'critical' });
  assert.ok(
    (reportOf(critical)?.performance?.findings.length ?? 0) < (reportOf(baseline)?.performance?.findings.length ?? 0),
  );
  const skipping = await scan({ directory, skip: ['reliability', 'maintainability', 'security', 'accessibility'] });
  assert.ok(reportOf(skipping)?.performance);
  assert.equal(reportOf(skipping)?.reliability ?? null, null);
});

test('failOn and reportUnusedDismissals reach the scan', async (context) => {
  const directory = tempProject(context, {
    'package.json': '{}',
    'entry.ts': slowSource(),
    'reviewed.ts': '// loadwise-reviewed array-repeated-membership -- bounded\nexport const answer = 42;\n',
  });
  const checkers = ['performance'] as const;
  const standard = await scan({ directory, checkers });
  assert.equal(standard.exitCode, 1);
  assert.equal(reportOf(standard)?.unusedDismissals, undefined);
  assert.equal((await scan({ directory, checkers, failOn: 'contract' })).exitCode, 0);
  const reported = await scan({ directory, checkers, reportUnusedDismissals: true });
  assert.deepEqual(
    reportOf(reported)?.unusedDismissals?.map(({ file, line, dismissedRule }) => [file, line, dismissedRule]),
    [['reviewed.ts', 1, 'array-repeated-membership']],
  );
});

test('a baseline file hides the findings it records', async (context) => {
  const directory = optedInProject(context, { 'package.json': '{}', 'entry.ts': slowSource() });
  const before = await scan({ directory, checkers: ['performance'] });
  const findings = reportOf(before)?.performance?.findings ?? [];
  assert.ok(findings.length > 0);
  const { spawnSync } = await import('node:child_process');
  const written = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'check', '--only', 'perf', '--write-baseline=base.json'],
    { cwd: directory, env: isolatedCliEnvironment(directory), encoding: 'utf8' },
  );
  assert.ok(fs.existsSync(`${directory}/base.json`), written.stderr);
  const after = await scan({ directory, checkers: ['performance'], baseline: 'base.json' });
  assert.equal(after.status, 'complete', after.notes);
  assert.equal(reportOf(after)?.performance?.findings.length, 0);
});

test('an abort signal settles the scan as incomplete with an aborted note', async (context) => {
  const directory = optedInProject(context, { 'package.json': '{}', 'entry.ts': slowSource() });
  const alreadyAborted = await scan({ directory, signal: AbortSignal.abort() });
  assert.deepEqual(alreadyAborted, { status: 'incomplete', exitCode: 2, report: null, notes: 'The scan was aborted.' });
  const controller = new AbortController();
  const running = scan({ directory, signal: controller.signal });
  controller.abort();
  const aborted = await running;
  assert.deepEqual(aborted, alreadyAborted);
  assert.notStrictEqual(aborted, alreadyAborted);
});

test('aborting while the checker child runs settles the scan as aborted and releases the child', async (context) => {
  const directory = optedInProject(context, { 'package.json': '{}', 'entry.ts': slowSource() });
  const listenersBefore = process.listenerCount('exit');
  const controller = new AbortController();
  const running = scan({ directory, signal: controller.signal });
  // Spawning a child installs the parent's exit handler, which shows the child started.
  while (process.listenerCount('exit') === listenersBefore) await new Promise((resolve) => setImmediate(resolve));
  controller.abort();
  assert.deepEqual(await running, {
    status: 'incomplete',
    exitCode: 2,
    report: null,
    notes: 'The scan was aborted.',
  });
  assert.equal(process.listenerCount('exit'), listenersBefore);
});

test('package exports expose the Node API, schemas, examples and package metadata only', () => {
  const { exports }: { exports: Record<string, unknown> } = JSON.parse(
    fs.readFileSync(packagePath('package.json'), 'utf8'),
  );
  assert.deepEqual(exports['.'], {
    types: './types/scan.d.ts',
    default: './dist/lib/shared/node-scan.js',
  });
  assert.deepEqual(Object.keys(exports), ['.', './schema/*', './examples/*', './package.json']);
  assert.ok(fs.existsSync(packagePath('examples/slow.ts')));
});

test('the Node scan reports the ignored loadwise.config.jsonc note once', async (context) => {
  const directory = optedInProject(context, {
    'package.json': '{}',
    'loadwise.config.json': '{}',
    'loadwise.config.jsonc': '{}',
    'a.ts': 'export const value = 1;\n',
  });
  const result = await scan({ directory, checkers: ['maintainability'] });
  const mentions = result.notes.match(/loadwise\.config\.jsonc is ignored because/g) ?? [];
  assert.equal(mentions.length, 1, result.notes);
});
