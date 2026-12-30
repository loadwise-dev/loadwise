import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { buildOptions } from './build.mjs';
import { releaseTargets } from './common.mjs';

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
