import assert from 'node:assert/strict';
import childProcess, { execFile } from 'node:child_process';
import fs from 'node:fs';
import { createServer } from 'node:http';
import { syncBuiltinESMExports } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { pathToFileURL } from 'node:url';
import { promisify } from 'node:util';
import { engineStartFailure, goCheck, runGoCheck } from '../../bin/go-check.js';
import { platformPackages } from '../../lib/shared/system/ast-grep-binary.js';
import { engineBinary } from '../../lib/shared/system/go-binary.js';
import { cliEntryPath, packageRoot } from '../../lib/shared/package-root.js';
import { EngineInstallError } from '../../lib/shared/system/engine-binary.js';
import { withLauncherRequest } from '../../lib/shared/system/launcher-request.js';
import { CliUsageError } from '../../lib/shared/system/sentry.js';
import { tempProject } from './temp-project.js';

const root = path.resolve('/package');
const binDirectory = path.join(root, 'dist', 'bin');
const cwd = path.resolve('/project');
const bundled = path.join(root, 'engine', 'bin', 'loadwise-engine');

function existing(...files: string[]): (file: string) => boolean {
  const present = new Set([path.join(root, 'package.json'), ...files]);
  return (file) => present.has(file);
}

function decide(argv: readonly string[], env: NodeJS.ProcessEnv = {}, exists = existing(bundled)) {
  return goCheck(argv, { environment: env, binDirectory, cwd, platform: 'linux', exists });
}

test('a check starts the bundled engine binary with the package root', () => {
  assert.deepEqual(decide(['check', '--all-findings', '--', '--engine']), {
    binary: bundled,
    args: ['check', '--all-findings', '--', '--engine'],
    launcherArgs: ['check', '--include-contextual', '--', '--engine'],
    env: { LOADWISE_PACKAGE_ROOT: root },
  });
});

test('under --online the engine gets the command that looks dependencies up', () => {
  const helper = path.join(binDirectory, '..', 'lib', 'security', 'deps', 'report-helper.js');
  assert.equal(
    decide(['check', '--online'])?.env.LOADWISE_DEPENDENCY_HELPER,
    JSON.stringify([process.execPath, ...process.execArgv, helper]),
  );
  assert.equal(decide(['check', '--', '--online'])?.env.LOADWISE_DEPENDENCY_HELPER, undefined);
});

test('the Windows engine binary has the .exe name', () => {
  const windowsBinary = path.join(root, 'engine', 'bin', 'loadwise-engine.exe');
  assert.equal(
    goCheck(['check'], { environment: {}, binDirectory, cwd, platform: 'win32', exists: existing(windowsBinary) })
      ?.binary,
    windowsBinary,
  );
});

test('LOADWISE_ENGINE_BINARY names the engine, relative to the working directory', () => {
  const custom = path.join(cwd, 'tools', 'engine');
  const env = { LOADWISE_ENGINE_BINARY: 'tools/engine' };
  assert.equal(decide(['check'], env, existing(custom))?.binary, custom);
  assert.throws(() => decide(['check'], env), EngineInstallError);
  assert.throws(() => decide(['check'], { LOADWISE_ENGINE_BINARY: '' }), EngineInstallError);
});

test('without an engine binary every scan stops with the message that names the package to install', (context) => {
  const installed = tempProject(context, { 'package.json': '{"name":"loadwise","version":"1.0.0"}' });
  const decideThere = (argv: readonly string[]) =>
    goCheck(argv, {
      environment: {},
      binDirectory: path.join(installed, 'dist', 'bin'),
      cwd,
      platform: 'linux',
      exists: fs.existsSync,
    });
  for (const argv of [['check'], ['.'], ['perf'], ['rel', 'contracts'], ['sec', 'dockerfile']])
    assert.throws(() => decideThere(argv), {
      name: 'EngineInstallError',
      message: /@loadwise\/engine-linux-.*, which is not installed/,
    });
  // A command of the Node CLI needs no engine to start.
  assert.equal(decideThere(['--help']), undefined);
});

