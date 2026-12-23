import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { showReviewFirst } from './show-review-first.js';
import { showUnprovenRulesInChildren } from './show-review-first.js';

showUnprovenRulesInChildren();

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
// The most nested projects auto-discovery scans.
const maximumNestedProjects = 32;
const tsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['**/*.ts'] });
const emptyCatch = 'export function run(work: () => void) { try { work(); } catch {} }\n';
const quietSource = 'export function double(value: number) {\n  return value * 2;\n}\n';

// A caller such as a Git hook can point these at its own repository, which fixture Git commands would then modify.
const repositoryVariables = new Set([
  'GIT_DIR',
  'GIT_WORK_TREE',
  'GIT_COMMON_DIR',
  'GIT_INDEX_FILE',
  'GIT_PREFIX',
  'GIT_CEILING_DIRECTORIES',
  'GIT_IMPLICIT_WORK_TREE',
  'GIT_OBJECT_DIRECTORY',
]);
const environment = Object.fromEntries(Object.entries(process.env).filter(([name]) => !repositoryVariables.has(name)));

function repository(context: TestContext, files: Readonly<Record<string, string>>): string {
  const root = fs.realpathSync.native(fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-nested-')));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  for (const [name, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), text);
  }
  const git = spawnSync('git', ['init', '--quiet'], { cwd: root, encoding: 'utf8', env: environment });
  assert.equal(git.status, 0, git.stderr);
  return root;
}

function loadwise(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...showReviewFirst([...args])], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: environment,
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

function nestedNote(root: string) {
  return loadwise(root, 'check', '--only', 'rel', '--json')
    .stderr.split('\n')
    .filter((line) => /nested project/.test(line));
}

const findingFiles = (findings: Finding[]) => findings.map(({ file, ruleId }) => `${file} ${ruleId}`);

test('a root with no config scans every nested project with its own config', (context) => {
  const root = repository(context, {
    'package.json': '{"name":"root"}',
    'server/tsconfig.json': tsconfig,
    'server/src/main.ts': emptyCatch,
    'frontend/tsconfig.json': tsconfig,
    'frontend/src/app.ts': emptyCatch,
  });
  const notes = nestedNote(root).join('\n');
  assert.match(notes, /scanned 2 nested project\(s\) with their own config: frontend, server\./);
  assert.doesNotMatch(notes, /Check the nested project separately/);

  const result = loadwise(root, 'check', '--only', 'perf,rel,sec', '--json');
  assert.equal(result.code, 1, result.stderr);
  const { reliability } = JSON.parse(result.stdout);
  assert.deepEqual(findingFiles(reliability.findings), [
    'frontend/src/app.ts swallowed-error',
    'server/src/main.ts swallowed-error',
  ]);
});

test('a root config or declared workspaces include additional sources unless scoped', (context) => {
  const root = repository(context, {
    'tsconfig.json': JSON.stringify({ include: ['root.ts'] }),
    'root.ts': quietSource,
    'server/tsconfig.json': tsconfig,
    'server/main.ts': emptyCatch,
  });
  assert.deepEqual(nestedNote(root), []);
  const configured = loadwise(root, 'check', '--only', 'perf', '--json');
  assert.equal(JSON.parse(configured.stdout).performance.scannedFiles, 2, configured.stderr);
  assert.match(configured.stderr, /additional source file.*server\/main\.ts/);

  const workspaces = repository(context, {
    'package.json': JSON.stringify({ workspaces: ['packages/*'] }),
    'packages/api/package.json': '{"name":"api"}',
    'packages/api/tsconfig.json': tsconfig,
    'packages/api/index.ts': emptyCatch,
    'tools/tsconfig.json': tsconfig,
    'tools/index.ts': emptyCatch,
  });
  assert.deepEqual(nestedNote(workspaces), []);
  const result = loadwise(workspaces, 'check', '--only', 'perf', '--json');
  assert.equal(JSON.parse(result.stdout).performance.scannedFiles, 2, result.stderr);
  assert.match(result.stderr, /additional source file.*tools\/index\.ts/);

  const selected = loadwise(workspaces, 'check', '--only', 'perf', '--workspace', 'api', '--json');
  assert.equal(JSON.parse(selected.stdout).performance.scannedFiles, 1, selected.stderr);
  assert.doesNotMatch(selected.stderr, /tools\/index\.ts/);
});

