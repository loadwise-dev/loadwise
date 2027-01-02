import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test, { afterEach, beforeEach } from 'node:test';
import type { TestContext } from 'node:test';
import { discoverWorkspaces } from '../../lib/shared/workspaces.js';
import type { Finding } from '../../lib/shared/types.js';
import { packagePath } from '../../lib/shared/package-root.js';

import { reviewFirstOptInConfig, showReviewFirst } from './show-review-first.js';
import { showUnprovenRulesInChildren } from './show-review-first.js';
import { removeTempDirectory } from './temp-project.js';

showUnprovenRulesInChildren();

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
  context.after(() => removeTempDirectory(root));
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
  assert.throws(() => discoverWorkspaces(root, ['app', './packages/broken'], root), /Invalid JSON in .*broken/);
});

test('a short name selects every alias of one package but rejects distinct packages', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*', 'alias'] },
    ...packageFiles('packages/app', '@org/web'),
  });
  fs.symlinkSync(
    path.join(root, 'packages/app'),
    path.join(root, 'alias'),
    process.platform === 'win32' ? 'junction' : 'dir',
  );
  const { packages } = discoverWorkspaces(root, ['web'], root);
  assert.deepEqual(
    packages.map(({ directory }) => directory),
    [path.join(root, 'alias'), path.join(root, 'packages/app')],
  );
  fs.mkdirSync(path.join(root, 'packages/other'));
  fs.writeFileSync(path.join(root, 'packages/other/package.json'), '{"name":"@org/web"}');
  assert.throws(() => discoverWorkspaces(root, ['web'], root), /--workspace web matches no/);
});

