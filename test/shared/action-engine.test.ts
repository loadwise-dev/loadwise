import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { pathToFileURL } from 'node:url';
import { packageRoot } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';

const version = '1.2.3';
const target = `${process.platform}-${process.arch}`;
const binaryName = `loadwise-engine${process.platform === 'win32' ? '.exe' : ''}`;
const binaryContents = 'published engine';
const pinned = createHash('sha256').update(binaryContents).digest('hex');
const scripts = [
  'scripts/stage-action.ts',
  'scripts/go-engine/release-pins.mjs',
  'scripts/go-engine/common.mjs',
  'scripts/go-engine/platform-binary.mjs',
  '.github/scripts/find-program.mjs',
];

function writeFile(root: string, name: string, contents: string): void {
  const file = path.join(root, name);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, contents);
}

/** An Action checkout with its engine sources, and a runtime staged from it. */
async function actionCheckout(context: TestContext) {
  const source = tempDirectory(context);
  const runtime = tempDirectory(context);
  for (const script of scripts) writeFile(source, script, fs.readFileSync(path.join(packageRoot, script), 'utf8'));
  writeFile(source, 'engine/main.go', 'package main\n');
  for (const directory of [source, runtime])
    writeFile(directory, 'package.json', JSON.stringify({ type: 'module', version }));
  const releasePins = await import(pathToFileURL(path.join(source, 'scripts/go-engine/release-pins.mjs')).href);
  const digest: string = releasePins.engineSourceDigest(source);
  const publish = (sha256: string = pinned) =>
    writeFile(
      source,
      'engine/release-pins.json',
      JSON.stringify({ version, source: digest, sha256: { [target]: sha256 } }),
    );
  const stage = (...args: string[]) =>
    spawnSync(process.execPath, [path.join(source, 'scripts/stage-action.ts'), ...args], {
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_ENGINE_BINARY: '', RUNNER_TEMP: tempDirectory(context) },
    });
  return { source, runtime, publish, stage };
}

/** The tarball `npm pack` writes for the engine package. */
function packEngine(context: TestContext, runtime: string): void {
  const contents = tempDirectory(context);
  writeFile(contents, 'package/package.json', JSON.stringify({ name: `@loadwise/engine-${target}`, version }));
  writeFile(contents, `package/bin/${binaryName}`, binaryContents);
  writeFile(contents, 'package/README.md', 'not needed to scan');
  const tarball = path.join(runtime, `loadwise-engine-${target}-${version}.tgz`);
  execFileSync('tar', ['-czf', path.relative(contents, tarball), 'package'], { cwd: contents });
}

test('a release commit names its engine package and pins it in the staged manifest', async (context) => {
  const { runtime, publish, stage } = await actionCheckout(context);
  publish();
  const result = stage('--engine-package', runtime);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout.trim(), `@loadwise/engine-${target}@${version}`);
  const manifest = JSON.parse(fs.readFileSync(path.join(runtime, 'package.json'), 'utf8'));
  assert.deepEqual(manifest.loadwiseEngine, { sha256: { [target]: pinned } });
});

test('a commit without a published engine says to use a release tag', async (context) => {
  const { source, runtime, publish, stage } = await actionCheckout(context);
  const unpublished = stage('--engine-package', runtime);
  assert.notEqual(unpublished.status, 0);
  assert.match(unpublished.stderr, /release-pins\.json is missing\. Use a release tag/);
  publish();
  writeFile(source, 'engine/main.go', 'package main // newer than the release\n');
  assert.match(stage('--engine-package', runtime).stderr, /engine\/ changed after/);
});

test('an engine built in the checkout is used without fetching', async (context) => {
  const { source, runtime, stage } = await actionCheckout(context);
  writeFile(source, `engine/bin/${binaryName}`, 'built here');
  const result = stage('--engine-package', runtime);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout.trim(), '');
});

test('the fetched engine is installed only when its binary is the pinned one', async (context) => {
  const { runtime, publish, stage } = await actionCheckout(context);
  const installed = path.join(runtime, 'node_modules/@loadwise', `engine-${target}`);
  publish('0'.repeat(64));
  stage('--engine-package', runtime);
  packEngine(context, runtime);
  const replaced = stage('--install-engine', runtime);
  assert.notEqual(replaced.status, 0);
  assert.match(replaced.stderr, /this Action pins 0{64}/);
  assert.equal(fs.existsSync(installed), false);

  publish();
  stage('--engine-package', runtime);
  packEngine(context, runtime);
  const result = stage('--install-engine', runtime);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(fs.readFileSync(path.join(installed, 'bin', binaryName), 'utf8'), binaryContents);
  assert.equal(fs.existsSync(path.join(installed, 'README.md')), false);
});
