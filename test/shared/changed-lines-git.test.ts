// How `--changed-since` and `--staged` use git: which commit they compare with, what they refuse to run and how
// they explain a failure.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { readChangedRanges } from '../../lib/shared/changed-lines.js';
import { mergeBaseSince } from '../../lib/shared/system/git-merge-base.js';
import { tempDirectory } from './temp-project.js';

const threeLines = 'export const one = 1;\nexport const two = 2;\nexport const three = 3;\n';
const readOptions = { pathspecs: ['.'], keepUnchangedRenames: false };

function git(root: string, ...args: string[]): void {
  execFileSync('git', ['-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', ...args], {
    cwd: root,
    stdio: 'ignore',
    windowsHide: true,
  });
}

function write(root: string, file: string, text: string): void {
  fs.writeFileSync(path.join(root, file), text);
}

function repositoryOnMain(context: TestContext): string {
  const root = tempDirectory(context, 'loadwise-changed-git-');
  git(root, 'init', '-q');
  git(root, 'checkout', '-q', '-b', 'main');
  write(root, 'branch-file.ts', threeLines);
  write(root, 'main-file.ts', threeLines);
  git(root, 'add', '.');
  git(root, 'commit', '-qm', 'base');
  return root;
}

function changedFiles(root: string, since: string): string[] {
  return [...readChangedRanges(root, { since }, readOptions).keys()];
}

test('merge-base resolution preserves whitespace at the end of a repository name', (context) => {
  // A nonbreaking space is a valid final character on Windows too.
  const name = 'workspace\u00a0';
  const root = path.join(tempDirectory(context), name);
  fs.mkdirSync(root);
  git(root, 'init', '-q');
  git(root, 'commit', '--allow-empty', '-qm', 'base');
  assert.equal(path.basename(mergeBaseSince('HEAD', root).top), name);
});

test('--changed-since ignores what the ref gained after the branch point', (context) => {
  const root = repositoryOnMain(context);
  git(root, 'branch', 'feature');
  write(root, 'main-file.ts', threeLines.replace('two = 2', 'two = 20'));
  git(root, 'commit', '-qam', 'main moves on');
  git(root, 'checkout', '-q', 'feature');
  write(root, 'branch-file.ts', threeLines.replace('three = 3', 'three = 30'));
  assert.deepEqual(readChangedRanges(root, { since: 'main' }, readOptions), new Map([['branch-file.ts', [[3, 3]]]]));
});

test('--changed-since falls back to the ref and says so when there is no merge base', (context) => {
  const root = repositoryOnMain(context);
  git(root, 'checkout', '-q', '--orphan', 'unrelated');
  git(root, 'commit', '-qm', 'unrelated root');
  write(root, 'branch-file.ts', threeLines.replace('one = 1', 'one = 10'));
  const notes: string[] = [];
  context.mock.method(process.stderr, 'write', (note: string) => notes.push(note));
  assert.deepEqual(changedFiles(root, 'main'), ['branch-file.ts']);
  changedFiles(root, 'main');
  assert.equal(notes.length, 1);
  assert.match(notes[0], /no merge base between main and HEAD; comparing with main itself/);
});

test('--changed-since explains how to fetch a ref a shallow checkout lacks', (context) => {
  const root = repositoryOnMain(context);
  assert.throws(
    () => changedFiles(root, 'origin/main'),
    /^Error: --changed-since could not read git changes: .*fetch-depth: 0/s,
  );
});

test('a missing ref and a branch without a commit are each explained in one sentence', (context) => {
  const root = repositoryOnMain(context);
  assert.throws(() => changedFiles(root, 'origin/main'), {
    message:
      '--changed-since could not read git changes: Git cannot find the commit or branch `origin/main`. Check the name, or fetch it first (for example `git fetch origin main`); in GitHub Actions set `fetch-depth: 0` on actions/checkout.',
  });
  git(root, 'checkout', '-q', '--orphan', 'empty');
  for (const since of ['main', 'HEAD']) {
    assert.throws(() => changedFiles(root, since), {
      message:
        '--changed-since could not read git changes: the current branch has no commit yet. Make a first commit, or check the staged files with --staged.',
    });
  }
});

test('a directory that does not exist is not reported as git missing', (context) => {
  const missing = path.join(tempDirectory(context, 'loadwise-changed-git-'), 'missing');
  assert.throws(() => changedFiles(missing, 'HEAD'), /directory not found: .*missing/);
  assert.throws(() => readChangedRanges(missing, { staged: true }, readOptions), /directory not found/);
});

