import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { applyChangesToText } from '../../lib/editor/apply-fix.js';
import { tempProject } from './temp-project.js';
import type { Finding } from '../../lib/shared/types.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

// The source of `file` after the fix a maintainability run offers for `ruleId`, or undefined when it offers none.
function fixedSource(context: TestContext, ruleId: string, file: string, files: Record<string, string>) {
  const directory = tempProject(context, { 'package.json': '{"private":true}', ...files });
  const run = spawnSync(process.execPath, [bin, 'maint', '--json', '--all-findings'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  const report: { findings: Finding[] } = JSON.parse(run.stdout);
  const finding = report.findings.find((candidate) => candidate.ruleId === ruleId);
  assert.ok(finding, run.stdout + run.stderr);
  if (!finding.fix) return;
  const applied = applyChangesToText(files[file], finding.fix.changes, { exactLocation: true });
  assert.equal(applied.error, undefined);
  return applied.text;
}

function parameterFix(context: TestContext, text: string, extraFiles: Record<string, string> = {}) {
  return fixedSource(context, 'long-parameter-list', 'service.ts', { 'service.ts': text, ...extraFiles });
}

const calendarService = [
  'export class CalendarService {',
  '  async list(startDate: string, endDate: string, eventType?: string, chefId?: number) {',
  '    return this.collect(startDate, endDate, eventType, 1, chefId, true);',
  '  }',
  '  async dashboard(start: string, end: string, chefId: number) {',
  '    return this.collect(start, end, undefined, undefined, chefId);',
  '  }',
  '  private async collect(',
  '    startDate: string,',
  '    endDate: string,',
  '    eventType?: string,',
  '    locationId?: number | number[],',
  '    chefId?: number,',
  '    includeDetails = false,',
  '  ) {',
  '    return [startDate, endDate, eventType, locationId, chefId, includeDetails];',
  '  }',
  '}',
].join('\n');

test('long-parameter-list writes optional members, omits literal undefined and groups trailing positions', (context) => {
  const after = parameterFix(context, calendarService);
  assert.ok(after);
  assert.match(after, /eventType\?: string;/);
  assert.match(after, /locationId\?: number \| number\[\];/);
  assert.match(after, /includeDetails\?: boolean;/);
  assert.match(after, /\{ startDate, endDate, eventType, locationId, chefId, includeDetails = false \}/);
  assert.doesNotMatch(after, /\) \| undefined|: undefined/);
  assert.match(after, /this\.collect\(\{ startDate: start, endDate: end, chefId \}\)/);
  assert.match(after, /eventType, locationId: 1, chefId, includeDetails: true \}\)/);
});

test('long-parameter-list keeps an explicit undefined member under exactOptionalPropertyTypes', (context) => {
  const tsconfig = '{ "compilerOptions": { "exactOptionalPropertyTypes": true } }';
  const after = parameterFix(context, calendarService, { 'tsconfig.json': tsconfig });
  assert.ok(after);
  assert.match(after, /eventType\?: string \| undefined;/);
});

function closureSource(signature: string, call: string) {
  return [
    'export function render() {',
    '  const draw = (' + signature + ') => [a, b, c, d, e, f];',
    '  return draw(' + call + ');',
    '}',
  ].join('\n');
}

test('long-parameter-list offers no fix for a closure whose parameter types cannot be swapped', (context) => {
  const distinct = closureSource(
    'a: string, b: number, c: boolean, d: Date, e: RegExp, f: bigint',
    "'x', 1, true, new Date(), /y/, 1n",
  );
  assert.equal(parameterFix(context, distinct), undefined);
  const swappable = closureSource(
    'a: string, b: number, c: boolean, d: number, e: RegExp, f: bigint',
    "'x', 1, true, 2, /y/, 1n",
  );
  assert.ok(parameterFix(context, swappable));
});

function seedStore(loopBody: string) {
  return [
    "'use strict';",
    "const assert = require('node:assert');",
    'class Store {',
    '  save(rows, existing, registryKey) {',
    '    for (const row of rows) {',
    '      if (row.owned) {',
    '        if (existing.length) {',
    '          if (row.checked) {',
    '            for (const [field, value] of Object.entries(row.identity))',
    '              ' + loopBody,
    '          }',
    '          row.count++;',
    '        }',
    '      }',
    '    }',
    '  }',
    '}',
    'module.exports = { Store };',
  ].join('\n');
}

test('deep-control-flow names an extracted loop that only asserts after what it checks', (context) => {
  const rewrite = (loopBody: string) =>
    fixedSource(context, 'deep-control-flow', 'seed.cjs', { 'seed.cjs': seedStore(loopBody) }) ?? '';
  const asserting = rewrite('assert.equal(existing[0][field], value, `Seed ownership changed: ${registryKey}`);');
  assert.match(asserting, /this\.assertChecked\(/);
  const updating = rewrite('existing[0][field] = value;');
  assert.match(updating, /this\.handleChecked\(/);
});
