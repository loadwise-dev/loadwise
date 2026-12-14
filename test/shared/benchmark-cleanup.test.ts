import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { cleanupBenchmarkFixture } from '../../bench/cleanup.js';
import { benchmarkLarge } from '../../bench/large.js';
import { tempProject } from './temp-project.js';

test('a cleanup failure preserves the measurement error and reports the retained fixture', (context) => {
  const directory = tempProject(context, { 'extra-output.js': 'compiler output' }, { isolate: false });
  const warnings: string[] = [];
  const failure = new Error('intentional benchmark failure');
  function measure() {
    try {
      throw failure;
    } finally {
      cleanupBenchmarkFixture(
        directory,
        () => fs.rmdirSync(directory),
        (message) => warnings.push(message),
      );
    }
  }
  assert.throws(measure, (error) => error === failure);
  assert.equal(fs.readFileSync(path.join(directory, 'extra-output.js'), 'utf8'), 'compiler output');
  assert.equal(warnings.length, 1);
  assert.ok(warnings[0].includes(directory));
  assert.match(warnings[0], /ENOTEMPTY/);
});

test('the large benchmark retains an owned --keep fixture when writing fails', (context) => {
  const directory = tempProject(context, { 'compiler-output.js': 'extra artifact' }, { isolate: false });
  const failure = new Error('cannot write fixture');
  context.mock.method(fs, 'mkdtempSync', () => directory);
  context.mock.method(fs, 'writeFileSync', () => {
    throw failure;
  });

  assert.throws(
    () => benchmarkLarge(['--keep']),
    (error) => error === failure,
  );
  assert.equal(fs.readFileSync(path.join(directory, 'compiler-output.js'), 'utf8'), 'extra artifact');
});

test('a failed first write cleans the directory already created for the benchmark file', (context) => {
  const directory = tempProject(context, {}, { isolate: false });
  context.mock.method(fs, 'mkdtempSync', () => directory);
  context.mock.method(fs, 'writeFileSync', () => {
    throw new Error('cannot create first file');
  });
  assert.throws(() => benchmarkLarge([]), /cannot create first file/);
  assert.equal(fs.existsSync(directory), false);
});

test('the large benchmark requires a directory after --reuse', () => {
  for (const args of [['--reuse'], ['--reuse', ''], ['--reuse', '--native']])
    assert.throws(() => benchmarkLarge(args), /--reuse requires a fixture directory/);
});

test('the large benchmark leaves a caller-supplied --reuse fixture intact on validation failure', (context) => {
  const directory = tempProject(context, { 'compiler-output.js': 'extra artifact' }, { isolate: false });
  assert.throws(() => benchmarkLarge(['--reuse', directory]), /ENOENT/);
  assert.equal(fs.readFileSync(path.join(directory, 'compiler-output.js'), 'utf8'), 'extra artifact');
});
