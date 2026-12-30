import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { pillarOrder } from '../../lib/shared/rule-registry.js';
import { scanResponse } from '../../lib/shared/reporting/scan-response.js';
import { scan } from '../../lib/shared/node-scan.js';
import type { ScanResult, ScanFinding, ScanFix, CheckerResult } from '../../types/scan.js';
import type { Finding, FindingFix, ScanResult as SourceReport } from '../../lib/shared/types.js';

function schema(name: string) {
  return JSON.parse(fs.readFileSync(packagePath('schema/loadwise.' + name + '.schema.json'), 'utf8'));
}

test('combined report schema covers registered checkers, unusedDismissals and their coverage keys', () => {
  const { properties, examples } = schema('check');
  assert.deepEqual(Object.keys(properties), [...pillarOrder, 'unusedDismissals', '_coverage']);
  assert.deepEqual(Object.keys(properties._coverage.properties), pillarOrder);
  assert.equal(properties.unusedDismissals.type, 'array');
  assert.deepEqual(properties.unusedDismissals.items.required, ['ruleId', 'dismissedRule', 'file', 'line', 'message']);
  assert.equal(properties.unusedDismissals.items.properties.ruleId.const, 'unused-dismissal');
  assert.equal(properties.unusedDismissals.items.properties.line.minimum, 1);
  assert.equal(properties.unusedDismissals.items.additionalProperties, false);
  assert.deepEqual(examples[0].performance, schema('checker').examples[0]);
  assert.deepEqual(examples[0].maintainability, schema('checker').examples[1]);
  assert.equal(examples[1]._coverage.accessibility.reason, 'no-frontend-sources');
  assert.equal(examples[2].security, null);
  assert.equal(examples[3]._coverage.reliability.exitCode, 2);
  assert.equal(schema('fix').examples[0].pendingReview[0].fix.requiresReview, true);
});

test('the checker schema exposes typed finding details and the inputs to a reviewed fix', () => {
  const checker = schema('checker');
  const finding = checker.definitions.finding.properties;
  assert.deepEqual(finding.level.enum, ['warn', 'error']);
  assert.ok(finding.checker.enum.includes(schema('fix').examples[0].pendingReview[0].checker));
  assert.equal(finding.endLine.minimum, 1);
  assert.equal(finding.endColumn.minimum, 1);
  assert.deepEqual(checker.properties.taintCoverage.required, ['status', 'callDepth', 'helperSize', 'callSiteCap']);
  assert.deepEqual(schema('scan').oneOf[0].required, ['report', 'incompleteCheckers']);
  assert.deepEqual(schema('scan').oneOf[2].not.anyOf, [{ required: ['report'] }, { required: ['incompleteCheckers'] }]);
  assert.deepEqual(finding.impact.properties.kind.enum, ['estimated', 'measured']);
  assert.deepEqual(finding.trace.items.required, ['file', 'line', 'text']);
  assert.deepEqual(finding.hotPath.required, ['rank', 'reason']);
  const fix = finding.fix.properties;
  assert.equal(fix.comment.type, 'string');
  assert.deepEqual(fix.sourceSnapshot.required, ['files', 'hash']);
  assert.deepEqual(fix.sourceSnapshot.properties.membership.required, ['root', 'hash']);
  assert.deepEqual(checker.properties.batchedConfigs.items.required, ['config', 'batches']);
});

test('only explicit non-applicability permits an empty section on a successful scan', () => {
  const [complete, noFrontend, unavailable, partial] = schema('check').examples;
  assert.equal(scanResponse(1, JSON.stringify(complete), '').status, 'complete');
  assert.equal(scanResponse(0, JSON.stringify(noFrontend), '').status, 'complete');
  assert.equal(scanResponse(0, JSON.stringify(unavailable), '').status, 'incomplete');
  assert.equal(scanResponse(0, JSON.stringify(partial), '').status, 'incomplete');
  assert.equal(scanResponse(2, JSON.stringify(complete), '').status, 'incomplete');
  for (const stdout of ['{', 'null', '[]', '{}', '{"performance":{}}', '{"security":{"findings":false}}']) {
    const unreadable = scanResponse(0, stdout, 'partial output');
    assert.equal(unreadable.status, 'incomplete');
    assert.equal(unreadable.exitCode, 2);
    assert.match(unreadable.notes, /partial output/);
  }
});

test('a malformed finding cannot be returned as a typed checker result', () => {
  const valid = { ruleId: 'example', message: 'Finding' };
  for (const malformed of [null, 'invalid', {}, { ...valid, ruleId: 1 }, { ...valid, message: null }]) {
    const stdout = JSON.stringify({ performance: { findings: [valid, malformed] } });
    const result = scanResponse(0, stdout, '');
    assert.equal(result.status, 'incomplete');
    assert.equal(result.exitCode, 2);
    assert.equal(result.report, null);
  }
});

test('malformed skipped files or contradictory coverage cannot produce a complete scan', () => {
  const performance = { findings: [] };
  const malformedSkips = [null, {}, -1, 0.5, '0', [null], [{ file: 'a.ts' }], [{ file: 1, reason: 'parse' }]];
  const malformedCoverage = [
    null,
    [],
    { unknown: { status: 'incomplete', exitCode: 2 } },
    { performance: null },
    { performance: { exitCode: 2 } },
    { performance: { status: 'not-applicable', reason: 'no-supported-sources' } },
  ];
  for (const report of [
    ...malformedSkips.map((skippedFiles) => ({ performance: { ...performance, skippedFiles } })),
    ...malformedCoverage.map((_coverage) => ({ performance, _coverage })),
    {
      performance,
      accessibility: null,
      _coverage: { accessibility: { status: 'not-applicable', reason: 'no-frontend-sources', exitCode: 2 } },
    },
  ]) {
    const result = scanResponse(0, JSON.stringify(report), 'partial output');
    assert.equal(result.status, 'incomplete', JSON.stringify(report));
    assert.equal(result.exitCode, 2);
    assert.equal(result.report, null);
    assert.match(result.notes, /partial output/);
  }
});

