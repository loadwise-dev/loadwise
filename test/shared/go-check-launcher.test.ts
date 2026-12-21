import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { goCheck } from '../../bin/go-check.js';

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

test('the Node CLI keeps every other command line', () => {
  assert.equal(decide(['check'], {}), undefined);
  assert.equal(decide(['check'], { LOADWISE_ENGINE: 'js' }), undefined);
  assert.equal(decide(['check'], { ...goEnv, LOADWISE_GO_CHECK: '0' }), undefined);
  assert.equal(decide([], goEnv), undefined);
  assert.equal(decide(['perf'], goEnv), undefined);
  assert.equal(decide(['--report-crashes', 'check'], goEnv), undefined);
  for (const option of ['--engine', '--engine=js', '--native', '--help', '-h', '--watch'])
    assert.equal(decide(['check', option], goEnv), undefined, option);
  assert.equal(decide(['check'], goEnv, existing()), undefined);
});
