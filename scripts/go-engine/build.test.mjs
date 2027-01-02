import assert from 'node:assert/strict';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { buildOptions } from './build.mjs';
import { binaryPath, releaseTargets } from './common.mjs';

test('plain and release builds keep distinct output targets', () => {
  const local = buildOptions([]);
  assert.deepEqual(local.targets, [{ platform: process.platform, arch: process.arch }]);
  assert.equal(local.output, undefined);
  assert.equal(local.required, false);
  assert.equal(local.pgo, true);

  const all = buildOptions(['--require', '--all']);
  assert.equal(all.required, true);
  assert.deepEqual(all.targets, releaseTargets);
  for (const target of releaseTargets) {
    const single = buildOptions(['--require', '--target', `${target.platform}-${target.arch}`]);
    assert.deepEqual(single.targets, [target]);
  }
});

test('custom paths and porting units preserve explicit build choices', () => {
  const selected = buildOptions(['--unit', 'one', '--with', 'two, three', '--out', 'bin/my engine']);
  assert.deepEqual(selected.units, ['one', 'two', 'three']);
  assert.equal(selected.output, path.resolve('bin/my engine'));
  assert.equal(selected.pgo, false);
  assert.equal(buildOptions(['--no-pgo']).pgo, false);
});

test('a cross-build with a custom path cannot replace the checkout engine', () => {
  for (const { platform, arch } of releaseTargets) {
    const target = `${platform}-${arch}`;
    const args = ['--target', target, '--out'];
    if (platform === process.platform && arch === process.arch) {
      assert.equal(buildOptions([...args, binaryPath()]).output, binaryPath());
    } else {
      assert.throws(() => buildOptions([...args, binaryPath()]), /--out.*local engine.*--target/);
    }
    const destination = path.resolve('bin', target);
    assert.equal(buildOptions([...args, destination]).output, destination);
  }
});

test('--out rejects existing directories for local and cross builds', () => {
  assert.throws(() => buildOptions(['--out', '.']), /--out.*directory/);
  for (const { platform, arch } of releaseTargets) {
    const args = ['--target', `${platform}-${arch}`, '--out', process.cwd()];
    assert.throws(() => buildOptions(args), /--out.*directory/);
  }
});

test('--out allows the temporary directory and rejects paths outside allowed roots', () => {
  const tempOut = path.join(os.tmpdir(), 'loadwise-test-engine');
  assert.equal(buildOptions(['--out', tempOut]).output, path.resolve(tempOut));
  const outside = path.resolve(path.parse(process.cwd()).root, 'loadwise-outside-out');
  assert.throws(() => buildOptions(['--out', outside]), /working directory, repository, or temporary directory/);
});

test('ambiguous or missing arguments cannot overwrite the wrong binary', () => {
  assert.throws(() => buildOptions(['--all', '--out', 'one']), /--out.*--all/);
  assert.throws(() => buildOptions(['--all', '--target', 'linux-x64']), /--all.*--target/);
  assert.throws(() => buildOptions(['--target', 'unknown']), /Unknown target/);
  assert.throws(() => buildOptions(['--out', '']), /file path/);
  assert.throws(() => buildOptions(['--with', 'one']), /--with requires --unit/);
  assert.throws(() => buildOptions(['--unit', 'one', '--with', 'two,']), /nonempty/);
  for (const flag of ['--target', '--unit', '--out', '--with']) {
    assert.throws(() => buildOptions([flag]), { code: 'ERR_PARSE_ARGS_INVALID_OPTION_VALUE' });
  }
});