test('the CLI exits without a report when the Go engine is missing for project or evidence scans', (context) => {
  const project = tempProject(context, {
    'example.ts': 'export const value = 1;',
    'plan.json': JSON.stringify({ Plan: { 'Node Type': 'Result', 'Actual Rows': 1, 'Actual Loops': 1 } }),
    'traces.json': JSON.stringify({ resourceSpans: [] }),
  });
  const env = { ...process.env, LOADWISE_ENGINE_BINARY: path.join(project, 'missing-engine') };
  const scans = ['check', '.', 'perf', 'rel', 'maint', 'sec', 'a11y'].map((command) => [command]);
  scans.push(['perf', 'plan', 'plan.json'], ['perf', 'traces', 'traces.json']);
  for (const args of scans) {
    const command = args.join(' ');
    const result = childProcess.spawnSync(process.execPath, [cliEntryPath, ...args, '--json'], {
      cwd: project,
      env,
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.ifError(result.error);
    assert.equal(result.status, 2, command);
    assert.equal(result.stdout, '', command);
    assert.match(
      result.stderr,
      /needs the Go engine binary at .*missing-engine, which LOADWISE_ENGINE_BINARY names/,
      command,
    );
  }
});

test('a permission error starting the engine explains how to check file and volume permissions', () => {
  const denied = Object.assign(new Error('spawn /bin/loadwise-engine EACCES'), { code: 'EACCES' });
  assert.match(engineStartFailure(denied), /\/bin\/loadwise-engine EACCES.*executable.*noexec/);
  const missing = Object.assign(new Error('spawn /bin/loadwise-engine ENOENT'), { code: 'ENOENT' });
  assert.equal(
    engineStartFailure(missing),
    'Loadwise could not start its scan engine: spawn /bin/loadwise-engine ENOENT. The file may be missing, damaged or blocked by security software: install loadwise again, or allow the file.',
  );
  const tooLong = Object.assign(new Error('spawn ENAMETOOLONG'), { code: 'ENAMETOOLONG' });
  assert.equal(engineStartFailure(tooLong), 'Loadwise could not start its scan engine: spawn ENAMETOOLONG.');
});

test('an engine the system refuses to start at once exits 2 with the start failure', async (context) => {
  context.mock.method(childProcess, 'spawn', () => {
    throw Object.assign(new Error('spawn UNKNOWN'), { code: 'UNKNOWN' });
  });
  const stderr = context.mock.method(process.stderr, 'write', () => true);
  syncBuiltinESMExports();
  context.after(() => {
    context.mock.restoreAll();
    syncBuiltinESMExports();
  });
  assert.equal(await runGoCheck({ binary: 'engine', args: ['contracts'], env: {} }), 2);
  assert.equal(
    stderr.mock.calls[0].arguments[0],
    'Loadwise could not start its scan engine: spawn UNKNOWN. The file may be missing, damaged or blocked by security software: install loadwise again, or allow the file.\n',
  );
});

test('rel contracts, rel migrations and sec dockerfile start the engine, as check does', () => {
  for (const [checker, subcommand] of [
    ['rel', 'contracts'],
    ['rel', 'migrations'],
    ['sec', 'dockerfile'],
  ])
    assert.deepEqual(decide([checker, subcommand, '--help']), {
      binary: bundled,
      args: [subcommand, '--help'],
      launcherArgs: [checker, subcommand, '--help'],
      env: { LOADWISE_PACKAGE_ROOT: root },
    });
});

test('standalone evidence files go straight to the engine with original options and operands', () => {
  for (const [command, route] of [
    ['plan', 'evidence-plan'],
    ['traces', 'evidence-traces'],
  ]) {
    const options = command === 'traces' ? ['--threshold', '7'] : [];
    const args = [...options, '--json', '--', '--input file.json'];
    const argv = ['--report-crashes', 'perf', '--concurrency=2', command, ...args];
    assert.deepEqual(decide(argv), {
      binary: bundled,
      args: [route, '--report-crashes', '--concurrency=2', ...args],
      launcherArgs: ['--report-crashes', 'perf', command, ...args],
      env: { LOADWISE_PACKAGE_ROOT: root },
    });
    assert.deepEqual(decide(['perf', command, '--help'])?.args, [route, '--help']);
    assert.deepEqual(decide(['perf', '--', command])?.args, ['checker', 'perf', '--', command]);
  }
});

test('the Node CLI keeps every other command line', () => {
  assert.equal(decide(['--help']), undefined);
  assert.equal(decide(['check', '--watch']), undefined);
});

test('global flags before a checker still run one scan with the original options', () => {
  for (const checker of ['perf', 'rel', 'maint', 'sec', 'a11y']) {
    for (const prefix of [['--report-crashes'], ['--concurrency', '2'], ['--concurrency=off', '--report-crashes']]) {
      const argv = [...prefix, checker, '--json'];
      assert.deepEqual(decide(argv)?.args, ['checker', ...argv], argv.join(' '));
    }
  }
  const positional = ['--report-crashes', 'rel', '--', 'contracts'];
  assert.deepEqual(decide(positional)?.args, ['checker', ...positional]);
});

test('the launcher sees the original crash opt-in and preserves positional arguments', () => {
  assert.deepEqual(decide(['--concurrency', '2', '--report-crashes', 'maint', '--all-findings'])?.launcherArgs, [
    '--report-crashes',
    'maint',
    '--include-contextual',
  ]);
  const positional = ['--', '--report-crashes', '--all-findings', '--concurrency=2'];
  assert.deepEqual(decide(['--concurrency=off', 'check', ...positional])?.launcherArgs, ['check', ...positional]);
  assert.deepEqual(decide(['sec', 'dockerfile', ...positional])?.launcherArgs, ['sec', 'dockerfile', ...positional]);
});

test('global flags before a command or subcommand preserve the correct engine or Node route', () => {
  for (const [checker, subcommand] of [
    ['rel', 'contracts'],
    ['rel', 'migrations'],
    ['sec', 'dockerfile'],
  ]) {
    const argv = ['--report-crashes', checker, '--concurrency', '2', subcommand, '--json'];
    assert.deepEqual(decide(argv)?.args, [subcommand, '--report-crashes', '--concurrency', '2', '--json']);
    assert.deepEqual(decide(argv)?.launcherArgs, ['--report-crashes', checker, subcommand, '--json']);
  }
  for (const argv of [
    ['perf', '--concurrency=2', 'db'],
    ['--report-crashes', 'perf', '--watch'],
    ['--concurrency', '2', 'maint', '--fix'],
    ['--report-crashes', 'sec', 'deps'],
  ])
    assert.equal(decide(argv), undefined, argv.join(' '));
});

test('a standalone checker starts the engine, except for its other commands and modes', () => {
  assert.deepEqual(decide(['perf', '-p', 'app', '--help']), {
    binary: bundled,
    args: ['checker', 'perf', '-p', 'app', '--help'],
    launcherArgs: ['perf', '-p', 'app', '--help'],
    env: { LOADWISE_PACKAGE_ROOT: root },
  });
  for (const command of ['rel', 'maint', 'sec', 'a11y']) assert.ok(decide([command]), command);
  assert.ok(decide(['sec', '--online'])?.env.LOADWISE_DEPENDENCY_HELPER);
  for (const argv of [
    ['perf', 'db'],
    ['sec', 'deps'],
    ['maint', 'agent', 'init'],
    ['perf', '--fix'],
    ['a11y', '--watch'],
  ]) {
    assert.equal(decide(argv), undefined, argv.join(' '));
  }
  // The engine refuses the watch these two checkers never had.
  for (const command of ['maint', 'sec']) assert.ok(decide([command, '--watch']), command);
});

test('the engine prints the help of check itself', () => {
  for (const option of ['--help', '-h']) assert.deepEqual(decide(['check', option])?.args, ['check', option]);
});

test('a scan another command starts reports a missing engine as a usage error', (context) => {
  const previous = process.env.LOADWISE_ENGINE_BINARY;
  context.after(() => {
    if (previous === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previous;
  });
  process.env.LOADWISE_ENGINE_BINARY = path.join(root, 'missing-engine');
  assert.throws(() => engineBinary(), CliUsageError);
  process.env.LOADWISE_ENGINE_BINARY = import.meta.filename;
  assert.equal(engineBinary(), import.meta.filename);
});

// A package folder with the platform packages of ast-grep's binary, when `installed`, as Node resolves them under
// Plug'n'Play.
function packageWithAstGrep(context: TestContext, installed: boolean): string {
  const folder = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-pnp-')));
  context.after(() => fs.rmSync(folder, { recursive: true, force: true }));
  fs.writeFileSync(path.join(folder, 'package.json'), '{}');
  if (!installed) return folder;
  for (const name of platformPackages(process.platform, process.arch)) {
    const platformFolder = path.join(folder, 'node_modules', name);
    fs.mkdirSync(platformFolder, { recursive: true });
    fs.writeFileSync(path.join(platformFolder, 'package.json'), '{}');
    fs.writeFileSync(path.join(platformFolder, process.platform === 'win32' ? 'ast-grep.exe' : 'ast-grep'), '');
  }
  return folder;
}

function astGrepFolder(packageRoot: string, plugAndPlay: boolean): string | undefined {
  const exists = (file: string) => file === path.join(packageRoot, 'package.json') || file.endsWith('loadwise-engine');
  const decision = goCheck(['check'], {
    environment: {},
    binDirectory: path.join(packageRoot, 'dist', 'bin'),
    cwd,
    platform: 'linux',
    exists,
    plugAndPlay,
  });
  assert.ok(decision);
  return decision.env.LOADWISE_AST_GREP_DIR;
}

test("under Yarn Plug'n'Play the engine gets the folder of the ast-grep binary Node resolves", (context) => {
  const installed = packageWithAstGrep(context, true);
  const [preferred] = platformPackages(process.platform, process.arch);
  assert.equal(astGrepFolder(installed, true), path.join(installed, 'node_modules', preferred ?? ''));
  assert.equal(astGrepFolder(installed, false), undefined);
  assert.equal(astGrepFolder(packageWithAstGrep(context, false), true), undefined);
});

test("Plug'n'Play skips a directory where the ast-grep executable should be", (context) => {
  const [preferred, fallback] = platformPackages(process.platform, process.arch);
  if (!preferred) return context.skip('No ast-grep package for this platform');
  const installed = packageWithAstGrep(context, true);
  const packages = path.join(installed, 'node_modules');
  const binary = path.join(packages, preferred, process.platform === 'win32' ? 'ast-grep.exe' : 'ast-grep');
  fs.unlinkSync(binary);
  fs.mkdirSync(binary);
  assert.equal(astGrepFolder(installed, true), fallback ? path.join(packages, fallback) : undefined);
});

test("each platform names its ast-grep package, and Linux its own C library's first", () => {
  const musl = () => true;
  const glibc = () => false;
  assert.deepEqual(platformPackages('win32', 'x64'), ['@ast-grep/cli-win32-x64-msvc']);
  assert.deepEqual(platformPackages('darwin', 'arm64'), ['@ast-grep/cli-darwin-arm64']);
  assert.deepEqual(platformPackages('linux', 'x64', musl), [
    '@ast-grep/cli-linux-x64-musl',
    '@ast-grep/cli-linux-x64-gnu',
  ]);
  assert.deepEqual(platformPackages('linux', 'arm64', glibc), [
    '@ast-grep/cli-linux-arm64-gnu',
    '@ast-grep/cli-linux-arm64-musl',
  ]);
  assert.deepEqual(platformPackages('win32', 'ia32'), []);
  assert.deepEqual(platformPackages('freebsd', 'x64'), []);
});

test('a crash the engine leaves for the launcher is sent only when the run opted in', async (context) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-launcher-request-'));
  const request = path.join(directory, 'request.json');
  fs.writeFileSync(request, JSON.stringify({ crashReport: true }));
  const envelopes: string[] = [];
  const server = createServer((incoming, response) => {
    let body = '';
    incoming.on('data', (chunk) => (body += chunk));
    incoming.on('end', () => {
      envelopes.push(body);
      response.end('{}');
    });
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  context.after(() => {
    server.close();
    fs.rmSync(directory, { recursive: true, force: true });
  });
  const address = server.address();
  assert.ok(address && typeof address === 'object');
  const module = pathToFileURL(path.join(packageRoot, 'dist', 'lib', 'shared', 'system', 'launcher-request.js'));
  const script = `await (await import(${JSON.stringify(module.href)})).handleLauncherRequest(
    ${JSON.stringify(request)}, process.argv.slice(1), Date.now());`;
  // The test runner's own marker switches crash reports off.
  const optedOut: NodeJS.ProcessEnv = { ...process.env };
  delete optedOut.NODE_TEST_CONTEXT;
  delete optedOut.LOADWISE_CRASH_REPORTS;
  delete optedOut.LOADWISE_SENTRY_DSN;
  const send = async (env: NodeJS.ProcessEnv) =>
    (await promisify(execFile)(process.execPath, ['--input-type=module', '-e', script, '--', 'check'], { env })).stderr;

  assert.equal(await send(optedOut), '');
  assert.equal(envelopes.length, 0);
  const optedIn = { ...optedOut, LOADWISE_SENTRY_DSN: `http://key@127.0.0.1:${address.port}/1` };
  assert.equal(await send(optedIn), 'Sent a crash report with Loadwise diagnostic metadata.\n');
  assert.equal(envelopes.length, 1);
});

test(
  'an engine the system kills is reported as running out of memory',
  // Windows reports a signal only for a child its parent killed.
  { skip: process.platform === 'win32' },
  async (context) => {
    const written = context.mock.method(process.stderr, 'write', () => true);
    const code = await runGoCheck({
      binary: process.execPath,
      args: ['-e', 'process.kill(process.pid, "SIGKILL")'],
      env: {},
    });
    written.mock.restore();
    assert.equal(code, 137);
    assert.match(String(written.mock.calls[0]?.arguments[0]), /ran out of memory.*more memory/);
  },
);

test('a check that does not start with the word check goes to the engine whole', () => {
  for (const argv of [
    [],
    ['.'],
    ['--json', 'apps/web'],
    ['--report-crashes', 'check'],
    ['--concurrency', '2', '.'],
    ['.', '--help'],
  ])
    assert.deepEqual(decide(argv)?.args, ['cli', ...argv], argv.join(' '));
  for (const argv of [['--help'], ['-v'], ['fix'], ['--report-crashes', 'fix'], ['--watch']])
    assert.equal(decide(argv), undefined, argv.join(' '));
});

test('an option that selected a removed engine goes to the engine, which says that it was removed', () => {
  for (const argv of [
    ['check', '--native'],
    ['check', '--engine', 'js'],
    ['check', '--watch', '--engine=native'],
    ['perf', '--watch', '--engine', 'js'],
    ['maint', '--fix', '--native'],
  ])
    assert.ok(decide(argv), argv.join(' '));
});

test('the engine is given a launcher request file only when crash reports are wanted or a terminal is there', async (context) => {
  const previous = process.env.LOADWISE_CRASH_REPORTS;
  context.after(() => {
    if (previous === undefined) delete process.env.LOADWISE_CRASH_REPORTS;
    else process.env.LOADWISE_CRASH_REPORTS = previous;
  });
  const requestFile = (argv: readonly string[]) =>
    withLauncherRequest(argv, {}, async (variables) => variables.LOADWISE_LAUNCHER_REQUEST);
  delete process.env.LOADWISE_CRASH_REPORTS;
  if (!process.stdout.isTTY) assert.equal(await requestFile(['check', '--runs']), undefined);
  process.env.LOADWISE_CRASH_REPORTS = '1';
  const file = await requestFile(['check', '--runs']);
  assert.ok(file);
  assert.equal(fs.existsSync(path.dirname(file)), false, 'the request folder is removed after the run');
});
