import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';

test('the earlier-file split benchmark isolates the fix that breaks an earlier file', () => {
  const run = spawnSync(
    process.execPath,
    [packagePath('bench/fix-verification.mjs'), '--scenario', 'earlier-file-error'],
    { encoding: 'utf8', timeout: 90_000, windowsHide: true },
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  // The benchmark itself fails when another fix than the breaking one is refused.
  const { behavior } = JSON.parse(run.stdout);
  assert.deepEqual(
    behavior.refusals.map(({ id }: { id: string }) => id),
    ['break-route'],
  );
});
