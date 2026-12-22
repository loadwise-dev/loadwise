import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import test, { afterEach, beforeEach } from 'node:test';
import type { TestContext } from 'node:test';
import {
  configlessCoverage,
  configlessSources,
  discoverWorkspaces,
  selectWorkspaces,
  hasWorkspaceSources,
  workspaceFileInventory,
} from '../../lib/shared/workspaces.js';
import type { Finding } from '../../lib/shared/types.js';
import { listFiles } from '../../lib/shared/system/project-files.js';
import { workspaceGitEntries } from '../../lib/shared/system/git-inventory.js';
import { executable } from '../../lib/performance/engine/native-runtime.js';
import { packagePath } from '../../lib/shared/package-root.js';

import { workspaceTarget } from '../../lib/performance/cli/cli-policy.js';
import { sourceSweepFiles } from '../../lib/performance/analysis/unscanned-javascript.js';
import { reviewFirstOptInConfig, showReviewFirst } from './show-review-first.js';
import { showUnprovenRulesInChildren } from './show-review-first.js';

showUnprovenRulesInChildren();

let nativeSkip: string | false = false;
try {
  executable();
} catch {
  nativeSkip = 'optional native compiler is absent';
}

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const slowSource = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
const quietSource = 'export function double(value: number) {\n  return value * 2;\n}\n';
const tsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] });

// A caller such as a Git hook can point these at its own repository, which fixture Git commands would then modify.
// The object directory does not affect the inventory's listing, but it would receive the fixtures' objects.
const repositoryVariables = [
  'GIT_DIR',
  'GIT_WORK_TREE',
  'GIT_COMMON_DIR',
  'GIT_INDEX_FILE',
  'GIT_PREFIX',
  'GIT_CEILING_DIRECTORIES',
  'GIT_IMPLICIT_WORK_TREE',
  'GIT_OBJECT_DIRECTORY',
];
let callerRepositoryEnvironment: ReadonlyArray<readonly [string, string | undefined]> = [];

beforeEach(() => {
  callerRepositoryEnvironment = repositoryVariables.map((name) => [name, process.env[name]]);
  for (const name of repositoryVariables) delete process.env[name];
});

afterEach(() => {
  for (const [name, value] of callerRepositoryEnvironment) {
    if (value === undefined) delete process.env[name];
    else process.env[name] = value;
  }
});

function monorepo(context: TestContext, files: Readonly<Record<string, string | object>>) {
  const root = fs.realpathSync.native(fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-workspaces-')));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  for (const [name, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), typeof text === 'string' ? text : JSON.stringify(text));
  }
  return root;
}

function packageFiles(directory: string, name: string, source = quietSource) {
  return {
    [`${directory}/package.json`]: { name },
    [`${directory}/tsconfig.json`]: tsconfig,
    [`${directory}/index.ts`]: source,
  };
}

function names(root: string) {
  return discoverWorkspaces(root).packages.map(({ name }) => name);
}

test('workspace paths read only the selected package manifest and still reject a malformed selected manifest', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    ...packageFiles('packages/app', 'app'),
    'packages/broken/package.json': '{malformed manifest',
    ...packageFiles('packages/other', 'other'),
  });
  const readFile = context.mock.method(fs, 'readFileSync');
  assert.deepEqual(
    discoverWorkspaces(root, ['./packages/app'], root).packages.map(({ name }) => name),
    ['app'],
  );
  assert.deepEqual(
    readFile.mock.calls.map(({ arguments: [filename] }) => path.relative(root, String(filename)).replaceAll('\\', '/')),
    ['package.json', 'packages/app/package.json'],
  );
  assert.throws(() => discoverWorkspaces(root, ['./packages/broken'], root), /Invalid JSON in .*broken/);
});

test('workspace names ignore unrelated external paths while explicit paths must stay inside the root', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*', 'web'] },
    ...packageFiles('packages/app', 'web'),
  });
  const outside = monorepo(context, { 'package.json': '{malformed external workspace' });
  fs.symlinkSync(outside, path.join(root, 'web'), process.platform === 'win32' ? 'junction' : 'dir');
  assert.deepEqual(names(root), ['web']);
  assert.deepEqual(selectWorkspaces([{ directory: path.join(root, 'web'), name: 'alias' }], root, []), []);
  assert.deepEqual(
    discoverWorkspaces(root, ['web'], root).packages.map(({ directory }) => directory),
    [path.join(root, 'packages', 'app')],
  );
  assert.throws(() => discoverWorkspaces(root, ['./web'], root), /must stay within the configured project/);
  assert.throws(() => discoverWorkspaces(root, [outside], root), /must stay within the configured project/);
});

test('ambiguous workspace selectors keep both a package name match and a directory match', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*', 'web'] },
    ...packageFiles('packages/app', 'web'),
    ...packageFiles('web', 'legacy-web'),
    'packages/broken/package.json': '{malformed sibling workspace',
  });
  assert.deepEqual(
    discoverWorkspaces(root, ['web'], root).packages.map(({ name }) => name),
    ['web', 'legacy-web'],
  );
  const readFile = context.mock.method(fs, 'readFileSync');
  assert.deepEqual(
    discoverWorkspaces(root, ['./web'], root).packages.map(({ name }) => name),
    ['legacy-web'],
  );
  assert.deepEqual(
    readFile.mock.calls.map(({ arguments: [filename] }) => path.relative(root, String(filename)).replaceAll('\\', '/')),
    ['package.json', 'web/package.json'],
  );
});

test('nested config lookups are shared for siblings and refreshed between inventories', (context) => {
  const root = monorepo(context, {
    'package.json': {},
    'src/first/a.ts': '',
    'src/first/b.ts': '',
    'src/second/c.ts': '',
  });
  const files = ['src/first/a.ts', 'src/first/b.ts', 'src/second/c.ts'];
  const coverage = () => configlessCoverage(root, () => files);
  const config = path.join(root, 'src', 'jsconfig.json');
  const stats = context.mock.method(fs, 'statSync');
  assert.equal(coverage()?.sources.length, 3);
  assert.equal(stats.mock.calls.filter(({ arguments: [name] }) => name === config).length, 1);
  fs.writeFileSync(config, '{}');
  assert.equal(coverage()?.skippedSources.length, 3);
  fs.unlinkSync(config);
  assert.equal(coverage()?.sources.length, 3);
});

test('workspace globs keep manifestless source folders in configless package and root coverage', (context) => {
  const root = monorepo(context, {
    'package.json': { main: 'src/util/index.ts', workspaces: ['src/*', 'packages/*'] },
    'src/util/index.ts': quietSource,
    'packages/app/package.json': { main: 'src/util/index.ts', workspaces: ['src/*'] },
    'packages/app/src/util/index.ts': quietSource,
  });
  const packageSource = path.join(root, 'packages', 'app', 'src', 'util', 'index.ts');
  const selected = workspaceTarget({ project: root, workspace: ['packages/app'], fix: true }, []);
  assert.ok(selected);
  assert.deepEqual(selected.standaloneFiles, [packageSource]);
  assert.deepEqual(selected.skippedSources, []);
  const whole = workspaceTarget({ project: root, workspace: [], fix: true }, []);
  assert.ok(whole);
  assert.deepEqual(whole.standaloneFiles, [path.join(root, 'src', 'util', 'index.ts'), packageSource]);
  assert.deepEqual(whole.skippedSources, []);
});

function loadwise(root: string, ...args: string[]) {
  return loadwiseDefault(root, ...showReviewFirst(args));
}

