import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { isolateHistory } from '../history-test-state.js';
import { tempDirectory } from '../temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
isolateHistory();
const blockMarker = '# >>> loadwise pre-commit';
const hasSh = spawnSync('sh', ['-c', 'exit 0']).status === 0;

function git(cwd: string, ...args: string[]) {
  const result = spawnSync('git', args, { cwd, encoding: 'utf8', windowsHide: true });
  assert.equal(result.status, 0, result.stderr);
  return result.stdout + result.stderr;
}

function repository(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-hook-');
  spawnSync('git', ['init', '-q'], { cwd: root });
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  const installHook = (...args: string[]) =>
    spawnSync(process.execPath, [bin, 'agent', 'init', ...args], { cwd: root, encoding: 'utf8' });
  const hookFile = path.join(root, '.git', 'hooks', 'pre-commit');
  return { root, installHook, hookFile };
}

test('--hook block writes an executable hook once and rerunning does not duplicate it', (context) => {
  const { installHook, hookFile } = repository(context);
  assert.equal(installHook('--hook', 'block').status, 0);
  const first = fs.readFileSync(hookFile, 'utf8');
  assert.ok(first.startsWith('#!/bin/sh\n'));
  assert.match(first, /node_modules\/\.bin\/loadwise check --staged \|\| exit 1/);
  assert.match(first, /fi \) \|\| exit 1/);
  assert.doesNotMatch(first, /exit 0/);
  if (process.platform !== 'win32') assert.ok(fs.statSync(hookFile).mode & 0o100);
  installHook('--hook', 'block');
  assert.equal(fs.readFileSync(hookFile, 'utf8'), first);
  assert.equal(first.match(/>>> loadwise pre-commit/g)?.length, 1);
});

test('--hook without a value means warn, and switching mode replaces only the block', (context) => {
  const { installHook, hookFile } = repository(context);
  installHook('--hook');
  assert.match(fs.readFileSync(hookFile, 'utf8'), /--staged \|\| true/);
  installHook('--hook', 'block');
  const text = fs.readFileSync(hookFile, 'utf8');
  assert.match(text, /--staged \|\| exit 1/);
  assert.doesNotMatch(text, /\|\| true/);
});

test('an existing hook is kept and the block is appended; --hook off removes only the block', (context) => {
  const { installHook, hookFile } = repository(context);
  const original = '#!/bin/sh\necho other tool\n';
  fs.mkdirSync(path.dirname(hookFile), { recursive: true });
  fs.writeFileSync(hookFile, original);
  installHook('--hook', 'warn');
  const installed = fs.readFileSync(hookFile, 'utf8');
  assert.ok(installed.startsWith(original));
  assert.ok(installed.includes(blockMarker));
  assert.equal(installHook('--hook', 'off').status, 0);
  assert.equal(fs.readFileSync(hookFile, 'utf8'), original);
  assert.match(installHook('--hook', 'off').stdout, /No loadwise pre-commit block to remove/);
});

test('--hook off deletes a hook that only held the loadwise block', (context) => {
  const { installHook, hookFile } = repository(context);
  installHook('--hook', 'block');
  assert.equal(installHook('--hook', 'off').status, 0);
  assert.equal(fs.existsSync(hookFile), false);
});

test('.husky takes precedence and core.hooksPath is honoured', (context) => {
  const husky = repository(context);
  fs.mkdirSync(path.join(husky.root, '.husky'));
  husky.installHook('--hook', 'warn');
  assert.ok(fs.readFileSync(path.join(husky.root, '.husky', 'pre-commit'), 'utf8').includes(blockMarker));
  assert.equal(fs.existsSync(husky.hookFile), false);

  const custom = repository(context);
  fs.mkdirSync(path.join(custom.root, '.husky'));
  spawnSync('git', ['config', 'core.hooksPath', 'custom-hooks'], { cwd: custom.root });
  custom.installHook('--hook', 'warn');
  assert.ok(fs.readFileSync(path.join(custom.root, 'custom-hooks', 'pre-commit'), 'utf8').includes(blockMarker));
});

