import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';

const hookDirectory = 'hooks';
const configuration = [
  '.editorconfig',
  '.gitattributes',
  '.gitignore',
  '.oxlintrc.json',
  '.prettierignore',
  '.prettierrc.json',
];

function git(root: string, ...args: string[]): string {
  const result = spawnSync('git', args, { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(result.status, 0, result.stderr + result.stdout);
  return result.stdout;
}

function repository(context: TestContext, files: Record<string, string>): string {
  const base = process.env.LOCALAPPDATA ? path.join(process.env.LOCALAPPDATA, 'Temp', 'AI-Work') : os.tmpdir();
  fs.mkdirSync(base, { recursive: true });
  const root = fs.mkdtempSync(path.join(base, 'loadwise-format-hook-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }));
  fs.writeFileSync(path.join(root, 'package.json'), '{ "private": true }\n');
  for (const [file, content] of Object.entries(files)) {
    const target = path.join(root, file);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, content);
  }
  for (const file of configuration) fs.copyFileSync(packagePath(file), path.join(root, file));
  fs.symlinkSync(packagePath('node_modules'), path.join(root, 'node_modules'), 'junction');
  git(root, 'init', '--quiet');
  git(root, 'config', 'user.name', 'Format fixture');
  git(root, 'config', 'user.email', 'format@example.test');
  git(root, 'config', 'commit.gpgsign', 'false');
  git(root, 'config', 'core.hooksPath', hookDirectory);
  git(root, 'add', '.');
  git(root, 'commit', '--quiet', '-m', 'Initialize fixture');
  fs.cpSync(packagePath(hookDirectory), path.join(root, hookDirectory), { recursive: true });
  const findProgram = '.github/scripts/find-program.mjs';
  fs.cpSync(packagePath(findProgram), path.join(root, findProgram));
  return root;
}

function hookWithLateWorkingChange(root: string, ...commands: string[]) {
  const lookup = spawnSync('sh', ['-c', 'command -v git'], { encoding: 'utf8' });
  assert.equal(lookup.status, 0, lookup.stderr);
  const bin = path.join(root, 'test-bin');
  fs.mkdirSync(bin);
  fs.writeFileSync(
    path.join(bin, 'git'),
    [
      '#!/bin/sh',
      'set -e',
      '"$REAL_GIT" "$@"',
      'if [ "$1" = "--literal-pathspecs" ] && [ "$2" = "add" ]; then',
      ...commands,
      'fi',
    ].join('\n') + '\n',
    { mode: 0o755 },
  );
  return spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
    cwd: root,
    env: {
      ...process.env,
      PATH: bin + path.delimiter + process.env.PATH,
      REAL_GIT: lookup.stdout.trim(),
      FIXTURE_ROOT: root,
    },
    encoding: 'utf8',
  });
}

test('the pre-commit hook formats source with over 1 MiB of staged paths', (context) => {
  const file = 'entry.ts';
  const root = repository(context, { [file]: 'export const first = 1;\n' });
  const blob = git(root, 'rev-parse', `HEAD:${file}`).trim();
  const longName = 'x'.repeat(180);
  const entries = Array.from(
    { length: 6_000 },
    (_, index) => `100644 ${blob}\tunrelated/${longName}-${index}.txt\n`,
  ).join('');
  const result = spawnSync('git', ['update-index', '--index-info'], {
    cwd: root,
    encoding: 'utf8',
    input: entries,
    windowsHide: true,
  });
  assert.equal(result.status, 0, result.stderr);
  const rawDiff = spawnSync('git', ['diff', '--cached', '--raw', '--no-abbrev', '--no-renames', '-z'], {
    cwd: root,
    maxBuffer: 4 * 1024 * 1024,
    windowsHide: true,
  });
  assert.equal(rawDiff.status, 0);
  assert.ok(rawDiff.stdout.length > 1024 * 1024);

  fs.writeFileSync(path.join(root, file), 'export const first={name:"entry"}\n');
  git(root, 'add', '--', file);
  git(root, 'commit', '--quiet', '-m', 'Format source with many staged paths');
  const expected = "export const first = { name: 'entry' };\n";
  assert.equal(git(root, 'show', `HEAD:${file}`), expected);
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), expected);
  assert.equal(git(root, 'rev-parse', `HEAD:unrelated/${longName}-5999.txt`).trim(), blob);
});

