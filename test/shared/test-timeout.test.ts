import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  defaultTestTimeoutMilliseconds,
  testTimeoutVariable,
  withDefaultTestTimeout,
} from '../../scripts/test-timeout.js';

test('a default per-test timeout is added when the caller gave none', () => {
  assert.deepEqual(withDefaultTestTimeout(['--test-reporter', 'tap'], {}), [
    `--test-timeout=${defaultTestTimeoutMilliseconds}`,
    '--test-reporter',
    'tap',
  ]);
});

test('the environment variable overrides the default', () => {
  assert.deepEqual(withDefaultTestTimeout([], { [testTimeoutVariable]: '5000' }), ['--test-timeout=5000']);
});

test('a caller-supplied timeout is kept in both spellings', () => {
  const separate = ['--test-timeout', '100'];
  assert.deepEqual(withDefaultTestTimeout(separate, { [testTimeoutVariable]: '5000' }), separate);
  assert.deepEqual(withDefaultTestTimeout(['--test-timeout=100'], {}), ['--test-timeout=100']);
});

test('an invalid environment override is rejected', () => {
  for (const value of ['0', '-5', '1.5', 'soon']) {
    assert.throws(() => withDefaultTestTimeout([], { [testTimeoutVariable]: value }), /whole number of milliseconds/);
  }
});