// Runs without --include-contextual, for tests that assert the default output of a project that opts in by config.
function loadwiseDefault(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

test('a root with no config discovers immediate apps and services with their own configs', (context) => {
  const emptyCatch = 'export function run(work: () => void) { try { work(); } catch {} }\n';
  const root = monorepo(context, {
    'apps/frontend/tsconfig.json': tsconfig,
    'apps/frontend/index.ts': emptyCatch,
    'apps/frontend/tools/build.ts': emptyCatch,
    'services/api/tsconfig.json': tsconfig,
    'services/api/index.ts': emptyCatch,
    'services/vendor/tsconfig.json': tsconfig,
    'services/vendor/index.ts': emptyCatch,
    'services/ignored/tsconfig.json': tsconfig,
    'services/ignored/index.ts': emptyCatch,
    'examples/unrelated/tsconfig.json': tsconfig,
    'examples/unrelated/index.ts': emptyCatch,
    '.gitignore': 'services/ignored/\n',
  });
  const git = spawnSync('git', ['init', '--quiet'], { cwd: root, encoding: 'utf8' });
  assert.equal(git.status, 0, git.stderr);
  const options = { project: root, workspace: [] };
  const target = workspaceTarget(options, []);
  assert.deepEqual(target?.configs, [path.join(root, 'apps', 'frontend'), path.join(root, 'services', 'api')]);
  assert.equal(workspaceTarget({ ...options, watch: true }, []), undefined);
  assert.equal(workspaceTarget({ ...options, fix: true }, []), undefined);

  const result = loadwise(root, 'check', '--only', 'perf,rel,sec', '--json');
  assert.equal(result.code, 1, result.stderr);
  const { performance, reliability, security } = JSON.parse(result.stdout);
  assert.equal(performance.scannedFiles, 2);
  assert.equal(security.scannedFiles, 2);
  assert.deepEqual(findingFiles(reliability.findings), [
    'apps/frontend/index.ts swallowed-error',
    'apps/frontend/tools/build.ts swallowed-error',
    'services/api/index.ts swallowed-error',
  ]);

  fs.writeFileSync(path.join(root, 'loadwise.config.json'), '{}');
  assert.equal(workspaceTarget(options, []), undefined, 'a project policy keeps explicit project selection');
  fs.writeFileSync(path.join(root, 'tsconfig.json'), '{"files":[]}');
  assert.equal(workspaceTarget(options, []), undefined, 'a root compiler config keeps its own inputs');
});

test('inferred projects report findings but only an explicitly selected project can be fixed', (context) => {
  const root = monorepo(context, {
    'apps/api/tsconfig.json': tsconfig,
    'apps/api/index.ts': slowSource,
    'apps/api/loadwise.config.json': reviewFirstOptInConfig,
  });
  const source = path.join(root, 'apps/api/index.ts');
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  assert.equal(spawnSync('git', ['add', '.'], { cwd: root }).status, 0);
  for (const args of [['perf'], ['check', '--only', 'perf,rel'], ['perf', '--staged']]) {
    const check = loadwise(root, ...args);
    assert.equal(check.code, 1, check.stderr);
    assert.match(check.stdout, /array-repeated-find/);
    assert.doesNotMatch(check.stdout, /--fix --only|Preview automatic fixes:/);
  }
  const rootFix = loadwise(root, 'fix', '--apply', '--only', 'perf');
  assert.equal(rootFix.code, 2, rootFix.stdout + rootFix.stderr);
  assert.match(rootFix.stderr, /select an individual project/);
  assert.equal(fs.readFileSync(source, 'utf8'), slowSource);

  const selected = loadwise(root, 'perf', '-p', 'apps/api');
  assert.equal(selected.code, 1, selected.stderr);
  assert.match(selected.stdout, /Fix all: npx loadwise perf -p apps\/api --fix --only/);
  const fix = loadwise(root, 'fix', 'apps/api', '--apply', '--only', 'perf');
  assert.equal(fix.code, 0, fix.stdout + fix.stderr);
  assert.notEqual(fs.readFileSync(source, 'utf8'), slowSource);
});

test('inferred projects, loose sources and other nested configs share one repository listing', (context) => {
  const root = monorepo(context, {
    'package.json': {},
    'root.ts': quietSource,
    'apps/one/tsconfig.json': tsconfig,
    'apps/one/index.ts': quietSource,
    'services/two/tsconfig.json': tsconfig,
    'services/two/index.ts': quietSource,
    'examples/other/tsconfig.json': tsconfig,
    'examples/other/index.ts': quietSource,
  });
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  const spawn = context.mock.method(childProcess, 'spawnSync');
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  const target = workspaceTarget({ project: root, workspace: [] }, []);
  assert.deepEqual(target?.standaloneFiles, [path.join(root, 'root.ts')]);
  assert.deepEqual(target?.skippedSources, [path.join(root, 'examples', 'other', 'index.ts')]);
  const listings = spawn.mock.calls.filter(
    ({ arguments: [command, args] }) => gitListingDirectory(command, args) !== undefined,
  );
  assert.equal(listings.length, 1);
});

// Git is spawned by absolute path on Windows with leading `-c` options, so match by name and membership.
function gitListingDirectory(command: unknown, args: unknown): string | undefined {
  if (typeof command !== 'string' || !Array.isArray(args) || !args.includes('ls-files')) return undefined;
  if (
    path
      .basename(command)
      .replace(/\.exe$/i, '')
      .toLowerCase() !== 'git'
  )
    return undefined;
  const directoryIndex = args.indexOf('-C') + 1;
  return directoryIndex > 0 ? args[directoryIndex] : undefined;
}

test('package JS fallbacks and a whole-workspace reliability sweep share one Git listing', (context) => {
  const root = monorepo(context, {
    'a/first.js': quietSource,
    'b/second.js': quietSource,
    'b/.gitignore': 'ignored.js\n',
    'b/ignored.js': quietSource,
    'tools/check.ts': quietSource,
  });
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  const a = path.join(root, 'a');
  const b = path.join(root, 'b');
  const scopes = new Map([a, b].map((scope) => [scope, { configs: [], checksLeftOut: true }]));
  const expected = [a, b, root].map((directory) => listFiles(directory));
  const spawn = context.mock.method(childProcess, 'spawnSync');
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  const filesIn = sourceSweepFiles(scopes, new Set([root]));
  assert.deepEqual(
    [a, b, root].map((directory) => filesIn(directory)),
    expected,
  );
  const listings = spawn.mock.calls.filter(
    ({ arguments: [command, args] }) => gitListingDirectory(command, args) !== undefined,
  );
  assert.equal(listings.length, 1);
});

test('Go performance and accessibility share the workspace listing only for a whole-workspace fallback', async (context) => {
  const { analyzeSources, performanceAnalyzers, accessibilityAnalyzer } =
    await import('../../lib/performance/projects.js');
  const { describePolicy } = await import('../../lib/performance/parallel/worker-policy.js');
  const root = monorepo(context, {
    ...packageFiles('first', 'first'),
    ...packageFiles('second', 'second'),
    'first/one.js': quietSource,
    'second/two.js': quietSource,
    'second/.gitignore': 'ignored.js\n',
    'second/ignored.js': quietSource,
    'unselected/other.js': quietSource,
  });
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  const folders = ['first', 'second'].map((name) => path.join(root, name));
  const project = folders.map((folder) => path.join(folder, 'tsconfig.json'));
  const spawn = context.mock.method(childProcess, 'spawnSync');
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  for (const name of ['LOADWISE_ENGINE', 'LOADWISE_CONCURRENCY']) {
    const previous = process.env[name];
    context.after(() => {
      if (previous === undefined) delete process.env[name];
      else process.env[name] = previous;
    });
  }
  process.env.LOADWISE_CONCURRENCY = 'auto';
  function listings(analyzers: typeof performanceAnalyzers, standaloneScope?: string[]) {
    spawn.mock.resetCalls();
    const candidates: string[] = [];
    analyzeSources({
      project,
      files: [],
      standaloneScope,
      analyzers,
      policy: describePolicy({}, { settingsDirectory: root }),
      // Observe the fallback candidates without submitting any programs to the engine.
      onlyFiles(file) {
        if (file.endsWith('.js')) candidates.push(path.basename(file));
        return false;
      },
    });
    assert.deepEqual(candidates, ['one.js', 'two.js']);
    return spawn.mock.calls.flatMap(({ arguments: [command, args] }) => gitListingDirectory(command, args) ?? []);
  }
  process.env.LOADWISE_ENGINE = 'go';
  assert.deepEqual(listings(performanceAnalyzers, [root]), [root]);
  assert.deepEqual(listings([accessibilityAnalyzer], [root]), [root]);
  assert.deepEqual(listings(performanceAnalyzers, folders), folders);
  assert.deepEqual(listings([accessibilityAnalyzer], [folders[0]]), folders);
  assert.deepEqual(listings(performanceAnalyzers), folders);
  process.env.LOADWISE_ENGINE = 'js';
  assert.deepEqual(listings(performanceAnalyzers, [root]), folders);
});

test('configless workspace discovery lists each package once and sees new files on the next call', (context) => {
  const packageNames = ['one', 'two', 'three'];
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    ...Object.fromEntries(
      packageNames.flatMap((name) => [
        [`packages/${name}/package.json`, { name }],
        [`packages/${name}/index.ts`, quietSource],
      ]),
    ),
  });
  const spawn = context.mock.method(childProcess, 'spawnSync');
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });

  const discover = () => workspaceTarget({ project: root, workspace: [], fix: false }, []);
  const searchedPackages = () =>
    spawn.mock.calls.flatMap(({ arguments: [command, args] }) => {
      const directory = gitListingDirectory(command, args);
      return directory === undefined ? [] : [path.basename(directory)];
    });
  assert.equal(discover()?.standaloneFiles.length, packageNames.length);
  assert.deepEqual(searchedPackages().sort(), [...packageNames].sort());

  fs.writeFileSync(path.join(root, 'packages', 'one', 'extra.ts'), quietSource);
  spawn.mock.resetCalls();
  assert.equal(discover()?.standaloneFiles.length, packageNames.length + 1);
  assert.deepEqual(searchedPackages().sort(), [...packageNames].sort());

  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  spawn.mock.resetCalls();
  assert.equal(discover()?.standaloneFiles.length, packageNames.length + 1);
  assert.deepEqual(searchedPackages(), [path.basename(root)]);

  fs.writeFileSync(path.join(root, 'packages', 'two', 'extra.ts'), quietSource);
  spawn.mock.resetCalls();
  assert.equal(discover()?.standaloneFiles.length, packageNames.length + 2);
  assert.deepEqual(searchedPackages(), [path.basename(root)]);
});

