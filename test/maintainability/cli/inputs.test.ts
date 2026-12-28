import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { listFiles } from '../../../lib/shared/system/project-files.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../../types/project-files.js';
import { tempProject, temporaryRoot } from '../../shared/temp-project.js';
import { workspaceGitEntries } from '../../../lib/shared/system/git-inventory.js';

function fixture(context: TestContext, files: FileMap) {
  const root = tempProject(context, files, { isolate: false, prefix: 'maintainability-inputs-' });
  context.after(() => assert.equal(path.dirname(root), temporaryRoot()));
  return root;
}

function git(directory: string, ...args: string[]) {
  const result = spawnSync('git', ['-C', directory, ...args], { encoding: 'utf8', windowsHide: true });
  assert.equal(result.status, 0, result.error?.message || result.stderr);
  return result.stdout;
}

const gitEntries = (entries: string[]) => () => ({ entries, links: new Set<string>() });

test('Git inventory includes tracked and new files and drops missing, excluded, and generated files', (context) => {
  const root = fixture(context, {
    '.gitignore': 'ignored.py\n',
    'src/user.ts': '',
    'src/new.go': '',
    'src/deleted.ts': '',
    'src/exclude.ts': '',
    'src/ignored.py': '',
    'dist/output.ts': '',
    'assets/bundle.min.js': '',
    'assets/bundle.js.map': '',
    '.yarn/releases/yarn-4.9.2.cjs': '',
    'src/deep/keep.py': '',
    'src/deeper/other.py': '',
  });
  git(root, 'init', '-q');
  git(root, 'add', '--', 'src/user.ts', 'src/deleted.ts');
  fs.unlinkSync(path.join(root, 'src/deleted.ts'));
  assert.deepEqual(listFiles(root, ['src/deep', 'src/exclude.ts']), [
    '.gitignore',
    'src/deeper/other.py',
    'src/new.go',
    'src/user.ts',
  ]);
  assert.deepEqual(listFiles(path.join(root, 'src'), ['deep', 'exclude.ts']), ['deeper/other.py', 'new.go', 'user.ts']);
});

// Windows with core.symlinks=false checks a link out as a text file holding its target; Git still records mode 120000.
test('Git inventory skips files Git records as symbolic links, as it skips links on disk', (context) => {
  const root = fixture(context, { 'src/a.ts': '', 'static/mocha.js': '../node_modules/mocha/mocha.js' });
  git(root, 'init', '-q');
  git(root, 'add', '--', 'src/a.ts');
  const blob = git(root, 'hash-object', '-w', '--', 'static/mocha.js').trim();
  git(root, 'update-index', '--add', '--cacheinfo', `120000,${blob},static/mocha.js`);
  const coverage = { skippedLink: false };
  assert.deepEqual(listFiles(root, [], undefined, undefined, coverage), ['src/a.ts']);
  assert.equal(coverage.skippedLink, true);
  const shared = { skippedLink: false };
  const files = listFiles(root, [], undefined, workspaceGitEntries(root), shared);
  assert.deepEqual(files, ['src/a.ts']);
  assert.equal(shared.skippedLink, true);
});

test('Git inventory limits sibling probes to tracked names and falls back when listing fails', (context) => {
  const root = fixture(context, { 'a.ts': '', 'b.ts': '', 'c.ts': '', 'unlisted.ts': '' });
  const entries = gitEntries(['a.ts', 'b.ts', 'missing.ts', 'c.ts']);
  const expected = ['a.ts', 'b.ts', 'c.ts'];
  const stats = context.mock.method(fs, 'lstatSync');
  assert.deepEqual(listFiles(root, [], undefined, entries), expected);
  if (process.platform === 'win32') {
    const queried = stats.mock.calls.map(({ arguments: args }) => args[0]);
    assert.ok(!queried.includes(path.join(root, 'b.ts')));
    const caseVariant = gitEntries(['a.ts', 'B.ts']);
    const expectedNames = fs.existsSync(path.join(root, 'B.ts')) ? ['B.ts', 'a.ts'] : ['a.ts'];
    assert.deepEqual(listFiles(root, [], undefined, caseVariant), expectedNames);
    const listing = context.mock.method(fs, 'opendirSync', () => {
      throw new Error('Directory listing unavailable');
    });
    assert.deepEqual(listFiles(root, [], undefined, entries), expected);
    assert.equal(listing.mock.callCount(), 1);
  }
});

