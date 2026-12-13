import assert from 'node:assert/strict';
import test from 'node:test';
import { applyChangesToText, relocatedChanges, relocationNote } from '../../lib/editor/apply-fix.js';
import type { FixChange } from '../../lib/shared/types.js';

const flush = { file: 'queue.ts', line: 2, before: 'await flush();', after: 'await flushAll();' };

function appliedChanges(text: string, changes: FixChange[]): FixChange[] {
  const applied: FixChange[] = [];
  assert.equal(applyChangesToText(text, changes, { capture: (change) => applied.push(change) }).error, undefined);
  return applied;
}

test('a change applied at its reported line is not reported as relocated', () => {
  const applied = appliedChanges('start();\nawait flush();\n', [flush]);
  assert.deepEqual(relocatedChanges([flush], applied), []);
});

test('a change that moved to a unique nearby match is reported with both lines', () => {
  const applied = appliedChanges('start();\n// edited\nawait flush();\n', [flush]);
  const relocated = relocatedChanges([flush], applied);
  assert.deepEqual(relocated, [{ file: 'queue.ts', reportedLine: 2, line: 3, text: 'await flush();' }]);
  assert.equal(
    relocationNote(relocated[0]),
    '  Note: edited queue.ts:3 instead of the reported line 2: await flush();',
  );
});

test('the note names the line the report showed, not the line earlier fixes moved it to', () => {
  const shownInReport = { ...flush, line: 2 };
  const movedByEarlierFix = { ...flush, line: 4 };
  const applied = appliedChanges('a();\nb();\nc();\n// edited\nawait flush();\n', [movedByEarlierFix]);
  const [relocated] = relocatedChanges([movedByEarlierFix], applied, [shownInReport]);
  assert.equal(relocated.reportedLine, 2);
  assert.equal(relocated.line, 5);
});
