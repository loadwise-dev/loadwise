import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import fs from 'node:fs';
import { createServer } from 'node:http';
import os from 'node:os';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { pathToFileURL } from 'node:url';
import { promisify } from 'node:util';
import { goCheck, runGoCheck } from '../../bin/go-check.js';
import { platformPackages } from '../../lib/shared/system/ast-grep-binary.js';
import { engineBinary, goEngineSelected, selectGoEngine } from '../../lib/shared/system/go-binary.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { withLauncherRequest } from '../../lib/shared/system/launcher-request.js';
import { CliUsageError } from '../../lib/shared/system/sentry.js';

const root = path.resolve('/package');
const binDirectory = path.join(root, 'dist', 'bin');
const cwd = path.resolve('/project');
const bundled = path.join(root, 'engine', 'bin', 'loadwise-engine');
const goEnv = { LOADWISE_ENGINE: 'go' };

function existing(...files: string[]): (file: string) => boolean {
  const present = new Set([path.join(root, 'package.json'), ...files]);
  return (file) => present.has(file);
}

function decide(argv: readonly string[], env: NodeJS.ProcessEnv, exists = existing(bundled)) {
  return goCheck(argv, env, binDirectory, cwd, 'linux', exists);
}

test('a check on the Go engine starts the bundled engine binary with the package root', () => {
  assert.deepEqual(decide(['check', '--all-findings', '--', '--engine'], goEnv), {
    binary: bundled,
    args: ['check', '--all-findings', '--', '--engine'],
    env: { LOADWISE_PACKAGE_ROOT: root },
  });
});

test('under --online the engine gets the command that looks dependencies up', () => {
  const helper = path.join(binDirectory, '..', 'lib', 'security', 'deps', 'report-helper.js');
  assert.equal(
    decide(['check', '--online'], goEnv)?.env.LOADWISE_DEPENDENCY_HELPER,
    JSON.stringify([process.execPath, ...process.execArgv, helper]),
  );
  assert.equal(decide(['check', '--', '--online'], goEnv)?.env.LOADWISE_DEPENDENCY_HELPER, undefined);
});

test('the Windows engine binary has the .exe name', () => {
  const windowsBinary = path.join(root, 'engine', 'bin', 'loadwise-engine.exe');
  assert.equal(goCheck(['check'], goEnv, binDirectory, cwd, 'win32', existing(windowsBinary))?.binary, windowsBinary);
});

test('LOADWISE_ENGINE_BINARY names the engine, relative to the working directory', () => {
  const custom = path.join(cwd, 'tools', 'engine');
  const env = { ...goEnv, LOADWISE_ENGINE_BINARY: 'tools/engine' };
  assert.equal(decide(['check'], env, existing(custom))?.binary, custom);
  assert.equal(decide(['check'], env), undefined);
  assert.equal(decide(['check'], { ...goEnv, LOADWISE_ENGINE_BINARY: '' }), undefined);
});

test('a check defaults to the bundled Go engine when LOADWISE_ENGINE is unset and the binary exists', () => {
  assert.deepEqual(decide(['check', '--all-findings', '--', '--engine'], {}), {
    binary: bundled,
    args: ['check', '--all-findings', '--', '--engine'],
    env: { LOADWISE_PACKAGE_ROOT: root },
  });
  assert.equal(decide(['check'], {}, existing()), undefined);
});

test('rel contracts, rel migrations and sec dockerfile default to the Go engine, as check does', () => {
  for (const [checker, subcommand] of [
    ['rel', 'contracts'],
    ['rel', 'migrations'],
    ['sec', 'dockerfile'],
  ]) {
    for (const env of [goEnv, {}])
      assert.deepEqual(decide([checker, subcommand, '--help'], env), {
        binary: bundled,
        args: [subcommand, '--help'],
        env: { LOADWISE_PACKAGE_ROOT: root },
      });
    assert.equal(decide([checker, subcommand], { LOADWISE_ENGINE: 'js' }), undefined);
    assert.equal(decide([checker, subcommand], { LOADWISE_GO_CHECK: '0' }), undefined);
    assert.equal(decide([checker, subcommand], {}, existing()), undefined);
  }
});

test('a checker that check started keeps the Node CLI, which reports its findings back over IPC', () => {
  assert.equal(decide(['rel', 'contracts'], { LOADWISE_INTERNAL_COLLECT_FIX_SIGNALS: '1' }), undefined);
});

test('the Node CLI keeps every other command line', () => {
  assert.equal(decide(['check'], { LOADWISE_ENGINE: 'js' }), undefined);
  assert.equal(decide(['check'], { LOADWISE_ENGINE: 'native' }), undefined);
  assert.equal(decide(['check'], { ...goEnv, LOADWISE_GO_CHECK: '0' }), undefined);
  assert.equal(decide(['check'], { LOADWISE_GO_CHECK: '0' }), undefined);
  assert.equal(decide(['--help'], goEnv), undefined);
  assert.equal(decide(['check', '--watch'], goEnv), undefined);
  assert.equal(decide(['check', '--watch'], {}), undefined);
  assert.equal(decide(['check'], goEnv, existing()), undefined);
});

