import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { randomInt } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { errorCode } from '../../../lib/shared/system/error-code.js';
import { gitOutputOrThrow, runGit } from '../../../lib/shared/system/git.js';

const gitNotARepositoryStatus = 128;
// Nine digits, padded, so one marker is never the prefix of another.
const markerFractionDigits = 9;

function temporaryDirectory(t: test.TestContext): string {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-git-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  return directory;
}

function temporaryRepository(t: test.TestContext): string {
  const directory = temporaryDirectory(t);
  assert.ok(runGit(directory, ['init', '-q']).ok);
  return directory;
}

test('runGit runs in the directory through -C by default', (t) => {
  const repository = temporaryRepository(t);
  const result = runGit(repository, ['rev-parse', '--show-toplevel']);
  assert.equal(result.ok, true);
  assert.equal(result.status, 0);
  assert.equal(result.notFound, false);
  assert.equal(result.error, undefined);
  assert.equal(fs.realpathSync.native(result.stdout.trim()), fs.realpathSync.native(repository));
});

test('runGit can start git with the directory as its working directory', (t) => {
  const repository = temporaryRepository(t);
  const result = runGit(repository, ['rev-parse', '--is-inside-work-tree'], { useCwd: true });
  assert.equal(result.ok, true);
  assert.equal(result.stdout.trim(), 'true');
});

test('runGit reports a failing git command with its status and stderr', (t) => {
  const outside = temporaryDirectory(t);
  const result = runGit(outside, ['rev-parse', '--show-toplevel']);
  // A temporary folder can sit inside a repository on some machines; only check the failure shape there.
  if (result.ok) return;
  assert.equal(result.status, gitNotARepositoryStatus);
  assert.equal(result.notFound, false);
  assert.equal(result.error, undefined);
  assert.match(result.stderr, /not a git repository/i);
});

test('runGit writes input to stdin', (t) => {
  const repository = temporaryRepository(t);
  const result = runGit(repository, ['hash-object', '--stdin'], { input: 'hello\n' });
  assert.equal(result.ok, true);
  assert.equal(result.stdout.trim(), 'ce013625030ba8dba906f756967f9e9ca394464a');
});

test('runGit fails with an error when output exceeds maxBuffer', () => {
  // Node kills git on overflow, but Git for Windows' cmd\git.exe launcher dies without its real git child, which
  // can still hold its -C directory open. Removing a temporary directory then fails with EPERM, so this test
  // runs in the system temporary directory, which it never removes; hash-object --stdin needs no repository.
  const result = runGit(os.tmpdir(), ['hash-object', '--stdin'], { input: 'hello\n', maxBuffer: 4 });
  // git can exit cleanly before Node stops it, so the exit status is racy; the buffer error is not.
  assert.equal(result.ok, false);
  assert.equal(result.notFound, false);
  assert.equal(errorCode(result.error), 'ENOBUFS');
});

test('runGit ends the whole git process tree when it times out', { skip: process.platform !== 'win32' }, (t) => {
  const directory = temporaryDirectory(t);
  // A sleep length no other process uses identifies the command line of the processes this test starts. A random
  // fraction keeps concurrent runs of this test apart, which a process id cut to three digits did not.
  const marker = `sleep 30.${String(randomInt(10 ** markerFractionDigits)).padStart(markerFractionDigits, '0')}`;
  const result = runGit(directory, ['-c', `alias.hang=!${marker}`, 'hang'], { useCwd: true, timeoutMs: 1000 });
  assert.equal(errorCode(result.error), 'ETIMEDOUT');
  const survivors = spawnSync(
    'powershell',
    [
      '-NoProfile',
      '-Command',
      `(Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and $_.CommandLine -like '*${marker}*' } | ForEach-Object { '' + $_.ProcessId + ' ' + $_.ExecutablePath + ' ' + $_.CommandLine })`,
    ],
    { encoding: 'utf8', windowsHide: true },
  );
  // Empty output only proves a clean shutdown when the query itself ran.
  assert.equal(survivors.status, 0, survivors.error?.message ?? survivors.stderr);
  assert.equal(survivors.stderr.trim(), '');
  // Each survivor is listed with its executable, so a failure shows which part of the tree was missed.
  assert.equal(survivors.stdout.trim(), '');
});

test('runGit marks a missing git binary as notFound with empty output', (t) => {
  const repository = temporaryRepository(t);
  const savedPath = process.env.PATH;
  t.after(() => {
    process.env.PATH = savedPath;
  });
  process.env.PATH = temporaryDirectory(t);
  const result = runGit(repository, ['status']);
  assert.equal(result.ok, false);
  assert.equal(result.notFound, true);
  assert.equal(result.status, null);
  assert.equal(result.stdout, '');
  assert.equal(result.stderr, '');
  assert.ok(result.error);
});

test('gitOutputOrThrow returns stdout on success', (t) => {
  const repository = temporaryRepository(t);
  assert.equal(gitOutputOrThrow(repository, ['rev-parse', '--is-inside-work-tree']).trim(), 'true');
});

test('gitOutputOrThrow throws with the command and stderr when git fails', (t) => {
  const repository = temporaryRepository(t);
  assert.throws(
    () => gitOutputOrThrow(repository, ['rev-parse', '--verify', 'no-such-ref']),
    /Command failed: git rev-parse --verify no-such-ref\nfatal: /,
  );
});

test('gitOutputOrThrow keeps the exit status and output on the thrown error', (t) => {
  const repository = temporaryRepository(t);
  const noMatchStatus = 1;
  fs.writeFileSync(path.join(repository, 'file.txt'), 'text\n');
  assert.ok(runGit(repository, ['add', 'file.txt']).ok);
  assert.throws(() => gitOutputOrThrow(repository, ['grep', '--cached', '-l', 'absent']), {
    status: noMatchStatus,
    stdout: '',
    stderr: '',
  });
});

test('gitOutputOrThrow rethrows the spawn error', (t) => {
  const missing = path.join(temporaryDirectory(t), 'missing');
  assert.throws(() => gitOutputOrThrow(missing, ['status'], { useCwd: true }), { code: 'ENOENT' });
});
