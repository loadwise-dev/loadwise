import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test, type TestContext } from 'node:test';
import { spawnSync } from 'node:child_process';
import type { SpawnSyncReturns } from 'node:child_process';
import { recognizedCommands } from '../../lib/shared/check-options.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { mcpArguments, verifyMcpOutput, verifyVerdictOutput } from '../../scripts/pack-agent-smoke.js';
import { verifySqlitePlan } from '../../scripts/pack-checker-smoke.js';
import { verifyCommandCoverage } from '../../scripts/pack-commands.js';
import { checkEditorCommands } from '../../scripts/pack-editor-smoke.js';
import { checkInstalledAssets, installWithRetry, isNetworkFailure, runNpm } from '../../scripts/pack-smoke.js';
import { tempProject } from './temp-project.js';

function installedConsumer(context: TestContext, omit?: string) {
  const project = tempProject(context, {
    'node_modules/loadwise/package.json': fs.readFileSync(packagePath('package.json'), 'utf8'),
  });
  const installed = path.join(project, 'node_modules', 'loadwise');
  for (const directory of ['examples', 'schema']) {
    fs.cpSync(packagePath(directory), path.join(installed, directory), {
      recursive: true,
      filter: (source) => !omit || source !== packagePath(omit),
    });
  }
  return { project, installed };
}

test('installed assets resolve through the public package exports', (context) => {
  checkInstalledAssets(installedConsumer(context).project);
  for (const missing of ['examples/slow.ts', 'examples/clean/source.ts', 'schema/loadwise.scan.schema.json']) {
    const { project } = installedConsumer(context, missing);
    assert.throws(() => checkInstalledAssets(project), { code: 'MODULE_NOT_FOUND' });
  }
});

test('installed assets reject redirected exports and malformed schemas', (context) => {
  const redirected = installedConsumer(context);
  const manifest = path.join(redirected.installed, 'package.json');
  const metadata = JSON.parse(fs.readFileSync(manifest, 'utf8'));
  metadata.exports['./examples/slow.ts'] = './examples/indexed.ts';
  fs.writeFileSync(manifest, JSON.stringify(metadata));
  assert.throws(() => checkInstalledAssets(redirected.project), /slow\.ts resolved to the wrong file/);

  const malformed = installedConsumer(context);
  fs.writeFileSync(path.join(malformed.installed, 'schema/loadwise.config.schema.json'), '{}');
  assert.throws(() => checkInstalledAssets(malformed.project), /config\.schema\.json is not a JSON Schema/);
});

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

test('installed MCP configuration must name the actual Node executable', (context) => {
  const project = tempProject(context, {});
  const cli = path.join(project, 'node_modules', 'loadwise', 'dist', 'bin', 'loadwise.js');
  const args = [cli, 'agent', 'mcp', project];
  const config = (command: string) => JSON.stringify({ type: 'stdio', command, args });
  assert.deepEqual(mcpArguments(project, config(process.execPath)), args);
  const basename = path.basename(process.execPath);
  assert.throws(() => mcpArguments(project, config(basename)), /absolute/);
  const unrelated = path.join(project, basename);
  fs.writeFileSync(unrelated, '');
  assert.throws(() => mcpArguments(project, config(unrelated)), /executable/);
});

test('installed verdict commands must return their documented JSON arrays', () => {
  const listing = JSON.stringify({ verdicts: [] });
  const stats = JSON.stringify({ rules: [], modelSuggestions: [] });
  verifyVerdictOutput(listing, stats);
  assert.throws(() => verifyVerdictOutput('text', stats), SyntaxError);
  assert.throws(() => verifyVerdictOutput('{}', stats), /verdicts/);
  assert.throws(() => verifyVerdictOutput(listing, 'text'), SyntaxError);
  assert.throws(() => verifyVerdictOutput(listing, '{}'), /rules/);
  assert.throws(() => verifyVerdictOutput(listing, '{"rules":[],"modelSuggestions":false}'), /modelSuggestions/);
});

test('installed MCP replies must advertise the review tools', () => {
  const greeting = { serverInfo: { name: 'loadwise' }, protocolVersion: '2025-11-25' };
  const reply = (tools: unknown) =>
    [JSON.stringify({ id: 1, result: greeting }), JSON.stringify({ id: 2, result: { tools } })].join('\n');
  const tools = ['loadwise_check', 'loadwise_list_reports', 'loadwise_read_report'].map((name) => ({ name }));
  verifyMcpOutput(reply(tools));
  assert.throws(() => verifyMcpOutput(reply(tools.slice(1))), /loadwise_check/);
  assert.throws(() => verifyMcpOutput(reply('placeholder')), /tools/);
});

test('installed SQLite check must expose a primary-key lookup plan', () => {
  const output = (details: string[]) => JSON.stringify({ engine: 'sqlite', plans: [{ details }] });
  verifySqlitePlan(output(['SEARCH items USING INTEGER PRIMARY KEY (rowid=?)']));
  assert.throws(() => verifySqlitePlan(output([])), /PRIMARY KEY/);
  assert.throws(() => verifySqlitePlan(output(['SCAN items'])), /PRIMARY KEY/);
});

test('installed editor doctor must report the packaged version before LSP startup', async (context) => {
  const project = tempProject(context, {
    'node_modules/loadwise/dist/bin/loadwise.js': '',
    'node_modules/loadwise/dist/lib/shared/formats/editor.js': '',
  });
  for (const loadwise of [undefined, '0.0.0-stale']) {
    const run = () => JSON.stringify({ task: { status: 'configured' }, loadwise });
    await assert.rejects(checkEditorCommands(project, run), /editor doctor version/);
  }
});

test('installed smoke coverage knows every command and subcommand in the current help output', () => {
  const cli = path.join(process.cwd(), 'dist', 'bin', 'loadwise.js');
  for (const command of recognizedCommands) {
    if (command.startsWith('-')) continue;
    const help = spawnSync(process.execPath, [cli, command, '--help'], { encoding: 'utf8' }).stdout;
    verifyCommandCoverage(command, help);
  }
});
