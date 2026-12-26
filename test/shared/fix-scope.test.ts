import assert from 'node:assert/strict';
import childProcess, { execFileSync, spawnSync } from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline/promises';
import { PassThrough } from 'node:stream';
import test, { type TestContext } from 'node:test';
import { fileURLToPath } from 'node:url';
import { applyChosenFixes, applyFixes } from '../../lib/shared/fix/checker-fix-maint.js';
import { fixScopeGuard } from '../../lib/shared/fix/fix-scope.js';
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

test('workspace fix scope excludes a linked package pruned by the scan boundary', (context) => {
  const root = tempProject(context, {
    'package.json': '{"workspaces":["packages/*","web"]}',
    'packages/app/package.json': '{"name":"web"}',
    'packages/app/orders.ts': 'export const orders = [];\n',
  });
  const outside = tempProject(context, { 'package.json': '{"name":"outside"}' });
  fs.symlinkSync(outside, path.join(root, 'web'), process.platform === 'win32' ? 'junction' : 'dir');
  const guard = fixScopeGuard({ directory: root, workspace: ['web'] });
  assert.ok(guard);
  const change = { line: 1, before: 'export const orders = [];', after: 'export const orders = [1];' };
  assert.equal(guard.allowsChange({ ...change, file: 'packages/app/orders.ts' }), true);
  assert.equal(guard.allowsChange({ ...change, file: 'web/orders.ts' }), false);
  assert.throws(
    () => fixScopeGuard({ directory: root, workspace: ['./web'] }),
    /must stay within the configured project/,
  );
});

test('final write validation rejects a target that left the selected workspace', (context) => {
  const root = tempProject(context, {
    'package.json': '{"workspaces":["packages/*"]}',
    'packages/app/package.json': '{"name":"app"}',
    'packages/app/orders.ts': 'export const orders = [];\n',
    'packages/other/package.json': '{"name":"other"}',
    'packages/other/orders.ts': 'export const orders = [];\n',
  });
  const guard = fixScopeGuard({ directory: root, workspace: ['app'] });
  assert.ok(guard);
  const update = { before: 'export const orders = [];\n', after: 'export const orders = [1];\n' };
  guard.validateUpdates([{ ...update, file: path.join(root, 'packages/app/orders.ts') }]);
  assert.throws(
    () => guard.validateUpdates([{ ...update, file: path.join(root, 'packages/other/orders.ts') }]),
    /outside the selected workspace/,
  );
});

test('direct maint checks every selected id against the workspace before writing any of them', (context) => {
  const before = 'export const orders = [];';
  const root = tempProject(context, {
    'package.json': '{"workspaces":["packages/*"]}',
    'packages/app/package.json': '{"name":"app"}',
    'packages/app/orders.ts': before,
    'packages/other/package.json': '{"name":"other"}',
    'packages/other/orders.ts': before,
  });
  const findings = ['app', 'other'].map((id) => ({
    id,
    ruleId: 'demo',
    message: 'demo',
    fix: { changes: [{ file: 'packages/' + id + '/orders.ts', line: 1, before, after: 'export const orders = [1];' }] },
  }));
  const options = { json: true, format: false, scope: { directory: root, workspace: ['app'] } };
  const log = context.mock.method(console, 'log', () => {});
  assert.equal(applyChosenFixes(findings, ['app', 'other'], root, options), 2);
  assert.match(log.mock.calls[0].arguments[0], /outside the selected workspace/);
  const read = (id: string) => fs.readFileSync(path.join(root, 'packages', id, 'orders.ts'), 'utf8');
  assert.equal(read('app'), before);
  assert.equal(read('other'), before);
  assert.equal(applyChosenFixes(findings, ['app'], root, options), 0);
  assert.equal(read('app'), 'export const orders = [1];');
  assert.equal(read('other'), before);
});

