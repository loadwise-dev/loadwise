import assert from 'node:assert/strict';
import test from 'node:test';
import { errorMessage } from '../../../lib/performance/cli/cli-arguments.js';
import { isRecord } from '../../../lib/shared/system/is-record.js';

test('configuration records exclude arrays and null, including nested values', () => {
  assert.equal(isRecord({ config: [] }), true);
  assert.equal(isRecord(Object.create(null)), true);
  for (const value of [null, undefined, [], 'text', 0]) assert.equal(isRecord(value), false);
});

test('the performance CLI preserves error messages and stringifies other thrown values', () => {
  assert.equal(errorMessage(new Error('problem')), 'problem');
  assert.equal(errorMessage(null), 'null');
  assert.equal(errorMessage('broken input'), 'broken input');
  assert.equal(errorMessage(2), '2');
  assert.equal(errorMessage({ message: 'not an exception' }), '[object Object]');
});
