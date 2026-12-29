import assert from 'node:assert/strict';
import childProcess, { execFileSync, spawnSync } from 'node:child_process';
import { randomInt } from 'node:crypto';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { parseCheckArgs } from '../../../lib/shared/check-args.js';
import { errorCode } from '../../../lib/shared/system/error-code.js';
import { gitExecutable, gitOutputAsync, gitOutputOrThrow, runGit } from '../../../lib/shared/system/git.js';
import { isExpectedCliError } from '../../../lib/shared/system/sentry.js';

const gitNotARepositoryStatus = 128;
// Nine digits, padded, so one marker is never the prefix of another.
const markerFractionDigits = 9;

function temporaryDirectory(t: test.TestContext): string {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-git-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  // The Windows runner's TEMP can use an 8.3 alias, while Git lookup returns canonical paths.
  return fs.realpathSync.native(directory);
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

test('rev-parse reports the repository hooks folder, not the hardening override', (t) => {
  const repository = temporaryRepository(t);
  const hooks = runGit(repository, ['rev-parse', '--git-path', 'hooks']).stdout.trim();
  assert.equal(path.resolve(repository, hooks), path.join(repository, '.git', 'hooks'));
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

test(
  'POSIX Git lookup ignores project binaries, package shims, and links back into the project',
  { skip: process.platform === 'win32' },
  (context) => {
    const workspace = temporaryDirectory(context);
    const project = path.join(workspace, 'project');
    const shim = path.join(workspace, 'node_modules', '.bin');
    const linked = path.join(workspace, 'linked');
    const installed = path.join(workspace, 'installed');
    const binary = (folder: string) => path.join(folder, 'git');
    for (const folder of [project, shim, linked, installed]) fs.mkdirSync(folder, { recursive: true });
    for (const folder of [project, shim, installed]) fs.writeFileSync(binary(folder), '', { mode: 0o755 });
    fs.symlinkSync(binary(project), binary(linked));
    const savedPath = process.env.PATH;
    context.after(() => {
      process.env.PATH = savedPath;
    });
    process.env.PATH = [shim, project, linked, installed].join(path.delimiter);
    assert.equal(gitExecutable(project), fs.realpathSync.native(binary(installed)));
    process.env.PATH = [shim, project, linked].join(path.delimiter);
    assert.equal(gitExecutable(project), undefined);
  },
);

test(
  'on Windows, PATH entries inside the scanned folder are not used to find git',
  { skip: process.platform !== 'win32' },
  (t) => {
    const repository = temporaryDirectory(t);
    const planted = path.join(repository, 'node_modules', '.bin');
    const installed = temporaryDirectory(t);
    for (const folder of [planted, installed]) {
      fs.mkdirSync(folder, { recursive: true });
      fs.writeFileSync(path.join(folder, 'git.exe'), '');
    }
    const savedPath = process.env.PATH;
    t.after(() => {
      process.env.PATH = savedPath;
    });
    process.env.PATH = [planted, installed].join(path.delimiter);
    assert.equal(gitExecutable(repository), path.join(installed, 'git.exe'));
  },
);

test(
  'on Windows, Git lookup rejects directories and junctions back into the project',
  { skip: process.platform !== 'win32' },
  (context) => {
    const workspace = temporaryDirectory(context);
    const project = path.join(workspace, 'project');
    const linked = path.join(workspace, 'linked');
    const installed = path.join(workspace, 'installed');
    fs.mkdirSync(path.join(workspace, 'git.exe'));
    fs.mkdirSync(project);
    fs.writeFileSync(path.join(project, 'git.exe'), '');
    fs.symlinkSync(project, linked, 'junction');
    fs.mkdirSync(installed);
    const executable = path.join(installed, 'git.exe');
    fs.writeFileSync(executable, '');
    const savedPath = process.env.PATH;
    context.after(() => {
      process.env.PATH = savedPath;
    });
    process.env.PATH = [workspace, linked, installed].join(path.delimiter);
    assert.equal(gitExecutable(project), fs.realpathSync.native(executable));
    process.env.PATH = linked;
    assert.equal(gitExecutable(project), undefined);
  },
);

test(
  'on Windows, a scanned folder that holds the only git still finds it, but never under node_modules',
  { skip: process.platform !== 'win32' },
  (t) => {
    // Scanning the home folder with a per-user Scoop git: every PATH entry is inside the scanned folder.
    const home = temporaryDirectory(t);
    const planted = path.join(home, 'project', 'node_modules', '.bin');
    const installed = path.join(home, 'scoop', 'shims');
    for (const folder of [planted, installed]) {
      fs.mkdirSync(folder, { recursive: true });
      fs.writeFileSync(path.join(folder, 'git.exe'), '');
    }
    const savedPath = process.env.PATH;
    t.after(() => {
      process.env.PATH = savedPath;
    });
    process.env.PATH = [planted, installed].join(path.delimiter);
    assert.equal(gitExecutable(home), path.join(installed, 'git.exe'));
    process.env.PATH = planted;
    assert.equal(gitExecutable(home), undefined);
  },
);

const gitUsageStatus = 129;

function fixtureGit(directory: string, ...args: string[]): string {
  return execFileSync('git', ['-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', ...args], {
    cwd: directory,
    encoding: 'utf8',
    windowsHide: true,
  });
}

function plantedCommand(t: test.TestContext): { marker: string; command: string } {
  const scripts = temporaryDirectory(t);
  const marker = path.join(scripts, 'ran.txt').replaceAll('\\', '/');
  const script = path.join(scripts, 'program.cjs').replaceAll('\\', '/');
  fs.writeFileSync(script, `require('node:fs').writeFileSync(${JSON.stringify(marker)}, 'ran');\n`);
  return { marker, command: `node "${script}"` };
}

// Two commits of one file, with the first version's blob removed as a blobless clone would leave it out.
function repositoryMissingBaseBlob(t: test.TestContext): string {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  fs.writeFileSync(path.join(repository, 'file.txt'), 'first\n');
  fixtureGit(repository, 'add', 'file.txt');
  fixtureGit(repository, 'commit', '-qm', 'first');
  const blobId = fixtureGit(repository, 'rev-parse', 'HEAD:file.txt').trim();
  fs.writeFileSync(path.join(repository, 'file.txt'), 'second\n');
  fixtureGit(repository, 'commit', '-qam', 'second');
  fs.rmSync(path.join(repository, '.git', 'objects', blobId.slice(0, 2), blobId.slice(2)), { force: true });
  return repository;
}

function configurePromisorRemote(repository: string, url: string): void {
  fixtureGit(repository, 'config', 'remote.origin.url', url);
  fixtureGit(repository, 'config', 'remote.origin.promisor', 'true');
  fixtureGit(repository, 'config', 'extensions.partialClone', 'origin');
}

function recordedGitArguments(t: test.TestContext): string[][] {
  const recorded: string[][] = [];
  const originalSpawn = childProcess.spawnSync;
  const spawnMock = t.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [, args] = call;
    if (Array.isArray(args)) recorded.push([...args]);
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  // Node restores t.mock only after the t.after hooks, so restore here first or the named import keeps the mock.
  t.after(() => {
    spawnMock.mock.restore();
    syncBuiltinESMExports();
  });
  return recorded;
}

test('a partial clone whose remote names a program cannot start it through a lazy fetch', (t) => {
  const repository = repositoryMissingBaseBlob(t);
  const program = plantedCommand(t);
  configurePromisorRemote(repository, temporaryDirectory(t).replaceAll('\\', '/'));
  fixtureGit(repository, 'config', 'remote.origin.uploadpack', program.command);
  const result = runGit(repository, ['diff', '--no-ext-diff', '--no-textconv', 'HEAD~1', 'HEAD']);
  assert.equal(fs.existsSync(program.marker), false);
  assert.equal(result.ok, false);
});

test('a partial clone of an https remote also disables lazy fetching', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  configurePromisorRemote(repository, 'https://example.invalid/repository.git');
  const recorded = recordedGitArguments(t);
  assert.ok(runGit(repository, ['ls-files']).ok);
  assert.ok(recorded.length > 0);
  assert.ok(recorded.at(-1)?.includes('--no-lazy-fetch'));
});

for (const [key, value] of [
  ['core.sshCommand', 'program'],
  ['url.file:///elsewhere.insteadOf', 'https://example.invalid/'],
  ['protocol.ext.allow', 'always'],
  ['credential.helper', 'program'],
  ['core.alternateRefsCommand', 'program'],
]) {
  test(`a partial clone whose config sets ${key} runs git without lazy fetching`, (t) => {
    const repository = temporaryDirectory(t);
    fixtureGit(repository, 'init', '-q');
    configurePromisorRemote(repository, 'https://example.invalid/repository.git');
    fixtureGit(repository, 'config', key, value);
    const recorded = recordedGitArguments(t);
    assert.ok(runGit(repository, ['ls-files']).ok);
    assert.ok(recorded.at(-1)?.includes('--no-lazy-fetch'));
  });
}

test('a repository without a promisor remote runs git without the lazy-fetch option', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  fixtureGit(repository, 'config', 'remote.origin.url', '/local/path');
  const recorded = recordedGitArguments(t);
  assert.ok(runGit(repository, ['ls-files']).ok);
  assert.ok(recorded.every((args) => !args.includes('--no-lazy-fetch')));
});

test('explicitly disabled promisor remotes do not require support for --no-lazy-fetch', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  for (const value of ['false', 'NO', 'Off', '0']) {
    fixtureGit(repository, 'config', '--add', 'remote.origin.promisor', value);
  }
  const recorded = recordedGitArguments(t);
  assert.ok(runGit(repository, ['ls-files']).ok);
  assert.ok(recorded.every((args) => !args.includes('--no-lazy-fetch')));
});

