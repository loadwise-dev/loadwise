import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { applyChosenFixes } from '../../../lib/performance/cli/fix-cli.js';
import { tempDirectory } from '../../shared/temp-project.js';

function fixAt(root: string, text: string, line: number) {
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'work.js'), text);
  const file = path.join(root, 'work.js');
  return {
    id: 'moved',
    ruleId: 'sequential-await',
    message: 'moved',
    file,
    line,
    fix: { changes: [{ file, line, before: 'await flush();', after: 'await flushAll();' }] },
  };
}

async function printedLines(context: TestContext, run: () => Promise<number>): Promise<string> {
  const log = context.mock.method(console, 'log', () => {});
  await run();
  return log.mock.calls.map((call) => String(call.arguments[0])).join('\n');
}

test('a fix applied away from its reported line prints the line that was edited', async (context) => {
  const root = tempDirectory(context, 'performance-relocated-');
  const finding = fixAt(root, 'start();\nbefore();\nawait flush();\n', 2);
  const output = await printedLines(context, () =>
    applyChosenFixes([finding], ['moved'], { project: root, format: false }),
  );
  assert.equal(fs.readFileSync(path.join(root, 'work.js'), 'utf8'), 'start();\nbefore();\nawait flushAll();\n');
  assert.match(output, /Note: edited .*work\.js:3 instead of the reported line 2: await flush\(\);/);
});

test('a fix applied at its reported line, or run with --json, prints no relocation note', async (context) => {
  const root = tempDirectory(context, 'performance-in-place-');
  const inPlace = fixAt(root, 'start();\nawait flush();\n', 2);
  const output = await printedLines(context, () =>
    applyChosenFixes([inPlace], ['moved'], { project: root, format: false }),
  );
  assert.equal(fs.readFileSync(path.join(root, 'work.js'), 'utf8'), 'start();\nawait flushAll();\n');
  assert.doesNotMatch(output, /Note: edited/);
  const moved = fixAt(root, 'start();\nbefore();\nawait flush();\n', 2);
  const jsonOutput = await printedLines(context, () =>
    applyChosenFixes([moved], ['moved'], { project: root, format: false, json: true }),
  );
  assert.equal(fs.readFileSync(path.join(root, 'work.js'), 'utf8'), 'start();\nbefore();\nawait flushAll();\n');
  assert.deepEqual(JSON.parse(jsonOutput).applied, ['moved']);
  assert.doesNotMatch(jsonOutput, /Note: edited/);
});
