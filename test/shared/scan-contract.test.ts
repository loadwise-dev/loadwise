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

test('combined report schema covers registered checkers and their coverage keys', () => {
  const { properties, examples } = schema('check');
  assert.deepEqual(Object.keys(properties), [...pillarOrder, '_coverage']);
  assert.deepEqual(Object.keys(properties._coverage.properties), pillarOrder);
  assert.deepEqual(examples[0].performance, schema('checker').examples[0]);
  assert.deepEqual(examples[0].maintainability, schema('checker').examples[1]);
  assert.equal(examples[1]._coverage.accessibility.reason, 'no-frontend-sources');
  assert.equal(examples[2].security, null);
  assert.equal(examples[3]._coverage.reliability.exitCode, 2);
  assert.equal(schema('fix').examples[0].pendingReview[0].fix.requiresReview, true);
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
