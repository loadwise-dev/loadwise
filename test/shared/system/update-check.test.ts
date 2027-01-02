import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {
  isNewerVersion,
  shouldCheckForUpdate,
  startUpdateCheck,
  stripUpdateCheckFlag,
} from '../../../lib/shared/system/update-check.js';

test('stripUpdateCheckFlag removes --no-update-check only before positional separator', () => {
  assert.deepEqual(stripUpdateCheckFlag(['check', '--no-update-check', '.']), {
    argv: ['check', '.'],
    disabled: true,
  });
  assert.deepEqual(stripUpdateCheckFlag(['check', '--', '--no-update-check']), {
    argv: ['check', '--', '--no-update-check'],
    disabled: false,
  });
  assert.deepEqual(stripUpdateCheckFlag(['check', '.']), {
    argv: ['check', '.'],
    disabled: false,
  });
});

test('isNewerVersion compares semver cores and avoids prompting stable users for prereleases', () => {
  assert.equal(isNewerVersion('0.15.0', '0.14.0'), true);
  assert.equal(isNewerVersion('1.0.0', '0.99.9'), true);
  assert.equal(isNewerVersion('0.14.1', '0.14.0'), true);
  assert.equal(isNewerVersion('0.14.0', '0.14.0'), false);
  assert.equal(isNewerVersion('0.13.9', '0.14.0'), false);
  assert.equal(isNewerVersion('0.15.0-rc.1', '0.14.0'), false);
  assert.equal(isNewerVersion('0.14.0', '0.14.0-rc.1'), true);
  assert.equal(isNewerVersion('invalid', '0.14.0'), false);
});

test('shouldCheckForUpdate requires interactive TTY and respects CI, DO_NOT_TRACK, flags, and commands', () => {
  assert.equal(shouldCheckForUpdate(['check'], {}, true, false), true);
  assert.equal(shouldCheckForUpdate(['check', '--format', 'text'], {}, true, false), true);
  assert.equal(shouldCheckForUpdate(['check'], {}, false, false), false);
  assert.equal(shouldCheckForUpdate(['check'], {}, true, true), false);
  assert.equal(shouldCheckForUpdate(['check'], { CI: 'true' }, true, false), false);
  assert.equal(shouldCheckForUpdate(['check'], { CI: '1' }, true, false), false);
  assert.equal(shouldCheckForUpdate(['check'], { CI: 'false' }, true, false), true);
  assert.equal(shouldCheckForUpdate(['check'], { GITHUB_ACTIONS: 'true' }, true, false), false);
  assert.equal(shouldCheckForUpdate(['check'], { DO_NOT_TRACK: '1' }, true, false), false);
  assert.equal(shouldCheckForUpdate(['check'], { LOADWISE_NO_UPDATE_CHECK: '1' }, true, false), false);
  assert.equal(shouldCheckForUpdate(['check', '--json'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['check', '--sarif'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['check', '--quiet'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['check', '--format=sarif'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['check', '--format', 'github'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['check', '--watch'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['check', '--tui'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['--help'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['--version'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['lsp'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['agent', 'pending'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['completion', 'bash'], {}, true, false), false);
  assert.equal(shouldCheckForUpdate(['editor', 'doctor'], {}, true, false), false);
});

test('startUpdateCheck caches responses for 24h, refreshes after expiry, and fails silently', async (t) => {
  let hits = 0;
  let mode: 'newer' | 'same' | 'error' | 'invalid' = 'newer';
  const server = http.createServer((_req, res) => {
    hits++;
    if (mode === 'error') {
      res.writeHead(500);
      res.end('boom');
      return;
    }
    if (mode === 'invalid') {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end('not json');
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ version: mode === 'newer' ? '0.15.0' : '0.14.0' }));
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => new Promise<void>((resolve, reject) => server.close((err) => (err ? reject(err) : resolve()))));
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const url = `http://127.0.0.1:${address.port}/latest.json`;
  const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-update-check-'));
  t.after(() => fs.rmSync(tempDir, { recursive: true, force: true }));
  const cacheFile = path.join(tempDir, 'update-check.json');

  const t0 = 1_700_000_000_000;
  const first = await startUpdateCheck({ currentVersion: '0.14.0', cacheFile, url, now: () => t0 }).finish(1000);
  assert.equal(first, 'Update available: 0.14.0 → 0.15.0  (run: npm i -g loadwise)');
  assert.equal(hits, 1);

  const stored: unknown = JSON.parse(fs.readFileSync(cacheFile, 'utf8'));
  assert.deepEqual(stored, { lastCheckedAt: t0, latestVersion: '0.15.0' });

  // Within 24h: served from cache with no extra network request.
  const cached = await startUpdateCheck({
    currentVersion: '0.14.0',
    cacheFile,
    url,
    now: () => t0 + 23 * 60 * 60 * 1000,
  }).finish(0);
  assert.equal(cached, 'Update available: 0.14.0 → 0.15.0  (run: npm i -g loadwise)');
  assert.equal(hits, 1);

  // After 24h: refreshes and goes quiet when current version matches latest.
  mode = 'same';
  const refreshed = await startUpdateCheck({
    currentVersion: '0.14.0',
    cacheFile,
    url,
    now: () => t0 + 25 * 60 * 60 * 1000,
  }).finish(1000);
  assert.equal(refreshed, undefined);
  assert.equal(hits, 2);

  // Errors and malformed JSON fail silently without throwing.
  mode = 'error';
  const onError = await startUpdateCheck({
    currentVersion: '0.14.0',
    cacheFile: path.join(tempDir, 'err.json'),
    url,
    now: () => t0,
  }).finish(1000);
  assert.equal(onError, undefined);

  mode = 'invalid';
  const onInvalid = await startUpdateCheck({
    currentVersion: '0.14.0',
    cacheFile: path.join(tempDir, 'bad.json'),
    url,
    now: () => t0,
  }).finish(1000);
  assert.equal(onInvalid, undefined);
});
