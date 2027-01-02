import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { PassThrough } from 'node:stream';
import test from 'node:test';
import {
  checkRuleSamples,
  freshProfiles,
  profilingSources,
  waitForProfiles,
  waitForScan,
  withProfileWork,
} from './pgo-profile.mjs';

function profileFixture(context) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'pgo-test-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  context.mock.method(os, 'tmpdir', () => root);
  return root;
}

test('only the successful automatic work folder is removed after merging', async (context) => {
  const root = profileFixture(context);
  const sibling = fs.mkdtempSync(path.join(root, 'loadwise-pgo-'));
  const output = path.join(root, 'merged.pgo');
  let automatic;
  await withProfileWork(undefined, async (work) => {
    automatic = work;
    const profiles = freshProfiles(work);
    fs.writeFileSync(path.join(profiles, 'run.start'), '');
    await Promise.resolve();
    fs.writeFileSync(path.join(profiles, 'run.pprof'), 'profile');
    waitForProfiles(profiles);
    fs.writeFileSync(output, 'merged');
    return output;
  });
  assert.equal(fs.existsSync(automatic), false);
  assert.equal(fs.existsSync(sibling), true);
  assert.equal(fs.readFileSync(output, 'utf8'), 'merged');
});

test('a locked temporary file does not invalidate an already merged profile', async (context) => {
  const root = profileFixture(context);
  const output = path.join(root, 'merged.pgo');
  const warning = context.mock.method(console, 'warn', () => {});
  const removal = context.mock.method(fs, 'rmSync', () => {
    throw new Error('file is busy');
  });
  try {
    const merged = await withProfileWork(undefined, async () => {
      fs.writeFileSync(output, 'merged');
      return output;
    });
    assert.equal(merged, output);
    assert.equal(fs.readFileSync(merged, 'utf8'), 'merged');
    assert.match(warning.mock.calls[0].arguments[0], /file is busy/);
  } finally {
    removal.mock.restore();
  }
});

test('a replacement at the automatic work path is left alone', async (context) => {
  const root = profileFixture(context);
  let replacement;
  await withProfileWork(undefined, async (work) => {
    fs.renameSync(work, path.join(root, 'moved'));
    fs.mkdirSync(work);
    replacement = path.join(work, 'unrelated');
    fs.writeFileSync(replacement, 'keep');
    const output = path.join(root, 'merged.pgo');
    fs.writeFileSync(output, 'merged');
    return output;
  });
  assert.equal(fs.readFileSync(replacement, 'utf8'), 'keep');
});

test('a failed merge preserves the automatic work folder', async (context) => {
  profileFixture(context);
  let partial;
  await assert.rejects(
    withProfileWork(undefined, async (work) => {
      partial = path.join(freshProfiles(work), 'run.partial');
      fs.writeFileSync(partial, 'diagnostic');
      throw new Error('merge failed');
    }),
    /merge failed/,
  );
  assert.equal(fs.readFileSync(partial, 'utf8'), 'diagnostic');
});

test('a merged output inside automatic work survives', async (context) => {
  profileFixture(context);
  const output = await withProfileWork(undefined, async (work) => {
    const file = path.join(work, 'merged.pgo');
    fs.writeFileSync(file, 'merged');
    return file;
  });
  assert.equal(fs.readFileSync(output, 'utf8'), 'merged');
});

test('explicit work isolates the binary, overlay and profiles on every run', async (context) => {
  const root = profileFixture(context);
  const requested = fs.mkdtempSync(path.join(root, 'loadwise-pgo-'));
  const previous = path.join(freshProfiles(requested), 'earlier.pprof');
  fs.writeFileSync(previous, 'earlier');
  const overlay = path.join(requested, 'overlay');
  fs.writeFileSync(overlay, 'existing overlay');
  let current;
  await withProfileWork(requested, async (work) => {
    assert.equal(path.dirname(work), path.resolve(requested));
    assert.deepEqual(fs.readdirSync(work), []);
    fs.mkdirSync(path.join(work, 'overlay'));
    const profiles = freshProfiles(work);
    assert.deepEqual(fs.readdirSync(profiles), []);
    current = path.join(profiles, 'run.pprof');
    fs.writeFileSync(current, 'current');
    const output = path.join(root, 'merged.pgo');
    fs.writeFileSync(output, 'current');
    return output;
  });
  await withProfileWork(requested, async (work) => {
    assert.equal(path.dirname(work), path.resolve(requested));
    assert.deepEqual(fs.readdirSync(work), []);
    return current;
  });
  assert.equal(fs.readFileSync(overlay, 'utf8'), 'existing overlay');
  assert.equal(fs.readFileSync(previous, 'utf8'), 'earlier');
  assert.equal(fs.readFileSync(current, 'utf8'), 'current');
});