test('a subfolder workspace shares one Git listing scoped to the workspace', (context) => {
  const root = monorepo(context, {
    'outside/unrelated.ts': quietSource,
    'project/package.json': { workspaces: ['packages/*'] },
    'project/packages/one/package.json': { name: 'one' },
    'project/packages/one/index.ts': quietSource,
    'project/packages/one/nested/.gitignore': 'private.ts\n',
    'project/packages/one/nested/visible.ts': quietSource,
    'project/packages/one/nested/private.ts': quietSource,
    'project/packages/two/package.json': { name: 'two' },
    'project/packages/two/index.ts': quietSource,
  });
  const workspace = path.join(root, 'project');
  const nested = path.join(workspace, 'packages', 'one', 'nested');
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: nested }).status, 0);
  const sources = ['one', 'two'].flatMap((name) => {
    const directory = path.join(workspace, 'packages', name);
    return listFiles(directory)
      .filter((file) => file.endsWith('.ts'))
      .map((file) => path.join(directory, file));
  });
  assert.ok(sources.includes(path.join(nested, 'visible.ts')));
  assert.ok(!sources.includes(path.join(nested, 'private.ts')));

  const spawn = context.mock.method(childProcess, 'spawnSync');
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  const discover = () => workspaceTarget({ project: workspace, workspace: [], fix: false }, []);
  assert.deepEqual(discover()?.standaloneFiles, sources);
  assert.deepEqual(
    spawn.mock.calls.flatMap(({ arguments: [command, args] }) =>
      [gitListingDirectory(command, args)].flatMap((directory) =>
        directory === undefined ? [] : [path.resolve(directory)],
      ),
    ),
    [workspace, nested],
  );
});

test('workspace discovery reuses the repository listing without crossing package and nested Git boundaries', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    '.gitignore': 'packages/ignored/\n',
    'packages/app/package.json': { name: 'app' },
    'packages/app/.gitignore': 'private.ts\n',
    'packages/app/start here.ts': quietSource,
    'packages/app/tracked.ts': quietSource,
    'packages/app/deleted.ts': quietSource,
    'packages/app/private.ts': quietSource,
    'packages/app/nested/.gitignore': 'quiet.ts\n',
    'packages/app/nested/quiet.ts': quietSource,
    'packages/app/nested/visible.ts': quietSource,
    'packages/application/package.json': { name: 'application' },
    'packages/application/index.ts': quietSource,
    'packages/ignored/package.json': { name: 'ignored' },
    'packages/ignored/index.ts': quietSource,
  });
  const app = path.join(root, 'packages', 'app');
  const sibling = path.join(root, 'packages', 'application');
  const ignored = path.join(root, 'packages', 'ignored');
  const nested = path.join(app, 'nested');
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  assert.equal(
    spawnSync('git', ['add', 'packages/app/tracked.ts', 'packages/app/deleted.ts'], { cwd: root }).status,
    0,
  );
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: nested }).status, 0);
  fs.unlinkSync(path.join(app, 'deleted.ts'));
  const expected = [app, sibling, ignored].map((directory) => listFiles(directory));
  assert.ok(expected[0].includes('nested/visible.ts'));
  assert.ok(!expected[0].includes('nested/quiet.ts'));
  assert.deepEqual(expected[2], []);

  const spawn = context.mock.method(childProcess, 'spawnSync');
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  const inventory = workspaceFileInventory(root, true);
  assert.deepEqual(
    [app, sibling, ignored].map((directory) => inventory(directory)),
    expected,
  );
  assert.deepEqual(
    spawn.mock.calls.flatMap(({ arguments: [command, args] }) =>
      [gitListingDirectory(command, args)].flatMap((directory) =>
        directory === undefined ? [] : [path.resolve(directory)],
      ),
    ),
    [root, nested],
  );
  fs.writeFileSync(path.join(app, 'new.ts'), quietSource);
  assert.ok(workspaceFileInventory(root, true)(app).includes('new.ts'));

  const index = process.env.GIT_INDEX_FILE;
  process.env.GIT_INDEX_FILE = path.join(root, '.git', 'index');
  try {
    spawn.mock.resetCalls();
    assert.deepEqual(workspaceFileInventory(root, true)(sibling), expected[1]);
    assert.ok(
      spawn.mock.calls.some(({ arguments: [command, args] }) => gitListingDirectory(command, args) === sibling),
    );
  } finally {
    if (index === undefined) delete process.env.GIT_INDEX_FILE;
    else process.env.GIT_INDEX_FILE = index;
  }
});

test('workspace listing keeps tracked files after a case-only directory rename', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/App/package.json': { name: 'app' },
    'packages/App/source.ts': quietSource,
  });
  const original = path.join(root, 'packages', 'App');
  const renamed = path.join(root, 'packages', 'app');
  if (!fs.existsSync(renamed)) {
    context.skip('requires a case-insensitive filesystem');
    return;
  }
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  assert.equal(spawnSync('git', ['config', 'core.ignorecase', 'true'], { cwd: root }).status, 0);
  assert.equal(spawnSync('git', ['add', 'packages/App'], { cwd: root }).status, 0);
  const temporary = path.join(root, 'packages', 'renaming-app');
  fs.renameSync(original, temporary);
  fs.renameSync(temporary, renamed);

  assert.deepEqual(listFiles(renamed), ['package.json', 'source.ts']);
  assert.deepEqual(workspaceFileInventory(root, true)(renamed), ['package.json', 'source.ts']);

  fs.writeFileSync(path.join(renamed, 'new.ts'), quietSource);
  assert.deepEqual(listFiles(renamed), ['new.ts', 'package.json', 'source.ts']);
  assert.deepEqual(workspaceFileInventory(root, true)(renamed), ['new.ts', 'package.json', 'source.ts']);
});

test('workspace listing shares the repository listing for a Windows path typed in another case', (context) => {
  if (process.platform !== 'win32') return context.skip('only Windows paths compare case-insensitively');
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/app/package.json': { name: 'app' },
    'packages/app/index.ts': quietSource,
  });
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  // Some terminals and editors pass a lower-case drive letter.
  const retyped = root[0].toLowerCase() + root.slice(1);
  const gitEntries = workspaceGitEntries(retyped);
  assert.deepEqual(gitEntries(path.join(retyped, 'PACKAGES', 'App'))?.entries, ['index.ts', 'package.json']);
});

test('workspace listing falls back when Git records a canonically equivalent directory name', (context) => {
  const composed = 'café'.normalize('NFC');
  const decomposed = composed.normalize('NFD');
  const spawn = context.mock.method(childProcess, 'spawnSync');
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });

  for (const [onDisk, recorded] of [
    [decomposed, composed],
    [composed, decomposed],
  ]) {
    const root = monorepo(context, {});
    const directory = path.join(root, 'packages', onDisk);
    const empty = path.join(root, 'packages', 'empty');
    fs.mkdirSync(directory, { recursive: true });
    fs.mkdirSync(empty);
    const git = (...args: string[]) => {
      const run = spawnSync('git', args, { cwd: root, encoding: 'utf8', input: '', windowsHide: true });
      assert.equal(run.status, 0, run.stderr);
      return run.stdout.trim();
    };
    git('init', '-q');
    // Keeps the recorded form as written, so every platform sees the same mismatch.
    git('config', 'core.precomposeunicode', 'false');
    const blob = git('hash-object', '-w', '--stdin');
    git('update-index', '--add', '--cacheinfo', `100644,${blob},packages/${recorded}/source.ts`);

    const gitEntries = workspaceGitEntries(root);
    // A directory can be rejected before anything is listed, so the root lookup fills the shared inventory.
    assert.deepEqual(gitEntries(root)?.entries, [`packages/${recorded}/source.ts`]);
    spawn.mock.resetCalls();
    assert.equal(gitEntries(directory), undefined);
    assert.deepEqual(gitEntries(empty)?.entries, []);
    assert.equal(spawn.mock.callCount(), 0);
  }
});