test(
  'the pre-commit hook skips invalid UTF-8 paths while formatting valid ones',
  {
    skip: process.platform === 'win32' || process.platform === 'darwin',
  },
  (context) => {
    const validFile = 'entry-\uFFFD.ts';
    const original = 'export const first = 1;\n';
    const unformatted = 'export const first={name:"entry"}\n';
    const root = repository(context, { [validFile]: original });
    const invalidName = Buffer.concat([Buffer.from('entry-'), Buffer.of(0xff), Buffer.from('.ts')]);
    const invalidFile = Buffer.concat([Buffer.from(root + path.sep), invalidName]);
    const unmatchedName = Buffer.concat([
      Buffer.from(root + path.sep + 'different-'),
      Buffer.of(0xff),
      Buffer.from('.ts'),
    ]);
    fs.writeFileSync(invalidFile, unformatted);
    fs.writeFileSync(unmatchedName, unformatted);
    fs.writeFileSync(path.join(root, validFile), unformatted);
    git(root, 'add', '.');
    git(root, 'commit', '--quiet', '-m', 'Format the valid UTF-8 path');

    const names = spawnSync('git', ['diff-tree', '--no-commit-id', '--name-only', '-z', '-r', 'HEAD'], { cwd: root });
    assert.equal(names.status, 0);
    assert.ok(names.stdout.includes(Buffer.concat([invalidName, Buffer.of(0)])));
    assert.equal(fs.readFileSync(invalidFile, 'utf8'), unformatted);
    assert.equal(fs.readFileSync(unmatchedName, 'utf8'), unformatted);
    assert.equal(git(root, 'show', `HEAD:${validFile}`), "export const first = { name: 'entry' };\n");
  },
);

test('the pre-commit hook formats a fully staged source file with a space in its name', (context) => {
  const file = 'package info.ts';
  const root = repository(context, { [file]: 'export const first = 1;\n' });
  fs.writeFileSync(path.join(root, file), 'export const first={name:"entry"}\n');
  git(root, 'add', '--', file);
  git(root, 'commit', '--quiet', '-m', 'Format fully staged source');
  const expected = "export const first = { name: 'entry' };\n";
  assert.equal(git(root, 'show', `HEAD:${file}`), expected);
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), expected);
});

test('the pre-commit hook formats staged Vue markup without overwriting later edits', (context) => {
  const file = 'Card.vue';
  const root = repository(context, { [file]: '<template></template>\n' });
  const target = path.join(root, file);
  fs.writeFileSync(target, '<template><p   >Hi</p></template>');
  git(root, 'add', '--', file);
  const working = '<template><p   >Later edit</p></template>';
  fs.writeFileSync(target, working);
  const hook = spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(hook.status, 0, hook.stderr + hook.stdout);
  assert.equal(git(root, 'show', `:${file}`), '<template><p>Hi</p></template>\n');
  assert.equal(fs.readFileSync(target, 'utf8'), working);
});

test('the pre-commit hook refuses a settings deletion staged after formatting', (context) => {
  const file = 'data.json';
  const root = repository(context, { [file]: '{}\n' });
  const staged = '{"number":1}\n';
  const working = '{"number":2}\n';
  fs.writeFileSync(path.join(root, file), staged);
  git(root, 'add', '--', file);
  fs.writeFileSync(path.join(root, file), working);
  const probe = path.join(root, 'delete-settings.cjs');
  fs.writeFileSync(
    probe,
    `
const fs = require('node:fs');
const { execFileSync } = require('node:child_process');
const open = fs.openSync;
fs.openSync = (target, flags, mode) => {
  if (flags === 'wx' && target.endsWith('index.lock')) {
    execFileSync('git', ['rm', '--cached', '--', '.prettierrc.json']);
  }
  return open(target, flags, mode);
};
`,
  );
  const hook = spawnSync(process.execPath, ['--require', probe, path.join(hookDirectory, 'pre-commit.mjs')], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(hook.status, 1, hook.stderr);
  assert.match(hook.stderr, /The staged files changed/);
  assert.equal(git(root, 'ls-files', '--', '.prettierrc.json'), '');
  assert.equal(git(root, 'show', ':' + file), staged);
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), working);
});

