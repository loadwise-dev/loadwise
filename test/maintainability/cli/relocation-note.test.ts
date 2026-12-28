import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { applyChosenFixes } from '../../../lib/shared/fix/checker-fix-maint.js';
import { tempDirectory } from '../../shared/temp-project.js';

function fixAt(root: string, text: string, line: number) {
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'work.js'), text);
  const file = 'work.js';
  return {
    id: 'moved',
    ruleId: 'deep-control-flow',
    message: 'moved',
    file,
    line,
    fix: { changes: [{ file, line, before: 'await flush();', after: 'await flushAll();' }] },
  };
}

function printedLines(context: TestContext, run: () => void): string {
  const log = context.mock.method(console, 'log', () => {});
  run();
  return log.mock.calls.map((call) => String(call.arguments[0])).join('\n');
}

test('a fix applied away from its reported line prints the line that was edited', (context) => {
  const root = tempDirectory(context, 'maintainability-relocated-');
  const finding = fixAt(root, 'start();\nbefore();\nawait flush();\n', 2);
  const output = printedLines(context, () => applyChosenFixes([finding], ['moved'], root, { format: false }));
  assert.equal(fs.readFileSync(path.join(root, 'work.js'), 'utf8'), 'start();\nbefore();\nawait flushAll();\n');
  assert.match(output, /Note: edited work\.js:3 instead of the reported line 2: await flush\(\);/);
});

test('a previous edit shifting the tracked line still prints the original line', (context) => {
  const root = tempDirectory(context, 'maintainability-rebased-');
  const finding = fixAt(root, 'start();\nawait flush();\n', 2);
  const earlier = {
    ...finding,
    id: 'earlier',
    line: 1,
    fix: { changes: [{ file: finding.file, line: 1, before: 'start();', after: 'start();\nbefore();' }] },
  };
  const output = printedLines(context, () =>
    applyChosenFixes([earlier, finding], ['earlier', 'moved'], root, { format: false }),
  );
  assert.match(output, /Note: edited work\.js:3 instead of the reported line 2: await flush\(\);/);
});

test('a fix applied at its reported line prints no relocation note', (context) => {
  const root = tempDirectory(context, 'maintainability-in-place-');
  const finding = fixAt(root, 'start();\nawait flush();\n', 2);
  const output = printedLines(context, () => applyChosenFixes([finding], ['moved'], root, { format: false }));
  assert.doesNotMatch(output, /Note: edited/);
});