test('a linked checkout recognizes shared hooks through an aliased common directory', (context) => {
  const { root, hookFile } = repository(context);
  const linked = tempDirectory(context, 'loadwise-linked-alias-');
  const alias = path.join(linked, 'primary');
  fs.symlinkSync(root, alias, 'junction');
  const metadata = path.join(root, '.git/worktrees/linked');
  fs.mkdirSync(metadata, { recursive: true });
  fs.writeFileSync(path.join(linked, '.git'), `gitdir: ${metadata}\n`);
  fs.writeFileSync(path.join(metadata, 'commondir'), path.join(alias, '.git') + '\n');
  fs.writeFileSync(path.join(metadata, 'gitdir'), path.join(linked, '.git') + '\n');
  fs.writeFileSync(path.join(metadata, 'HEAD'), 'ref: refs/heads/linked\n');
  const result = spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'block'], {
    cwd: linked,
    encoding: 'utf8',
    env: { ...process.env, GIT_COMMON_DIR: path.join(alias, '.git') },
  });
  assert.equal(result.status, 2, result.stdout);
  assert.match(result.stderr, /shared.*other worktrees/i);
  assert.equal(fs.existsSync(hookFile), false);
});

test('linked checkout keeps shared hooks untouched while preparing, removing and restoring local hooks', (context) => {
  const { root, hookFile } = repository(context);
  const linked = tempDirectory(context, 'loadwise-linked-hook-');
  git(root, '-c', 'user.email=test@example.invalid', '-c', 'user.name=Test', 'commit', '--allow-empty', '-qm', 'base');
  git(root, 'worktree', 'add', '--detach', linked);
  const install = (temporaryHooksPath?: string, mode: 'block' | 'off' = 'block') =>
    spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', mode], {
      cwd: linked,
      encoding: 'utf8',
      env: temporaryHooksPath
        ? {
            ...process.env,
            GIT_CONFIG_COUNT: '1',
            GIT_CONFIG_KEY_0: 'core.hooksPath',
            GIT_CONFIG_VALUE_0: temporaryHooksPath,
          }
        : process.env,
    });

  const shared = install();
  assert.equal(shared.status, 2);
  assert.match(shared.stderr, /shared.*other worktrees/i);
  assert.match(shared.stderr, /if the shared hooks directory is inside the primary checkout/i);
  assert.match(shared.stderr, /test the replacement hooks before switching/i);
  assert.match(shared.stderr, /operator-owned, ignored and untracked/);
  assert.match(shared.stderr, /all worktrees that inherit it/);
  assert.match(shared.stderr, /git config --worktree core\.hooksPath \.loadwise-hooks/);
  assert.equal(fs.existsSync(hookFile), false);

  const outsideFolder = tempDirectory(context, 'loadwise-external-hooks-');
  git(root, 'config', 'core.hooksPath', outsideFolder);
  const outside = install();
  assert.equal(outside.status, 2);
  assert.match(outside.stderr, /Refusing to write git hook outside repository root/);
  assert.doesNotMatch(outside.stderr, /shared.*other worktrees/i);
  assert.equal(fs.existsSync(path.join(outsideFolder, 'pre-commit')), false);

  git(root, 'config', '--unset', 'core.hooksPath');
  const sharedCheck = '#!/bin/sh\necho existing-shared-check\n';
  fs.writeFileSync(hookFile, sharedCheck, { mode: 0o755 });
  const localFolder = path.join(linked, '.loadwise-hooks');
  fs.mkdirSync(localFolder);
  const localHook = path.join(localFolder, 'pre-commit');
  fs.copyFileSync(hookFile, localHook);
  assert.equal(install(outsideFolder).status, 2);
  assert.match(git(linked, 'hook', 'run', 'pre-commit'), /existing-shared-check/);
  const local = install('.loadwise-hooks');
  assert.equal(local.status, 0, local.stderr);
  assert.equal(fs.readFileSync(hookFile, 'utf8'), sharedCheck);
  const replacement = fs.readFileSync(localHook, 'utf8');
  assert.ok(replacement.startsWith(sharedCheck));
  assert.match(replacement, /loadwise check --staged/);
  const activeHooks = () =>
    spawnSync('git', ['rev-parse', '--git-path', 'hooks'], { cwd: linked, encoding: 'utf8' }).stdout.trim();
  assert.equal(path.resolve(linked, activeHooks()), path.dirname(hookFile));
  assert.match(
    git(linked, '-c', 'core.hooksPath=.loadwise-hooks', 'hook', 'run', 'pre-commit'),
    /existing-shared-check/,
  );
  git(root, 'config', 'extensions.worktreeConfig', 'true');
  git(linked, 'config', '--worktree', 'core.hooksPath', '.loadwise-hooks');
  assert.equal(path.resolve(linked, activeHooks()), localFolder);
  assert.equal(fs.readFileSync(hookFile, 'utf8'), sharedCheck);

  const updatedShared = replacement + 'echo updated-shared-check\n';
  fs.writeFileSync(hookFile, updatedShared);
  assert.doesNotMatch(git(linked, 'hook', 'run', 'pre-commit'), /updated-shared-check/);

  git(linked, 'config', '--worktree', '--unset', 'core.hooksPath');
  assert.equal(path.resolve(linked, activeHooks()), path.dirname(hookFile));
  assert.match(git(linked, 'hook', 'run', 'pre-commit'), /updated-shared-check/);

  const blockedRemoval = install(undefined, 'off');
  assert.equal(blockedRemoval.status, 2);
  assert.match(blockedRemoval.stderr, /remove Loadwise only here/);
  assert.match(blockedRemoval.stderr, /confirm the Loadwise block is absent/);
  assert.doesNotMatch(blockedRemoval.stderr, /rerun this command.*primary checkout/i);
  assert.equal(fs.readFileSync(hookFile, 'utf8'), updatedShared);

  fs.copyFileSync(hookFile, localHook);
  const removed = install('.loadwise-hooks', 'off');
  assert.equal(removed.status, 0, removed.stderr);
  assert.doesNotMatch(fs.readFileSync(localHook, 'utf8'), /loadwise check --staged/);
  assert.match(
    git(linked, '-c', 'core.hooksPath=.loadwise-hooks', 'hook', 'run', 'pre-commit'),
    /updated-shared-check/,
  );
  assert.equal(fs.readFileSync(hookFile, 'utf8'), updatedShared);
});

