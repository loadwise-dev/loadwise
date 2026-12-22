import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { createResolver } from '../../../lib/maintainability/cli/inputs.js';
import { listFiles } from '../../../lib/shared/system/project-files.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../../types/project-files.js';
import type { UnscannedLocation } from '../../../lib/maintainability/types/module-resolver.js';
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

test('nearest inherited aliases and emitted .js imports resolve only to inventoried implementations', (context) => {
  const root = fixture(context, {
    'tsconfig.json': '{"extends":"./configs/base.json"}',
    'configs/base.json': '{"compilerOptions":{"baseUrl":"..","paths":{"@core/*":["src/core/*"]}}}',
    'src/entry.ts': '',
    'src/core/item.ts': '',
    'src/core/types.d.ts': '',
    'feature/jsconfig.json':
      '{"extends":"../configs/base.json","compilerOptions":{"baseUrl":".","verbatimModuleSyntax":true,"paths":{"@core/*":["local/*"]}}}',
    'feature/entry.js': '',
    'feature/local/item.ts': '',
    'feature/local/missing.ts': '',
    'node_modules/library/package.json': '{"main":"index.js"}',
    'node_modules/library/index.js': '',
  });
  const files = new Set(listFiles(root, ['feature/local/missing.ts']));
  const resolve = createResolver(root, files);
  const primary = path.join(root, 'src/entry.ts');
  const nested = path.join(root, 'feature/entry.js');
  const nestedOptions = resolve.optionsFor(nested);
  const primaryOptions = resolve.optionsFor(primary);
  assert.ok(nestedOptions && primaryOptions);
  assert.equal(nestedOptions.verbatimModuleSyntax, true);
  assert.equal(primaryOptions.verbatimModuleSyntax, undefined);
  assert.equal(resolve('@core/item', primary), 'src/core/item.ts');
  assert.equal(resolve('./core/item.js', primary), 'src/core/item.ts');
  assert.equal(resolve('@core/item', nested), 'feature/local/item.ts');
  assert.equal(resolve('@core/missing', nested), undefined);
  assert.equal(resolve('@core/types', primary), undefined);
  assert.equal(resolve('library', primary), undefined);
  assert.equal(resolve('node:fs', primary), undefined);
});

test('repeated external imports share a physical lookup but still notify every caller', (context) => {
  const root = fixture(context, {
    'src/a.ts': '',
    'src/b.ts': '',
    'node_modules/library/package.json': '{"main":"index.js"}',
    'node_modules/library/index.js': '',
  });
  const files = ['src/a.ts', 'src/b.ts'];
  const resolve = createResolver(root, files);
  const physical = context.mock.method(fs.realpathSync, 'native');
  const outside = context.mock.fn();
  const lookup = (file: string) => resolve('library', path.join(root, file), undefined, outside);
  assert.equal(lookup(files[0]), undefined);
  const initial = physical.mock.callCount();
  assert.ok(initial > 0);
  assert.equal(lookup(files[1]), undefined);
  assert.equal(physical.mock.callCount(), initial);
  assert.equal(outside.mock.callCount(), 2);
});

test('an unscanned import target is reported as an installed package or as an unscanned project file', (context) => {
  const root = fixture(context, {
    'src/a.ts': '',
    'dist/util.d.ts': 'export declare const util: number;',
    'node_modules/library/package.json': '{"main":"index.js"}',
    'node_modules/library/index.js': '',
  });
  const resolve = createResolver(root, ['src/a.ts']);
  const locationOf = (specifier: string) => {
    const locations: UnscannedLocation[] = [];
    resolve(specifier, path.join(root, 'src/a.ts'), undefined, (location) => locations.push(location));
    return locations;
  };
  assert.deepEqual(locationOf('library'), ['package']);
  assert.deepEqual(locationOf('../dist/util.js'), ['project']);
  assert.deepEqual(locationOf('./missing'), []);
});

test('a base config from an uninstalled package keeps local settings while a missing relative base fails', (context) => {
  const root = fixture(context, {
    'tsconfig.json':
      '{"extends":"@workspace/tsconfig/library.json","compilerOptions":{"baseUrl":".","paths":{"@core/*":["src/core/*"]}}}',
    'src/entry.ts': '',
    'src/core/item.ts': '',
  });
  const resolve = createResolver(root, new Set(listFiles(root)));
  assert.equal(resolve('@core/item', path.join(root, 'src/entry.ts')), 'src/core/item.ts');

  fs.writeFileSync(path.join(root, 'tsconfig.json'), '{"extends":"./configs/missing.json"}');
  const broken = createResolver(root, new Set(listFiles(root)));
  assert.throws(() => broken('./core/item', path.join(root, 'src/entry.ts')), /Invalid compiler configuration/);
});