test('Git inventory omits linked sibling files even if a link points to a regular file', (context) => {
  const root = fixture(context, { 'a.ts': '', 'c.ts': '' });
  try {
    fs.symlinkSync(path.join(root, 'a.ts'), path.join(root, 'b.ts'), 'file');
  } catch (error) {
    if (error instanceof Error && 'code' in error && ['EPERM', 'EACCES', 'ENOSYS'].includes(String(error.code)))
      return context.skip('File links unavailable');
    throw error;
  }
  const coverage = { skippedLink: false };
  const files = listFiles(root, [], undefined, gitEntries(['a.ts', 'b.ts', 'c.ts']), coverage);
  assert.deepEqual(files, ['a.ts', 'c.ts']);
  assert.equal(coverage.skippedLink, true);
});

test('Git inventory preserves coverage for links encountered between regular siblings', (context) => {
  const base = fixture(context, { 'app/a.ts': '', 'app/c.ts': '', 'outside/file.ts': '' });
  const root = path.join(base, 'app');
  try {
    fs.symlinkSync(path.join(base, 'outside'), path.join(root, 'b'), process.platform === 'win32' ? 'junction' : 'dir');
  } catch (error) {
    if (error instanceof Error && 'code' in error && ['EPERM', 'EACCES', 'ENOSYS'].includes(String(error.code)))
      return context.skip('Directory links unavailable');
    throw error;
  }
  const coverage = { skippedLink: false };
  const files = listFiles(root, [], undefined, gitEntries(['a.ts', 'b', 'c.ts', 'b/file.ts']), coverage);
  assert.deepEqual(files, ['a.ts', 'c.ts']);
  assert.equal(coverage.skippedLink, true);
});

test('plain working folders discover nested Git repositories while honoring each repository ignore file', (context) => {
  const root = fixture(context, {
    'notes.md': '',
    'api/.gitignore': 'secret.py\n',
    'api/service.py': '',
    'api/secret.py': '',
    'packages/app/.gitignore': 'unused.go\n',
    'packages/app/main.go': '',
    'packages/app/unused.go': '',
    'dist/output.ts': '',
    'Lib/venv/main.py': '',
    'runtime/venv/pyvenv.cfg': '',
    'runtime/venv/library.py': '',
    'local-exclude/drop.py': '',
  });
  git(path.join(root, 'api'), 'init', '-q');
  git(path.join(root, 'packages/app'), 'init', '-q');
  assert.deepEqual(listFiles(root, ['local-exclude']), [
    'Lib/venv/main.py',
    'api/.gitignore',
    'api/service.py',
    'notes.md',
    'packages/app/.gitignore',
    'packages/app/main.go',
  ]);
});

test('a replaced tracked directory cannot pull external files into the inventory', (context) => {
  const base = fixture(context, { 'app/stale/handler.ts': '', 'outside/handler.ts': '' });
  const root = path.join(base, 'app');
  git(root, 'init', '-q');
  git(root, 'add', '--', 'stale/handler.ts');
  const stale = path.join(root, 'stale');
  fs.unlinkSync(path.join(stale, 'handler.ts'));
  fs.rmdirSync(stale);
  try {
    fs.symlinkSync(path.join(base, 'outside'), stale, process.platform === 'win32' ? 'junction' : 'dir');
  } catch (error) {
    if (error instanceof Error && 'code' in error && ['EPERM', 'EACCES', 'ENOSYS'].includes(String(error.code)))
      return context.skip('Directory links unavailable');
    throw error;
  }
  assert.deepEqual(listFiles(root), []);
});

test('build-output folder names are skipped only at the root or beside a manifest, not as source folders', (context) => {
  const root = fixture(context, {
    'build/out.ts': '',
    'packages/app/package.json': '{}',
    'packages/app/dist/out.ts': '',
    'packages/app/src/index.ts': '',
    'src/build/plan.ts': '',
    'src/vendor/client.ts': '',
    'src/coverage/report.ts': '',
  });
  assert.deepEqual(listFiles(root), [
    'packages/app/package.json',
    'packages/app/src/index.ts',
    'src/build/plan.ts',
    'src/coverage/report.ts',
    'src/vendor/client.ts',
  ]);
});

// Paired with TestResolverEmptyPathCapture and TestResolverEmptyCaptureIgnoresSubstitutionDecoys in
// engine/internal/shared/maintinputs/empty_capture_test.go. An empty wildcard capture leaves the
// target alone instead of substituting an empty string; exact keys and nonempty captures still win.
