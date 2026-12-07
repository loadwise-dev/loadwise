import assert from 'node:assert/strict';
import test from 'node:test';
import { failingTests, failureSummary } from './stress-failures.mjs';

const failedRun = [
  '✔ a passing test (1.2ms)',
  '✖ two slow checks leave time for feedback (3258.6ms)',
  '\u001b[31m✖ failing tests:\u001b[39m',
  '',
  'test at dist\\test\\agent-hooks\\edit-hook.test.js:301:1',
  '✖ two slow checks leave time for feedback (3258.6ms)',
  '  AssertionError [ERR_ASSERTION]: The input did not match',
  '      at TestContext.<anonymous> (file:///D:/a/dist/test/agent-hooks/edit-hook.test.js:317:12)',
  '',
  'test at dist/test/editor/language-server.test.js:840:1',
  '✖ watched files refresh diagnostics (20000.1ms)',
].join('\r\n');

test('reads the failing tests from the spec reporter summary', () => {
  assert.deepEqual(failingTests(failedRun), [
    'dist/test/agent-hooks/edit-hook.test.js › two slow checks leave time for feedback',
    'dist/test/editor/language-server.test.js › watched files refresh diagnostics',
  ]);
});

test('a passing run has no failing tests', () => {
  assert.deepEqual(failingTests('✔ a passing test (1.2ms)\nℹ fail 0\n'), []);
});

test('the summary counts the repeated runs each test failed in', () => {
  assert.deepEqual(failureSummary([failedRun, 'ℹ fail 0\n']), [
    '- `dist/test/agent-hooks/edit-hook.test.js › two slow checks leave time for feedback` (failed in 1 of 2 runs)',
    '- `dist/test/editor/language-server.test.js › watched files refresh diagnostics` (failed in 1 of 2 runs)',
  ]);
});