test('the pre-commit hook updates an alternate index without changing the repository index', (context) => {
  const file = 'entry.ts';
  const original = 'export const first = 1;\n';
  const root = repository(context, { [file]: original });
  const alternateIndex = 'alternate index';
  fs.copyFileSync(path.join(root, '.git', 'index'), path.join(root, alternateIndex));
  const env = { ...process.env, GIT_INDEX_FILE: alternateIndex };
  const alternateGit = (...args: string[]) => {
    const result = spawnSync('git', args, { cwd: root, env, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr + result.stdout);
    return result.stdout;
  };
  fs.writeFileSync(path.join(root, file), 'export const first={name:"entry"}\n');
  alternateGit('add', '--', file);
  const hook = spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
    cwd: root,
    env,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(hook.status, 0, hook.stderr + hook.stdout);
  assert.equal(alternateGit('show', `:${file}`), "export const first = { name: 'entry' };\n");
  assert.equal(git(root, 'show', `:${file}`), original);
});

test('a path-limited commit requiring formatting leaves both indexes and working files intact', (context) => {
  const selected = 'entry.ts';
  const unrelated = 'other.ts';
  const original = 'export const first = 1;\n';
  const unformatted = 'export const first={name:"entry"}\n';
  const unrelatedChange = 'export const second = 3;\n';
  const root = repository(context, { [selected]: original, [unrelated]: original });
  const head = git(root, 'rev-parse', 'HEAD');
  fs.writeFileSync(path.join(root, selected), unformatted);
  fs.writeFileSync(path.join(root, unrelated), unrelatedChange);
  git(root, 'add', '--', unrelated);

  const commit = spawnSync('git', ['commit', '--quiet', '-m', 'Only the selected file', '--only', '--', selected], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(commit.status, 1, commit.stderr + commit.stdout);
  assert.match(commit.stderr, /path-limited commit/);
  assert.equal(git(root, 'rev-parse', 'HEAD'), head);
  assert.equal(git(root, 'show', `:${selected}`), original);
  assert.equal(git(root, 'show', `:${unrelated}`), unrelatedChange);
  assert.equal(fs.readFileSync(path.join(root, selected), 'utf8'), unformatted);

  const formatted = "export const first = { name: 'entry' };\n";
  fs.writeFileSync(path.join(root, selected), formatted);
  git(root, 'commit', '--quiet', '-m', 'Only the formatted selected file', '--only', '--', selected);
  assert.equal(git(root, 'show', `HEAD:${selected}`), formatted);
  assert.equal(git(root, 'show', `:${selected}`), formatted);
  assert.equal(git(root, 'show', `HEAD:${unrelated}`), original);
  assert.equal(git(root, 'show', `:${unrelated}`), unrelatedChange);
});

test('the pre-commit hook formats staged skip-worktree entries without creating a working copy', (context) => {
  const file = 'entry.ts';
  const root = repository(context, { [file]: 'export const first = 1;\n' });
  const target = path.join(root, file);
  fs.writeFileSync(target, 'export const first={name:"entry"}\n');
  git(root, 'add', '--', file);
  git(root, 'update-index', '--skip-worktree', '--', file);
  fs.unlinkSync(target);
  git(root, 'commit', '--quiet', '-m', 'Format skip-worktree entry');
  assert.equal(git(root, 'show', `HEAD:${file}`), "export const first = { name: 'entry' };\n");
  assert.equal(git(root, 'ls-files', '-v', '--', file), `S ${file}\n`);
  assert.equal(fs.existsSync(target), false);
});

test(
  'the pre-commit hook skips synchronization when a working parent becomes a symlink',
  {
    skip: process.platform === 'win32',
  },
  (context) => {
    const file = 'source/entry.ts';
    const staged = 'export const first={name:"entry"}\n';
    const root = repository(context, { [file]: 'export const first = 1;\n' });
    const outside = path.join(root, 'other-folder');
    fs.mkdirSync(outside);
    fs.writeFileSync(path.join(outside, 'entry.ts'), staged);
    fs.writeFileSync(path.join(root, file), staged);
    git(root, 'add', '--', file);

    const hook = hookWithLateWorkingChange(
      root,
      '  if env -u GIT_DIR -u GIT_INDEX_FILE -u GIT_WORK_TREE "$REAL_GIT" -C "$FIXTURE_ROOT" update-index --assume-unchanged source/entry.ts 2>"$FIXTURE_ROOT/writer-error"; then',
      '    echo "Concurrent Git writer acquired the index lock" >&2',
      '    exit 1',
      '  fi',
      '  mv "$FIXTURE_ROOT/source" "$FIXTURE_ROOT/old-source"',
      '  ln -s "$FIXTURE_ROOT/other-folder" "$FIXTURE_ROOT/source"',
    );
    assert.equal(hook.status, 0, hook.stderr + hook.stdout);
    assert.match(fs.readFileSync(path.join(root, 'writer-error'), 'utf8'), /index\.lock/);
    assert.equal(git(root, 'show', `:${file}`), "export const first = { name: 'entry' };\n");
    assert.equal(fs.readFileSync(path.join(outside, 'entry.ts'), 'utf8'), staged);
    assert.equal(fs.readFileSync(path.join(root, 'old-source', 'entry.ts'), 'utf8'), staged);
  },
);

test(
  'a working directory that denies formatter sync does not block other files',
  {
    skip: process.platform === 'win32' || process.getuid?.() === 0,
  },
  (context) => {
    const restrictedFile = 'blocked/entry.ts';
    const otherFile = 'other.ts';
    const original = 'export const first = 1;\n';
    const staged = 'export const first={name:"entry"}\n';
    const formatted = "export const first = { name: 'entry' };\n";
    const root = repository(context, { [restrictedFile]: original, [otherFile]: original });
    for (const file of [restrictedFile, otherFile]) fs.writeFileSync(path.join(root, file), staged);
    git(root, 'add', '--', restrictedFile, otherFile);

    try {
      const hook = hookWithLateWorkingChange(root, '  chmod 555 "$FIXTURE_ROOT/blocked"');
      assert.equal(hook.status, 0, hook.stderr + hook.stdout);
      assert.match(hook.stderr, /working copy of "blocked\/entry\.ts"/);
      assert.equal(git(root, 'show', `:${restrictedFile}`), formatted);
      assert.equal(git(root, 'show', `:${otherFile}`), formatted);
      assert.equal(fs.readFileSync(path.join(root, restrictedFile), 'utf8'), staged);
      assert.equal(fs.readFileSync(path.join(root, otherFile), 'utf8'), formatted);
    } finally {
      fs.chmodSync(path.join(root, 'blocked'), 0o755);
    }
  },
);

test('the pre-commit hook formats staged source with a large unrelated working diff', (context) => {
  const file = 'entry [draft].ts';
  const root = repository(context, { [file]: 'export const first = 1;\n' });
  const blob = git(root, 'rev-parse', `HEAD:${file}`).trim();
  // Track missing paths directly so Git reports over 1 MiB of unrelated working deletions.
  const longName = 'x'.repeat(180);
  const missingFiles = Array.from(
    { length: 6_000 },
    (_, index) => `100644 ${blob}\tunrelated/${longName}-${index}.txt\n`,
  ).join('');
  const result = spawnSync('git', ['update-index', '--index-info'], {
    cwd: root,
    encoding: 'utf8',
    input: missingFiles,
    windowsHide: true,
  });
  assert.equal(result.status, 0, result.stderr);
  const tree = git(root, 'write-tree').trim();
  const baseline = git(root, 'commit-tree', tree, '-p', 'HEAD', '-m', 'Track unrelated paths').trim();
  git(root, 'update-ref', 'HEAD', baseline);

  fs.writeFileSync(path.join(root, file), 'export const first={name:"entry"}\n');
  git(root, 'add', '--', file);
  git(root, 'commit', '--quiet', '-m', 'Format staged source in a large worktree');

  const expected = "export const first = { name: 'entry' };\n";
  assert.equal(git(root, 'show', `HEAD:${file}`), expected);
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), expected);
});

