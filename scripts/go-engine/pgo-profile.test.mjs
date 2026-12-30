import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import fs from 'node:fs';
import path from 'node:path';
import { PassThrough } from 'node:stream';
import test from 'node:test';
import { checkRuleSamples, profilingSources, waitForProfiles, waitForScan } from './pgo-profile.mjs';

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