test('a temporary hooks path leaves Husky and Lefthook routing intact in a linked checkout', (context) => {
  const { root } = repository(context);
  const linked = tempDirectory(context, 'loadwise-linked-manager-');
  git(root, '-c', 'user.email=test@example.invalid', '-c', 'user.name=Test', 'commit', '--allow-empty', '-qm', 'base');
  git(root, 'worktree', 'add', '--detach', linked);
  git(root, 'config', 'core.hooksPath', '.husky/_');
  const managedHook = path.join(linked, '.husky', 'pre-commit');
  fs.mkdirSync(path.join(linked, '.husky', '_'), { recursive: true });
  fs.writeFileSync(managedHook, '#!/bin/sh\necho existing-manager-check\n', { mode: 0o755 });
  fs.writeFileSync(path.join(linked, '.husky', '_', 'pre-commit'), '#!/bin/sh\nexec sh .husky/pre-commit\n', {
    mode: 0o755,
  });
  const preparedHook = path.join(linked, '.loadwise-hooks', 'pre-commit');
  fs.mkdirSync(path.dirname(preparedHook));
  const prepared = '#!/bin/sh\necho prepared-check\n';
  fs.writeFileSync(preparedHook, prepared, { mode: 0o755 });
  const install = () =>
    spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'block'], {
      cwd: linked,
      encoding: 'utf8',
      windowsHide: true,
      env: {
        ...process.env,
        GIT_CONFIG_COUNT: '1',
        GIT_CONFIG_KEY_0: 'core.hooksPath',
        GIT_CONFIG_VALUE_0: '.loadwise-hooks',
      },
    });
  const husky = install();
  assert.equal(husky.status, 0, husky.stderr);
  const installed = fs.readFileSync(managedHook, 'utf8');
  assert.ok(installed.includes(blockMarker));
  assert.match(git(linked, 'hook', 'run', 'pre-commit'), /existing-manager-check/);
  assert.equal(fs.readFileSync(preparedHook, 'utf8'), prepared);
  const config = path.join(linked, 'lefthook.yml');
  fs.writeFileSync(config, 'pre-commit:\n  commands: {}\n');
  const lefthook = install();
  assert.equal(lefthook.status, 0, lefthook.stderr);
  assert.match(lefthook.stdout, /loadwise check --staged/);
  assert.equal(fs.readFileSync(config, 'utf8'), 'pre-commit:\n  commands: {}\n');
  assert.equal(fs.readFileSync(managedHook, 'utf8'), installed);
  assert.equal(fs.readFileSync(preparedHook, 'utf8'), prepared);
  assert.equal(git(linked, 'config', '--get', 'core.hooksPath').trim(), '.husky/_');
});

