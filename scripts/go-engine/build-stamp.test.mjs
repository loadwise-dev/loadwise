import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { buildStampProblem, writeBuildStamp } from './build-stamp.mjs';
import { engineSourceDigest } from './release-pins.mjs';

test('an edit after the compiler pin was read leaves the local build stale', (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-pin-edit-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const scripts = path.join(root, 'scripts', 'go-engine');
  fs.mkdirSync(scripts, { recursive: true });
  fs.mkdirSync(path.join(root, 'engine'));
  fs.writeFileSync(path.join(root, 'engine', 'typescript-go.pin.json'), 'original');
  for (const script of ['build.mjs', 'build-stamp.mjs', 'release-pins.mjs', 'platform-binary.mjs'])
    fs.copyFileSync(path.join(import.meta.dirname, script), path.join(scripts, script));
  // Simulate the two subprocesses without a compiler checkout or a real Go build.
  fs.writeFileSync(
    path.join(scripts, 'common.mjs'),
    `import fs from 'node:fs';
    import path from 'node:path';
    export const repositoryRoot = process.cwd(), engineRoot = path.join(repositoryRoot, 'engine');
    export const releaseTargets = [
      { platform: process.platform, arch: process.arch, goos: 'native-os', goarch: 'native-arch' },
    ];
    export const binaryPath = () => path.join(engineRoot, 'bin', 'loadwise-engine'), releaseBinaryPath = binaryPath;
    export const embedLibpgQuery = () => {}, goCommand = () => 'fixture';
    const pin = path.join(engineRoot, 'typescript-go.pin.json');
    let pinned;
    export function run(command, args, options) {
      if (command === process.execPath) {
        pinned = fs.readFileSync(pin);
        fs.writeFileSync(pin, 'changed');
      } else {
        if (options.env.GOOS !== 'native-os' || options.env.GOARCH !== 'native-arch')
          throw new Error('Inherited a foreign build target');
        fs.writeFileSync(binaryPath(), pinned);
      }
    }`,
  );
  execFileSync(process.execPath, [path.join(scripts, 'build.mjs')], {
    cwd: root,
    env: { ...process.env, GOOS: 'other-os', GOARCH: 'other-arch' },
    stdio: 'pipe',
    windowsHide: true,
  });
  const binary = path.join(root, 'engine', 'bin', 'loadwise-engine');
  assert.equal(fs.readFileSync(binary, 'utf8'), 'original');
  assert.match(buildStampProblem(root, binary), /sources changed/);
});

test('the checkout stamp detects changed sources and replaced binaries without requiring release pins', (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-build-stamp-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const engine = path.join(root, 'engine');
  const binary = path.join(engine, 'bin', 'loadwise-engine');
  const source = path.join(engine, 'main.go');
  fs.mkdirSync(path.dirname(binary), { recursive: true });
  fs.writeFileSync(source, 'package main\nconst n = 1\n');
  assert.equal(buildStampProblem(root, binary), undefined);
  fs.writeFileSync(binary, 'binary');
  assert.match(buildStampProblem(root, binary), /could not be verified/);
  writeBuildStamp(binary, engineSourceDigest(root));
  fs.writeFileSync(path.join(engine, 'main_test.go'), 'package main\n');
  assert.equal(buildStampProblem(root, binary), undefined);
  fs.writeFileSync(source, 'package main\nconst n = 2\n');
  assert.match(buildStampProblem(root, binary), /sources changed/);
  writeBuildStamp(binary, engineSourceDigest(root));
  fs.writeFileSync(binary, 'replacement');
  assert.match(buildStampProblem(root, binary), /binary changed/);
});
