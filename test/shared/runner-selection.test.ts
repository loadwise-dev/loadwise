import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { testFiles, unitTestFiles } from '../../scripts/test-files.js';
import { tempDirectory } from './temp-project.js';

test('coverage merge rejects an empty shard even when the other report passes the gate', (context) => {
  const directory = tempDirectory(context);
  const merge = () =>
    spawnSync(process.execPath, ['dist/scripts/merge-coverage.js', directory], {
      env: { ...process.env, GITHUB_STEP_SUMMARY: '' },
      encoding: 'utf8',
    });
  const lcov = 'SF:example.js\nDA:1,1\nend_of_record\n';
  fs.writeFileSync(path.join(directory, 'first.info'), lcov);
  const second = path.join(directory, 'second.info');
  fs.writeFileSync(second, '');
  const empty = merge();
  assert.equal(empty.status, 1);
  assert.match(empty.stderr, /No line coverage records in second\.info/);
  fs.writeFileSync(second, lcov);
  const result = merge();
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /1 of 1 lines in 1 files, merged from 2 reports/);
});

test('every listed unit suite belongs to the full test inventory', () => {
  const fullInventory = new Set(fs.globSync(testFiles).map((file) => path.normalize(file)));
  assert.ok(unitTestFiles.length > 0);
  assert.equal(new Set(unitTestFiles).size, unitTestFiles.length);
  for (const file of unitTestFiles) assert.ok(fullInventory.has(path.normalize(file)), file);
});

test('unit selection refuses an explicit test file with a clear error', () => {
  const result = spawnSync(
    process.execPath,
    ['dist/scripts/run-tests.js', '--unit', '--', 'dist/test/shared/check.test.js'],
    { encoding: 'utf8' },
  );
  assert.equal(result.status, 1);
  assert.match(result.stderr, /--unit cannot be combined with explicit test files/);
});

test('a compiled-only unit run rejects missing files before selecting the shard', (context) => {
  const directory = tempDirectory(context, 'loadwise-linked-unit-');
  const [missing, ...compiled] = unitTestFiles;
  for (const file of [...compiled, 'dist/test/manual-session.js']) {
    const target = path.join(directory, file);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, '');
  }
  for (const shard of [[], ['--ci-shard=1/1']]) {
    const result = spawnSync(process.execPath, [path.resolve('dist/scripts/run-tests.js'), '--unit', ...shard], {
      cwd: directory,
      encoding: 'utf8',
    });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /Missing compiled test/);
    assert.ok(result.stderr.includes(missing), result.stderr);
  }
});