function stagedPair(context: TestContext) {
  const root = tempProject(context, { 'a.txt': 'old\n', 'b.txt': 'old\n' });
  commitFixture(root);
  const ids = ['a', 'b'];
  const files = ids.map((id) => path.join(root, id + '.txt'));
  for (const file of files) fs.writeFileSync(file, 'before\n');
  git(root, 'add', '.');
  const findings = ids.map((id, index) => ({
    id,
    ruleId: 'demo',
    message: 'demo',
    fix: { changes: [{ file: files[index], line: 1, before: 'before', after: 'after' }] },
  }));
  const options = { json: true, format: false, scope: { directory: root, workspace: [], staged: true } };
  const log = context.mock.method(console, 'log', () => {});
  return { root, files, findings, options, log, ids };
}

test('scoped maint reserves unapproved explicit edits without blocking unrelated automatic changes', async (context) => {
  const { root, files, findings, options, log, ids } = stagedPair(context);
  const sensitive = {
    ...findings[0],
    id: 'sensitive',
    fix: { ...findings[0].fix, requiresExplicitSelection: true },
  };
  const scanned = [...findings, sensitive];
  assert.equal(applyChosenFixes(scanned, ids, root, options), 2);
  assert.match(log.mock.calls[0].arguments[0], /individual approval/);
  for (const file of files) assert.equal(fs.readFileSync(file, 'utf8'), 'before\n');
  assert.equal(await applyFixes(scanned, root, { ...options, all: true }), 2);
  assert.equal(fs.readFileSync(files[0], 'utf8'), 'before\n');
  assert.equal(fs.readFileSync(files[1], 'utf8'), 'after\n');
  assert.equal(applyChosenFixes(scanned, [sensitive.id], root, options), 0);
  assert.equal(fs.readFileSync(files[0], 'utf8'), 'after\n');
});

test('scoped maint keeps review-marked lines reserved during automatic application', async (context) => {
  const { root, files, findings, options } = stagedPair(context);
  const review = { ...findings[0], id: 'review', fix: { ...findings[0].fix, requiresReview: true } };
  assert.equal(await applyFixes([...findings, review], root, { ...options, all: true }), 2);
  assert.equal(fs.readFileSync(files[0], 'utf8'), 'before\n');
  assert.equal(fs.readFileSync(files[1], 'utf8'), 'after\n');
});

test('scoped maint rejects the full selection for unknown or manual IDs', (context) => {
  const { root, files, findings, options, log } = stagedPair(context);
  const manual = { id: 'manual', ruleId: 'demo', message: 'manual only' };
  for (const id of ['unknown', manual.id]) {
    assert.equal(applyChosenFixes([...findings, manual], [findings[0].id, id], root, options), 2);
    const result = JSON.parse(log.mock.calls.at(-1)?.arguments[0]);
    assert.deepEqual(result.applied, []);
    assert.deepEqual(result.failed.map((failure: { id: string }) => failure.id).sort(), [findings[0].id, id]);
    assert.equal(fs.readFileSync(files[0], 'utf8'), 'before\n');
  }
});

test('scoped maint checks the current index after staging replacements', (context) => {
  const { root, files, findings, options, log, ids } = stagedPair(context);
  const chmod = fs.fchmodSync;
  let unstaged = false;
  context.mock.method(fs, 'fchmodSync', (...args: Parameters<typeof chmod>) => {
    chmod(...args);
    if (unstaged) return;
    unstaged = true;
    git(root, 'restore', '--staged', 'a.txt');
  });
  assert.equal(applyChosenFixes(findings, ids, root, options), 2);
  assert.equal(unstaged, true);
  assert.match(log.mock.calls[0].arguments[0], /outside the verified changed lines/);
  for (const file of files) assert.equal(fs.readFileSync(file, 'utf8'), 'before\n');
  assert.equal(git(root, 'show', ':a.txt'), 'old\n');
});

