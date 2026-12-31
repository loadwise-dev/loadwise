import assert from 'node:assert/strict';
import test from 'node:test';
import { isRecord } from '../../../lib/shared/system/is-record.js';

test('configuration records exclude arrays and null, including nested values', () => {
  assert.equal(isRecord({ config: [] }), true);
  assert.equal(isRecord(Object.create(null)), true);
  for (const value of [null, undefined, [], 'text', 0]) assert.equal(isRecord(value), false);
});