test('workspace paths retain declarations for each alias and relative base', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*', 'nested/packages/*', 'alias'] },
    ...packageFiles('packages/app', 'app'),
    ...packageFiles('nested/packages/app', 'nested-app'),
  });
  fs.symlinkSync(
    path.join(root, 'packages/app'),
    path.join(root, 'alias'),
    process.platform === 'win32' ? 'junction' : 'dir',
  );
  const { packages } = discoverWorkspaces(root, ['./packages/app'], path.join(root, 'nested'));
  assert.deepEqual(
    packages.map(({ directory }) => path.relative(root, directory).replaceAll('\\', '/')),
    ['alias', 'nested/packages/app', 'packages/app'],
  );
});

function selectorMonorepo(context: TestContext) {
  return monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    ...packageFiles('packages/app', 'app'),
    ...packageFiles('packages/lib', 'lib'),
    ...packageFiles('packages/other', 'other'),
  });
}

test('many selectors preserve duplicate names, unique aliases and discovery order', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*', 'web'] },
    ...packageFiles('packages/a', '@first/api'),
    ...packageFiles('packages/b', '@first/lib'),
    ...packageFiles('packages/c', '@second/lib'),
    ...packageFiles('packages/d', 'web'),
    ...packageFiles('packages/e', 'web'),
    ...packageFiles('packages/f', '@org/web'),
    ...packageFiles('web', 'legacy'),
  });
  const selectors = ['web', '@second/lib', 'api', 'web'];
  const expected = ['@first/api', '@second/lib', 'web', 'web', 'legacy'];
  assert.deepEqual(
    discoverWorkspaces(root, selectors, root).packages.map(({ name }) => name),
    expected,
  );
  const ambiguous = ['@first/lib', 'lib'];
  assert.throws(() => discoverWorkspaces(root, ambiguous, root), /--workspace lib matches no/);
});

test('repeated workspace selectors share candidate lookups only for the current discovery', (context) => {
  const root = selectorMonorepo(context);
  const resolve = context.mock.method(fs.realpathSync, 'native');
  const read = context.mock.method(fs, 'readFileSync');
  const selectors = ['./packages/lib', 'app', './packages/app', 'lib'];
  const discovered = discoverWorkspaces(root, selectors, root);
  assert.deepEqual(
    discovered.packages.map(({ name }) => name),
    ['app', 'lib'],
  );
  const other = path.join(root, 'packages', 'other');
  const manifest = path.join(root, 'packages', 'app', 'package.json');
  assert.equal(resolve.mock.calls.filter(({ arguments: [filename] }) => filename === other).length, 1);
  assert.equal(read.mock.calls.filter(({ arguments: [filename] }) => filename === manifest).length, 1);
  fs.writeFileSync(manifest, '{"name":"renamed"}');
  assert.equal(discoverWorkspaces(root, ['./packages/app'], root).packages[0].name, 'renamed');
});

test('workspace names ignore unrelated external paths while explicit paths must stay inside the root', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*', 'web'] },
    ...packageFiles('packages/app', 'web'),
  });
  const outside = monorepo(context, { 'package.json': '{malformed external workspace' });
  fs.symlinkSync(outside, path.join(root, 'web'), process.platform === 'win32' ? 'junction' : 'dir');
  assert.deepEqual(names(root), ['web']);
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

test('workspace globs keep manifestless source folders in configless package and root coverage', (context) => {
  const root = monorepo(context, {
    'package.json': { main: 'src/util/index.ts', workspaces: ['src/*', 'packages/*'] },
    'src/util/index.ts': quietSource,
    'packages/app/package.json': { main: 'src/util/index.ts', workspaces: ['src/*'] },
    'packages/app/src/util/index.ts': quietSource,
  });
  for (const [selection, scannedFiles] of [
    [['--workspace', 'packages/app'], 1],
    [[], 2],
  ] as const) {
    const run = loadwise(root, 'perf', ...selection, '--json');
    assert.equal(run.code, 0, run.stderr);
    assert.equal(JSON.parse(run.stdout).scannedFiles, scannedFiles);
    assert.doesNotMatch(run.stderr, /skipped/);
  }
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

  const result = loadwise(root, 'check', '--only', 'perf,rel,sec', '--json');
  assert.equal(result.code, 1, result.stderr);
  const { performance, reliability, security } = JSON.parse(result.stdout);
  assert.deepEqual(performance.packages, [
    { name: 'apps/frontend', directory: 'apps/frontend' },
    { name: 'services/api', directory: 'services/api' },
  ]);
  assert.equal(performance.scannedFiles, 3);
  assert.equal(security.scannedFiles, 3);
  assert.match(result.stderr, /1 additional source file.*apps\/frontend\/tools\/build\.ts/);
  assert.deepEqual(findingFiles(reliability.findings), [
    'apps/frontend/index.ts swallowed-error',
    'apps/frontend/tools/build.ts swallowed-error',
    'services/api/index.ts swallowed-error',
  ]);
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

test('overlapping workspace paths use Windows file identity for includes and exclusions', (context) => {
  if (process.platform !== 'win32') return context.skip('Windows paths');
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*', 'packages/web'] },
    ...packageFiles('packages/Web', 'web'),
  });
  assert.deepEqual(names(root), ['web']);
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ workspaces: ['packages/*', '!packages/web'] }));
  assert.deepEqual(names(root), []);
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

test('pnpm flow lists keep embedded hashes and allow trailing comments on plain entries', (context) => {
  const root = monorepo(context, {
    'pnpm-workspace.yaml': 'packages: # members\n  [packages/a#b, apps/* # note, ignored/*\n  ]\n',
    ...packageFiles('packages/a#b', 'selected'),
    ...packageFiles('apps/web', 'web'),
    ...packageFiles('ignored/other', 'other'),
  });
  assert.deepEqual(names(root), ['web', 'selected']);
});

test('pnpm block lists reject missing entries and nested mappings', (context) => {
  const root = monorepo(context, { ...packageFiles('apps/web', 'web') });
  for (const content of ['  -\n  - apps/*', '  - # empty\n  - apps/*', '  nested:\n    - apps/*']) {
    fs.writeFileSync(path.join(root, 'pnpm-workspace.yaml'), 'packages:\n' + content);
    assert.throws(() => names(root), /packages.*pnpm-workspace\.yaml/, content);
  }
});

test('pnpm block entries reject YAML scalars that are not plain string globs', (context) => {
  const root = monorepo(context, { 'pnpm-workspace.yaml': 'packages:\n  - true\n' });
  assert.throws(() => names(root), /Invalid unquoted workspace glob/);
});

test('pnpm recognizes quoted packages keys in block and flow lists', (context) => {
  const root = monorepo(context, { ...packageFiles('apps/web', 'web') });
  const workspace = path.join(root, 'pnpm-workspace.yaml');
  for (const manifest of ["'packages':\n  - apps/*", '"packages": [apps/*]']) {
    fs.writeFileSync(workspace, manifest);
    assert.deepEqual(names(root), ['web']);
  }
  fs.writeFileSync(workspace, "'packages': apps/*");
  assert.throws(() => names(root), /Unsupported packages list/);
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

test('a package without a config is checked with the standalone defaults', (context) => {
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
  const run = loadwise(root, 'perf', '-p', '.', '--json');
  assert.equal(run.code, 1, run.stderr);
  const report = JSON.parse(run.stdout);
  assert.deepEqual(findingFiles(report.findings), ['packages/plain/index.js node-sync-fs-in-async']);
  assert.deepEqual(report.packages.map(({ name }: { name: string }) => name).sort(), ['plain', 'typed']);
  // A package with no sources has nothing to check, so it is not reported as skipped.
  assert.doesNotMatch(run.stderr, /workspace bare/);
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
  const run = loadwise(root, 'perf', '--json');
  assert.equal(run.code, 1, run.stderr);
  assert.deepEqual(findingFiles(JSON.parse(run.stdout).findings), ['lib/index.js node-sync-fs-in-async']);
  const selected = loadwise(root, 'perf', '--workspace', 'typed', '--json');
  assert.equal(selected.code, 0, selected.stderr);
  assert.deepEqual(findingFiles(JSON.parse(selected.stdout).findings), []);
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
  const scoped = loadwise(root, 'perf', '-p', 'packages/typed/tsconfig.json', '--json');
  assert.equal(scoped.code, 1, scoped.stderr);
  assert.deepEqual(resolverLines(JSON.parse(scoped.stdout).findings), [8]);
  const explicit = loadwise(root, 'perf', '-p', 'jsconfig.json', '--json');
  assert.equal(explicit.code, 1, explicit.stderr);
  assert.deepEqual(resolverLines(JSON.parse(explicit.stdout).findings), [12]);
  const whole = loadwise(root, 'perf', '-p', '.', '--json');
  assert.equal(whole.code, 1, whole.stderr);
  const { findings } = JSON.parse(whole.stdout);
  assert.deepEqual(resolverLines(findings), [8]);
  assert.deepEqual(findingFiles(findings.filter(({ ruleId }: Finding) => ruleId === 'node-sync-fs-in-async')), [
    'packages/invalid/source.ts node-sync-fs-in-async',
    'packages/typed/excluded.ts node-sync-fs-in-async',
    'root.js node-sync-fs-in-async',
  ]);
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

test('explicit nested build configs cover overlapping sources once within the selected workspace', (context) => {
  const main = 'packages/utils/src/index.ts';
  const node = 'packages/utils/src/node/index.ts';
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/utils/package.json': {
      name: 'utils',
      scripts: {
        'build:main': 'tsdown src/index.ts --tsconfig src/tsconfig.json',
        'build:node': 'tsdown src/node/index.ts --tsconfig src/node/tsconfig.json',
      },
    },
    'packages/utils/src/tsconfig.json': { include: ['**/*.ts'] },
    'packages/utils/src/node/tsconfig.json': tsconfig,
    [main]: syncReadSource,
    [node]: syncReadSource,
    ...packageFiles('packages/other', 'other', syncReadSource),
  });
  function checkScope(expected: string[], ...args: string[]) {
    const run = loadwise(root, 'check', '--only', 'perf', '--json', ...args);
    assert.equal(run.code, 1, run.stderr);
    const { performance, _coverage } = JSON.parse(run.stdout);
    assert.equal(_coverage, undefined);
    assert.equal(performance.scannedFiles, expected.length);
    assert.deepEqual(
      performance.findings.map(({ file, line, ruleId }: Finding) => `${file}:${line} ${ruleId}`).sort(),
      expected.map((file) => `${file}:2 node-sync-fs-in-async`),
    );
  }
  checkScope(['packages/other/index.ts', main, node]);
  checkScope([main, node], '--workspace', 'utils');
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
  const plugin = path.join(root, 'packages', 'plugin');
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

