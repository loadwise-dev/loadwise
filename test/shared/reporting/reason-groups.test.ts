import assert from 'node:assert/strict';
import test from 'node:test';
import { diffLines, findingDetailLines, printFindings } from '../../../lib/shared/reporting/finding-text.js';
import type { Finding } from '../../../lib/shared/types.js';

const reason: Finding = {
  ruleId: 'array-repeated-membership',
  impactLevel: 'medium',
  message: 'Each includes() rescans.',
};
const example = { language: 'typescript', code: 'const lookup = new Set(values);' };

function printed(findings: Finding[]) {
  const lines: string[] = [];
  printFindings(findings, 'npx loadwise perf', (line: string) => lines.push(line));
  return lines;
}

test('project, file and line findings print only the location and action details they have', () => {
  const finding = { ruleId: 'example', message: 'Review.' };
  assert.deepEqual(printed([finding]), ['Project [example]: Review.']);
  const review = { changes: [], requiresReview: true };
  assert.deepEqual(
    printed([
      { ...finding, file: 'one.ts', column: 2, fix: review },
      { ...finding, file: 'two.ts', line: 5, id: 'abc', fix: review },
      { ...finding, file: 'three.ts', line: 8, column: 4 },
      { ...finding, id: 'def' },
    ]),
    [
      '[example]: Review. (4 findings)',
      '  one.ts',
      '  two.ts:5 #abc',
      '    After individual review: npx loadwise perf --fix --only abc',
      '  three.ts:8:4',
      '  Project #def',
    ],
  );
});

test('findings that share a reason print it once, above each location and its own details', () => {
  const lines = printed([
    { ...reason, id: 'a1', file: 'a.ts', line: 2, column: 3, example },
    { ...reason, ruleId: 'other-rule', id: 'b1', file: 'b.ts', line: 1, column: 1 },
    { ...reason, id: 'a2', file: 'c.ts', line: 9, column: 4, example },
  ]);
  assert.deepEqual(lines, [
    '[array-repeated-membership] medium: Each includes() rescans. (2 findings)',
    '  a.ts:2:3 #a1',
    '  c.ts:9:4 #a2',
    '  Example (generic, adapt it to this code):',
    '    const lookup = new Set(values);',
    'b.ts:1:1 [other-rule #b1] medium: Each includes() rescans.',
  ]);
});

test('a different message or contextual reason keeps findings apart', () => {
  const lines = printed([
    { ...reason, id: 'a1', file: 'a.ts', line: 2, column: 3 },
    { ...reason, id: 'a2', file: 'a.ts', line: 5, column: 3, message: 'Each indexOf() rescans.' },
    { ...reason, id: 'a3', file: 'a.ts', line: 7, column: 3, contextualReason: 'Test or example source.' },
  ]);
  assert.equal(lines.length, 3);
  assert.ok(lines.every((line) => line.startsWith('a.ts:')));
});

test('fix previews strip only an identical indentation prefix', () => {
  assert.deepEqual(diffLines('\treturn value;', ' return value;'), ['    - \treturn value;', '    +  return value;']);
  assert.deepEqual(diffLines('  \tcall();', '   call();'), ['    - \tcall();', '    +  call();']);
});

test('whitespace-only edits remain visible with and without indented context', () => {
  assert.deepEqual(diffLines('  ', '    '), ['    -   ', '    +     ']);
  assert.deepEqual(diffLines('  start\n \n  end', '  start\n  \n  end'), [
    '      start',
    '    -  ',
    '    +   ',
    '      end',
  ]);
});

// A sub-megabyte edit can have more rows than V8 permits as arguments to a single call.
const largeEditRows = 150_000;
const largeEdit = '  a\n' + '  x\n'.repeat(largeEditRows) + '  z';

test('large replacements retain context and remove only the shared indentation', () => {
  const change = { file: 'one.ts', line: 3, before: '  a\n  b\n  z', after: largeEdit };
  const lines = findingDetailLines({ ...reason, fix: { changes: [change] } });
  assert.equal(lines.length, largeEditRows + 4);
  assert.deepEqual(lines.slice(0, 4), ['  Fix (one.ts:3):', '      a', '    - b', '    + x']);
  assert.equal(lines.at(-1), '      z');
});

test('large new-file previews preserve every row and the following note', () => {
  const change = { file: 'new.ts', line: 1, before: '', after: largeEdit, create: true };
  const lines = findingDetailLines({ ...reason, fix: { changes: [change], note: 'Review.' } });
  assert.equal(lines.length, largeEditRows + 4);
  assert.deepEqual(lines.slice(0, 2), ['  Fix (new.ts, new file):', '    +   a']);
  assert.deepEqual(lines.slice(-2), ['    +   z', '  Note: Review.']);
});

test('a fix that creates a file prints the whole file as added lines', () => {
  const change = { file: 'migrations/1_add.sql', line: 1, before: '', after: 'CREATE INDEX a ON t (b);', create: true };
  assert.deepEqual(findingDetailLines({ ruleId: 'test-create-file', message: '', fix: { changes: [change] } }), [
    '  Fix (migrations/1_add.sql, new file):',
    '    + CREATE INDEX a ON t (b);',
  ]);
});