test('the pre-commit hook formats the staged snapshot without staging or editing working changes', (context) => {
  const file = 'entry.ts';
  const root = repository(context, { [file]: 'export const first = 1;\nexport const second = 2;\n' });
  fs.writeFileSync(path.join(root, file), 'export const first={name:"entry"}\nexport const second = 2;\n');
  git(root, 'add', '--', file);
  // The unstaged lint error must not block the staged snapshot from being committed.
  const working = 'export const first={name:"entry"}\nvar second = 3;\n';
  fs.writeFileSync(path.join(root, file), working);
  git(root, 'commit', '--quiet', '-m', 'Format staged source only');
  assert.equal(
    git(root, 'show', `HEAD:${file}`),
    "export const first = { name: 'entry' };\nexport const second = 2;\n",
  );
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), working);
});

for (const { name, trackFileMode } of [
  { name: 'formats only the index when the working copy has an unstaged executable bit', trackFileMode: true },
  { name: 'keeps an ignored executable bit when syncing formatted content', trackFileMode: false },
]) {
  test(`the pre-commit hook ${name}`, { skip: process.platform === 'win32' }, (context) => {
    const file = 'entry.ts';
    const root = repository(context, { [file]: 'export const first = 1;\n' });
    const target = path.join(root, file);
    const staged = 'export const first={name:"entry"}\n';
    const formatted = "export const first = { name: 'entry' };\n";
    git(root, 'config', 'core.filemode', String(trackFileMode));
    fs.writeFileSync(target, staged);
    git(root, 'add', '--', file);
    fs.chmodSync(target, 0o755);
    const beforeInode = fs.statSync(target).ino;

    git(root, 'commit', '--quiet', '-m', 'Format source with a working mode change');

    assert.match(git(root, 'ls-tree', 'HEAD', '--', file), /^100644 blob /);
    assert.equal(git(root, 'show', `HEAD:${file}`), formatted);
    assert.equal(fs.statSync(target).mode & 0o777, 0o755);
    if (!trackFileMode) assert.notEqual(fs.statSync(target).ino, beforeInode);
    assert.equal(fs.readFileSync(target, 'utf8'), trackFileMode ? staged : formatted);
  });

  test(
    `the pre-commit hook ${name} after a late working mode change`,
    { skip: process.platform === 'win32' },
    (context) => {
      const file = 'entry.ts';
      const root = repository(context, { [file]: 'export const first = 1;\n' });
      const target = path.join(root, file);
      const staged = 'export const first={name:"entry"}\n';
      const formatted = "export const first = { name: 'entry' };\n";
      git(root, 'config', 'core.filemode', String(trackFileMode));
      fs.writeFileSync(target, staged);
      git(root, 'add', '--', file);

      const hook = hookWithLateWorkingChange(root, '  chmod 755 "$FIXTURE_ROOT/entry.ts"');
      assert.equal(hook.status, 0, hook.stderr + hook.stdout);
      assert.match(git(root, 'ls-files', '--stage', '--', file), /^100644 /);
      assert.equal(git(root, 'show', `:${file}`), formatted);
      assert.equal(fs.statSync(target).mode & 0o777, 0o755);
      assert.equal(fs.readFileSync(target, 'utf8'), trackFileMode ? staged : formatted);
    },
  );
}

