import assert from 'node:assert/strict';
import path from 'node:path';
import { test } from 'node:test';
import { spawnSync } from 'node:child_process';
import type { SpawnSyncReturns } from 'node:child_process';
import { recognizedCommands } from '../../lib/shared/check-options.js';
import { verifyCommandCoverage } from '../../scripts/pack-commands.js';
import { installWithRetry, isNetworkFailure, runNpm } from '../../scripts/pack-smoke.js';
import { tempProject } from './temp-project.js';

function setNpmEnvironment(context: { after: (restore: () => void) => void }, key: string, value?: string): void {
  const previous = process.env[key];
  if (value === undefined) delete process.env[key];
  else process.env[key] = value;
  context.after(() => {
    if (previous === undefined) delete process.env[key];
    else process.env[key] = previous;
  });
}

test(
  'Windows package smoke passes literal spaces and percent signs to npm',
  { skip: process.platform !== 'win32' },
  (context) => {
    const project = tempProject(
      context,
      { 'npm-cli.js': 'console.log(JSON.stringify({ args: process.argv.slice(2), cwd: process.cwd() }));' },
      { prefix: 'loadwise pack 100% ' },
    );
    setNpmEnvironment(context, 'npm_execpath', path.join(project, 'npm-cli.js'));

    const args = ['pack', '--pack-destination', path.join(project, 'output 100%')];
    const result = runNpm(args, project);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.stdout), { args, cwd: project });
  },
);

test(
  'a direct Windows smoke run selects the npm installation on PATH',
  { skip: process.platform !== 'win32' },
  (context) => {
    const project = tempProject(context, {
      'library-only/node_modules/npm/bin/npm-cli.js': "console.log('npm library without a command');",
      'first npm/npm.cmd': '@exit /b 17',
      'first npm/node_modules/npm/bin/npm-cli.js': "console.log('npm from PATH');",
    });
    const libraryOnly = path.join(project, 'library-only');
    const pathNpm = path.join(project, 'first npm');
    setNpmEnvironment(context, 'npm_execpath');
    setNpmEnvironment(context, 'PATH', [libraryOnly, `"${pathNpm}"`, process.env.PATH ?? ''].join(path.delimiter));

    const result = runNpm(['--version'], project);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout.trim(), 'npm from PATH');
  },
);

test(
  'an unsupported npm.cmd on Windows PATH does not fall through to another npm installation',
  { skip: process.platform !== 'win32' },
  (context) => {
    const project = tempProject(context, { 'custom npm/npm.cmd': '@exit /b 17' });
    const customNpm = path.join(project, 'custom npm');
    setNpmEnvironment(context, 'npm_execpath');
    setNpmEnvironment(context, 'PATH', [customNpm, process.env.PATH ?? ''].join(path.delimiter));

    assert.throws(() => runNpm(['--version'], project), /custom npm.*npm\.cmd.*npm run pack:smoke/);
  },
);

function npmResult(status: number, stderr = '', error?: Error): SpawnSyncReturns<string> {
  return { status, stderr, stdout: '', error, pid: 0, output: [], signal: null };
}

test('the tarball install retries once after a network failure', () => {
  let calls = 0;
  const results = [npmResult(1, 'npm error code EIDLETIMEOUT'), npmResult(0)];
  const nextResult = (): SpawnSyncReturns<string> => results[calls++] ?? npmResult(1);
  const result = installWithRetry(nextResult, () => '');
  assert.equal(calls, 2);
  assert.equal(result.status, 0);
});

test('the tarball install retries once after a spawn timeout and then gives up', () => {
  const timeout = Object.assign(new Error('spawnSync npm ETIMEDOUT'), { code: 'ETIMEDOUT' });
  let calls = 0;
  const result = installWithRetry(
    () => (calls++, npmResult(1, '', timeout)),
    () => '',
  );
  assert.equal(calls, 2);
  assert.equal(result.status, 1);
});

test('the tarball install does not retry a real install error', () => {
  let calls = 0;
  const result = installWithRetry(
    () => (calls++, npmResult(1, 'npm error code ETARGET\nnotarget')),
    () => '',
  );
  assert.equal(calls, 1);
  assert.equal(result.status, 1);
  assert.equal(isNetworkFailure(npmResult(0)), false);
});

test('installed smoke coverage rejects unknown commands, subcommands and shells', () => {
  assert.throws(() => verifyCommandCoverage('new-command', ''), /Missing installed CLI test for new-command/);
  assert.throws(() => verifyCommandCoverage('perf', 'Usage: loadwise perf new-route [options]'), /perf new-route/);
  assert.throws(() => verifyCommandCoverage('completion', 'Usage: loadwise completion <bash|another>'));
  verifyCommandCoverage('perf', '  loadwise perf plan <file>');
});

test('installed smoke coverage knows every command and subcommand in the current help output', () => {
  const cli = path.join(process.cwd(), 'dist', 'bin', 'loadwise.js');
  for (const command of recognizedCommands) {
    if (command.startsWith('-')) continue;
    const help = spawnSync(process.execPath, [cli, command, '--help'], { encoding: 'utf8' }).stdout;
    verifyCommandCoverage(command, help);
  }
});
