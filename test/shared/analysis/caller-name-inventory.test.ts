import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { assertLinearTime } from '../linear-time.js';
import { callerNames } from '../../../lib/shared/analysis/caller-name-inventory.js';

test('call inventory skips long non-calls and keeps full generic and optional call names', () => {
  const identifier = 'item2'.repeat(10_000);
  const text = `${identifier}; obj.$read2?.(key); _load<T>(); obj.$read2(key);`;
  const source = ts.createSourceFile('inventory.ts', text, ts.ScriptTarget.Latest);
  assert.deepEqual([...callerNames(source)], ['$read2', '_load']);
});

test('caller inventory scales linearly on long identifiers without calls', () => {
  const input = (size: number) => ts.createSourceFile('inventory.ts', 'item2'.repeat(size), ts.ScriptTarget.Latest);
  const small = input(25_000);
  const full = input(100_000);
  assertLinearTime((scale) => callerNames(scale === 1 ? full : small), 'caller inventory');
});
