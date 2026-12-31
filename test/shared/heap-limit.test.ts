import assert from 'node:assert/strict';
import os from 'node:os';
import { test } from 'node:test';
import { recommendedHeapMegabytes, userSetHeapLimit } from '../../lib/shared/system/heap-limit.js';

const bytesPerGigabyte = 1024 ** 3;

test('heap increases fit a constrained process even on a large host', (context) => {
  context.mock.method(os, 'totalmem', () => 64 * bytesPerGigabyte);
  const limit = context.mock.method(process, 'constrainedMemory', () => 2 * bytesPerGigabyte);
  assert.equal(recommendedHeapMegabytes(undefined, 1024), Math.floor(2 * 1024 * 0.6));
  assert.equal(recommendedHeapMegabytes(undefined, 2048), 2048);
  limit.mock.restore();
  context.mock.method(process, 'constrainedMemory', () => 0);
  assert.equal(recommendedHeapMegabytes(undefined, 1024), 16384);
});

test('an explicit percentage heap limit takes precedence', () => {
  assert.equal(userSetHeapLimit('', ['--max-old-space-size']), false);
  assert.equal(userSetHeapLimit('--max-old-space-size-percentage=35', []), true);
  assert.equal(userSetHeapLimit('', ['--max-old-space-size-percentage', '35.5']), true);
  assert.equal(userSetHeapLimit('--max-old-space-size-percentage-other=35', []), false);
});
