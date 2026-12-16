import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { setImmediate } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';
import { prepareCorpus } from '../../scripts/prepare-corpus.js';
import { tempDirectory } from './temp-project.js';

const pin = { name: 'test.repo', url: 'https://github.com/org/test.git', commit: 'a'.repeat(40) };

test('the preparation CLI only uses a fresh loadwise-corpus in the runner temporary directory', (context) => {
  const cwd = tempDirectory(context);
  const runnerTemp = tempDirectory(context);
  const script = fileURLToPath(new URL('../../scripts/prepare-corpus.js', import.meta.url));
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [script, ...args], {
      cwd,
      encoding: 'utf8',
      env: { TMPDIR: runnerTemp, TEMP: runnerTemp, TMP: runnerTemp, PATH: '' },
    });
  const manifest = path.join(cwd, 'bench/corpus/manifest.json');
  fs.mkdirSync(path.dirname(manifest), { recursive: true });
  fs.writeFileSync(manifest, 'invalid working-directory manifest');
  fs.mkdirSync(path.join(runnerTemp, 'loadwise-corpus'));
  assert.match(run('other').stderr, /always prepared in the temporary directory/);
  assert.equal(fs.existsSync(path.join(cwd, 'other')), false);
  assert.match(run().stderr, /EEXIST/);
  const holdoutRoot = path.join(runnerTemp, 'loadwise-holdout');
  fs.mkdirSync(holdoutRoot);
  assert.match(run('--holdout').stderr, /EEXIST.*loadwise-holdout/);
  assert.match(run('--holdout', 'other').stderr, /always prepared in the temporary directory/);
  assert.equal(fs.existsSync(path.join(cwd, 'loadwise-corpus')), false);
});

test('the corpus fetch overlaps at most three checkouts and verifies every detached pin', async (context) => {
  const dest = path.join(tempDirectory(context), 'pins');
  const repos = Array.from({ length: 8 }, (_, i) => ({ ...pin, name: 'repo-' + i, commit: String(i).repeat(40) }));
  const calls = new Map<string, string[][]>();
  let active = 0;
  let peak = 0;
  await prepareCorpus(dest, { repos }, async (cwd, args) => {
    assert.ok(fs.statSync(cwd).isDirectory());
    const log = calls.get(cwd) ?? [];
    calls.set(cwd, log);
    log.push(args);
    if (args[0] === 'fetch') {
      peak = Math.max(peak, ++active);
      await setImmediate();
      active--;
    }
    return args[0] === 'rev-parse' ? (log[1].at(-1) ?? '') : '';
  });
  assert.equal(peak, 3);
  for (const { name, url, commit } of repos) {
    assert.deepEqual(calls.get(path.join(dest, name)), [
      ['init', '--quiet'],
      ['fetch', '--quiet', '--no-tags', '--depth=1', url, commit],
      ['checkout', '--quiet', '--detach', commit],
      ['rev-parse', 'HEAD'],
    ]);
  }
});

test('invalid manifests fail before fetching, and mismatched or reused directories fail closed', async (context) => {
  const dest = path.join(tempDirectory(context), 'pins');
  const run = async () => '';
  for (const bad of [{ name: '../other' }, { url: 'file:///local' }, { commit: 'main' }, { name: pin.name }]) {
    await assert.rejects(prepareCorpus(dest, { repos: [pin, { ...pin, ...bad }] }, run), /Invalid|Duplicate/);
    assert.equal(fs.existsSync(dest), false);
  }
  await assert.rejects(prepareCorpus(dest, { repos: [pin] }, run), /does not match pin/);
  await assert.rejects(prepareCorpus(dest, { repos: [pin] }, run), { code: 'EEXIST' });
});
