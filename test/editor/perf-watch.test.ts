import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { editorEnvironment } from '../../lib/editor/editor-launcher.js';
import { startPerfWatch } from '../../lib/editor/perf-watch.js';
import type { Finding } from '../../lib/shared/types.js';
import { tempProject } from '../shared/temp-project.js';

test('watcher reports split across output chunks arrive whole and in order', async (context) => {
  const watcher = [
    'process.stdout.write(\'{"findings":[\');',
    'setImmediate(() => {',
    '  process.stdout.write(\'{"ruleId":"first","message":"m"}]}\\n{"findings":[]}\\n{"findings"\');',
    '  setImmediate(() => process.stdout.write(\':[{"ruleId":"last","message":"m"}]}\\n\'));',
    '});',
    'setInterval(() => {}, 1 << 30);',
  ].join('\n');
  const directory = tempProject(context, { 'watcher.cjs': watcher });
  const reports: string[][] = [];
  const done = Promise.withResolvers<void>();
  const handle = startPerfWatch({
    script: path.join(directory, 'watcher.cjs'),
    project: 'tsconfig.json',
    cwd: directory,
    env: process.env,
    security: false,
    onFindings(findings: Finding[]) {
      reports.push(findings.map(({ ruleId }) => ruleId));
      if (reports.length === 3) done.resolve();
    },
    onError: (error) => done.reject(error),
    onExit: (error) => done.reject(error),
  });
  try {
    await done.promise;
  } finally {
    handle.stop();
  }
  assert.deepEqual(reports, [['first'], [], ['last']]);
});

test('a watcher rejects malformed entries and can recover with an older report without security', async (context) => {
  const outputs = [
    { findings: [null] },
    { findings: [], security: {} },
    { findings: [], security: { findings: [{ ruleId: 'missing-message' }] } },
    { findings: [] },
  ];
  const watcher = [
    `for (const report of ${JSON.stringify(outputs)}) console.log(JSON.stringify(report));`,
    'setInterval(() => {}, 1 << 30);',
  ].join('\n');
  const directory = tempProject(context, { 'watcher.cjs': watcher });
  const errors: string[] = [];
  const done = Promise.withResolvers<void>();
  const handle = startPerfWatch({
    script: path.join(directory, 'watcher.cjs'),
    project: 'tsconfig.json',
    cwd: directory,
    env: process.env,
    security: true,
    onFindings: () => done.resolve(),
    onError(error, unavailable) {
      if (!unavailable) done.reject(error);
      errors.push(error.message);
    },
    onExit: (error) => done.reject(error),
  });
  try {
    await done.promise;
    assert.deepEqual(errors, Array(3).fill('Watch mode returned an invalid findings report.'));
  } finally {
    handle.stop();
  }
});

test('editor CLI commands run without the connection string only perf db may read', (context) => {
  const previous = process.env.DATABASE_URL;
  context.after(() => {
    if (previous === undefined) delete process.env.DATABASE_URL;
    else process.env.DATABASE_URL = previous;
  });
  process.env.DATABASE_URL = 'postgres://fixture.invalid/loadwise';
  const environment = editorEnvironment();
  assert.equal(environment.DATABASE_URL, undefined);
  assert.equal(environment.PATH ?? environment.Path, process.env.PATH ?? process.env.Path);
});