for (const [key, value] of [
  ['remote.origin.promisor', 'true'],
  ['remote.origin.partialCloneFilter', 'blob:none'],
  ['extensions.partialClone', 'origin'],
]) {
  test(`a later disabled promisor flag cannot undo ${key}`, (t) => {
    const repository = temporaryDirectory(t);
    fixtureGit(repository, 'init', '-q');
    fixtureGit(repository, 'config', key, value);
    fixtureGit(repository, 'config', '--add', 'remote.origin.promisor', 'false');
    const recorded = recordedGitArguments(t);
    assert.ok(runGit(repository, ['ls-files']).ok);
    assert.ok(recorded.at(-1)?.includes('--no-lazy-fetch'));
  });
}

test('a git too old for --no-lazy-fetch refuses an unsafe partial clone with a clear message', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  configurePromisorRemote(repository, '/local/path');
  const originalSpawn = childProcess.spawnSync;
  const spawnMock = t.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [, args] = call;
    if (Array.isArray(args) && args.includes('--no-lazy-fetch'))
      return {
        pid: 0,
        output: [],
        stdout: '',
        stderr: 'unknown option: --no-lazy-fetch\n',
        status: gitUsageStatus,
        signal: null,
      };
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  t.after(() => {
    spawnMock.mock.restore();
    syncBuiltinESMExports();
  });
  const result = runGit(repository, ['ls-files']);
  assert.equal(result.ok, false);
  assert.match(result.error?.message ?? '', /lazy fetch.*was not run/);
});