test('a package with sources only under an admin config is scanned', (context) => {
  const nestedOnly = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/plugin/package.json': { name: 'plugin' },
    'packages/plugin/admin/tsconfig.json': tsconfig,
    'packages/plugin/admin/index.ts': slowSource,
  });
  const run = loadwise(nestedOnly, 'perf', '--json');
  const files = findingFiles(JSON.parse(run.stdout).findings).map((entry) => entry.split(' ')[0]);
  assert.deepEqual([...new Set(files)], ['packages/plugin/admin/index.ts']);
});

test('a root config that covers its packages keeps the single-project scan', (context) => {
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
  const run = loadwise(covering, 'perf', '--json');
  assert.match(run.stderr, /\(packages\/scripts\/index\.js\) were checked with standalone settings/);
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
  assert.doesNotMatch(fix.stderr, /Unexpected Loadwise error/);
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

test('check and fix resolve a caller-relative workspace inside the named project', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'loadwise.config.json': reviewFirstOptInConfig,
    ...packageFiles('packages/App UI', 'client', slowSource),
    ...packageFiles('packages/other', 'other', slowSource),
  });
  const caller = path.join(root, 'packages');
  const scope = ['..', '--only', 'perf', '--workspace', './App UI'];
  const check = loadwiseDefault(caller, 'check', ...scope, '--json');
  assert.equal(check.code, 1, check.stderr);
  const { performance } = JSON.parse(check.stdout);
  assert.equal(performance.scannedFiles, 1);
  assert.ok(performance.findings.some(({ ruleId }: Finding) => ruleId === 'array-repeated-find'));

  const fix = loadwiseDefault(caller, 'fix', ...scope, '--apply');
  assert.equal(fix.code, 0, fix.stderr + fix.stdout);
  assert.notEqual(fs.readFileSync(path.join(caller, 'App UI/index.ts'), 'utf8'), slowSource);
  assert.equal(fs.readFileSync(path.join(caller, 'other/index.ts'), 'utf8'), slowSource);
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

test('a directory scan covers omitted workspace sources while an explicit config follows only its references', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'tsconfig.json': JSON.stringify({ files: ['root.ts'], references: [{ path: 'packages/a' }] }),
    'root.ts': quietSource,
    'packages/a/package.json': { name: 'a' },
    'packages/a/tsconfig.json': JSON.stringify({ compilerOptions: { composite: true }, files: ['index.ts'] }),
    'packages/a/index.ts': quietSource,
    ...packageFiles('packages/b', 'b', slowSource),
  });
  const run = loadwise(root, 'check', '--only', 'perf', '--json');
  assert.equal(run.code, 1, run.stderr);
  const { performance } = JSON.parse(run.stdout);
  assert.equal(performance.scannedFiles, 3);
  assert.deepEqual([...new Set(performance.findings.map(({ file }: Finding) => file))], ['packages/b/index.ts']);
  assert.match(run.stderr, /1 additional source file.*packages\/b\/index\.ts/);

  const explicit = loadwise(root, 'perf', '-p', 'tsconfig.json', '--json');
  assert.equal(explicit.code, 0, explicit.stderr);
  const configReport = JSON.parse(explicit.stdout);
  assert.equal(configReport.scannedFiles, 2);
  assert.deepEqual(configReport.findings, []);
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

