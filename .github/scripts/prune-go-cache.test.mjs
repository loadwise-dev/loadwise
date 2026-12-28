import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { parse } from 'yaml';
import { pruneGoCache } from '../actions/prepare-go-tests/keep/prune-go-cache.mjs';

const minuteMs = 60 * 1000;
const jobStart = Date.parse('2026-12-24T12:00:00Z');

function writeEntry(cache, name, modifiedMs) {
  const file = path.join(cache, name);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, 'compiled');
  fs.utimesSync(file, modifiedMs / 1000, modifiedMs / 1000);
}

test('only entries the job can have used stay in the Go cache', (context) => {
  const cache = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-go-cache-'));
  context.after(() => fs.rmSync(cache, { recursive: true, force: true }));
  const old = jobStart - 24 * 60 * minuteMs;
  writeEntry(cache, '0a/compiled-now-d', jobStart + minuteMs);
  writeEntry(cache, '0a/unused-d', old);
  // Go does not mark a use within an hour of the last one.
  writeEntry(cache, 'ff/maybe-used-a', jobStart - 59 * minuteMs);
  // A cached program: a marked folder around an old file, and one that was not used.
  writeEntry(cache, 'ff/used-program-d/tool', old);
  fs.utimesSync(path.join(cache, 'ff/used-program-d'), jobStart / 1000, jobStart / 1000);
  writeEntry(cache, 'ff/unused-program-d/tool', old);
  fs.utimesSync(path.join(cache, 'ff/unused-program-d'), old / 1000, old / 1000);
  writeEntry(cache, 'README', old);
  writeEntry(cache, 'trim.txt', old);

  assert.deepEqual(pruneGoCache(cache, jobStart), { kept: 3, deleted: 2 });
  assert.deepEqual(
    fs
      .readdirSync(cache, { recursive: true, withFileTypes: true })
      .filter((entry) => entry.isFile())
      .map(({ name }) => name)
      .sort(),
    ['README', 'compiled-now-d', 'maybe-used-a', 'tool', 'trim.txt'],
  );
});

test('every job that restores compiled Go packages prunes them before it saves them', () => {
  let saves = 0;
  for (const name of ['go-engine', 'go-engine-platforms']) {
    const workflow = parse(fs.readFileSync(new URL(`../workflows/${name}.yml`, import.meta.url), 'utf8'));
    for (const { steps = [] } of Object.values(workflow.jobs)) {
      if (!steps.some(({ uses }) => uses === './.github/actions/prepare-go-tests')) continue;
      assert.ok(!steps.some(({ uses }) => uses?.startsWith('actions/cache/save@')), `${name} saves without pruning`);
      saves += steps.filter(({ uses }) => uses === './.github/actions/prepare-go-tests/keep').length;
    }
  }
  assert.equal(saves, 5);
});