test('a missing base is reported once per resolver and remains visible on a later scan', (context) => {
  const root = fixture(context, {
    'tsconfig.json': '{"extends":"@project/base-config/tsconfig.json"}',
    'src/entry.ts': '',
    'src/item.ts': '',
  });
  const notes = context.mock.method(console, 'error', () => {});
  for (let index = 0; index < 2; index++) {
    const resolve = createResolver(root, listFiles(root));
    resolve('./item', path.join(root, 'src/entry.ts'));
    resolve('./entry', path.join(root, 'src/item.ts'));
  }
  assert.equal(notes.mock.callCount(), 2);
});

test('an explicit JSONC base supplies inherited compiler aliases', (context) => {
  const root = fixture(context, {
    'tsconfig.json': '{"extends":"./base.jsonc"}',
    'base.jsonc': '{// shared settings\n"compilerOptions":{"paths":{"@core/*":["./src/core/*"]}}}',
    'src/entry.ts': '',
    'src/core/item.ts': '',
  });
  const resolve = createResolver(root, listFiles(root));
  assert.equal(resolve('@core/item', path.join(root, 'src/entry.ts')), 'src/core/item.ts');
});

test('conditional package imports respect the usage-site resolution mode', (context) => {
  const source = "import '#impl'; import value = require('#impl');";
  const root = fixture(context, {
    'package.json': '{"type":"module","imports":{"#impl":{"import":"./esm.js","require":"./cjs.js"}}}',
    'tsconfig.json': '{"compilerOptions":{"module":"NodeNext","moduleResolution":"NodeNext"}}',
    'entry.ts': source,
    'esm.ts': '',
    'cjs.ts': '',
  });
  const filename = path.join(root, 'entry.ts');
  const parsed = ts.createSourceFile(filename, source, ts.ScriptTarget.Latest, true);
  const resolve = createResolver(root, listFiles(root));
  const [importDeclaration, importEquals] = parsed.statements;
  assert.ok(importDeclaration && ts.isImportDeclaration(importDeclaration));
  assert.ok(ts.isStringLiteralLike(importDeclaration.moduleSpecifier));
  assert.ok(importEquals && ts.isImportEqualsDeclaration(importEquals));
  assert.ok(ts.isExternalModuleReference(importEquals.moduleReference));
  assert.ok(ts.isStringLiteralLike(importEquals.moduleReference.expression));
  assert.equal(resolve('#impl', filename, importDeclaration.moduleSpecifier), 'esm.ts');
  assert.equal(resolve('#impl', filename, importEquals.moduleReference.expression), 'cjs.ts');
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
test('TS path aliases keep empty captures, priority, literal stars and nonempty captures', (context) => {
  const root = fixture(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: {
        moduleResolution: 'bundler',
        paths: {
          '@lib*': ['./src*'],
          '@data*': ['./src*', './backup.ts'],
          'use-*': ['./src*'],
          'use-': ['./exact.ts'],
          'prefix*post': ['./src*'],
          'literal*': ['./unusual*'],
          '@single*': ['./fixed.ts'],
        },
      },
    }),
    'main.ts': '',
    'src/index.ts': '',
    'src/util.ts': '',
    'src.ts': '',
    'exact.ts': '',
    'backup.ts': '',
    'fixed.ts': '',
    'unusual.ts': '',
  });
  const resolve = createResolver(root, listFiles(root));
  const from = path.join(root, 'main.ts');
  // Empty captures leave the target alone: './src*' and './unusual*' name no real file, and the
  // substitution decoys src.ts and unusual.ts must not match. A file literally named 'unusual*.ts'
  // would match 'literal', but Windows cannot create it; the Go pair covers that branch virtually.
  assert.equal(resolve('@lib', from), undefined);
  assert.equal(resolve('prefixpost', from), undefined);
  assert.equal(resolve('literal', from), undefined);
  // A starless target still resolves on an empty capture, including after a failed first target.
  assert.equal(resolve('@single', from), 'fixed.ts');
  assert.equal(resolve('@data', from), 'backup.ts');
  // An exact key outranks the pattern, and nonempty captures substitute normally.
  assert.equal(resolve('use-', from), 'exact.ts');
  assert.equal(resolve('@lib/util', from), 'src/util.ts');
});

test('solution references resolve aliases for files in the corresponding project', (context) => {
  const root = fixture(context, {
    'tsconfig.json': '{"files":[],"references":[{"path":"./tsconfig.app.json"}]}',
    'tsconfig.app.json': '{"compilerOptions":{"paths":{"@/*":["./src/*"]}},"include":["src"]}',
    'src/app.ts': '',
    'src/lib.ts': '',
  });
  const resolve = createResolver(root, ['src/app.ts', 'src/lib.ts']);
  assert.equal(resolve('@/lib', path.join(root, 'src/app.ts')), 'src/lib.ts');
});
