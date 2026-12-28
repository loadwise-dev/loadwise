import assert from 'node:assert/strict';
import test from 'node:test';
import { parseCheckArgs } from '../../lib/shared/check-args.js';
import { isExpectedCliError } from '../../lib/shared/system/sentry.js';
import { tempDirectory } from './temp-project.js';

test('extra directories are usage errors and -- ends flag processing', () => {
  assert.throws(() => parseCheckArgs(['one', 'two']), isExpectedCliError);
  assert.throws(() => parseCheckArgs(['--fix']), /check never changes/);
  assert.throws(() => parseCheckArgs(['one', '--', '--fix']), /check accepts at most one directory/);
});

test('check selection normalizes checker names and keeps report order', (context) => {
  const directory = tempDirectory(context, 'loadwise-check-selection-');
  const keys = (...args: string[]) =>
    parseCheckArgs([directory, '--json', ...args]).selected.map(({ jsonKey }) => jsonKey);

  assert.deepEqual(keys('--only', 'maint'), ['maintainability']);
  assert.deepEqual(keys('--only', 'maint,performance,maintainability'), ['performance', 'maintainability']);
  assert.deepEqual(keys('--only', 'rel'), ['reliability']);
  assert.deepEqual(keys('--only', 'sec'), ['security']);
  for (const [short, long] of [
    ['perf', 'performance'],
    ['rel', 'reliability'],
    ['maint', 'maintainability'],
    ['sec', 'security'],
    ['a11y', 'accessibility'],
  ]) {
    assert.deepEqual(keys('--only', short, '--ignore', 'floating-promise'), [long]);
    assert.deepEqual(keys('--only', long, '--ignore', 'floating-promise'), [long]);
  }
  assert.deepEqual(keys('--skip', 'performance'), ['reliability', 'maintainability', 'security', 'accessibility']);
  assert.deepEqual(keys('--skip', 'sec'), ['performance', 'reliability', 'maintainability', 'accessibility']);
});

test('check rejects conflicting and empty checker selections', (context) => {
  const directory = tempDirectory(context, 'loadwise-check-selection-');
  assert.throws(
    () => parseCheckArgs([directory, '--only', 'perf,lint']),
    /Unknown --only name "lint"; use perf, rel, maint, sec, a11y\./,
  );
  assert.throws(
    () => parseCheckArgs([directory, '--only', 'perf', '--skip', 'maint']),
    /Choose either --only or --skip\./,
  );
  assert.throws(
    () => parseCheckArgs([directory, '--skip', 'perf,rel,maint,sec,a11y']),
    /--skip leaves nothing to check\./,
  );
});