test('nested linked Git checks cover root hook paths and distinguish repository config rollback', (context) => {
  const { root } = repository(context);
  fs.mkdirSync(path.join(root, 'nested'));
  fs.writeFileSync(path.join(root, 'nested', 'package.json'), '{}');
  git(root, 'add', '.');
  const commit = (message: string) =>
    git(root, '-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', 'commit', '-qm', message);
  commit('trusted checkout');
  const trusted = git(root, 'rev-parse', 'HEAD').trim();
  const linked = tempDirectory(context, 'loadwise-docs-linked-');
  git(root, 'worktree', 'add', '--detach', linked, trusted);
  const nested = path.join(linked, 'nested');
  fs.mkdirSync(path.join(root, '.loadwise-hooks'));
  fs.writeFileSync(path.join(root, '.loadwise-hooks', 'pre-commit'), '# inert verification fixture\n');
  git(root, 'add', '-f', '--', '.loadwise-hooks/pre-commit');
  commit('root hook path in target tree');
  const target = git(root, 'rev-parse', 'HEAD').trim();
  assert.equal(git(nested, 'ls-tree', '-r', '--name-only', target, '--', '.loadwise-hooks').trim(), '');
  const rootHookPaths = (revision: string) =>
    git(nested, 'ls-tree', '-r', '--name-only', '--full-tree', revision, '--', '.loadwise-hooks').trim();
  assert.equal(rootHookPaths(target), '.loadwise-hooks/pre-commit');
  assert.equal(rootHookPaths(trusted), '');

  git(root, 'config', '--local', 'core.hooksPath', '.shared-hooks');
  assert.equal(git(nested, 'config', '--get', 'core.hooksPath').trim(), '.shared-hooks');
  git(root, 'config', '--local', 'extensions.worktreeConfig', 'true');
  git(nested, 'config', '--worktree', 'core.hooksPath', '.loadwise-hooks');
  assert.equal(git(nested, 'config', '--get', 'core.hooksPath').trim(), '.loadwise-hooks');
  assert.equal(git(root, 'config', '--get', 'core.hooksPath').trim(), '.shared-hooks');
  const configScopes = (checkout: string) => git(checkout, 'config', '--show-scope', '--name-only', '--list');
  assert.match(configScopes(nested), /^worktree\s+core\.hookspath$/m);
  git(nested, 'config', '--worktree', '--unset', 'core.hooksPath');
  assert.equal(git(nested, 'config', '--get', 'core.hooksPath').trim(), '.shared-hooks');
  assert.equal(git(root, 'config', '--local', '--get', 'extensions.worktreeConfig').trim(), 'true');
  assert.doesNotMatch(configScopes(nested), /^worktree\s+/m);
  assert.doesNotMatch(configScopes(root), /^worktree\s+/m);
  git(root, 'config', '--local', '--unset', 'extensions.worktreeConfig');
  assert.equal(git(nested, 'config', '--get', 'core.hooksPath').trim(), '.shared-hooks');
});

