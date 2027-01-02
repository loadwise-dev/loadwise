import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import { PassThrough } from 'node:stream';
import test from 'node:test';
import { scan } from '../../lib/shared/node-scan.js';

test('a failed Git process leaves a scan incomplete while an invalid Git scope rejects the input', async (context) => {
  context.mock.method(childProcess, 'spawn', () => {
    const child = Object.assign(new EventEmitter(), { stdout: new PassThrough(), stderr: new PassThrough() });
    queueMicrotask(() => child.emit('close', 2, null));
    return child;
  });
  const error = Object.assign(new Error('Git could not start'), { code: 'EAGAIN' });
  const git = context.mock.method(childProcess, 'spawnSync', () => ({ status: null, error }));
  syncBuiltinESMExports();
  try {
    for (const scope of [{ staged: true }, { changedSince: 'HEAD' }, { uncommitted: true }]) {
      const result = await scan(scope);
      assert.equal(result.status, 'incomplete');
      assert.equal(result.exitCode, 2);
      assert.equal(result.report, null);
      assert.match(result.notes, /Git could not start/);
    }
    git.mock.restore();
    context.mock.method(childProcess, 'spawnSync', () => ({ status: 128, stderr: 'fatal: not a git repository' }));
    syncBuiltinESMExports();
    const invalid = await scan({ staged: true });
    assert.equal(invalid.status, 'invalid-input');
    assert.match(invalid.notes, /requires a Git repository/);
  } finally {
    context.mock.restoreAll();
    syncBuiltinESMExports();
  }
});
