import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { goCheck } from '../../bin/go-check.js';
import { engineBinary, goEngineSelected, selectGoEngine } from '../../lib/shared/system/go-binary.js';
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
  assert.equal(decide([], goEnv), undefined);
  assert.equal(decide(['perf'], goEnv), undefined);
  assert.equal(decide(['perf'], {}), undefined);
  assert.equal(decide(['--report-crashes', 'check'], goEnv), undefined);
  for (const option of ['--engine', '--engine=js', '--engine=go', '--native', '--help', '-h', '--watch']) {
    assert.equal(decide(['check', option], goEnv), undefined, option);
    assert.equal(decide(['check', option], {}), undefined, option);
  }
  assert.equal(decide(['check'], goEnv, existing()), undefined);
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

// A package folder whose @ast-grep/cli answers with `body`, standing in for the one Node resolves under Plug'n'Play.
function packageWithAstGrep(context: TestContext, body?: string): string {
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-pnp-'));
  context.after(() => fs.rmSync(folder, { recursive: true, force: true }));
  fs.writeFileSync(path.join(folder, 'package.json'), '{}');
  if (body !== undefined) {
    const cli = path.join(folder, 'node_modules', '@ast-grep', 'cli');
    fs.mkdirSync(cli, { recursive: true });
    fs.writeFileSync(path.join(cli, 'postinstall.js'), body);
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
  const installed = packageWithAstGrep(context, "exports.resolveBinaryDir = () => '/unplugged/ast-grep';");
  assert.equal(astGrepFolder(installed, true), '/unplugged/ast-grep');
  assert.equal(astGrepFolder(installed, false), undefined);
  const unsupported = packageWithAstGrep(context, 'exports.resolveBinaryDir = () => null;');
  assert.equal(astGrepFolder(unsupported, true), undefined);
  assert.equal(astGrepFolder(packageWithAstGrep(context), true), undefined);
});