test('direct maint cancels queued approvals on Ctrl+C but keeps them on q', async (context) => {
  const { root, files, findings, options } = stagedPair(context);
  const prior = Object.getOwnPropertyDescriptor(process.stdin, 'isTTY');
  Object.defineProperty(process.stdin, 'isTTY', { value: true, configurable: true });
  const create = readline.createInterface;
  const answers = ['y\n', '\x03', 'y\n', 'q\n'];
  const terminal = context.mock.method(readline, 'createInterface', () => {
    const input = new PassThrough();
    const prompt = create({ input, output: new PassThrough(), terminal: true });
    setImmediate(() => input.end(answers.shift()));
    return prompt;
  });
  syncBuiltinESMExports();
  context.after(() => {
    terminal.mock.restore();
    syncBuiltinESMExports();
    if (prior) Object.defineProperty(process.stdin, 'isTTY', prior);
    else Reflect.deleteProperty(process.stdin, 'isTTY');
  });
  for (const first of ['before\n', 'after\n']) {
    await applyFixes(findings, root, options);
    assert.equal(fs.readFileSync(files[0], 'utf8'), first);
    assert.equal(fs.readFileSync(files[1], 'utf8'), 'before\n');
    for (const file of files) assert.equal(git(root, 'show', ':' + path.basename(file)), 'before\n');
  }
  assert.deepEqual(answers, []);
});

for (const fault of ['linked', 'linked during commit', 'stale', 'I/O']) {
  test('direct maint reports every selected ID after a scoped batch failure: ' + fault, (context) => {
    const { root, files, findings, options, log, ids } = stagedPair(context);
    const [first, second] = files;
    let linked = fault === 'linked';
    const lstat = fs.lstatSync;
    context.mock.method(fs, 'lstatSync', (...args: Parameters<typeof lstat>) => {
      const stat = lstat(...args);
      return linked && args[0] === second && stat ? Object.assign(stat, { nlink: 2 }) : stat;
    });
    const rename = fs.renameSync;
    const writes = context.mock.method(fs, 'renameSync', (from: string, to: string) => {
      if (to === second && fault === 'I/O') {
        fs.writeFileSync(first, 'owner edit\n');
        throw new Error('injected write failure');
      }
      rename(from, to);
      if (to === first && fault === 'linked during commit') linked = true;
    });
    if (fault === 'stale') findings[1].fix.changes[0].before = 'old';
    assert.equal(applyChosenFixes(findings, ids, root, options), 2);
    const result = JSON.parse(log.mock.calls[0].arguments[0]);
    assert.deepEqual(result.applied, []);
    assert.deepEqual(
      result.failed.map((failure: { id: string }) => failure.id),
      ids,
    );
    const reason = result.failed[0].reason;
    if (fault === 'I/O') {
      assert.match(reason, /injected write failure.*could not be restored/);
      assert.ok(reason.includes(first));
    } else if (fault === 'stale') assert.match(reason, /changed since the scan/);
    else assert.match(reason, /hard-linked/);
    if (fault === 'linked') assert.equal(writes.mock.callCount(), 0);
    assert.equal(fs.readFileSync(first, 'utf8'), fault === 'I/O' ? 'owner edit\n' : 'before\n');
    assert.equal(fs.readFileSync(second, 'utf8'), 'before\n');
    for (const file of files) assert.equal(git(root, 'show', ':' + path.basename(file)), 'before\n');
  });
}

test('direct maint validates formatted bytes before replacing a staged file', (context) => {
  const initial = 'export const keep=1;\nexport const value = 1;\n';
  const root = tempProject(context, { 'app.ts': initial });
  commitFixture(root);
  const file = path.join(root, 'app.ts');
  const before = 'export const value = 2;';
  const after = 'export const value = 3;';
  const edited = initial.replace('export const value = 1;', before);
  fs.writeFileSync(file, edited);
  git(root, 'add', 'app.ts');
  const originalSpawn = childProcess.spawnSync;
  const spawn = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    if (call[0] === process.execPath && call[1]?.some((arg) => arg.endsWith('fix-presentation.js'))) {
      const formatted = edited.replace(before, after).replace('keep=1', 'keep = 1');
      return { stdout: JSON.stringify({ results: [{ file, steps: [formatted] }] }) };
    }
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  const log = context.mock.method(console, 'log', () => {});
  const finding = { id: 'f', ruleId: 'demo', message: 'demo', fix: { changes: [{ file, line: 2, before, after }] } };
  const options = { json: true, format: true, scope: { directory: root, workspace: [], staged: true } };
  assert.equal(applyChosenFixes([finding], ['f'], root, options), 2);
  assert.match(log.mock.calls[0].arguments[0], /outside the verified changed lines/);
  assert.equal(fs.readFileSync(file, 'utf8'), edited);
  assert.equal(git(root, 'show', ':app.ts'), edited);
});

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

