import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import { PassThrough } from 'node:stream';
import test from 'node:test';
import { loadSettings } from '../../lib/shared/config.js';
import { watchSource } from '../../lib/shared/source-watch.js';
import type { SourceScanValues } from '../../lib/performance/types/source-scan-values.js';
import { tempProject } from './temp-project.js';
import { until } from '../editor/lsp-client.js';

test('watchSource propagates a non-zero exit code from watchCheck', async (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] }),
  });
  const engine = Object.assign(new EventEmitter(), {
    pid: 2 ** 30,
    stdin: new PassThrough(),
    stdout: new PassThrough(),
  });
  const launch = context.mock.method(childProcess, 'spawn', () => engine);
  syncBuiltinESMExports();
  context.after(() => {
    launch.mock.restore();
    syncBuiltinESMExports();
  });
  const existing = new Set(process.rawListeners('SIGTERM'));
  const values: SourceScanValues = {
    project: path.join(root, 'tsconfig.json'),
    workspace: [],
    'fail-on': 'contract',
    'include-contextual': false,
    ignore: [],
    only: [],
    projectDirectory: root,
    settings: loadSettings({ directory: root }),
  };
  const stopped = watchSource('rel', ['--watch', '-p', 'tsconfig.json'], values, undefined);
  await until(() => launch.mock.callCount() === 1, 'the engine scan');
  const close = process.rawListeners('SIGTERM').find((listener) => !existing.has(listener));
  assert.ok(close);
  engine.emit('close', 2, null);
  await new Promise<void>((resolve) => setImmediate(resolve));
  close.call(process, 'SIGTERM');
  assert.equal(await stopped, 2);
});