test('a lint error in the staged snapshot leaves both copies untouched', (context) => {
  const file = 'entry.ts';
  const working = 'export const first = 1;\n';
  const root = repository(context, { [file]: working });
  const staged = 'export const first={name:"entry"}\nvar unused = 3;\n';
  fs.writeFileSync(path.join(root, file), staged);
  git(root, 'add', '--', file);
  fs.writeFileSync(path.join(root, file), working);
  const commit = spawnSync('git', ['commit', '--quiet', '-m', 'Reject staged lint error'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(commit.status, 1);
  assert.match(commit.stderr + commit.stdout, /eslint\(no-unused-vars\)/);
  assert.equal(git(root, 'show', `:${file}`), staged);
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), working);
});

async function holdIndexWithoutDeleteShare(
  indexPath: string,
  durationMs: number,
  waitForPath?: string,
): Promise<(kill?: boolean) => Promise<void>> {
  const script = [
    "$stream = [System.IO.File]::Open($env:INDEX_PATH, 'Open', 'Read', 'ReadWrite')",
    "Write-Output 'LOCKED'",
    'try {',
    '  if ($env:WAIT_PATH) {',
    '    $deadline = [DateTime]::UtcNow.AddSeconds(20)',
    // The hook creates its lock empty and fills it just before the rename, so wait for content to hold across the rename.
    '    while (-not ((Test-Path $env:WAIT_PATH) -and (Get-Item $env:WAIT_PATH).Length -gt 0) -and [DateTime]::UtcNow -lt $deadline) { Start-Sleep -Milliseconds 10 }',
    '  }',
    '  Start-Sleep -Milliseconds ([int]$env:HOLD_MS)',
    '} finally { $stream.Dispose() }',
  ].join('; ');
  const child = spawn('powershell', ['-NoProfile', '-Command', script], {
    env: { ...process.env, INDEX_PATH: indexPath, HOLD_MS: String(durationMs), WAIT_PATH: waitForPath ?? '' },
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true,
  });
  await new Promise<void>((resolve, reject) => {
    let out = '';
    child.stdout.on('data', (chunk: Buffer) => {
      out += chunk.toString('utf8');
      if (out.includes('LOCKED')) resolve();
    });
    child.on('error', reject);
    child.on('exit', (code) => {
      if (!out.includes('LOCKED')) reject(new Error(`Locker exited early (${code})`));
    });
  });
  return (kill = false) =>
    new Promise<void>((resolve) => {
      if (child.exitCode !== null) resolve();
      else {
        child.once('exit', () => resolve());
        if (kill) child.kill();
      }
    });
}