test('a primary checkout with a separate Git directory keeps the outside-root refusal', (context) => {
  const checkout = tempDirectory(context, 'loadwise-separate-checkout-');
  const gitDir = tempDirectory(context, 'loadwise-separate-gitdir-');
  const setup = spawnSync('git', ['init', '-q', '--separate-git-dir', gitDir, checkout], { encoding: 'utf8' });
  assert.equal(setup.status, 0, setup.stderr);
  const result = spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'warn'], {
    cwd: checkout,
    encoding: 'utf8',
  });
  assert.equal(result.status, 2);
  assert.match(result.stderr, /Refusing to write git hook outside repository root/);
  assert.doesNotMatch(result.stderr, /shared.*other worktrees/i);
  const linked = tempDirectory(context, 'loadwise-linked-separate-gitdir-');
  const commit = spawnSync(
    'git',
    ['-c', 'user.email=test@example.invalid', '-c', 'user.name=Test', 'commit', '--allow-empty', '-qm', 'base'],
    { cwd: checkout, encoding: 'utf8' },
  );
  assert.equal(commit.status, 0, commit.stderr);
  const add = spawnSync('git', ['worktree', 'add', '--detach', linked], { cwd: checkout, encoding: 'utf8' });
  assert.equal(add.status, 0, add.stderr);
  const linkedResult = spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'warn'], {
    cwd: linked,
    encoding: 'utf8',
  });
  assert.equal(linkedResult.status, 2);
  assert.match(linkedResult.stderr, /if the shared hooks directory is inside the primary checkout/i);
  assert.equal(fs.existsSync(path.join(gitDir, 'hooks', 'pre-commit')), false);
});

test('lefthook is not edited; the command to add is printed', (context) => {
  const { root, installHook, hookFile } = repository(context);
  fs.writeFileSync(path.join(root, 'lefthook.yml'), 'pre-commit:\n  commands: {}\n');
  const result = installHook('--hook', 'block');
  assert.match(result.stdout, /run: 'cd "\." && node_modules\/\.bin\/loadwise check --staged'$/m);
  assert.match(installHook('--hook', 'warn').stdout, /check --staged \|\| true/);
  assert.equal(fs.readFileSync(path.join(root, 'lefthook.yml'), 'utf8'), 'pre-commit:\n  commands: {}\n');
  assert.equal(fs.existsSync(hookFile), false);
});

test('a project below the git root is entered by the hook, including leading-dash directories', (context) => {
  const { root } = repository(context);
  const projectDirectory = path.join(root, 'apps', 'api');
  fs.mkdirSync(projectDirectory, { recursive: true });
  fs.writeFileSync(path.join(projectDirectory, 'package.json'), '{}');
  const result = spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'block'], {
    cwd: projectDirectory,
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  const hookText = fs.readFileSync(path.join(root, '.git', 'hooks', 'pre-commit'), 'utf8');
  assert.match(hookText, /cd "\.\/apps\/api" &&/);
  assert.match(hookText, /elif \[ -x \.\.\/\.\.\/node_modules\/\.bin\/loadwise \]; then/);
  assert.match(hookText, /\.\.\/\.\.\/node_modules\/\.bin\/loadwise check --staged \|\| exit 1/);

  const dashRepo = repository(context);
  const dashProject = path.join(dashRepo.root, '-app');
  fs.mkdirSync(dashProject, { recursive: true });
  fs.writeFileSync(path.join(dashProject, 'package.json'), '{}');
  const dashInit = spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'block'], {
    cwd: dashProject,
    encoding: 'utf8',
  });
  assert.equal(dashInit.status, 0, dashInit.stderr);
  const dashHook = path.join(dashRepo.root, '.git', 'hooks', 'pre-commit');
  assert.match(fs.readFileSync(dashHook, 'utf8'), /cd "\.\/-app" &&/);
  if (hasSh) {
    const binDirectory = path.join(dashProject, 'node_modules', '.bin');
    fs.mkdirSync(binDirectory, { recursive: true });
    fs.writeFileSync(path.join(binDirectory, 'loadwise'), '#!/bin/sh\necho "checker ran: $*"\nexit 1\n', {
      mode: 0o755,
    });
    const blocked = spawnSync('sh', [dashHook], { cwd: dashRepo.root, encoding: 'utf8' });
    assert.equal(blocked.status, 1);
    assert.match(blocked.stdout, /checker ran: check --staged/);
    const warnInit = spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'warn'], {
      cwd: dashProject,
      encoding: 'utf8',
    });
    assert.equal(warnInit.status, 0, warnInit.stderr);
    const warned = spawnSync('sh', [dashHook], { cwd: dashRepo.root, encoding: 'utf8' });
    assert.equal(warned.status, 0);
    assert.match(warned.stdout, /checker ran: check --staged/);
  }
  fs.writeFileSync(path.join(dashRepo.root, 'lefthook.yml'), 'pre-commit:\n  commands: {}\n');
  const lefthook = spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'block'], {
    cwd: dashProject,
    encoding: 'utf8',
  });
  assert.equal(lefthook.status, 0, lefthook.stderr);
  assert.match(lefthook.stdout, /cd "\.\/-app" && node_modules\/\.bin\/loadwise check --staged/);
});