test('workspace listing uses the linked worktree index', (context) => {
  const fixture = monorepo(context, {
    'base/package.json': { workspaces: ['packages/*'] },
    'base/packages/app/package.json': { name: 'app' },
    'base/packages/app/index.ts': quietSource,
  });
  const root = path.join(fixture, 'base');
  const linked = path.join(fixture, 'linked');
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  assert.equal(spawnSync('git', ['add', '.'], { cwd: root }).status, 0);
  assert.equal(spawnSync('git', ['commit', '-qm', 'Fixture'], { cwd: root }).status, 0);
  assert.equal(spawnSync('git', ['worktree', 'add', '--detach', '-q', linked, 'HEAD'], { cwd: root }).status, 0);
  const app = path.join(linked, 'packages', 'app');
  fs.writeFileSync(path.join(app, 'linked.ts'), quietSource);
  assert.equal(spawnSync('git', ['add', 'linked.ts'], { cwd: app }).status, 0);
  const spawn = context.mock.method(childProcess, 'spawnSync');
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  const inventory = workspaceFileInventory(fixture, true);
  assert.deepEqual(inventory(app), ['index.ts', 'linked.ts', 'package.json']);
  assert.deepEqual(inventory(path.join(root, 'packages', 'app')), ['index.ts', 'package.json']);
  assert.deepEqual(
    spawn.mock.calls.flatMap(({ arguments: [command, args] }) =>
      [gitListingDirectory(command, args)].flatMap((directory) =>
        directory === undefined ? [] : [path.resolve(directory)],
      ),
    ),
    [linked, root],
  );
  spawn.mock.resetCalls();
  assert.equal(workspaceTarget({ project: linked, workspace: [], fix: false }, [])?.standaloneFiles.length, 2);
  assert.deepEqual(
    spawn.mock.calls.flatMap(({ arguments: [command, args] }) =>
      [gitListingDirectory(command, args)].flatMap((directory) =>
        directory === undefined ? [] : [path.resolve(directory)],
      ),
    ),
    [app],
  );
});

test('package.json workspaces as an array expands * and nested ** globs', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['apps/*', 'libs/**'] },
    ...packageFiles('apps/api', 'api'),
    ...packageFiles('libs/shared/deep', 'deep'),
    ...packageFiles('other/ignored', 'ignored'),
  });
  assert.deepEqual(names(root).sort(), ['api', 'deep']);
});

test('package.json workspaces as { packages } is read', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: { packages: ['pkgs/*'] } },
    ...packageFiles('pkgs/a', 'a'),
  });
  assert.deepEqual(names(root), ['a']);
});

test('workspace globs can re-include an excluded member and preserve quoted YAML values', (context) => {
  const root = monorepo(context, {
    'pnpm-workspace.yaml': [
      'packages: # members',
      "  - 'pkgs/*'",
      "  - '!pkgs/*'",
      "  - 'pkgs/it''s #1' # comment",
      '  - "pkgs/\\u0061"',
    ].join('\n'),
    ...packageFiles("pkgs/it's #1", 'first'),
    ...packageFiles('pkgs/a', 'second'),
    ...packageFiles('pkgs/b', 'excluded'),
  });
  assert.deepEqual(names(root).sort(), ['first', 'second']);
  fs.writeFileSync(path.join(root, 'pnpm-workspace.yaml'), 'packages:\n  - "pkgs/\\q"');
  assert.throws(() => names(root), /Invalid quoted workspace glob/);
});

test('recursive workspace globs share overlapping suffixes and collapse adjacent globstars', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/' + '**/'.repeat(30) + '*'] },
    ...packageFiles('packages/a/b/c/d/e/f/g/h', 'nested'),
  });
  assert.deepEqual(names(root), ['nested']);
});

test('plain workspace globs keep embedded hashes and trim whitespace before comments', (context) => {
  const root = monorepo(context, {
    'pnpm-workspace.yaml': 'packages:\n  - packages/a#b   # selected\n',
    ...packageFiles('packages/a#b', 'selected'),
  });
  assert.deepEqual(names(root), ['selected']);
});

test('pnpm block entries reject YAML scalars that are not plain string globs', (context) => {
  const root = monorepo(context, { 'pnpm-workspace.yaml': 'packages:\n  - true\n' });
  assert.throws(() => names(root), /Invalid unquoted workspace glob/);
});

test('pnpm-workspace.yaml lists quoted globs and negations', (context) => {
  const root = monorepo(context, {
    'package.json': { name: 'root' },
    'pnpm-workspace.yaml':
      "# comment\npackages:\n  - 'packages/*'\n  - \"!packages/skip\"\ncatalog:\n  - 'ignored/*'\n",
    ...packageFiles('packages/keep', 'keep'),
    ...packageFiles('packages/skip', 'skip'),
    ...packageFiles('ignored/x', 'x'),
  });
  assert.deepEqual(names(root), ['keep']);
});

test('check scans pnpm packages listed at the same indentation as the packages key', (context) => {
  const root = monorepo(context, {
    'pnpm-workspace.yaml': "packages:\n- 'packages/*'\n- '!packages/skip'\nonlyBuiltDependencies:\n- unrelated\n",
    ...packageFiles('packages/api', 'api', slowSource),
    ...packageFiles('packages/skip', 'skip', slowSource),
    ...packageFiles('unrelated', 'unrelated', slowSource),
  });
  const run = loadwise(root, 'check', '--only', 'perf,sec', '--json');
  assert.equal(run.code, 1, run.stderr);
  const { performance, security } = JSON.parse(run.stdout);
  assert.equal(performance.scannedFiles, 1);
  assert.equal(security.scannedFiles, 1);
  assert.deepEqual([...new Set(performance.findings.map(({ file }: Finding) => file))], ['packages/api/index.ts']);
});

test('invalid workspace manifests explain why discovery could not run', (context) => {
  const root = monorepo(context, { 'package.json': '{"workspaces":', ...packageFiles('packages/api', 'api') });
  const run = loadwise(root, 'check', '--only', 'perf');
  assert.equal(run.code, 2, run.stderr);
  assert.match(run.stderr, /Invalid JSON in .*package\.json/);
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ workspaces: [42] }));
  const invalidPattern = loadwise(root, 'check', '--only', 'perf');
  assert.equal(invalidPattern.code, 2, invalidPattern.stderr);
  assert.match(invalidPattern.stderr, /workspaces.*package\.json.*non-empty strings/);
});

test('inline pnpm workspace globs match block lists with exclusions and spaces', (context) => {
  const root = monorepo(context, {
    'pnpm-workspace.yaml':
      'packages: ["packages/*", \'!packages/skip\', "special folders/*", "comma,group/*"] # comment\n',
    ...packageFiles('packages/keep', 'keep'),
    ...packageFiles('packages/skip', 'skip'),
    ...packageFiles('special folders/one', 'one'),
    ...packageFiles('comma,group/two', 'two'),
    ...packageFiles('ignored/three', 'three'),
  });
  const flow = names(root).sort();
  const scan = loadwise(root, 'check', '--only', 'maint', '--workspace', './packages/keep', '--json');
  assert.equal(scan.code, 0, scan.stderr || scan.stdout);
  fs.writeFileSync(
    path.join(root, 'pnpm-workspace.yaml'),
    "packages:\n  - 'packages/*'\n  - '!packages/skip'\n  - 'special folders/*'\n  - 'comma,group/*'\n",
  );
  assert.deepEqual(flow, names(root).sort());
  assert.deepEqual(flow, ['keep', 'one', 'two']);
});

test('malformed and non-list pnpm workspace declarations retain diagnostics', (context) => {
  const root = monorepo(context, { ...packageFiles('packages/api', 'api') });
  for (const manifest of ['packages: package', 'packages: ["packages/*"', 'packages: [42]', 'packages: [""]']) {
    fs.writeFileSync(path.join(root, 'pnpm-workspace.yaml'), manifest);
    assert.throws(() => names(root), /packages.*pnpm-workspace\.yaml/);
  }
});

test('pnpm flow sequences reject plain mapping entries', (context) => {
  const root = monorepo(context, { ...packageFiles('packages/api', 'api') });
  for (const entry of ['packages/*: ignored', 'packages/*:', '? packages/*']) {
    fs.writeFileSync(path.join(root, 'pnpm-workspace.yaml'), `packages: [${entry}]`);
    assert.throws(() => names(root), /Invalid packages flow sequence/, entry);
  }
});

