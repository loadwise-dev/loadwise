import { test } from 'node:test';
import assert from 'node:assert/strict';
import { hasStackTrace, isPlaceholder } from '../../scripts/smoke-output-text.js';

test('placeholders are angle groups or the finding id', () => {
  assert.equal(isPlaceholder('<file>'), true);
  assert.equal(isPlaceholder('a<b<c>'), true);
  assert.equal(isPlaceholder('FINDING_ID'), true);
  assert.equal(isPlaceholder('<>'), false);
  assert.equal(isPlaceholder('a<b'), false);
  assert.equal(isPlaceholder('<'.repeat(100_000)), false);
});

test('stack traces are indented frames with a location, or node internals', () => {
  assert.equal(hasStackTrace('Error: x\n    at run (/a/b.js:1:2)\n'), true);
  assert.equal(hasStackTrace('\nat run (/a/b.js:1:2)'), true);
  assert.equal(hasStackTrace('at run (/a/b.js:1:2)'), false);
  assert.equal(hasStackTrace('    at run (/a/b.js:1)'), false);
  assert.equal(hasStackTrace('    at (:1:2)'), false);
  assert.equal(hasStackTrace('ran at node:internal/x'), true);
  assert.equal(hasStackTrace(' '.repeat(100_000) + 'x'), false);
});
