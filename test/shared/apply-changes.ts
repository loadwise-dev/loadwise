import assert from 'node:assert/strict';
import type { FixChange } from '../../lib/shared/types.js';

/**
 * The source of one file after its reported changes, which must fit exactly where the report says. It says what a report
 * proposes; whether the command writes it safely is tested with the command itself.
 */
export function applyChanges(source: string, changes: readonly FixChange[]): string {
  const lineEnd = source.includes('\r\n') ? '\r\n' : '\n';
  const lines = source.split(lineEnd);
  const lastFirst = [...changes].sort((left, right) => right.line - left.line);
  let rowsBelowStart = lines.length;
  for (const change of lastFirst) {
    const before = change.before.split('\n');
    const start = change.line - 1;
    assert.ok(start + before.length <= rowsBelowStart, 'overlapping changes at line ' + change.line);
    assert.deepEqual(lines.slice(start, start + before.length), before, 'the code at line ' + change.line);
    lines.splice(start, before.length, ...change.after.split('\n'));
    rowsBelowStart = start;
  }
  return lines.join(lineEnd);
}
