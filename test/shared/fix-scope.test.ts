import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from './temp-project.js';
import { reviewFirstOptInConfig } from './show-review-first.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const example = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
const tsconfig = '{"include":["*.ts"]}';

function fix(directory: string, ...flags: string[]) {
  return run(directory, 'fix', ...flags);
}

function run(directory: string, ...args: string[]) {
  return spawnSync(process.execPath, [cli, ...args, '--json'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
    windowsHide: true,
  });
}

function git(directory: string, ...flags: string[]) {
  return execFileSync('git', ['-c', 'core.autocrlf=false', '-c', 'core.hooksPath=/dev/null', ...flags], {
    cwd: directory,
    encoding: 'utf8',
    windowsHide: true,
  });
}

function commitFixture(directory: string) {
  git(directory, 'init', '--quiet');
  git(directory, 'add', '.');
  git(
    directory,
    '-c',
    'user.email=test@example.com',
    '-c',
    'user.name=Test',
    '-c',
    'commit.gpgsign=false',
    'commit',
    '--quiet',
    '-m',
    'fixture',
  );
}

test('fix applies the named directory, config and workspace together', (context) => {
  const root = tempProject(context, {
    'project/package.json': '{"workspaces":["packages/*"]}',
    'project/packages/app/package.json': '{"name":"app"}',
    'project/packages/app/tsconfig.json': tsconfig,
    'project/packages/app/slow.ts': example,
    'project/packages/app/ignored.ts': example,
    'project/packages/other/package.json': '{"name":"other"}',
    'project/packages/other/tsconfig.json': tsconfig,
    'project/packages/other/slow.ts': example,
    'custom.json': JSON.stringify({
      ...JSON.parse(reviewFirstOptInConfig),
      checkers: ['perf'],
      ignore: ['**/ignored.ts'],
    }),
    'slow.ts': example,
  });
  const preview = fix(root, 'project', '--workspace', 'app', '--config', 'custom.json');
  assert.equal(preview.status, 0, preview.stderr);
  assert.match(
    JSON.parse(preview.stdout).instructions,
    /npx loadwise fix --apply project --workspace app --config custom\.json --json$/,
  );
  const result = fix(root, '--apply', 'project', '--workspace', 'app', '--config', 'custom.json');
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).changedFiles, 1);
  const read = (name: string) => fs.readFileSync(path.join(root, name), 'utf8');
  assert.notEqual(read('project/packages/app/slow.ts'), example);
  for (const untouched of ['project/packages/app/ignored.ts', 'project/packages/other/slow.ts', 'slow.ts']) {
    assert.equal(read(untouched), example);
  }
});

test('changed-line fixes preserve surrounding source and the Git index through preview and apply', (context) => {
  const prefix = 'export const untouched=[1,2,3];\nexport function labels(names: string[]) {\n';
  const suffix = '}\nexport const untouchedTail=[4,5,6];\n';
  const original = prefix + '  return names;\n' + suffix;
  const changed = prefix + '  return names.reduce<string[]>((labels, name) => [...labels, name], []);\n' + suffix;
  const prettier = path.dirname(fileURLToPath(import.meta.resolve('prettier/package.json')));
  const root = tempProject(context, {
    'tsconfig.json': tsconfig,
    'site.ts': original,
    'loadwise.config.json': reviewFirstOptInConfig,
    'node_modules/prettier/package.json': '{"name":"prettier","main":"index.cjs"}',
    'node_modules/prettier/index.cjs': `module.exports = require(${JSON.stringify(prettier)});`,
  });
  commitFixture(root);
  const file = path.join(root, 'site.ts');
  fs.writeFileSync(file, changed);
  git(root, 'add', 'site.ts');
  const preview = fix(root, '--dry-run', '--only', 'perf', '--uncommitted');
  assert.equal(preview.status, 0, preview.stderr);
  assert.equal(JSON.parse(preview.stdout).changedFiles, 1);
  assert.match(JSON.parse(preview.stdout).instructions, /--uncommitted/);
  assert.equal(fs.readFileSync(file, 'utf8'), changed);
  const partiallyStaged = changed.replace('untouchedTail', 'renamedAfterStaging');
  fs.writeFileSync(file, partiallyStaged);
  const deferred = fix(root, '--yes', '--only', 'perf', '--staged');
  assert.equal(deferred.status, 0, deferred.stderr);
  assert.equal(JSON.parse(deferred.stdout).changedFiles, 0);
  assert.equal(fs.readFileSync(file, 'utf8'), partiallyStaged);
  assert.equal(git(root, 'show', ':site.ts'), changed);
  fs.writeFileSync(file, changed);
  const applied = fix(root, '--yes', '--only', 'perf', '--staged');
  assert.equal(applied.status, 0, applied.stderr);
  assert.equal(JSON.parse(applied.stdout).changedFiles, 1);
  const result = fs.readFileSync(file, 'utf8');
  assert.ok(result.startsWith(prefix) && result.endsWith(suffix), result);
  assert.match(result, /Loadwise reduce-copy-accumulator/);
  assert.equal(git(root, 'show', ':site.ts'), changed);
});