test(
  'the pre-commit hook retries transient Windows index rename failures and cleans up on persistent lock',
  { skip: process.platform !== 'win32' },
  async (context) => {
    const file = 'entry.ts';
    const unformatted = 'export const first={name:"entry"}\n';
    const formatted = "export const first = { name: 'entry' };\n";
    const root = repository(context, { [file]: 'export const first = 1;\n' });
    const indexPath = path.join(root, '.git', 'index');

    fs.writeFileSync(path.join(root, file), unformatted);
    git(root, 'add', '--', file);
    const waitShort = await holdIndexWithoutDeleteShare(indexPath, 1000, indexPath + '.lock');
    const recovered = spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
    });
    await waitShort();
    assert.equal(recovered.status, 0, recovered.stderr + recovered.stdout);
    assert.equal(git(root, 'show', `:${file}`), formatted);
    assert.equal(fs.existsSync(indexPath + '.lock'), false);

    fs.writeFileSync(path.join(root, file), unformatted);
    git(root, 'add', '--', file);
    const waitLong = await holdIndexWithoutDeleteShare(indexPath, 30_000);
    let failed: ReturnType<typeof spawnSync>;
    try {
      failed = spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
        cwd: root,
        encoding: 'utf8',
        windowsHide: true,
      });
    } finally {
      await waitLong(true);
    }
    assert.notEqual(failed.status, 0);
    assert.equal(git(root, 'show', `:${file}`), unformatted);
    assert.equal(fs.existsSync(indexPath + '.lock'), false);
  },
);

test('the pre-commit hook syncs staged files from an aliased checkout root', (context) => {
  const file = 'data.json';
  const root = repository(context, { [file]: '{}\n' });
  const alias = path.join(tempDirectory(context), 'checkout');
  fs.symlinkSync(root, alias, 'junction');
  git(root, 'config', 'core.autocrlf', 'false');
  fs.writeFileSync(path.join(root, file), '{"a":1}\n');
  git(root, 'add', '--', file);
  const result = spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
    cwd: alias,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(git(root, 'show', ':' + file), '{ "a": 1 }\n');
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), '{ "a": 1 }\n');
});