test('a worktree diff and status skip submodules from the command line', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  const recorded = recordedGitArguments(t);
  runGit(repository, ['-c', 'core.quotepath=false', '--literal-pathspecs', 'diff', '--name-only']);
  runGit(repository, ['status', '--porcelain']);
  runGit(repository, ['log', '-1']);
  const final = recorded.filter((args) => !args.includes('config'));
  assert.deepEqual(
    final.map((args) => args.slice(args.indexOf('-C') + 2)),
    [
      ['-c', 'core.quotepath=false', '--literal-pathspecs', 'diff', '--ignore-submodules=all', '--name-only'],
      ['status', '--ignore-submodules=all', '--porcelain'],
      ['log', '-1'],
    ],
  );
});

function configProbes(recorded: readonly string[][]): string[][] {
  return recorded.filter((args) => args.includes('config') && args.includes('--list'));
}

test('the repository config is refreshed after a config change, and not for a rev-parse that names no revision', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  const recorded = recordedGitArguments(t);
  assert.ok(runGit(repository, ['rev-parse', '--git-dir']).ok);
  assert.equal(configProbes(recorded).length, 0);
  assert.ok(runGit(repository, ['ls-files']).ok);
  fixtureGit(repository, 'config', 'filter.added.clean', 'program');
  assert.ok(runGit(repository, ['ls-files']).ok);
  assert.ok(recorded.at(-1)?.includes('filter.added.clean='));
  assert.deepEqual(
    configProbes(recorded).map((args) => args[args.indexOf('config') + 1]),
    ['--local', '--local'],
  );
});

test('the repository config probe is cached while unchanged and invalidated when .git/config changes', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  const recorded = recordedGitArguments(t);
  assert.ok(runGit(repository, ['ls-files']).ok);
  assert.ok(runGit(repository, ['status', '--porcelain']).ok);
  assert.equal(configProbes(recorded).length, 1);
  fixtureGit(repository, 'config', 'filter.added.clean', 'program');
  assert.ok(runGit(repository, ['ls-files']).ok);
  assert.ok(recorded.at(-1)?.includes('filter.added.clean='));
  assert.equal(configProbes(recorded).length, 2);
});