test('skipped files keep partial checker reports incomplete even without coverage metadata', () => {
  const findings = [{ ruleId: 'example', message: 'Review.' }];
  for (const skippedFiles of [2, [{ file: 'a.ts', reason: 'parse error' }]]) {
    const report = { performance: { findings, skippedFiles }, reliability: { findings: [] } };
    for (const code of [0, 1, 2]) {
      const result = scanResponse(code, JSON.stringify(report), 'note');
      assert.equal(result.status, 'incomplete');
      assert.equal(result.exitCode, code);
      assert.deepEqual(result.report, report);
      assert.deepEqual(result.incompleteCheckers, [{ checker: 'performance', reason: 'skipped-files' }]);
    }
    for (const [metadata, reason] of [
      [{ exitCode: 2 }, 'exit-code-2'],
      [{ reason: 'no-source-config' }, 'no-source-config'],
    ] as const) {
      const _coverage = { performance: { status: 'incomplete', ...metadata } };
      const result = scanResponse(0, JSON.stringify({ ...report, _coverage }), '');
      assert.equal(result.status, 'incomplete');
      assert.deepEqual(result.incompleteCheckers, [{ checker: 'performance', reason }]);
    }
  }
  for (const skippedFiles of [0, []]) {
    const report = { performance: { findings, skippedFiles } };
    assert.equal(scanResponse(1, JSON.stringify(report), '').status, 'complete');
  }
});

test('explicit checker names and aliases require a report even when another checker succeeded', () => {
  const performance = { findings: [] };
  const stdout = JSON.stringify({ performance });
  assert.equal(scanResponse(0, stdout, '', ['perf']).status, 'complete');
  for (const checker of ['reliability', 'rel'] as const) {
    const result = scanResponse(1, stdout, '', ['performance', checker]);
    assert.equal(result.status, 'incomplete');
    assert.deepEqual(result.report, { performance });
    assert.equal(result.exitCode, 1);
  }
  const noFrontend = JSON.stringify({
    performance,
    _coverage: { accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' } },
  });
  assert.equal(scanResponse(0, noFrontend, '', ['perf', 'a11y']).status, 'complete');
});

test('maintainability with no supported sources is complete, and mismatched pairs stay incomplete', () => {
  const skipped = (checker: string, reason: string) =>
    JSON.stringify({ [checker]: null, _coverage: { [checker]: { status: 'not-applicable', reason } } });
  const supported = skipped('maintainability', 'no-supported-sources');
  assert.equal(scanResponse(0, supported, '', ['maint']).status, 'complete');
  for (const [checker, reason] of [
    ['maintainability', 'no-frontend-sources'],
    ['accessibility', 'no-supported-sources'],
    ['security', 'no-supported-sources'],
  ] as const)
    assert.equal(scanResponse(0, skipped(checker, reason), '', [checker]).status, 'incomplete');
});

test('the combined schema lists both not-applicable reasons and no others', () => {
  const check = schema('check');
  assert.equal(check.properties._coverage.properties.maintainability.$ref, '#/definitions/coverage');
  const { status, reason } = check.definitions.notApplicable.properties;
  assert.equal(status.const, 'not-applicable');
  assert.deepEqual(reason.enum, ['no-frontend-sources', 'no-supported-sources']);
});

test('a checker that could not start for lack of source configuration is incomplete with that reason', () => {
  const [, , , , noSourceConfig] = schema('check').examples;
  const result = scanResponse(0, JSON.stringify(noSourceConfig), '', ['perf']);
  assert.equal(result.status, 'incomplete');
  assert.deepEqual(result.incompleteCheckers, [{ checker: 'performance', reason: 'no-source-config' }]);
});

test('explicitly incomplete coverage stays incomplete without a usable reason or exit code', () => {
  for (const detail of [{}, { reason: null }, { reason: ' ' }, { exitCode: null }, { exitCode: 0 }, { exitCode: 2 }]) {
    const performance = { status: 'incomplete', ...detail };
    const stdout = JSON.stringify({ performance: null, _coverage: { performance } });
    const result = scanResponse(0, stdout, '', ['perf']);
    assert.equal(result.status, 'incomplete');
    const reason = detail.exitCode === 2 ? 'exit-code-2' : 'no-report';
    assert.deepEqual(result.incompleteCheckers, [{ checker: 'performance', reason }]);
  }
});

test('invalid Node input matches the public example and has no report', async () => {
  const result: ScanResult = await scan({ directory: packagePath('package.json') });
  assert.deepEqual(result, schema('scan').examples[2]);
  if (result.status === 'invalid-input') {
    // @ts-expect-error No checker ran.
    assert.equal(result.report, undefined);
  }
});

// Compile against the internal emitter shapes without exposing internal imports in the package.
type Compatible<T, Actual extends T> = Actual;
export type ContractChecks = [
  Compatible<ScanFinding, Finding>,
  Compatible<ScanFix, FindingFix>,
  Compatible<CheckerResult, SourceReport & Record<string, unknown>>,
];
