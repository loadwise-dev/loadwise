import assert from 'node:assert/strict';
import childProcess, { execFileSync } from 'node:child_process';
import { EventEmitter } from 'node:events';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import { PassThrough } from 'node:stream';
import test, { type TestContext } from 'node:test';
import { runFix } from '../../../lib/shared/fix.js';
import { scanForFixes, startEngine } from '../../../lib/shared/fix/fix-scan.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { reviewFirstOptInConfig } from '../show-review-first.js';
import { tempProject } from '../temp-project.js';

const source = [
  "import { join } from 'node:path';",
  "import { readFileSync } from 'node:fs';",
  'export function load(file: string) {',
  "  var text = readFileSync(file, 'utf8');",
  '  return text;',
  '}',
  '',
].join('\n');

function project(context: TestContext): string {
  return tempProject(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true, "types": [] }, "include": ["src"] }',
    'loadwise.config.json': reviewFirstOptInConfig,
    'src/load.ts': source,
  });
}

/** Scans and returns the findings with every process the scan started. */
async function scanWith(context: TestContext, scan: Parameters<typeof scanForFixes>[0]) {
  const spawn = context.mock.method(childProcess, 'spawn');
  context.mock.method(process.stderr, 'write', () => true);
  syncBuiltinESMExports();
  try {
    const findings = await scanForFixes(scan);
    return { findings, started: spawn.mock.calls.map(({ arguments: [command, args] }) => ({ command, args })) };
  } finally {
    context.mock.restoreAll();
    syncBuiltinESMExports();
  }
}

test('fix scans register the child for signal cleanup until its output closes', async (context) => {
  const previous = process.env.LOADWISE_ENGINE_BINARY;
  process.env.LOADWISE_ENGINE_BINARY = process.execPath;
  const child = Object.assign(new EventEmitter(), { stdout: new PassThrough(), stderr: new PassThrough() });
  context.mock.method(childProcess, 'spawn', () => child);
  syncBuiltinESMExports();
  const listeners = process.listenerCount('SIGTERM');
  try {
    const result = startEngine(['check', '--runs']);
    const active = process.listenerCount('SIGTERM');
    child.emit('close', 0, null);
    assert.equal((await result).code, 0);
    assert.equal(active, listeners + 1);
    assert.equal(process.listenerCount('SIGTERM'), listeners);
  } finally {
    if (previous === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previous;
    context.mock.restoreAll();
    syncBuiltinESMExports();
  }
});

test('a fix scan whose engine cannot start at once reports the start failure', async (context) => {
  const previous = process.env.LOADWISE_ENGINE_BINARY;
  process.env.LOADWISE_ENGINE_BINARY = process.execPath;
  context.mock.method(childProcess, 'spawn', () => {
    throw Object.assign(new Error('spawn UNKNOWN'), { code: 'UNKNOWN' });
  });
  syncBuiltinESMExports();
  try {
    await assert.rejects(startEngine(['check', '--runs']), {
      name: 'CliUsageError',
      message:
        'Loadwise could not start its scan engine: spawn UNKNOWN. The file may be missing, damaged or blocked by security software: install loadwise again, or allow the file.',
    });
  } finally {
    if (previous === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previous;
    context.mock.restoreAll();
    syncBuiltinESMExports();
  }
});

test('comment removal preserves both named approvals without approving a filtered-out edit', async (context) => {
  const file = 'shared.txt';
  const original = 'header\nbefore\n';
  const root = tempProject(context, { [file]: original });
  const comment = '// reason';
  const changes = [{ file, line: 2, before: 'before', after: comment + '\nafter' }];
  const automatic = { id: 'auto', ruleId: 'unused-import', message: 'Automatic', fix: { comment, changes } };
  const explicit = {
    id: 'explicit',
    ruleId: 'unused-export',
    message: 'Review',
    fix: { comment, changes, requiresExplicitSelection: true },
  };
  const stdout = JSON.stringify({ findings: [automatic, explicit] });
  const runs = [{ checker: 'maint', code: 0, stderr: '', stdout }];
  const report = JSON.stringify({ runs, notes: [], facts: { uncheckedWorkspaces: [] } });
  const log = context.mock.method(console, 'log', () => {});
  context.mock.method(childProcess, 'spawn', () => {
    const child = Object.assign(new EventEmitter(), { stdout: new PassThrough(), stderr: new PassThrough() });
    queueMicrotask(() => {
      child.stdout.end(report);
      child.emit('close', 0, null);
    });
    return child;
  });
  syncBuiltinESMExports();
  try {
    const args = [root, '--only', 'maint', '--dry-run', '--no-comments', '--json'];
    assert.equal(await runFix([...args, '--all', '--rule', 'unused-import']), 0);
    assert.equal(JSON.parse(log.mock.calls[0].arguments[0]).changedFiles, 0);
    assert.equal(await runFix([...args, '--id', 'auto,explicit']), 0);
    const selected = JSON.parse(log.mock.calls[1].arguments[0]);
    assert.equal(selected.applied.length, 2);
    assert.equal(selected.applied[0].fix.changes[0].after, 'after');
    assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), original);
  } finally {
    context.mock.restoreAll();
    syncBuiltinESMExports();
  }
});

