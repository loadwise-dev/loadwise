import assert from 'node:assert/strict';
import { test } from 'node:test';
import { userSetHeapLimit } from '../../lib/shared/system/heap-limit.js';

test('an explicit percentage heap limit takes precedence', () => {
  assert.equal(userSetHeapLimit('', ['--max-old-space-size']), false);
  assert.equal(userSetHeapLimit('--max-old-space-size-percentage=35', []), true);
  assert.equal(userSetHeapLimit('', ['--max-old-space-size-percentage', '35.5']), true);
  assert.equal(userSetHeapLimit('--max-old-space-size-percentage-other=35', []), false);
});