test('two configs report a shared file once', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'shared.ts': slowSource,
    'packages/a/package.json': { name: 'a' },
    'packages/a/tsconfig.json': JSON.stringify({ include: ['../../shared.ts'] }),
    'packages/b/package.json': { name: 'b' },
    'packages/b/tsconfig.json': JSON.stringify({ include: ['../../shared.ts'] }),
  });
  const report = JSON.parse(loadwise(root, 'perf', '-p', '.', '--json').stdout);
  assert.equal(report.scannedFiles, 1);
  assert.equal(report.findings.length, 3);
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

test('combined checks report skipped nested sources only in the selected workspace', (context) => {
  const root = monorepo(context, {
    'package.json': { workspaces: ['packages/*'] },
    'packages/plain/package.json': { name: 'plain' },
    'packages/plain/index.ts': quietSource,
    'packages/plain/nested/tsconfig.json': tsconfig,
    'packages/plain/nested/helper.ts': quietSource,
    ...packageFiles('packages/configured', 'configured'),
  });
  const selected = loadwise(root, 'check', '--only', 'rel', '--workspace', 'plain', '--json');
  assert.equal(selected.code, 0, selected.stderr);
  const report = JSON.parse(selected.stdout);
  assert.deepEqual(report.reliability.findings, []);
  assert.deepEqual(report._coverage, { reliability: { status: 'incomplete', reason: 'no-source-config' } });

  const configured = loadwise(root, 'check', '--only', 'rel', '--workspace', 'configured', '--json');
  assert.equal(configured.code, 0, configured.stderr);
  assert.equal(JSON.parse(configured.stdout)._coverage, undefined);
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
  const selected = loadwise(root, 'rel', '--workspace', 'plain', '--json');
  assert.equal(selected.code, 1, selected.stderr);
  assert.match(selected.stderr, /workspace plain .* skipped those sources/);
  assert.deepEqual(findingFiles(JSON.parse(selected.stdout).findings), ['packages/plain/index.ts swallowed-error']);

  const configured = loadwise(root, 'rel', '--workspace', 'configured', '--json');
  assert.equal(configured.code, 0, configured.stderr);
  assert.doesNotMatch(configured.stderr, /workspace plain/);

  const all = loadwise(root, 'rel', '--json');
  assert.equal(all.code, 1, all.stderr);
  assert.match(all.stderr, /workspace plain .* skipped those sources/);
  assert.deepEqual(findingFiles(JSON.parse(all.stdout).findings), [
    'packages/plain/index.ts swallowed-error',
    'scripts/check.ts swallowed-error',
  ]);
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
    const run = loadwise(root, 'rel', '--json');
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
