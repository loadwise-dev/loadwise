import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { cachedRun } from '../../../lib/shared/analysis/scan-cache.js';
import { rulePackFingerprint } from '../../../lib/shared/reporting/rule-pack-fingerprint.js';
import { tempProject } from '../temp-project.js';

function engineFixture(context: TestContext) {
  const project = tempProject(context, { 'index.ts': 'export const value = 1;' });
  execFileSync('git', ['init', '-q'], { cwd: project, windowsHide: true });
  const cacheRoot = tempProject(context);
  const binary = path.join(cacheRoot, 'engine');
  const variables = ['LOADWISE_NO_CACHE', 'LOADWISE_SCAN_CACHE_ROOT', 'LOADWISE_ENGINE', 'LOADWISE_ENGINE_BINARY'];
  const original = variables.map((name) => [name, process.env[name]] as const);
  context.after(() => {
    for (const [name, value] of original) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
  });
  process.env.LOADWISE_NO_CACHE = '0';
  process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
  process.env.LOADWISE_ENGINE_BINARY = binary;
  delete process.env.LOADWISE_ENGINE;
  let executions = 0;
  const scan = (...flags: string[]) =>
    cachedRun(['perf', '--json', ...flags], project, async () => ({
      code: 0,
      stdout: String(++executions),
      stderr: '',
    }));
  fs.writeFileSync(binary, 'version 1', { mode: 0o755 });
  return { project, binary, scan };
}

for (const flags of [[], ['--engine', 'go'], ['--engine=go']]) {
  const selection = flags.join(' ') || 'LOADWISE_ENGINE';
  test(`cached reports follow the Go executable selected by ${selection}`, async (context) => {
    const { project, binary, scan } = engineFixture(context);
    if (flags.length) process.env.LOADWISE_ENGINE_BINARY = path.relative(project, binary);
    else process.env.LOADWISE_ENGINE = 'go';
    const first = await scan(...flags);
    assert.deepEqual(await scan(...flags), first);

    const originalTime = fs.statSync(binary).mtime;
    fs.writeFileSync(binary, 'version 2');
    fs.utimesSync(binary, originalTime, originalTime);
    const rebuilt = await scan(...flags);
    assert.notDeepEqual(rebuilt, first);
    assert.deepEqual(await scan(...flags), rebuilt);
  });
}

test('removing the Go binary bypasses its cache and leaves JavaScript reports intact', async (context) => {
  const { binary, scan } = engineFixture(context);
  process.env.LOADWISE_ENGINE = 'js';
  const javascript = await scan();
  process.env.LOADWISE_ENGINE = 'go';
  const go = await scan();
  assert.notDeepEqual(go, javascript);
  fs.unlinkSync(binary);
  const missing = await scan();
  assert.notDeepEqual(missing, go);
  assert.notDeepEqual(await scan(), missing);
  process.env.LOADWISE_ENGINE = 'js';
  assert.deepEqual(await scan(), javascript);
});

test('a Go binary replaced during a scan cannot seed a report for the earlier binary', async (context) => {
  const { project, binary } = engineFixture(context);
  process.env.LOADWISE_ENGINE = 'go';
  const args = ['rel', '--json'];
  await cachedRun(args, project, async () => {
    fs.writeFileSync(binary, 'version 2');
    return { code: 0, stdout: 'new', stderr: '' };
  });
  fs.writeFileSync(binary, 'version 1');
  const restored = await cachedRun(args, project, async () => ({ code: 0, stdout: 'original', stderr: '' }));
  assert.equal(restored.stdout, 'original');
});

test('a new repository above a nested project invalidates cached root discovery', async (context) => {
  engineFixture(context);
  const parent = tempProject(context, { 'inner/index.ts': 'export const value = 1;' });
  const inner = path.join(parent, 'inner');
  execFileSync('git', ['init', '-q'], { cwd: inner, windowsHide: true });
  const marker = path.join(parent, '.git');
  let executions = 0;
  const scan = () =>
    cachedRun(['maint', '--engine', 'go', '--json'], inner, async (recordFingerprint, watch) => {
      recordFingerprint?.(rulePackFingerprint(undefined));
      assert.ok(watch);
      assert.equal(watch.keyedFiles.includes(marker), !fs.existsSync(marker));
      return { code: 0, stdout: String(++executions), stderr: '' };
    });
  const initial = await scan();
  assert.deepEqual(await scan(), initial);
  execFileSync('git', ['init', '-q'], { cwd: parent, windowsHide: true });
  const nested = await scan();
  assert.notDeepEqual(nested, initial);
  assert.deepEqual(await scan(), nested);
});

test('an explicit JavaScript or native choice overrides the inherited Go engine', async (context) => {
  const { binary, scan } = engineFixture(context);
  process.env.LOADWISE_ENGINE = 'go';
  fs.unlinkSync(binary);
  for (const flags of [['--engine', 'js'], ['--native']]) {
    const report = await scan(...flags);
    assert.deepEqual(await scan(...flags), report);
  }
});