test('a repository config using include.path is never cached so external edits are always observed', (t) => {
  const repository = temporaryDirectory(t);
  const included = path.join(temporaryDirectory(t), 'extra.gitconfig');
  fs.writeFileSync(included, '');
  fixtureGit(repository, 'init', '-q');
  fixtureGit(repository, 'config', 'include.path', included.replaceAll('\\', '/'));
  const recorded = recordedGitArguments(t);
  assert.ok(runGit(repository, ['ls-files']).ok);
  fs.writeFileSync(included, '[filter "external"]\n\tclean = program\n');
  assert.ok(runGit(repository, ['ls-files']).ok);
  assert.ok(recorded.at(-1)?.includes('filter.external.clean='));
  assert.equal(configProbes(recorded).length, 2);
});

test('a rev-parse that names a revision is probed, because reading an object can start a lazy fetch', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  fixtureGit(repository, 'commit', '-q', '--allow-empty', '-m', 'base');
  const recorded = recordedGitArguments(t);
  assert.ok(runGit(repository, ['rev-parse', '--git-path', 'hooks']).ok);
  assert.equal(configProbes(recorded).length, 0);
  assert.ok(runGit(repository, ['rev-parse', '--verify', 'HEAD^{commit}']).ok);
  assert.equal(configProbes(recorded).length, 1);
});

function linkedWorktree(t: test.TestContext, repository: string): string {
  fixtureGit(repository, 'commit', '-q', '--allow-empty', '-m', 'base');
  const linked = path.join(temporaryDirectory(t), 'linked');
  fixtureGit(repository, 'worktree', 'add', '-q', '-b', 'linked', linked);
  return linked;
}

test('missing worktree config keeps shared filters disabled in main and linked checkouts', (context) => {
  const repository = temporaryRepository(context);
  const linked = linkedWorktree(context, repository);
  fixtureGit(repository, 'config', 'extensions.worktreeConfig', 'true');
  fixtureGit(repository, 'config', 'filter.shared.clean', 'program');
  const recorded = recordedGitArguments(context);
  for (const checkout of [repository, linked]) {
    const nested = path.join(checkout, 'nested');
    fs.mkdirSync(nested);
    const result = runGit(nested, ['ls-files']);
    assert.ok(result.ok, result.error?.message);
    assert.ok(recorded.at(-1)?.includes('filter.shared.clean='));
  }
});

test('a fatal local config error does not permit an uninspected Git operation', (context) => {
  const repository = temporaryRepository(context);
  const originalSpawn = childProcess.spawnSync;
  const spawnMock = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [, args] = call;
    if (Array.isArray(args) && args.includes('--local')) {
      return { status: gitNotARepositoryStatus, stderr: 'fatal: bad config line' };
    }
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  context.after(() => {
    spawnMock.mock.restore();
    syncBuiltinESMExports();
  });
  const result = runGit(repository, ['ls-files']);
  assert.equal(result.ok, false);
  assert.equal(
    result.error?.message,
    'Git cannot read this repository: bad config line. Run `git status` in it, fix what Git reports, then run Loadwise again.',
  );
  assert.ok(isExpectedCliError(result.error));
});

test('a failed listing of an existing worktree config is an actionable refusal', (context) => {
  const repository = temporaryRepository(context);
  fixtureGit(repository, 'config', 'extensions.worktreeConfig', 'true');
  fixtureGit(repository, 'config', '--worktree', 'filter.shared.clean', 'program');
  const originalSpawn = childProcess.spawnSync;
  const spawnMock = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [, args] = call;
    if (Array.isArray(args) && args.includes('--worktree')) {
      return { status: gitNotARepositoryStatus, stderr: 'fatal: cannot read config.worktree' };
    }
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  context.after(() => {
    spawnMock.mock.restore();
    syncBuiltinESMExports();
  });
  const result = runGit(repository, ['ls-files']);
  assert.equal(result.ok, false);
  assert.match(
    result.error?.message ?? '',
    /Check Git configuration and permissions: fatal: cannot read config.worktree/,
  );
  assert.ok(isExpectedCliError(result.error));
});

test('a malformed worktree config still fails the Git operation', (context) => {
  const repository = temporaryRepository(context);
  fixtureGit(repository, 'config', 'extensions.worktreeConfig', 'true');
  fs.writeFileSync(path.join(repository, '.git', 'config.worktree'), '[invalid\n');
  const result = runGit(repository, ['ls-files']);
  assert.equal(result.ok, false);
  assert.match(result.error?.message ?? result.stderr, /config\.worktree/);
});

test('a filter in a linked worktree config is switched off when worktree config is on', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  const linked = linkedWorktree(t, repository);
  fixtureGit(repository, 'config', 'extensions.worktreeConfig', 'true');
  fixtureGit(linked, 'config', '--worktree', 'filter.evil.clean', 'program');
  const recorded = recordedGitArguments(t);
  assert.ok(runGit(linked, ['ls-files']).ok);
  assert.ok(recorded.at(-1)?.includes('filter.evil.clean='));
});

