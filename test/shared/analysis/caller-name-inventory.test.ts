import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { callerNames } from '../../../lib/shared/analysis/caller-name-inventory.js';

test('call inventory skips long non-calls and keeps full generic and optional call names', () => {
  const identifier = 'item2'.repeat(10_000);
  const text = `${identifier}; obj.$read2?.(key); _load<T>(); obj.$read2(key);`;
  const source = ts.createSourceFile('inventory.ts', text, ts.ScriptTarget.Latest);
  assert.deepEqual([...callerNames(source)], ['$read2', '_load']);
});
