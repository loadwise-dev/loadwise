import assert from 'node:assert/strict';
import test from 'node:test';
import { fixOptions } from '../../lib/shared/fix.js';

test('fix selection normalizes names and keeps review opt-in for --yes', () => {
  const automatic = fixOptions(['--yes', 'performance', 'security']);
  assert.deepEqual(automatic.selected, ['perf', 'sec']);
  assert.equal(automatic.includeReview, false);
  assert.equal(automatic.dryRun, false);

  const all = fixOptions(['--all', 'maintainability,security']);
  assert.deepEqual(all.selected, ['maint', 'sec']);
  assert.equal(all.includeReview, true);
  assert.equal(all.dryRun, false);

  const selected = fixOptions(['--only', 'perf,sec', '--id', 'selected', '--id', 'selected']);
  assert.deepEqual(selected.ids, new Set(['selected']));
  assert.equal(selected.includeReview, true);
});

test('fix rejects invalid checker operands even when another checker is valid', () => {
  for (const invalid of ['1', '3', 'perf,,sec', 'spelling-error']) {
    const rejectedName = invalid === 'perf,,sec' ? '' : invalid;
    assert.throws(() => fixOptions(['--all', 'performance', invalid]), {
      message: `Invalid checker "${rejectedName}". Choose performance, reliability, maintainability, security, or accessibility.`,
    });
  }
});

test('fix rejects blank rule IDs and conflicting handoff flags', () => {
  for (const rule of ['', '  ', 'array-repeated-membership,']) {
    assert.throws(() => fixOptions(['--apply', '--only', 'perf', `--rule=${rule}`]), /nonempty rule ID/);
  }
  assert.throws(() => fixOptions(['--apply', '--handoff']), /--handoff is read-only/);
});

test('fix --review refuses a preview, which would save no report', () => {
  for (const preview of [['--review'], ['--review', '--dry-run'], ['--review', '--apply', '--dry-run']]) {
    assert.throws(() => fixOptions(preview), /--review saves an applied fix report/);
  }
  assert.equal(fixOptions(['--review', '--apply']).requestReview, true);
  assert.equal(fixOptions(['--review', '--id', 'selected']).requestReview, true);
});