test('a linked worktree without worktree config skips the worktree listing', (t) => {
  const repository = temporaryDirectory(t);
  fixtureGit(repository, 'init', '-q');
  const linked = linkedWorktree(t, repository);
  fixtureGit(repository, 'config', 'extensions.worktreeConfig', 'false');
  const recorded = recordedGitArguments(t);
  assert.ok(runGit(linked, ['ls-files']).ok);
  assert.ok(configProbes(recorded).every((args) => !args.includes('--worktree')));
});

test('a repository Git refuses or cannot read is reported in one expected sentence', (context) => {
  const repository = temporaryRepository(context);
  const originalSpawn = childProcess.spawnSync;
  let answer = '';
  const spawnMock = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [, args] = call;
    if (Array.isArray(args) && args.includes('rev-parse')) return { status: gitNotARepositoryStatus, stderr: answer };
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  context.after(() => {
    spawnMock.mock.restore();
    syncBuiltinESMExports();
  });
  const sentences = [
    [
      "fatal: detected dubious ownership in repository at '/work'\nTo add an exception for this directory, call:\n\n\tgit config --global --add safe.directory /work\n",
      'Git refuses to read this repository because another user owns it. If you trust it, run `git config --global --add safe.directory /work`, then run Loadwise again.',
    ],
    [
      'error: bad signature 0x67617262\r\nfatal: index file corrupt\r\n',
      'Git cannot read this repository: bad signature 0x67617262. Run `git status` in it, fix what Git reports, then run Loadwise again.',
    ],
  ];
  for (const [stderr, message] of sentences) {
    answer = stderr;
    const result = runGit(repository, ['rev-parse', '--is-inside-work-tree']);
    assert.equal(result.error?.message, message);
    assert.ok(isExpectedCliError(result.error));
    assert.ok(isExpectedCliError(new Error(`--staged could not read git changes: ${message}`)));
    assert.throws(() => parseCheckArgs([repository, '--staged']), { message });
  }
});

test('a Git that was stopped stays an unexpected failure', (context) => {
  const repository = temporaryRepository(context);
  const originalSpawn = childProcess.spawnSync;
  const spawnMock = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [, args] = call;
    if (Array.isArray(args) && args.includes('rev-parse')) return { status: null, signal: 'SIGKILL', stderr: '' };
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  context.after(() => {
    spawnMock.mock.restore();
    syncBuiltinESMExports();
  });
  assert.throws(
    () => parseCheckArgs([repository, '--staged']),
    (error: unknown) => !isExpectedCliError(error),
  );
  const inspection = "Could not inspect the repository's git filters. Check Git configuration and permissions: ";
  assert.equal(isExpectedCliError(new Error(`${inspection}spawnSync git ETIMEDOUT`)), false);
});

test('runGit and gitOutputAsync omit connection variables but keep ordinary settings', async (context) => {
  const repository = temporaryRepository(context);
  const savedDatabase = process.env.DATABASE_URL;
  const savedPassword = process.env.PGPASSWORD;
  const savedKeep = process.env.LOADWISE_TEST_KEEP;
  context.after(() => {
    if (savedDatabase === undefined) delete process.env.DATABASE_URL;
    else process.env.DATABASE_URL = savedDatabase;
    if (savedPassword === undefined) delete process.env.PGPASSWORD;
    else process.env.PGPASSWORD = savedPassword;
    if (savedKeep === undefined) delete process.env.LOADWISE_TEST_KEEP;
    else process.env.LOADWISE_TEST_KEEP = savedKeep;
  });
  process.env.DATABASE_URL = 'postgres://user:pass@localhost/db';
  process.env.PGPASSWORD = 'secret';
  process.env.LOADWISE_TEST_KEEP = 'yes';
  const expected = { database: false, pgPassword: false, kept: 'yes' };
  const probe =
    "node -e \"console.log(JSON.stringify({database: 'DATABASE_URL' in process.env, pgPassword: 'PGPASSWORD' in process.env, kept: process.env.LOADWISE_TEST_KEEP}))\"";
  const syncResult = runGit(repository, ['-c', `alias.envprobe=!${probe}`, 'envprobe']);
  assert.equal(syncResult.ok, true, syncResult.error?.message ?? syncResult.stderr);
  assert.deepEqual(JSON.parse(syncResult.stdout), expected);
  const asyncOutput = await gitOutputAsync(repository, ['-c', `alias.envprobe=!${probe}`, 'envprobe']);
  assert.deepEqual(JSON.parse(asyncOutput), expected);
});