test('a repository config cannot run its core.fsmonitor program', (context) => {
  const root = repositoryOnMain(context);
  const scripts = tempDirectory(context, 'loadwise-fsmonitor-script-');
  const marker = path.join(scripts, 'ran.txt').replaceAll('\\', '/');
  const script = path.join(scripts, 'fsmonitor.cjs').replaceAll('\\', '/');
  write(scripts, 'fsmonitor.cjs', `require('node:fs').writeFileSync(${JSON.stringify(marker)}, 'ran');\n`);
  write(root, 'branch-file.ts', threeLines.replace('one = 1', 'one = 10'));
  git(root, 'add', '.');
  // Set last: this fixture's own git commands would run the program too.
  git(root, 'config', 'core.fsmonitor', `node "${script}"`);
  assert.deepEqual(changedFiles(root, 'HEAD'), ['branch-file.ts']);
  assert.deepEqual([...readChangedRanges(root, { staged: true }, readOptions).keys()], ['branch-file.ts']);
  assert.equal(fs.existsSync(marker), false);
});

function repositoryWithFilter(context: TestContext, required: boolean): { root: string; marker: string } {
  const root = repositoryOnMain(context);
  const scripts = tempDirectory(context, 'loadwise-filter-script-');
  const marker = path.join(scripts, 'ran.txt').replaceAll('\\', '/');
  const script = path.join(scripts, 'clean.cjs').replaceAll('\\', '/');
  write(scripts, 'clean.cjs', `require('node:fs').writeFileSync(${JSON.stringify(marker)}, 'ran');\n`);
  write(root, '.gitattributes', '* filter=evil\n');
  git(root, 'add', '.');
  git(root, 'commit', '-qm', 'attributes');
  write(root, 'branch-file.ts', threeLines.replace('one = 1', 'one = 10'));
  // Set last: this fixture's own git commands would run the filter too.
  git(root, 'config', 'filter.evil.clean', `node "${script}"`);
  if (required) git(root, 'config', 'filter.evil.required', 'true');
  return { root, marker };
}

test('a repository config cannot run its clean filter', (context) => {
  const { root, marker } = repositoryWithFilter(context, false);
  assert.deepEqual(readChangedRanges(root, { since: 'HEAD' }, readOptions), new Map([['branch-file.ts', [[1, 1]]]]));
  assert.equal(fs.existsSync(marker), false);
});

test('a required repository filter does not make the scan fail', (context) => {
  const { root, marker } = repositoryWithFilter(context, true);
  assert.deepEqual(changedFiles(root, 'HEAD'), ['branch-file.ts']);
  assert.equal(fs.existsSync(marker), false);
});

interface PlantedProgram {
  marker: string;
  /** A shell command that creates the marker when git runs it. */
  command: string;
}

function plantedProgram(context: TestContext): PlantedProgram {
  const scripts = tempDirectory(context, 'loadwise-planted-script-');
  const marker = path.join(scripts, 'ran.txt').replaceAll('\\', '/');
  const script = path.join(scripts, 'program.cjs').replaceAll('\\', '/');
  write(scripts, 'program.cjs', `require('node:fs').writeFileSync(${JSON.stringify(marker)}, 'ran');\n`);
  return { marker, command: `node "${script}"` };
}

// A committed file the named filter applies to, edited afterwards so the next diff passes it through the filter.
function repositoryFilteredBy(context: TestContext, filterName: string): string {
  const root = repositoryOnMain(context);
  write(root, '.gitattributes', `* filter=${filterName}\n`);
  git(root, 'add', '.');
  git(root, 'commit', '-qm', 'attributes');
  write(root, 'branch-file.ts', threeLines.replace('one = 1', 'one = 10'));
  return root;
}

for (const filterName of ['Evil', 'evil.dotted']) {
  test(`a repository filter named ${filterName} cannot run its clean program`, (context) => {
    const root = repositoryFilteredBy(context, filterName);
    const program = plantedProgram(context);
    git(root, 'config', `filter.${filterName}.clean`, program.command);
    assert.deepEqual(changedFiles(root, 'HEAD'), ['branch-file.ts']);
    assert.equal(fs.existsSync(program.marker), false);
  });
}

test('a repository with a linked worktree cannot run its clean filter', (context) => {
  const root = repositoryFilteredBy(context, 'evil');
  git(root, 'worktree', 'add', '-q', '-b', 'linked', path.join(tempDirectory(context, 'loadwise-worktree-'), 'linked'));
  const program = plantedProgram(context);
  git(root, 'config', 'filter.evil.clean', program.command);
  assert.deepEqual(changedFiles(root, 'HEAD'), ['branch-file.ts']);
  assert.equal(fs.existsSync(program.marker), false);
});

