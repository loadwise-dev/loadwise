import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { applyChosenFixes, applyFixes } from '../../../lib/shared/fix/checker-fix-source.js';
import { whyComment } from '../../../lib/shared/fix/fix-presentation.js';
import type { FixChange } from '../../../lib/shared/types.js';
import { tempProject } from '../temp-project.js';

const ruleId = 'array-repeated-membership';
const code = ['// Input', 'start();', '// Output', 'finish();'];

function sharedEdits(context: TestContext, lines = code) {
  const project = tempProject(context, { 'entry.ts': lines.join('\n') + '\n' });
  const file = path.join(project, 'entry.ts');
  const change = (line: number, after: string): FixChange => ({ file, line, before: lines[line - 1], after });
  const comment = (line: number) => change(line, whyComment(ruleId) + '\n' + lines[line - 1]);
  const finding = (id: string, changes: FixChange[]) => ({
    file,
    line: changes[0].line,
    ruleId,
    id,
    message: id,
    fix: { changes },
  });
  const shared = [change(2, 'begin();'), change(4, 'end();')];
  const first = finding('first', [comment(1), ...shared]);
  const second = finding('second', [shared[0], comment(3), shared[1]]);
  const options = { project, format: false };
  const log = context.mock.method(console, 'log', () => {});
  function chosen(findings = [first, second], comments = true) {
    const ids = findings.map(({ id }) => id);
    const status = applyChosenFixes(findings, ids, { ...options, comments, json: true });
    const output = log.mock.calls.at(-1);
    assert.ok(output);
    return { status, report: JSON.parse(output.arguments[0]) };
  }
  const text = () => fs.readFileSync(file, 'utf8');
  return { file, options, first, second, finding, change, chosen, log, text };
}

for (const comments of [true, false]) {
  test('chosen fixes share a rewrite despite different comment locations, comments=' + comments, (context) => {
    const { chosen, text } = sharedEdits(context);
    assert.deepEqual(chosen(undefined, comments), {
      status: 0,
      report: { applied: ['first'], alreadyApplied: [{ id: 'second', status: 'already applied' }], failed: [] },
    });
    assert.equal(text().includes('Loadwise'), comments);
    assert.match(text(), /begin\(\);\n\/\/ Output\nend\(\);/);
  });
}

test('automatic fixes count the second id as covered by the first write', async (context) => {
  const { first, second, log, options, text } = sharedEdits(context);
  assert.equal(await applyFixes([first, second], { ...options, all: true }), 0);
  assert.ok(log.mock.calls.some((call) => /1 already applied by another/.test(call.arguments[0])));
  assert.match(text(), /begin\(\);\n\/\/ Output\nend\(\);/);
});

test('a shared hunk cannot hide a conflicting edit in the rest of a fix', (context) => {
  const { first, second, change, chosen, text } = sharedEdits(context);
  second.fix.changes[2] = change(4, 'different();');
  const { status, report } = chosen([first, second]);
  assert.equal(status, 2);
  assert.deepEqual(report.alreadyApplied, []);
  assert.equal(report.failed[0].id, 'second');
  assert.ok(text().includes('end();'));
});

test('identical replacements on separate lines are independent', (context) => {
  const { change, finding, chosen, text } = sharedEdits(context, [...code, 'start();']);
  const findings = [2, 5].map((line) => finding(String(line), [change(line, 'begin();')]));
  const { status, report } = chosen(findings);
  assert.equal(status, 0);
  assert.deepEqual(report.applied, ['2', '5']);
  assert.equal(text().match(/begin\(\);/g)?.length, 2);
});

test('a failed write cannot mark a later identical rewrite as applied', (context) => {
  const { file, chosen, text } = sharedEdits(context);
  const rename = fs.renameSync;
  let fail = true;
  context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    if (fail && to === file) {
      fail = false;
      throw new Error('injected write failure');
    }
    rename(from, to);
  });
  const { status, report } = chosen();
  assert.equal(status, 2);
  assert.equal(report.failed[0].id, 'first');
  assert.deepEqual(report.alreadyApplied, []);
  assert.deepEqual(report.applied, ['second']);
  assert.ok(text().includes('end();'));
});