test('pnpm flow sequences require quotes around base-prefixed integers', (context) => {
  const root = monorepo(context, {
    ...packageFiles('0x2a', 'hex'),
    ...packageFiles('0o52', 'octal'),
    ...packageFiles('0X2B', 'upper-x'),
  });
  const workspace = path.join(root, 'pnpm-workspace.yaml');
  for (const entry of ['0x2a', '0xAB', '0o52']) {
    fs.writeFileSync(workspace, `packages: [${entry}]`);
    assert.throws(() => names(root), /Invalid packages flow sequence/, entry);
  }
  fs.writeFileSync(workspace, 'packages: ["0x2a", \'0o52\', 0X2B]');
  assert.deepEqual(names(root).sort(), ['hex', 'octal', 'upper-x']);
});

test('pnpm flow sequences preserve dotted glob strings and reject decimal numbers', (context) => {
  const root = monorepo(context, { ...packageFiles('.1.2', 'dotted') });
  const workspace = path.join(root, 'pnpm-workspace.yaml');
  fs.writeFileSync(workspace, 'packages: [.1.2]');
  assert.deepEqual(names(root), ['dotted']);
  for (const entry of ['.12', '+.12', '-.12', '1.2e3']) {
    fs.writeFileSync(workspace, `packages: [${entry}]`);
    assert.throws(() => names(root), /Invalid packages flow sequence/, entry);
  }
});

test('explicit workspace selectors report an error when no typed workspace can run', (context) => {
  const root = monorepo(context, { 'package.json': { name: 'plain' }, 'index.ts': quietSource });
  for (const checkers of ['perf', 'sec', 'perf,sec']) {
    const run = loadwise(root, 'check', '--only', checkers, '--workspace', 'missing', '--json');
    assert.equal(run.code, 2, checkers);
    assert.match(run.stderr, /--workspace/);
  }
});

const syncReadSource =
  'const { readFileSync } = require("node:fs");\nmodule.exports = async () => readFileSync("demo");\n';
const findingFiles = (findings: Finding[]) => findings.map(({ file, ruleId }) => `${file} ${ruleId}`);

test('a package without a config is checked with the standalone defaults on both engines', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    ...packageFiles('packages/typed', 'typed'),
    'packages/plain/package.json': { name: 'plain' },
    'packages/plain/index.js': syncReadSource,
    'packages/bare/package.json': { name: 'bare' },
  });
  assert.deepEqual(
    discoverWorkspaces(root).withoutConfig.map(({ name }) => name),
    ['bare', 'plain'],
  );
  for (const engine of nativeSkip ? ['js'] : ['js', 'native']) {
    const run = loadwise(root, 'perf', '-p', '.', '--engine', engine, '--json');
    assert.equal(run.code, 1, run.stderr);
    const report = JSON.parse(run.stdout);
    assert.deepEqual(findingFiles(report.findings), ['packages/plain/index.js node-sync-fs-in-async']);
    assert.deepEqual(report.packages.map(({ name }: { name: string }) => name).sort(), ['plain', 'typed']);
    // A package with no sources has nothing to check, so it is not reported as skipped.
    assert.doesNotMatch(run.stderr, /workspace bare/);
  }
  const selected = loadwise(root, 'check', '--only', 'perf,sec', '--workspace', 'plain', '--json');
  assert.equal(selected.code, 1, selected.stderr);
  assert.deepEqual(findingFiles(JSON.parse(selected.stdout).performance.findings), [
    'packages/plain/index.js node-sync-fs-in-async',
  ]);
});

test('a monorepo of packages without configs is checked', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/plain/package.json': { name: 'plain' },
    'packages/plain/index.js': syncReadSource,
  });
  const run = loadwise(root, 'check', '--only', 'perf,sec,rel', '--json');
  assert.equal(run.code, 1, run.stderr);
  assert.doesNotMatch(run.stderr, /no tsconfig\.json or jsconfig\.json/);
  assert.deepEqual(findingFiles(JSON.parse(run.stdout).performance.findings), [
    'packages/plain/index.js node-sync-fs-in-async',
  ]);
});

test('a workspace root with its own entry checks root sources beside its workspaces', (context) => {
  const root = monorepo(context, {
    'package.json': { name: 'publisher', main: 'lib/index.js', workspaces: ['packages/*'] },
    ...packageFiles('packages/typed', 'typed'),
    'lib/index.js': syncReadSource,
    'lib/nested/tsconfig.json': tsconfig,
    'lib/nested/index.ts': slowSource,
  });
  for (const engine of nativeSkip ? ['js'] : ['js', 'native']) {
    const run = loadwise(root, 'perf', '--engine', engine, '--json');
    assert.equal(run.code, 1, run.stderr);
    assert.deepEqual(findingFiles(JSON.parse(run.stdout).findings), ['lib/index.js node-sync-fs-in-async']);
    const selected = loadwise(root, 'perf', '--workspace', 'typed', '--engine', engine, '--json');
    assert.equal(selected.code, 0, selected.stderr);
    assert.deepEqual(findingFiles(JSON.parse(selected.stdout).findings), []);
  }
});

test('a root config that leaves workspace packages out is checked beside the packages it leaves out', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*', 'tools/*'] },
    'jsconfig.json': { compilerOptions: { checkJs: true }, exclude: ['packages'] },
    'root.js': syncReadSource,
    ...packageFiles('packages/typed', 'typed'),
    'packages/plain/package.json': { name: 'plain' },
    'packages/plain/index.js': syncReadSource,
    ...packageFiles('tools/covered', 'covered'),
    'packages/nested/package.json': { name: 'nested' },
    'packages/nested/tools/tsconfig.json': tsconfig,
    'packages/nested/tools/index.ts':
      'export function run(work: () => void) {\n  try {\n    work();\n  } catch {}\n}\n',
  });
  const target = workspaceTarget({ project: root, workspace: [], fix: false }, []);
  assert.ok(target);
  // The root config's scan swept the nested package's sources for swallowed errors before, so they stay swept.
  assert.deepEqual(target.skippedSources, []);
  // The root joins as its folder, but the tools package owns its listed TypeScript sources.
  assert.deepEqual(target.configs, [
    root,
    path.join(root, 'packages', 'typed', 'tsconfig.json'),
    path.join(root, 'tools', 'covered', 'tsconfig.json'),
  ]);
  assert.deepEqual(target.standaloneFiles, [path.join(root, 'packages', 'plain', 'index.js')]);
  assert.equal(workspaceTarget({ project: root, workspace: [], fix: false, watch: true }, []), undefined);

  const run = loadwise(root, 'check', '--only', 'perf', '--json');
  assert.equal(run.code, 1, run.stderr);
  assert.deepEqual(findingFiles(JSON.parse(run.stdout).performance.findings), [
    'packages/plain/index.js node-sync-fs-in-async',
    'root.js node-sync-fs-in-async',
  ]);
  assert.match(run.stderr, /workspace nested has no tsconfig\.json or jsconfig\.json, and a sub-folder's own/);
  const reliability = loadwise(root, 'rel', '--json');
  assert.deepEqual(
    findingFiles(JSON.parse(reliability.stdout).findings).filter((entry) => entry.endsWith('swallowed-error')),
    ['packages/nested/tools/index.ts swallowed-error'],
  );
});

test('a root jsconfig leaves overlapping workspace sources to their own tsconfig', (context) => {
  const resolver = 'packages/typed/src/resolver.ts';
  const query = 'return this.repository.findUniqueOrThrow(id);';
  const cached = 'return { id };';
  const service = (details: string, fallback: string) => `
    export class DetailsService {
      constructor(private repository: { findUniqueOrThrow(id: string): Promise<unknown> }) {}
      readDetails(id: string) { ${details} }
      readFallback(id: string) { ${fallback} }
    }
  `;
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'jsconfig.json': {
      compilerOptions: { paths: { 'app/service': ['./root-service.ts'] }, experimentalDecorators: true },
    },
    'root-service.ts': service(cached, query),
    'root.js': syncReadSource,
    'packages/typed/package.json': { name: 'typed' },
    'packages/typed/tsconfig.json': {
      compilerOptions: { paths: { 'app/service': ['./src/service.ts'] }, experimentalDecorators: true },
      include: ['src'],
    },
    'packages/typed/excluded.ts': syncReadSource,
    'packages/invalid/package.json': { name: 'invalid' },
    'packages/invalid/tsconfig.json': '{"compilerOptions":',
    'packages/invalid/source.ts': syncReadSource,
    'packages/typed/src/service.ts': service(query, cached),
    [resolver]: `import { DetailsService } from 'app/service';
declare function ResolveField(): MethodDecorator;
declare function Parent(): ParameterDecorator;
export class UserResolver {
  constructor(private readonly detailsService: DetailsService) {}
  @ResolveField()
  details(@Parent() user: { id: string }) {
    return this.detailsService.readDetails(user.id);
  }
  @ResolveField()
  fallback(@Parent() user: { id: string }) {
    return this.detailsService.readFallback(user.id);
  }
}
`,
  });
  function resolverLines(findings: readonly Finding[]) {
    return findings
      .filter((finding) => finding.file === resolver && finding.ruleId === 'graphql-n-plus-one-resolver')
      .map(({ line }) => line);
  }
  for (const engine of nativeSkip ? ['js'] : ['js', 'native']) {
    const scoped = loadwise(root, 'perf', '-p', 'packages/typed/tsconfig.json', '--engine', engine, '--json');
    assert.equal(scoped.code, 1, scoped.stderr);
    assert.deepEqual(resolverLines(JSON.parse(scoped.stdout).findings), [8], engine);
    const explicit = loadwise(root, 'perf', '-p', 'jsconfig.json', '--engine', engine, '--json');
    assert.equal(explicit.code, 1, explicit.stderr);
    assert.deepEqual(resolverLines(JSON.parse(explicit.stdout).findings), [12], engine);
    const whole = loadwise(root, 'perf', '-p', '.', '--engine', engine, '--json');
    assert.equal(whole.code, 1, whole.stderr);
    const { findings } = JSON.parse(whole.stdout);
    assert.deepEqual(resolverLines(findings), [8], engine);
    assert.deepEqual(
      findingFiles(findings.filter(({ ruleId }: Finding) => ruleId === 'node-sync-fs-in-async')),
      [
        'packages/invalid/source.ts node-sync-fs-in-async',
        'packages/typed/excluded.ts node-sync-fs-in-async',
        'root.js node-sync-fs-in-async',
      ],
      engine,
    );
  }
  const combined = loadwise(root, 'check', '--only', 'perf,rel,sec', '--json');
  assert.equal(combined.code, 1, combined.stderr);
  assert.deepEqual(resolverLines(JSON.parse(combined.stdout).performance.findings), [8]);
});

test('a root tsconfig that excludes configless packages still has their JavaScript checked', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'tsconfig.json': { include: ['**/*.ts'], exclude: ['packages'] },
    'root.ts': quietSource,
    'root.js': syncReadSource,
    'packages/plain/package.json': { name: 'plain' },
    'packages/plain/index.js': syncReadSource,
  });
  const target = workspaceTarget({ project: root, workspace: [], fix: false }, []);
  assert.ok(target);
  assert.deepEqual(target.standaloneFiles, [path.join(root, 'packages', 'plain', 'index.js')]);
  const run = loadwise(root, 'perf', '--json');
  assert.deepEqual(findingFiles(JSON.parse(run.stdout).findings), [
    'packages/plain/index.js node-sync-fs-in-async',
    'root.js node-sync-fs-in-async',
  ]);
});