test('agent init without --hook leaves git hooks alone and the AGENTS.md block explains the commit hook', (context) => {
  const { root, installHook, hookFile } = repository(context);
  installHook();
  assert.equal(fs.existsSync(hookFile), false);
  const agents = fs.readFileSync(path.join(root, 'AGENTS.md'), 'utf8');
  assert.match(agents, /loadwise check --staged/);
  assert.match(agents, /--no-verify/);
});

test('perf agent init and maint agent init install the same single hook', (context) => {
  const { root, hookFile } = repository(context);
  for (const checker of ['perf', 'maint']) {
    const result = spawnSync(process.execPath, [bin, checker, 'agent', 'init', '--hook', 'block'], {
      cwd: root,
      encoding: 'utf8',
    });
    assert.equal(result.status, 0, result.stderr);
  }
  assert.equal(fs.readFileSync(hookFile, 'utf8').split(blockMarker).length, 2);
});

// Runs the generated hook with a fake checker that reports findings, to prove block fails and warn
// does not.
function runHook(root: string, hookFile: string, checkerExitCode: number) {
  const binDirectory = path.join(root, 'node_modules', '.bin');
  fs.mkdirSync(binDirectory, { recursive: true });
  fs.writeFileSync(
    path.join(binDirectory, 'loadwise'),
    `#!/bin/sh\necho "checker ran: $*"\nexit ${checkerExitCode}\n`,
    {
      mode: 0o755,
    },
  );
  return spawnSync('sh', [hookFile], { cwd: root, encoding: 'utf8' });
}

test('block mode fails the hook when the checker fails, warn mode does not', { skip: !hasSh }, (context) => {
  const { root, installHook, hookFile } = repository(context);
  installHook('--hook', 'block');
  const blocked = runHook(root, hookFile, 1);
  assert.equal(blocked.status, 1);
  assert.match(blocked.stdout, /checker ran: check --staged/);
  assert.equal(runHook(root, hookFile, 0).status, 0);
  installHook('--hook', 'warn');
  assert.equal(runHook(root, hookFile, 1).status, 0);
});

test('the hook skips quietly when the checker is not installed', { skip: !hasSh }, (context) => {
  const { root, installHook, hookFile } = repository(context);
  installHook('--hook', 'block');
  const result = spawnSync('sh', [hookFile], { cwd: root, encoding: 'utf8' });
  assert.equal(result.status, 0);
  assert.match(result.stdout, /loadwise: not installed here, skipped/);
});

