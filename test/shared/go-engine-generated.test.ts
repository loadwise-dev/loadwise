import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';

const generators = ['scripts/go-engine/finish-data.mjs', 'engine/internal/plan/lwconfig/gen_registry.mjs'];

test('the tables the Go engine embeds are what their generators write', () => {
  for (const generator of generators) {
    const result = spawnSync(process.execPath, [generator, '--check'], {
      cwd: packagePath(),
      encoding: 'utf8',
      windowsHide: true,
      timeout: 120_000,
    });
    assert.equal(result.status, 0, result.stderr);
  }
});