test('a root config checked beside its packages reports only the files inside the project', (context) => {
  const outer = monorepo(context, {
    'shared/helper.js': syncReadSource,
    'project/package.json': { workspaces: ['packages/*'] },
    'project/jsconfig.json': { compilerOptions: { checkJs: true }, include: ['*.js', '../shared/*.js'] },
    'project/root.js': syncReadSource,
    'project/packages/plain/package.json': { name: 'plain' },
    'project/packages/plain/index.js': syncReadSource,
  });
  const root = path.join(outer, 'project');
  const run = loadwise(root, 'perf', '--json');
  assert.deepEqual(findingFiles(JSON.parse(run.stdout).findings), [
    'packages/plain/index.js node-sync-fs-in-async',
    'root.js node-sync-fs-in-async',
  ]);
});

test('a configless package split into admin and server folders is checked through their configs', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/plugin/package.json': { name: 'plugin' },
    'packages/plugin/index.js': syncReadSource,
    'packages/plugin/admin/tsconfig.json': tsconfig,
    'packages/plugin/admin/index.ts': slowSource,
    'packages/plugin/server/jsconfig.json': { compilerOptions: { checkJs: true } },
    'packages/plugin/server/index.js': syncReadSource,
    'packages/plugin/tools/tsconfig.json': tsconfig,
    'packages/plugin/tools/index.ts': slowSource,
  });
  const target = workspaceTarget({ project: root, workspace: [], fix: false }, []);
  assert.ok(target);
  const plugin = path.join(root, 'packages', 'plugin');
  assert.deepEqual(target.configs, [
    path.join(plugin, 'admin', 'tsconfig.json'),
    path.join(plugin, 'server', 'jsconfig.json'),
  ]);
  assert.deepEqual(target.standaloneFiles, [path.join(plugin, 'index.js')]);
  // tools/ keeps its own config, which only a scan of that folder applies.
  assert.deepEqual(target.skippedSources, [path.join(plugin, 'tools', 'index.ts')]);
  const run = loadwise(root, 'perf', '--json');
  const files = findingFiles(JSON.parse(run.stdout).findings).map((entry) => entry.split(' ')[0]);
  assert.deepEqual(
    [...new Set(files)],
    ['packages/plugin/admin/index.ts', 'packages/plugin/index.js', 'packages/plugin/server/index.js'],
  );
  assert.match(run.stderr, /workspace plugin has no tsconfig\.json or jsconfig\.json, and a sub-folder's own/);

  // Without a nested folder of another name, nothing is left out and nothing is noted.
  fs.rmSync(path.join(plugin, 'tools'), { recursive: true });
  const complete = loadwise(root, 'perf', '--json');
  assert.doesNotMatch(complete.stderr, /sub-folder's own/);
});

test('a package with sources only under admin and server configs counts as having workspace sources', (context) => {
  const nestedOnly = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/plugin/package.json': { name: 'plugin' },
    'packages/plugin/admin/tsconfig.json': tsconfig,
    'packages/plugin/admin/index.ts': slowSource,
  });
  assert.equal(hasWorkspaceSources(nestedOnly), true);
  const run = loadwise(nestedOnly, 'perf', '--json');
  const files = findingFiles(JSON.parse(run.stdout).findings).map((entry) => entry.split(' ')[0]);
  assert.deepEqual([...new Set(files)], ['packages/plugin/admin/index.ts']);
  // A config under any other folder name is not an admin or server project, and a config-only folder has no sources.
  const otherFolder = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/plugin/package.json': { name: 'plugin' },
    'packages/plugin/tools/tsconfig.json': tsconfig,
    'packages/plugin/tools/index.ts': slowSource,
    'packages/plugin/server/tsconfig.json': tsconfig,
  });
  assert.equal(hasWorkspaceSources(otherFolder), false);
});

test('a root config that covers its packages or references them keeps the single-project scan', (context) => {
  // The JavaScript-only package and the empty package config add nothing: the root config without
  // `allowJs` already checks that JavaScript with the standalone defaults.
  const covering = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'tsconfig.json': { include: ['**/*.ts'] },
    ...packageFiles('packages/typed', 'typed'),
    'packages/scripts/package.json': { name: 'scripts' },
    'packages/scripts/index.js': syncReadSource,
    'packages/empty/package.json': { name: 'empty' },
    'packages/empty/tsconfig.json': { include: ['src/**/*.ts'] },
  });
  assert.equal(workspaceTarget({ project: covering, workspace: [], fix: false }, []), undefined);
  const run = loadwise(covering, 'perf', '--json');
  assert.match(run.stderr, /\(packages\/scripts\/index\.js\) were checked with standalone settings/);
  const referencing = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'tsconfig.json': { files: [], references: [{ path: 'packages/typed' }] },
    ...packageFiles('packages/typed', 'typed'),
  });
  assert.equal(workspaceTarget({ project: referencing, workspace: [], fix: false }, []), undefined);
});

test("a package whose TypeScript sits under a sub-folder's own tsconfig is noted, skipped and blocks fixes", (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    ...packageFiles('packages/typed', 'typed'),
    'packages/nested/package.json': { name: 'nested' },
    'packages/nested/src/tsconfig.json': tsconfig,
    'packages/nested/src/index.ts': slowSource,
  });
  const run = loadwise(root, 'perf', '-p', '.', '--json');
  assert.equal(run.code, 0, run.stderr);
  assert.match(run.stderr, /workspace nested has no tsconfig\.json or jsconfig\.json, and a sub-folder's own/);
  const fix = loadwise(root, 'fix', '--yes', '--only', 'perf');
  assert.equal(fix.code, 2, fix.stderr);
  assert.match(fix.stderr, /missing a source config: nested\. No fixes applied\./);
});