test('a changed-line recipe that also edits an untouched line defers the whole finding', (context) => {
  const marker = 'export const retained = true;';
  const original = marker + '\nexport const config = { ssl: { rejectUnauthorized: true as const } };\n';
  const changed = original.replace('rejectUnauthorized: true', 'rejectUnauthorized: false');
  const root = tempProject(context, {
    'tsconfig.json': tsconfig,
    'loadwise.config.json': reviewFirstOptInConfig,
    'site.ts': original,
    'policy.cjs': `module.exports = { 'sec/tls-verification-disabled'({source}) {
      const [first, second] = source.split(/\\r?\\n/);
      return [{line: 1, before: first, after: first.replace('true','false')},
        {line: 2, before: second, after: second.replace('false','true')}];
    }};`,
  });
  commitFixture(root);
  const file = path.join(root, 'site.ts');
  fs.writeFileSync(file, changed);
  const result = fix(root, '--all', '--only', 'sec', '--changed-since', 'HEAD', '--recipe', './policy.cjs');
  assert.equal(result.status, 0, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.equal(report.changedFiles, 0);
  assert.ok(
    report.notApplied.some((finding: { ruleId: string }) => finding.ruleId === 'tls-verification-disabled'),
    result.stdout,
  );
  assert.equal(fs.readFileSync(file, 'utf8'), changed);
});

test('--uncommitted checks and fixes staged, unstaged and untracked files, preserving the index', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': tsconfig,
    'staged.ts': 'export {};',
    'unstaged.ts': 'export {};',
    'unchanged.ts': example,
    'loadwise.config.json': reviewFirstOptInConfig,
  });
  git(root, 'init', '--quiet');
  for (const args of [['check'], ['fix', '--dry-run']]) {
    for (const conflicting of [['--staged'], ['--changed-since', 'HEAD']]) {
      const invalid = run(root, ...args, '--uncommitted', ...conflicting);
      assert.equal(invalid.status, 2);
      assert.doesNotMatch(invalid.stderr, /Unexpected Loadwise error/);
      assert.match(invalid.stderr, /Choose one of --uncommitted, --staged, or --changed-since/);
    }
    const unborn = run(root, ...args, '--uncommitted');
    assert.equal(unborn.status, 2);
    assert.match(unborn.stderr, /existing HEAD commit/);
  }
  commitFixture(root);
  const files = ['staged.ts', 'unstaged.ts', 'untracked.ts'];
  for (const file of files) fs.writeFileSync(path.join(root, file), example);
  git(root, 'add', 'staged.ts');
  const check = run(root, 'check', '--only', 'perf', '--uncommitted');
  assert.equal(check.status, 1, check.stderr);
  const reported = JSON.parse(check.stdout).performance.findings.map((finding: { file: string }) => finding.file);
  assert.deepEqual([...new Set(reported)].sort(), files);
  const result = fix(root, '--yes', '--only', 'perf', '--uncommitted');
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).changedFiles, files.length);
  for (const file of files) assert.notEqual(fs.readFileSync(path.join(root, file), 'utf8'), example);
  assert.equal(fs.readFileSync(path.join(root, 'unchanged.ts'), 'utf8'), example);
  assert.equal(git(root, 'show', ':staged.ts'), example);
});

test('a scoped fix through a nested project link applies physical checker findings', (context) => {
  const root = tempProject(context, {
    'project/site.ts': 'export {};',
    'project/tsconfig.json': tsconfig,
    'project/loadwise.config.json': reviewFirstOptInConfig,
  });
  const project = path.join(root, 'project');
  const aliases = path.join(root, 'aliases');
  fs.mkdirSync(aliases);
  const linked = path.join(aliases, 'linked');
  fs.symlinkSync(project, linked, process.platform === 'win32' ? 'junction' : 'dir');
  commitFixture(project);
  const file = path.join(project, 'site.ts');
  fs.writeFileSync(file, example);
  const applied = fix(root, linked, 'perf', '--apply', '--uncommitted');
  assert.equal(applied.status, 0, applied.stderr);
  assert.equal(JSON.parse(applied.stdout).changedFiles, 1, applied.stdout);
  assert.notEqual(fs.readFileSync(file, 'utf8'), example);
});

test('fix help works with other options before inspecting the target', (context) => {
  const directory = tempProject(context, {});
  for (const flags of [
    ['--help', '--apply'],
    ['--apply', '--help'],
    ['./missing', '-h'],
  ]) {
    const result = fix(directory, ...flags);
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /Usage: loadwise fix/i);
  }
});

test('fix distinguishes invalid project paths from misspelled checkers', (context) => {
  const directory = tempProject(context, { 'source.ts': '', 'perf/app.ts': 'export const ok = true;\n' });
  for (const operand of ['./missing', path.join(directory, 'missing'), 'source.ts']) {
    const result = fix(directory, operand);
    assert.equal(result.status, 2);
    assert.match(result.stderr, /Project directory .* (does not exist|is not a directory)/);
  }
  assert.match(fix(directory, 'perff').stderr, /Invalid checker/);
  const selected = fix(directory, './perf', '--only', 'maint');
  assert.equal(selected.status, 0, selected.stderr);
});

test('fix validates every rule selection before scanning', (context) => {
  const directory = tempProject(context, { 'source.ts': 'export const ok = true;\n' });
  for (const flags of [
    ['--rule', 'not-a-rule'],
    ['--rule', 'stray-console,not-a-rule'],
    ['--rule', 'stray-console', '--rule', 'not-a-rule'],
  ]) {
    const result = fix(directory, '--apply', '--only', 'maint', ...flags);
    assert.equal(result.status, 2);
    assert.match(result.stderr, /Unknown Loadwise rule "not-a-rule"/);
  }
  const known = fix(directory, '--only', 'maint', '--rule', 'stray-console');
  assert.equal(known.status, 0, known.stderr);
  assert.equal(fs.readFileSync(path.join(directory, 'source.ts'), 'utf8'), 'export const ok = true;\n');
});