test('a nested hook ignores CDPATH and only block mode stops on a missing package', { skip: !hasSh }, (context) => {
  const { root, hookFile } = repository(context);
  const project = path.join(root, 'apps', 'api');
  const otherBranch = path.join(root, 'other-branch');
  fs.mkdirSync(otherBranch);
  for (const folder of [project, path.join(root, 'shadow', 'apps', 'api')]) {
    const bin = path.join(folder, 'node_modules', '.bin');
    fs.mkdirSync(bin, { recursive: true });
    const output = folder === project ? 'own' : 'other';
    fs.writeFileSync(path.join(bin, 'loadwise'), `#!/bin/sh\necho ${output}\n`, { mode: 0o755 });
  }
  const run = (cwd: string) =>
    spawnSync('sh', ['-e', hookFile], { cwd, encoding: 'utf8', env: { ...process.env, CDPATH: 'shadow' } });

  const installHook = (mode: string) =>
    spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', mode], { cwd: project, encoding: 'utf8' });
  fs.writeFileSync(path.join(project, 'package.json'), '{}');
  installHook('block');
  fs.appendFileSync(hookFile, 'echo continued\n');
  assert.equal(run(otherBranch).status, 1);
  installHook('warn');
  const missing = run(otherBranch);
  assert.equal(missing.status, 0, missing.stderr);
  assert.equal(missing.stdout.trim(), 'continued');
  assert.deepEqual(run(root).stdout.trim().split(/\r?\n/), ['own', 'continued']);
});

test(
  'a nested workspace project uses a hoisted repository-root binary without leaving the package',
  { skip: !hasSh },
  (context) => {
    const { root, hookFile } = repository(context);
    const projectDirectory = path.join(root, 'apps', 'api');
    fs.mkdirSync(projectDirectory, { recursive: true });
    fs.writeFileSync(path.join(projectDirectory, 'package.json'), '{}');
    const install = spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'block'], {
      cwd: projectDirectory,
      encoding: 'utf8',
    });
    assert.equal(install.status, 0, install.stderr);

    const rootBin = path.join(root, 'node_modules', '.bin');
    fs.mkdirSync(rootBin, { recursive: true });
    fs.writeFileSync(path.join(rootBin, 'loadwise'), '#!/bin/sh\necho "hoisted pwd=$(pwd) args=$*"\nexit 1\n', {
      mode: 0o755,
    });

    const blocked = spawnSync('sh', [hookFile], { cwd: root, encoding: 'utf8' });
    assert.equal(blocked.status, 1);
    assert.match(blocked.stdout, /hoisted pwd=.*apps[/\\]api args=check --staged/);

    const warnInstall = spawnSync(process.execPath, [bin, 'agent', 'init', '--hook', 'warn'], {
      cwd: projectDirectory,
      encoding: 'utf8',
    });
    assert.equal(warnInstall.status, 0, warnInstall.stderr);
    const warned = spawnSync('sh', [hookFile], { cwd: root, encoding: 'utf8' });
    assert.equal(warned.status, 0);
    assert.match(warned.stdout, /hoisted pwd=.*apps[/\\]api args=check --staged/);

    const localBin = path.join(projectDirectory, 'node_modules', '.bin');
    fs.mkdirSync(localBin, { recursive: true });
    fs.writeFileSync(path.join(localBin, 'loadwise'), '#!/bin/sh\necho "local-bin"\nexit 0\n', { mode: 0o755 });
    const preferred = spawnSync('sh', [hookFile], { cwd: root, encoding: 'utf8' });
    assert.equal(preferred.status, 0);
    assert.match(preferred.stdout, /local-bin/);
  },
);

test('--hook leaves a pre-commit file that is not UTF-8 byte for byte', (context) => {
  const { installHook, hookFile } = repository(context);
  const original = Buffer.from('#!/bin/sh\necho café\n', 'latin1');
  fs.mkdirSync(path.dirname(hookFile), { recursive: true });
  fs.writeFileSync(hookFile, original);
  for (const mode of ['warn', 'off']) {
    const result = installHook('--hook', mode);
    assert.equal(result.status, 2);
    assert.match(result.stderr, /not UTF-8 text/);
    assert.deepEqual(fs.readFileSync(hookFile), original);
  }
});