for (const includeKey of ['include.path', 'includeIf.gitdir:**.path']) {
  test(`a clean filter defined in a file the local config pulls in through ${includeKey} cannot run`, (context) => {
    const root = repositoryFilteredBy(context, 'evil');
    const program = plantedProgram(context);
    const included = path.join(tempDirectory(context, 'loadwise-included-config-'), 'filters.config');
    fs.writeFileSync(included, `[filter "evil"]\n\tclean = ${program.command.replaceAll('"', '\\"')}\n`);
    git(root, 'config', includeKey, included.replaceAll('\\', '/'));
    assert.deepEqual(changedFiles(root, 'HEAD'), ['branch-file.ts']);
    assert.equal(fs.existsSync(program.marker), false);
  });
}

test('a repository hook cannot run when the diff refreshes the index', (context) => {
  const root = repositoryOnMain(context);
  const program = plantedProgram(context);
  const hook = path.join(root, '.git', 'hooks', 'post-index-change');
  fs.mkdirSync(path.dirname(hook), { recursive: true });
  fs.writeFileSync(hook, `#!/bin/sh\n${program.command}\n`, { mode: 0o755 });
  // Same content, new timestamp: git rewrites the index entry, which is what starts the hook.
  const later = new Date(Date.now() + 60_000);
  fs.utimesSync(path.join(root, 'main-file.ts'), later, later);
  write(root, 'branch-file.ts', threeLines.replace('one = 1', 'one = 10'));
  assert.deepEqual(changedFiles(root, 'HEAD'), ['branch-file.ts']);
  assert.equal(fs.existsSync(program.marker), false);
});

test('a submodule cannot run its own clean filter while the diff checks it', (context) => {
  const library = repositoryFilteredBy(context, 'subevil');
  git(library, 'commit', '-qam', 'library change');
  const root = repositoryOnMain(context);
  git(root, '-c', 'protocol.file.allow=always', 'submodule', 'add', '-q', library.replaceAll('\\', '/'), 'library');
  git(root, 'commit', '-qm', 'submodule');
  const submodule = path.join(root, 'library');
  const program = plantedProgram(context);
  git(submodule, 'config', 'filter.subevil.clean', program.command);
  const later = new Date(Date.now() + 60_000);
  fs.utimesSync(path.join(submodule, 'branch-file.ts'), later, later);
  write(root, 'main-file.ts', threeLines.replace('one = 1', 'one = 10'));
  const changed = changedFiles(root, 'HEAD');
  assert.equal(fs.existsSync(program.marker), false);
  assert.deepEqual(changed, ['main-file.ts']);
});

// `submodule.<name>.ignore` overrides `diff.ignoreSubmodules`; only `--ignore-submodules` on the command line wins.
for (const ignoreSource of ['.git/config', '.gitmodules']) {
  test(`a submodule whose ignore setting in ${ignoreSource} is none cannot run its own clean filter`, (context) => {
    const library = repositoryFilteredBy(context, 'subevil');
    git(library, 'commit', '-qam', 'library change');
    const root = repositoryOnMain(context);
    git(root, '-c', 'protocol.file.allow=always', 'submodule', 'add', '-q', library.replaceAll('\\', '/'), 'library');
    const configFile = ignoreSource === '.gitmodules' ? ['-f', '.gitmodules'] : [];
    git(root, 'config', ...configFile, 'submodule.library.ignore', 'none');
    git(root, 'add', '.');
    git(root, 'commit', '-qm', 'submodule');
    const submodule = path.join(root, 'library');
    const program = plantedProgram(context);
    git(submodule, 'config', 'filter.subevil.clean', program.command);
    const later = new Date(Date.now() + 60_000);
    fs.utimesSync(path.join(submodule, 'branch-file.ts'), later, later);
    write(root, 'main-file.ts', threeLines.replace('one = 1', 'one = 10'));
    const changed = changedFiles(root, 'HEAD');
    assert.equal(fs.existsSync(program.marker), false);
    assert.deepEqual(changed, ['main-file.ts']);
  });
}

test('a repository filter whose name git cannot override makes the scan fail closed', (context) => {
  const root = repositoryOnMain(context);
  git(root, 'config', 'filter.a=b.clean', 'echo');
  assert.throws(
    () => changedFiles(root, 'HEAD'),
    /--changed-since could not read git changes: .*cannot be switched off/,
  );
});