test('rule budgets require complete samples and tolerate a single noisy run', () => {
  const sample = '100000 ns/op 200000 B/op 2000 allocs/op';
  const report = ['SwallowedSubmit', 'UnprovenClick', 'StrayConsole']
    .map((rule) => `Benchmark${rule}File-4  100  ${sample}\r\n`.repeat(3))
    .join('');
  assert.throws(() => checkRuleSamples(report.split('BenchmarkStrayConsole')[0]), /samples for StrayConsole/);
  for (const [metric, noisy] of [
    ['ms', sample.replace('100000 ns', '100000000 ns')],
    ['bytes', sample.replace('200000 B', '1000000 B')],
    ['allocations', sample.replace('2000 allocs', '12000 allocs')],
  ]) {
    const once = report.replace(sample, noisy);
    checkRuleSamples(once);
    assert.throws(() => checkRuleSamples(once.replace(sample, noisy)), new RegExp('median ' + metric));
  }
});

test('the profiling overlay flushes explicit exits in each engine command', () => {
  const directory = path.resolve(import.meta.dirname, '../../engine/cmd/loadwise-engine');
  const overlay = profilingSources(directory);
  assert.match(overlay.get('main.go'), /^func loadwiseMain\(\) \{$/m);
  for (const name of fs.readdirSync(directory)) {
    if (!name.endsWith('.go') || name.endsWith('_test.go')) {
      assert.ok(!overlay.has(name));
      continue;
    }
    const original = fs.readFileSync(path.join(directory, name), 'utf8');
    const patched = overlay.get(name) ?? original;
    assert.doesNotMatch(patched, /\bos\.Exit\(/, name);
    assert.equal(
      patched.match(/pgoExit\(os\.Exit, /g)?.length ?? 0,
      original.match(/\bos\.Exit\(/g)?.length ?? 0,
      name,
    );
  }
});

test('profiling disables the early exit notice before the engine takes the launcher stream', () => {
  const directory = path.resolve(import.meta.dirname, '../../engine/cmd/loadwise-engine');
  const wrapper = profilingSources(directory).get('pgo_main.go');
  const disable = wrapper.indexOf('os.Unsetenv(exitNoticeVariable)');
  assert.ok(disable > wrapper.indexOf('loadwiseMain()'));
  assert.ok(disable < wrapper.lastIndexOf('loadwiseMain()'));
});

test('a retained unique start marker owns each partial and finished filename', () => {
  const directory = path.resolve(import.meta.dirname, '../../engine/cmd/loadwise-engine');
  const wrapper = profilingSources(directory).get('pgo_main.go');
  assert.match(wrapper, /os\.CreateTemp\(directory, strconv\.Itoa\(os\.Getpid\(\)\)\+"-\*\.start"\)/);
  assert.match(wrapper, /strings\.TrimSuffix\(marker\.Name\(\), "\.start"\)/);
  assert.match(wrapper, /os\.Rename\(name\+"\.partial", name\+"\.pprof"\)/);
});

test('one finished profile cannot stand in for another start with the same PID', (context) => {
  const names = ['42-123.start', '42-123.pprof', '42-456.start', '42-456.partial'];
  context.mock.method(fs, 'readdirSync', () => names);
  let time = 0;
  context.mock.method(Date, 'now', () => (time += 120_000));
  assert.throws(() => waitForProfiles('profiles'), /1 engine process.*left no profile/);
  names.push('42-456.pprof');
  waitForProfiles('profiles');
});

test('training accepts threshold exits and rejects incomplete or interrupted checks', async () => {
  for (const code of [0, 1, 2, 3, null]) {
    const scan = new EventEmitter();
    scan.stderr = new PassThrough();
    const completion = waitForScan(scan, 'example');
    scan.stderr.end('test note');
    scan.emit('close', code);
    if (code === 0 || code === 1) await completion;
    else await assert.rejects(completion, /example exited with .*: test note/);
  }
});