test(
  'the pre-commit hook retries Windows working file locks and preserves late edits',
  { skip: process.platform !== 'win32' },
  (context) => {
    const root = repository(context, { 'data.json': '{}\n' });
    git(root, 'config', 'core.autocrlf', 'false');
    const probe = path.join(root, 'busy.cjs');
    fs.writeFileSync(
      probe,
      `
const fs = require('node:fs');
const rename = fs.renameSync;
let busy = true;
fs.renameSync = (source, target) => {
  if (busy && source.includes('.loadwise-format-')) {
    busy = false;
    if (process.env.LATE_EDIT) fs.writeFileSync(target, process.env.LATE_EDIT);
    throw Object.assign(new Error('temporarily busy'), { code: 'EBUSY' });
  }
  return rename(source, target);
};
`,
    );
    for (const lateEdit of ['', '{"user":true}\n']) {
      fs.writeFileSync(path.join(root, 'data.json'), '{"a":1}\n');
      git(root, 'add', '--', 'data.json');
      const hook = spawnSync(process.execPath, ['--require', probe, path.join(hookDirectory, 'pre-commit.mjs')], {
        cwd: root,
        env: { ...process.env, LATE_EDIT: lateEdit },
        encoding: 'utf8',
        windowsHide: true,
      });
      assert.equal(hook.status, 0, hook.stderr);
      assert.equal(fs.readFileSync(path.join(root, 'data.json'), 'utf8'), lateEdit || '{ "a": 1 }\n');
      assert.equal(git(root, 'show', ':data.json'), '{ "a": 1 }\n');
      assert.equal(
        fs.readdirSync(root).some((name) => name.startsWith('.loadwise-format-')),
        false,
      );
    }
  },
);

test('the pre-commit hook syncs a fully staged JSON file from normal and uppercase Windows cwd', (context) => {
  const file = 'data.json';
  const unformatted = '{"a":1,"b":2}\n';
  const formatted = '{ "a": 1, "b": 2 }\n';
  const root = repository(context, { [file]: '{"a":1}\n' });
  git(root, 'config', 'core.autocrlf', 'false');
  fs.writeFileSync(path.join(root, file), unformatted);
  git(root, 'add', '--', file);
  const normal = spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(normal.status, 0, normal.stderr + normal.stdout);
  assert.equal(git(root, 'show', `:${file}`), formatted);
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), formatted);

  if (process.platform === 'win32') {
    fs.writeFileSync(path.join(root, file), unformatted);
    git(root, 'add', '--', file);
    const upper = spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
      cwd: root.toUpperCase(),
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.equal(upper.status, 0, upper.stderr + upper.stdout);
    assert.equal(git(root, 'show', `:${file}`), formatted);
    assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), formatted);
  }
});

test('the pre-commit hook uses a staged rename to .prettierrc and preserves working edits', (context) => {
  const file = 'entry.ts';
  const root = repository(context, { [file]: "export const label = 'initial';\n" });
  const stagedSettings = git(root, 'show', 'HEAD:.prettierrc.json');
  git(root, 'mv', '.prettierrc.json', '.prettierrc');
  fs.writeFileSync(path.join(root, file), 'export const label="staged"\n');
  git(root, 'add', '--', file);
  const workingSettings = '{"singleQuote":false}\n';
  const workingSource = 'export const label="working"\n';
  fs.writeFileSync(path.join(root, '.prettierrc'), workingSettings);
  fs.writeFileSync(path.join(root, file), workingSource);

  const result = spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(result.status, 0, result.stderr + result.stdout);
  assert.equal(git(root, 'show', `:${file}`), "export const label = 'staged';\n");
  assert.equal(git(root, 'show', ':.prettierrc'), stagedSettings);
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), workingSource);
  assert.equal(fs.readFileSync(path.join(root, '.prettierrc'), 'utf8'), workingSettings);
});

test('the pre-commit hook leaves partially staged JSON working edits untouched from uppercase Windows cwd', (context) => {
  const file = 'data.json';
  const staged = '{"a":1,"b":2}\n';
  const working = '{"a":1,"b":2,"c":3}\n';
  const formatted = '{ "a": 1, "b": 2 }\n';
  const root = repository(context, { [file]: '{"a":1}\n' });
  git(root, 'config', 'core.autocrlf', 'false');
  fs.writeFileSync(path.join(root, file), staged);
  git(root, 'add', '--', file);
  fs.writeFileSync(path.join(root, file), working);
  const cwd = process.platform === 'win32' ? root.toUpperCase() : root;
  const result = spawnSync(process.execPath, [path.join(hookDirectory, 'pre-commit.mjs')], {
    cwd,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(result.status, 0, result.stderr + result.stdout);
  assert.equal(git(root, 'show', `:${file}`), formatted);
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), working);
});