test('a standalone checker starts the engine, except for its other commands and modes', () => {
  assert.deepEqual(decide(['perf', '-p', 'app', '--help'], {}), {
    binary: bundled,
    args: ['checker', 'perf', '-p', 'app', '--help'],
    env: { LOADWISE_PACKAGE_ROOT: root },
  });
  for (const command of ['rel', 'maint', 'sec', 'a11y']) assert.ok(decide([command], goEnv), command);
  assert.ok(decide(['sec', '--online'], {})?.env.LOADWISE_DEPENDENCY_HELPER);
  for (const argv of [
    ['perf', 'db'],
    ['perf', 'traces', 'spans.json'],
    ['sec', 'deps'],
    ['maint', 'agent', 'init'],
    ['perf', '--fix'],
    ['a11y', '--watch'],
  ]) {
    assert.equal(decide(argv, {}), undefined, argv.join(' '));
  }
  assert.equal(decide(['perf'], { LOADWISE_ENGINE: 'js' }), undefined);
  assert.equal(decide(['perf'], { LOADWISE_GO_CHECK: '0' }), undefined);
});

test('the engine prints the help of check itself', () => {
  for (const option of ['--help', '-h']) assert.deepEqual(decide(['check', option], {})?.args, ['check', option]);
});

test('goEngineSelected defaults to Go when LOADWISE_ENGINE is unset and the binary exists', (context) => {
  const previousEngine = process.env.LOADWISE_ENGINE;
  const previousBinary = process.env.LOADWISE_ENGINE_BINARY;
  const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-go-default-'));
  const presentBinary = path.join(tempDir, 'loadwise-engine');
  const missingBinary = path.join(tempDir, 'missing-engine');
  fs.writeFileSync(presentBinary, '');
  context.after(() => {
    if (previousEngine === undefined) delete process.env.LOADWISE_ENGINE;
    else process.env.LOADWISE_ENGINE = previousEngine;
    if (previousBinary === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previousBinary;
    fs.rmSync(tempDir, { recursive: true, force: true });
  });

  assert.equal(goEngineSelected({ LOADWISE_ENGINE_BINARY: presentBinary }), true);
  assert.equal(goEngineSelected({ LOADWISE_ENGINE_BINARY: missingBinary }), false);
  assert.equal(goEngineSelected({ LOADWISE_ENGINE_BINARY: '' }), false);
  assert.equal(goEngineSelected({ LOADWISE_ENGINE: 'js', LOADWISE_ENGINE_BINARY: presentBinary }), false);
  assert.equal(goEngineSelected({ LOADWISE_ENGINE: 'go', LOADWISE_ENGINE_BINARY: missingBinary }), true);
  assert.equal(goEngineSelected({ LOADWISE_ENGINE: 'native', LOADWISE_ENGINE_BINARY: presentBinary }), false);

  selectGoEngine(false);
  assert.equal(process.env.LOADWISE_ENGINE, 'js');
  selectGoEngine(true);
  assert.equal(process.env.LOADWISE_ENGINE, 'go');

  process.env.LOADWISE_ENGINE_BINARY = missingBinary;
  assert.throws(() => engineBinary(tempDir), CliUsageError);
  process.env.LOADWISE_ENGINE_BINARY = presentBinary;
  assert.equal(engineBinary(tempDir), presentBinary);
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
  const decision = goCheck(['check'], {}, path.join(packageRoot, 'dist', 'bin'), cwd, 'linux', exists, plugAndPlay);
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
  for (const argv of [[], ['.'], ['--json', 'apps/web'], ['--report-crashes', 'check'], ['--concurrency', '2', '.']])
    assert.deepEqual(decide(argv, {})?.args, ['cli', ...argv], argv.join(' '));
  for (const argv of [['--help'], ['-v'], ['.', '--help'], ['fix'], ['--report-crashes', 'perf'], ['--watch']])
    assert.equal(decide(argv, {}), undefined, argv.join(' '));
});

test('an option that selected the TypeScript engine goes to the Go engine, unless LOADWISE_ENGINE is js', () => {
  for (const argv of [
    ['check', '--native'],
    ['check', '--engine', 'js'],
    ['check', '--watch', '--engine=native'],
    ['perf', '--watch', '--engine', 'js'],
    ['maint', '--fix', '--native'],
  ]) {
    assert.notEqual(decide(argv, {}), undefined, argv.join(' '));
    assert.equal(decide(argv, { LOADWISE_ENGINE: 'js' }), undefined, argv.join(' '));
  }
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