test('a copy inserted in a changed range cannot stand in for a modified untouched line', (context) => {
  const root = tempProject(context, { 'app.txt': 'head\nfirst\nprotected\nlast\ntail\n' });
  commitFixture(root);
  const file = path.join(root, 'app.txt');
  const before = 'head\nchanged first\nprotected\nchanged last\ntail\n';
  fs.writeFileSync(file, before);
  const guard = fixScopeGuard({ directory: root, workspace: [], ref: 'HEAD' });
  assert.ok(guard);
  const after = 'head\nprotected\nchanged first\nprotected\nchanged last\ntail\n';
  guard.validateUpdates([{ file, before, after }]);
  assert.throws(
    () => guard.validateUpdates([{ file, before, after: after.replace('first\nprotected', 'first\nmodified') }]),
    /outside the verified changed lines/,
  );
});

test('final scope validation preserves untouched blocks between distant edits', (context) => {
  const middle = Array.from({ length: 2000 }, (_, index) => String(index)).join('\n');
  const root = tempProject(context, { 'large.txt': `first\n${middle}\nlast\n` });
  commitFixture(root);
  const file = path.join(root, 'large.txt');
  const before = `changed first\n${middle}\nchanged last\n`;
  fs.writeFileSync(file, before);
  const guard = fixScopeGuard({ directory: root, workspace: [], ref: 'HEAD' });
  assert.ok(guard);
  const after = `fixed\n${middle}\nfixed\n`;
  guard.validateUpdates([{ file, before, after }]);
  assert.throws(
    () => guard.validateUpdates([{ file, before, after: after.replace('\n999\n', '\nother\n') }]),
    /outside/,
  );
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

test('a linked project directory uses physical Git ranges for changed, staged and partially staged files', (context) => {
  const root = tempProject(context, { 'project/site.ts': 'old\nkeep\n' });
  const project = path.join(root, 'project');
  const linked = path.join(root, 'linked');
  fs.symlinkSync(project, linked, process.platform === 'win32' ? 'junction' : 'dir');
  commitFixture(project);
  const physicalFile = fs.realpathSync.native(path.join(linked, 'site.ts'));
  assert.notEqual(physicalFile, path.join(linked, 'site.ts'));
  const before = 'changed\nkeep\n';
  fs.writeFileSync(physicalFile, before);
  git(project, 'add', 'site.ts');
  const change = { file: 'site.ts', line: 1, before: 'changed', after: 'fixed' };
  for (const selection of [{ staged: true }, { ref: 'HEAD' }]) {
    const guard = fixScopeGuard({ directory: linked, workspace: [], ...selection });
    assert.ok(guard);
    assert.equal(guard.allowsChange(change), true);
    assert.equal(guard.allowsChange({ ...change, line: 2 }), false);
    guard.validateUpdates([{ file: physicalFile, before, after: 'fixed\nkeep\n' }]);
    guard.validateUpdates([{ file: path.join(linked, 'site.ts'), before, after: 'fixed\nkeep\n' }]);
  }
  fs.writeFileSync(physicalFile, 'changed\nunstaged\n');
  const partiallyStaged = fixScopeGuard({ directory: linked, workspace: [], staged: true });
  assert.ok(partiallyStaged);
  assert.equal(partiallyStaged.allowsChange(change), false);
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