test('the engine scans for fixes in one process', async (context) => {
  const root = project(context);
  const engine = await scanWith(context, { scopeArgs: [root] });
  assert.equal(engine.started.length, 1);
  assert.deepEqual(engine.started[0].args, ['check', '--runs', '--json', root, '--fix-selection', 'all']);
  assert.deepEqual(
    engine.findings.filter(({ fix }) => fix).map(({ checker, ruleId, file }) => [checker, ruleId, file]),
    [['maint', 'unused-import', 'src/load.ts']],
  );
});

test('a rule filter and chosen ids narrow the engine scan to the owning checker and the chosen edits', async (context) => {
  const root = project(context);
  const all = await scanWith(context, { scopeArgs: [root] });
  const chosen = all.findings.find(({ ruleId }) => ruleId === 'unused-import')?.id;
  assert.ok(chosen);
  const narrowed = { scopeArgs: [root], selectedIds: new Set([chosen]), ruleIds: new Set(['unused-import']) };
  const engine = await scanWith(context, narrowed);
  assert.deepEqual(engine.started[0].args, [
    'check',
    '--runs',
    '--json',
    root,
    '--only',
    'maint',
    '--fix-selection',
    chosen,
  ]);
  assert.deepEqual(
    engine.findings,
    all.findings.filter(({ checker }) => checker === 'maint'),
  );
});

test('a folder reached through a link has its changed files scanned', async (context) => {
  const root = project(context);
  const linked = path.join(tempProject(context), 'linked');
  fs.symlinkSync(root, linked, process.platform === 'win32' ? 'junction' : 'dir');
  const git = (...flags: string[]) =>
    execFileSync('git', ['-c', 'core.autocrlf=false', '-c', 'core.hooksPath=/dev/null', ...flags], { cwd: root });
  git('init', '--quiet');
  git('add', '.');
  git(
    '-c',
    'user.email=test@example.com',
    '-c',
    'user.name=Test',
    '-c',
    'commit.gpgsign=false',
    'commit',
    '-qm',
    'base',
  );
  // A source checker reads the file by its real path, where the engine has to look for the changed lines too.
  fs.writeFileSync(path.join(root, 'src/load.ts'), fs.readFileSync(packagePath('examples/slow.ts'), 'utf8'));
  const scope = { checkers: ['perf'], scopeArgs: [linked, '--uncommitted'] };
  const engine = await scanWith(context, scope);
  assert.deepEqual(
    engine.findings.map(({ ruleId, file }) => [ruleId, file]),
    [
      ['array-repeated-membership', 'src/load.ts'],
      ['array-repeated-find', 'src/load.ts'],
      ['reduce-copy-accumulator', 'src/load.ts'],
    ],
  );
});

test('a command line the engine refuses fails as a usage error', async (context) => {
  const root = project(context);
  await assert.rejects(scanWith(context, { scopeArgs: [root, '--changed-since', 'no-such-revision'] }), {
    name: 'CliUsageError',
    message: /^--changed-since /,
  });
});
