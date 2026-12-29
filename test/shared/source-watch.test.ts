import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { EventEmitter } from 'node:events';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import { PassThrough } from 'node:stream';
import test, { type TestContext } from 'node:test';
import { loadSettings } from '../../lib/shared/config.js';
import { watchSource } from '../../lib/shared/source-watch.js';
import type { SourceScanValues } from '../../lib/performance/types/source-scan-values.js';
import { tempProject } from './temp-project.js';
import { until } from '../editor/lsp-client.js';

async function startSourceWatch(context: TestContext, root: string, schema?: string) {
  const launch = context.mock.method(childProcess, 'spawn', () => {
    const engine = Object.assign(new EventEmitter(), {
      pid: 2 ** 30,
      stdin: new PassThrough(),
      stdout: new PassThrough(),
    });
    queueMicrotask(() => engine.emit('close', 2, null));
    return engine;
  });
  syncBuiltinESMExports();
  context.after(() => {
    launch.mock.restore();
    syncBuiltinESMExports();
  });
  type Poll = (current: fs.Stats, previous: fs.Stats) => void;
  const polls = new Map<string, Poll>();
  context.mock.method(fs, 'watch', () => Object.assign(new EventEmitter(), { close() {} }));
  context.mock.method(fs, 'watchFile', (file: string, _options: unknown, poll: Poll) => polls.set(file, poll));
  context.mock.method(fs, 'unwatchFile', (file: string) => polls.delete(file));
  const existing = new Set(process.rawListeners('SIGTERM'));
  const project = path.join(root, 'tsconfig.json');
  const values: SourceScanValues = {
    project,
    schema,
    json: true,
    workspace: [],
    'fail-on': 'contract',
    'include-contextual': false,
    ignore: [],
    only: [],
    projectDirectory: root,
    settings: loadSettings({ directory: root }),
  };
  const args = ['--watch', '--json', '-p', project];
  if (schema) args.push('--schema', schema);
  const stopped = watchSource('perf', args, values, undefined);
  await until(() => launch.mock.callCount() === 1, 'the engine scan');
  const close = process.rawListeners('SIGTERM').find((listener) => !existing.has(listener));
  assert.ok(close);
  const stop = () => {
    close.call(process, 'SIGTERM');
    return stopped;
  };
  context.after(async () => {
    await stop();
  });
  async function save(file: string, contents: string) {
    const poll = polls.get(file);
    assert.ok(poll, 'Missing watch for ' + file);
    const scans = launch.mock.callCount();
    fs.writeFileSync(file, contents);
    const stats = fs.statSync(file);
    poll(stats, stats);
    await until(() => launch.mock.callCount() > scans, 'a scan after editing ' + file);
  }
  return { polls, save, stop };
}

test('watchSource tracks an external schema and propagates a non-zero exit code', async (context) => {
  const root = tempProject(context, { 'tsconfig.json': '{}' });
  const schema = path.join(tempProject(context), 'snapshot.json');
  const watch = await startSourceWatch(context, root, path.relative(process.cwd(), schema));
  await watch.save(schema, '{}');
  assert.equal(await watch.stop(), 2);
  assert.equal(watch.polls.size, 0);
});

test('watchSource keeps the last valid settings chain and follows only the current broken parent', async (context) => {
  const root = tempProject(context, {
    'project/tsconfig.json': '{}',
    'project/loadwise.config.json': '{"extends":"../valid.json"}',
    'valid.json': '{}',
  });
  const project = path.join(root, 'project');
  const settings = path.join(project, 'loadwise.config.json');
  const valid = path.join(root, 'valid.json');
  const missing = path.join(root, 'missing.json');
  const replacement = path.join(root, 'replacement.json');
  const watch = await startSourceWatch(context, project);
  await watch.save(settings, '{"extends":"../missing.json"}');
  assert.ok(watch.polls.has(valid) && watch.polls.has(missing));
  await watch.save(settings, '{"extends":"../replacement.json"}');
  assert.ok(watch.polls.has(valid) && !watch.polls.has(missing));
  await watch.save(replacement, '{}');
  assert.ok(watch.polls.has(replacement) && !watch.polls.has(valid));
});