test('a skipped monorepo names the sources left under nested configs', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/nested/package.json': { name: 'nested' },
    'packages/nested/src/tsconfig.json': tsconfig,
    'packages/nested/src/index.ts': quietSource,
  });
  const nested = 'sit under sub-folders with their own tsconfig\\.json or jsconfig\\.json';
  const packagesOnly = loadwise(root, 'check', '--only', 'perf');
  assert.match(packagesOnly.stderr, new RegExp(`, and workspace package sources ${nested}`));
  assert.doesNotMatch(packagesOnly.stderr, /no workspace package has sources/);
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ main: 'index.js', workspaces: ['packages/*'] }));
  fs.mkdirSync(path.join(root, 'lib'));
  fs.writeFileSync(path.join(root, 'lib/tsconfig.json'), tsconfig);
  fs.writeFileSync(path.join(root, 'lib/index.ts'), quietSource);
  const withRootSources = loadwise(root, 'check', '--only', 'perf');
  assert.match(withRootSources.stderr, new RegExp(`a workspace root whose own sources ${nested}`));
});

test('check analyses every package once, groups findings per package and keeps cwd-relative paths', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    ...packageFiles('packages/slow', 'slow-pkg', slowSource),
    ...packageFiles('packages/quiet', 'quiet-pkg'),
  });
  const run = loadwise(root, 'check', '--only', 'perf');
  assert.equal(run.code, 1, run.stderr);
  assert.match(run.stdout, /-- slow-pkg \(packages\/slow\) --\npackages\/slow\/index\.ts:\d+:\d+ /);
  assert.doesNotMatch(run.stdout, /quiet-pkg/);
  assert.match(run.stdout, /2 files checked, 3 findings\./);
});

test('--workspace limits the scan to a package name or path and can repeat', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    ...packageFiles('packages/slow', 'slow-pkg', slowSource),
    ...packageFiles('packages/quiet', 'quiet-pkg'),
    ...packageFiles('packages/third', 'third-pkg'),
  });
  assert.match(
    loadwise(root, 'perf', '-p', '.', '--workspace', 'quiet-pkg').stdout,
    /^1 file\(s\) checked, 0 finding\(s\)\./,
  );
  const both = loadwise(root, 'perf', '-p', '.', '--workspace', 'packages/quiet', '--workspace', 'slow-pkg');
  assert.match(both.stdout, /-- slow-pkg \(packages\/slow\) --/);
  assert.match(both.stdout, /2 file\(s\) checked, 3 finding\(s\)\./);
  const unknown = loadwise(root, 'perf', '-p', '.', '--workspace', 'missing');
  assert.equal(unknown.code, 2);
  assert.match(unknown.stderr, /--workspace missing matches no workspace package/);
});

test('a file included by two packages is reported once', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'shared.ts': slowSource,
    'packages/a/package.json': { name: 'a' },
    'packages/a/tsconfig.json': JSON.stringify({ include: ['../../shared.ts'] }),
    'packages/b/package.json': { name: 'b' },
    'packages/b/tsconfig.json': JSON.stringify({ include: ['../../shared.ts'] }),
  });
  const run = loadwise(root, 'perf', '-p', '.', '--json');
  const report = JSON.parse(run.stdout);
  assert.equal(report.scannedFiles, 1);
  assert.equal(report.findings.length, 3);
});

test("a root tsconfig keeps today's behaviour even when workspaces are declared", (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'tsconfig.json': JSON.stringify({ files: ['root.ts'], references: [{ path: 'packages/a' }] }),
    'root.ts': quietSource,
    'packages/a/package.json': { name: 'a' },
    'packages/a/tsconfig.json': JSON.stringify({ compilerOptions: { composite: true }, files: ['index.ts'] }),
    'packages/a/index.ts': quietSource,
    ...packageFiles('packages/b', 'b', slowSource),
  });
  const run = loadwise(root, 'check', '--only', 'perf');
  assert.equal(run.code, 0, run.stderr);
  assert.match(run.stdout, /^== Performance ==\nPerformance: 2 files checked, 0 findings\./m);
});

test('maint --workspace keeps only the chosen packages, by name or path, in check and maint', (context) => {
  const nested = [
    'export function pick(items: number[][][][]) {',
    '  for (const a of items) {',
    '    for (const b of a) {',
    '      for (const c of b) {',
    '        if (c.length) return c;',
    '      }',
    '    }',
    '  }',
    '}',
    '',
  ].join('\n');
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/a/package.json': { name: 'a' },
    'packages/a/index.ts': nested,
    'packages/b/package.json': { name: 'b' },
    'packages/b/index.ts': nested,
    'packages/c/package.json': { name: 'c' },
    'packages/c/index.ts': quietSource,
  });
  const all = JSON.parse(loadwise(root, 'maint', '.', '--json').stdout);
  const onlyC = JSON.parse(loadwise(root, 'maint', '.', '--json', '--workspace', 'c').stdout);
  assert.equal(onlyC.scannedFiles, 1);
  assert.ok(onlyC.findings.every((finding: Finding) => finding.file?.startsWith('packages/c/')));
  const aAndB = JSON.parse(
    loadwise(root, 'maint', '.', '--json', '--workspace', 'packages/a', '--workspace', 'b').stdout,
  );
  assert.equal(aAndB.scannedFiles, 2);
  assert.ok(aAndB.findings.every((finding: Finding) => /^packages\/[ab]\//.test(finding.file ?? '')));
  assert.ok(all.findings.length > 0, 'fixture must produce maintainability findings');
  assert.equal(aAndB.findings.length, all.findings.length);
  const checked = JSON.parse(loadwise(root, 'check', '--only', 'maint', '--json', '--workspace', 'c').stdout);
  assert.equal(checked.maintainability.scannedFiles, 1);
  assert.equal(loadwise(root, 'maint', '.', '--workspace', 'missing').code, 2);
});

test('two configs on the TypeScript 7 engine report a shared file once', { skip: nativeSkip }, (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'shared.ts': slowSource,
    'packages/a/package.json': { name: 'a' },
    'packages/a/tsconfig.json': JSON.stringify({ include: ['../../shared.ts'] }),
    'packages/b/package.json': { name: 'b' },
    'packages/b/tsconfig.json': JSON.stringify({ include: ['../../shared.ts'] }),
  });
  const report = JSON.parse(loadwise(root, 'perf', '-p', '.', '--engine', 'native', '--json').stdout);
  assert.equal(report.scannedFiles, 1);
  assert.equal(report.findings.length, 3);
});

test('JavaScript under a sub-folder jsconfig, or a git-ignored tsconfig, is not checked with the defaults', (context) => {
  const root = monorepo(context, {
    'jsconfig-package/package.json': { name: 'js' },
    'jsconfig-package/src/jsconfig.json': { compilerOptions: { paths: { '@/*': ['./*'] } } },
    'jsconfig-package/src/index.js': syncReadSource,
    'ignored-package/package.json': { name: 'ignored' },
    'ignored-package/.gitignore': 'src/tsconfig.json\n',
    'ignored-package/src/tsconfig.json': tsconfig,
    'ignored-package/src/index.ts': quietSource,
    'plain-package/package.json': { name: 'plain' },
    'plain-package/index.js': syncReadSource,
  });
  assert.equal(configlessSources(path.join(root, 'jsconfig-package')), undefined);
  // Git hides the ignored config from the inventory, so only the disk check can see it.
  const ignoredPackage = path.join(root, 'ignored-package');
  assert.equal(spawnSync('git', ['init', '-q'], { cwd: root }).status, 0);
  assert.deepEqual(
    listFiles(ignoredPackage).filter((file) => file.startsWith('src/')),
    ['src/index.ts'],
  );
  assert.equal(configlessSources(ignoredPackage), undefined);
  assert.equal(configlessSources(path.join(root, 'plain-package'))?.length, 1);
});

test('a monorepo whose only package keeps its TypeScript under a sub-folder tsconfig names it as skipped', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/nested/package.json': { name: 'nested' },
    'packages/nested/src/tsconfig.json': tsconfig,
    'packages/nested/src/index.ts': slowSource,
  });
  const run = loadwise(root, 'perf', '-p', '.', '--json');
  assert.match(run.stderr, /workspace nested has no tsconfig\.json or jsconfig\.json/);
});

test('the ignore setting applies to the sources inferred for a package without a config', (context) => {
  const root = monorepo(context, {
    'package.json': { name: 'plain' },
    'index.js': syncReadSource,
    'fixtures/broken.ts': 'export const = ;\n',
    'loadwise.config.json': { ignore: ['fixtures/**'] },
  });
  const run = loadwise(root, 'perf', '-p', '.', '--json');
  assert.equal(run.code, 1, run.stderr);
  assert.doesNotMatch(run.stdout + run.stderr, /broken/);
  assert.deepEqual(findingFiles(JSON.parse(run.stdout).findings), ['index.js node-sync-fs-in-async']);
});