test('the shallowest config owns a subtree and build, install and test folders are not projects', (context) => {
  const root = repository(context, {
    'server/tsconfig.json': tsconfig,
    'server/main.ts': quietSource,
    'server/plugins/tsconfig.json': tsconfig,
    'server/plugins/plugin.ts': quietSource,
    'node_modules/library/tsconfig.json': tsconfig,
    'node_modules/library/index.ts': quietSource,
    'dist/tsconfig.json': tsconfig,
    'dist/index.ts': quietSource,
    'cypress-tests/jsconfig.json': '{}',
    'cypress-tests/spec.js': quietSource,
    'examples/demo/tsconfig.json': tsconfig,
    'examples/demo/index.ts': quietSource,
    'plain/lib/tsconfig.json': tsconfig,
    'plain/lib/index.ts': quietSource,
  });
  assert.match(nestedNote(root).join('\n'), /with their own config: plain\/lib, server\./);
});

test('auto-discovery stops at the cap and names the skipped projects', (context) => {
  const files: Record<string, string> = {};
  const total = maximumNestedProjects + 2;
  const names = Array.from({ length: total }, (_unused, index) => `project${String(index).padStart(2, '0')}`);
  for (const name of names) {
    files[`${name}/tsconfig.json`] = tsconfig;
    files[`${name}/index.ts`] = quietSource;
  }
  const root = repository(context, files);
  const result = loadwise(root, 'check', '--only', 'perf,rel', '--json');
  assert.equal(result.code, 2, result.stderr);
  const report = JSON.parse(result.stdout);
  for (const checker of ['performance', 'reliability']) {
    assert.equal(report._coverage[checker].status, 'incomplete');
    const skipped = report[checker].skippedFiles.map(({ file }: { file: string }) => file);
    assert.deepEqual(skipped, names.slice(-2));
  }
  assert.match(
    result.stderr,
    new RegExp(
      `found ${total} nested projects .* checked at most ${maximumNestedProjects}; skipped ${names.slice(-2).join(', ')}\\.`,
    ),
  );
});

test('a source two nested configs include is reported once, by the project that holds it', (context) => {
  const sharedConfig = JSON.stringify({ include: ['**/*.ts', '../shared/**/*.ts'] });
  const root = repository(context, {
    'server/tsconfig.json': sharedConfig,
    'server/main.ts': quietSource,
    'worker/tsconfig.json': sharedConfig,
    'worker/main.ts': quietSource,
    'shared/tsconfig.json': tsconfig,
    'shared/util.ts': emptyCatch,
  });
  const result = loadwise(root, 'check', '--only', 'rel', '--json');
  assert.equal(result.code, 1, result.stderr);
  const { reliability } = JSON.parse(result.stdout);
  assert.deepEqual(findingFiles(reliability.findings), ['shared/util.ts swallowed-error']);
});

test('a solution-style nested tsconfig still scans the sources of the projects it references', (context) => {
  const root = repository(context, {
    'package.json': '{"name":"root"}',
    'web/tsconfig.json': JSON.stringify({ files: [], references: [{ path: './tsconfig.app.json' }] }),
    'web/tsconfig.app.json': JSON.stringify({ compilerOptions: { strict: true }, include: ['src'] }),
    'web/src/slow.ts': fs.readFileSync(path.resolve(import.meta.dirname, '../../../examples/slow.ts'), 'utf8'),
  });
  const result = loadwise(root, 'check', '--only', 'perf', '--json');
  const { performance } = JSON.parse(result.stdout);
  assert.ok(
    performance.findings.some(({ file }: Finding) => file === 'web/src/slow.ts'),
    result.stdout + result.stderr,
  );
});