test('--workspace on a package without a config keeps the accessibility checker', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/plain/package.json': { name: 'plain' },
    'packages/plain/App.jsx': 'export const App = () => <img src="logo.png" />;\n',
  });
  const run = loadwise(root, 'check', '--only', 'a11y', '--workspace', 'plain', '--json');
  assert.equal(run.code, 1, run.stderr);
  assert.ok(JSON.parse(run.stdout).accessibility.findings.length > 0);
});

test('direct fixes guard incomplete configless workspaces within the selected scope', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/mixed/package.json': { name: 'mixed' },
    'packages/mixed/index.ts': slowSource,
    'packages/mixed/nested/tsconfig.json': tsconfig,
    'packages/mixed/nested/caller.ts': "import { visibleNames } from '../index';\nvoid visibleNames;\n",
    ...packageFiles('packages/safe', 'safe', slowSource),
  });
  const scan = loadwise(root, 'perf', '--workspace', 'mixed', '--json');
  assert.equal(scan.code, 1, scan.stderr);
  assert.ok(JSON.parse(scan.stdout).findings.some(({ file }: Finding) => file === 'packages/mixed/index.ts'));
  for (const args of [['perf'], ['perf', '--workspace', 'mixed'], ['sec', '--workspace', 'mixed']]) {
    const fix = loadwise(root, ...args, '--fix', '--yes');
    assert.equal(fix.code, 2, `${args.join(' ')}\n${fix.stderr}\n${fix.stdout}`);
    assert.match(fix.stderr, /Workspace packages are missing a source config: mixed\. No fixes applied\./);
    assert.equal(fs.readFileSync(path.join(root, 'packages/mixed/index.ts'), 'utf8'), slowSource);
  }
  const safe = loadwise(root, 'perf', '--workspace', 'safe', '--fix', '--yes');
  assert.equal(safe.code, 0, safe.stderr + safe.stdout);
  assert.notEqual(fs.readFileSync(path.join(root, 'packages/safe/index.ts'), 'utf8'), slowSource);
});

test('workspace reliability sweeps do not revive sources under skipped project configs', (context) => {
  const emptyCatch = 'export function run(work: () => void) { try { work(); } catch {} }\n';
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/plain/package.json': { name: 'plain' },
    'packages/plain/index.ts': emptyCatch,
    'packages/plain/nested/tsconfig.json': tsconfig,
    'packages/plain/nested/helper.ts': emptyCatch,
    ...packageFiles('packages/configured', 'configured'),
    'scripts/check.ts': emptyCatch,
  });
  for (const engine of nativeSkip ? ['js'] : ['js', 'native']) {
    const selected = loadwise(root, 'rel', '--workspace', 'plain', '--engine', engine, '--json');
    assert.equal(selected.code, 1, selected.stderr);
    assert.match(selected.stderr, /workspace plain .* skipped those sources/);
    assert.deepEqual(findingFiles(JSON.parse(selected.stdout).findings), ['packages/plain/index.ts swallowed-error']);

    const configured = loadwise(root, 'rel', '--workspace', 'configured', '--engine', engine, '--json');
    assert.equal(configured.code, 0, configured.stderr);
    assert.doesNotMatch(configured.stderr, /workspace plain/);

    const all = loadwise(root, 'rel', '--engine', engine, '--json');
    assert.equal(all.code, 1, all.stderr);
    assert.match(all.stderr, /workspace plain .* skipped those sources/);
    assert.deepEqual(findingFiles(JSON.parse(all.stdout).findings), [
      'packages/plain/index.ts swallowed-error',
      'scripts/check.ts swallowed-error',
    ]);
  }
});

test('configless scans infer nested projects directly and report them skipped in publishing-root scans', (context) => {
  const emptyCatch = 'export function run(work: () => void) { try { work(); } catch {} }\n';
  const direct = monorepo(context, {
    'package.json': { name: 'plain' },
    'index.ts': emptyCatch,
    'nested/tsconfig.json': tsconfig,
    'nested/index.ts': emptyCatch,
  });
  const workspace = monorepo(context, {
    'package.json': { name: 'publisher', main: 'index.ts', workspaces: ['packages/*'] },
    'index.ts': emptyCatch,
    'nested/tsconfig.json': tsconfig,
    'nested/index.ts': emptyCatch,
    ...packageFiles('packages/configured', 'configured'),
  });
  for (const root of [direct, workspace]) {
    for (const engine of nativeSkip ? ['js'] : ['js', 'native']) {
      const run = loadwise(root, 'rel', '--engine', engine, '--json');
      assert.equal(run.code, 1, run.stderr);
      // Without declared workspaces the nested project is inferred and scanned with its own config.
      if (root === direct) {
        assert.match(run.stderr, /scanned 1 nested project\(s\) with their own config: nested\./);
        assert.deepEqual(findingFiles(JSON.parse(run.stdout).findings), [
          'index.ts swallowed-error',
          'nested/index.ts swallowed-error',
        ]);
        continue;
      }
      assert.match(
        run.stderr,
        /sub-folder's own tsconfig\.json or jsconfig\.json holds some sources; skipped those sources/,
      );
      assert.deepEqual(findingFiles(JSON.parse(run.stdout).findings), ['index.ts swallowed-error']);
    }
  }
});

test('fixes guard nested workspace containers within the selected scope', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'loadwise.config.json': reviewFirstOptInConfig,
    'packages/group/package.json': { name: 'group', main: 'index.js', workspaces: ['children/*'] },
    'packages/group/index.js': 'export {};\n',
    ...packageFiles('packages/group/children/child', 'child', slowSource),
    ...packageFiles('packages/sibling', 'sibling', slowSource),
  });
  const sibling = path.join(root, 'packages/sibling/index.ts');
  const check = loadwiseDefault(root, 'check', '--only', 'perf');
  assert.equal(check.code, 1, check.stderr);
  assert.match(check.stdout, /packages\/sibling\/index\.ts/);
  assert.match(check.stdout, /Resolve the incomplete scan before previewing automatic fixes/);
  assert.doesNotMatch(check.stdout, /Preview automatic fixes:|Fix all:/);
  for (const args of [
    ['fix', '--all', '--only', 'perf'],
    ['perf', '--fix', '--yes'],
    ['perf', '--workspace', 'group', '--workspace', 'sibling', '--fix', '--yes'],
  ]) {
    const fix = loadwiseDefault(root, ...args);
    assert.equal(fix.code, 2, `${args.join(' ')}\n${fix.stderr}\n${fix.stdout}`);
    assert.match(fix.stderr, /Workspace packages are missing a source config: group\. No fixes applied/);
    assert.equal(fs.readFileSync(sibling, 'utf8'), slowSource);
  }
  fs.writeFileSync(
    path.join(root, 'package.json'),
    JSON.stringify({ workspaces: ['packages/*', 'packages/group/children/*'] }),
  );
  for (const args of [
    ['fix', '--all', '--only', 'perf'],
    ['perf', '--fix', '--yes'],
  ]) {
    const fix = loadwiseDefault(root, ...args);
    assert.equal(fix.code, 0, `${args.join(' ')}\n${fix.stderr}\n${fix.stdout}`);
  }
  fs.writeFileSync(
    path.join(root, 'packages/group/package.json'),
    JSON.stringify({ name: 'group', workspaces: ['children/*'] }),
  );
  fs.unlinkSync(path.join(root, 'packages/group/index.js'));
  fs.writeFileSync(sibling, slowSource);
  const complete = loadwiseDefault(root, 'perf', '--fix', '--yes');
  assert.equal(complete.code, 0, complete.stderr + complete.stdout);
  assert.notEqual(fs.readFileSync(sibling, 'utf8'), slowSource);

  fs.writeFileSync(sibling, slowSource);
  const scan = loadwiseDefault(root, 'perf', '--workspace', 'sibling', '--json');
  assert.equal(scan.code, 1, scan.stderr + scan.stdout);
  assert.doesNotMatch(scan.stderr, /workspace group/);
});

test('workspace discovery matches path selectors according to filesystem case sensitivity', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/Web/package.json': { name: 'web-pkg' },
    'packages/Web/tsconfig.json': {},
    'packages/Web/index.ts': quietSource,
  });
  assert.equal(discoverWorkspaces(root, ['web-pkg'], root).packages.length, 1);
  assert.equal(discoverWorkspaces(root, ['./packages/Web'], root).packages.length, 1);

  const lowerExists = fs.existsSync(path.join(root, 'packages', 'web'));
  if (lowerExists) {
    assert.equal(discoverWorkspaces(root, ['./packages/web'], root).packages.length, 1);
  } else {
    assert.throws(() => discoverWorkspaces(root, ['./packages/web'], root), /matches no workspace package/);
  }
});
