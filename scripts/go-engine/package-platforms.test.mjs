import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { localCommandTimeoutMs } from './common.mjs';
import { linkedModules, moduleDirectory, section } from './notices.mjs';
import { engineSourceDigest, releasePinsProblem } from './release-pins.mjs';

// The real notices need a Go binary and its module cache; packaging only has to ship what they return.
const noticesStub = `export function engineNotices(binary) {
  if (process.env.NOTICES_FAIL) throw new Error('Missing licence text for example.com/module');
  return 'notices of ' + binary.replaceAll('\\\\', '/').split('/').slice(-2).join('/');
}
`;

function temporaryDirectory(context) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-packages-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  return root;
}

function writeFile(root, name, contents) {
  const file = path.join(root, name);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, contents);
}

function fixture(context, { license = 'license text', includeBinary = true } = {}) {
  const root = temporaryDirectory(context);
  const scripts = path.join(root, 'scripts/go-engine');
  fs.mkdirSync(scripts, { recursive: true });
  for (const name of ['package-platforms.mjs', 'common.mjs', 'platform-binary.mjs', 'release-pins.mjs'])
    fs.copyFileSync(path.join(import.meta.dirname, name), path.join(scripts, name));
  writeFile(root, 'scripts/go-engine/notices.mjs', noticesStub);
  writeFile(root, 'package.json', JSON.stringify({ version: '1.0.0', license: 'MIT' }));
  writeFile(root, 'engine/main.go', 'package main\n');
  writeFile(root, 'LICENSE', license);
  if (includeBinary) writeFile(root, 'engine/bin/linux-x64/loadwise-engine', 'mock binary');
  const output = path.join(root, 'packages');
  writeFile(output, 'engine-pins.json', '{}');
  writeFile(output, 'previous', 'preserved');
  function run(args, env = {}) {
    return spawnSync(process.execPath, ['scripts/go-engine/package-platforms.mjs', '--out', output, ...args], {
      cwd: root,
      encoding: 'utf8',
      timeout: localCommandTimeoutMs,
      windowsHide: true,
      env: { ...process.env, GITHUB_REF_TYPE: '', ...env },
    });
  }
  return { root, output, run };
}

function assertPreserved(output) {
  assert.deepEqual(fs.readdirSync(output).sort(), ['engine-pins.json', 'previous']);
  assert.equal(fs.readFileSync(path.join(output, 'previous'), 'utf8'), 'preserved');
}

test('an empty license leaves the previous packages intact', (context) => {
  const { output, run } = fixture(context, { license: '' });
  const result = run(['--allow-missing']);
  assert.equal(result.status, 1, result.stderr);
  assert.match(result.stderr, /required attribution file/);
  assertPreserved(output);
});

test('a missing third-party licence text leaves the previous packages intact', (context) => {
  const { output, run } = fixture(context);
  const result = run(['--allow-missing'], { NOTICES_FAIL: '1' });
  assert.equal(result.status, 1, result.stderr);
  assert.match(result.stderr, /Missing licence text/);
  assertPreserved(output);
});

test('--allow-missing can still emit empty pins when there are no binaries to distribute', (context) => {
  const { output, run } = fixture(context, { license: '', includeBinary: false });
  const result = run(['--allow-missing']);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(fs.readdirSync(output), ['engine-pins.json']);
  const pins = JSON.parse(fs.readFileSync(path.join(output, 'engine-pins.json'), 'utf8'));
  assert.deepEqual(pins, { optionalDependencies: {}, loadwiseEngine: { sha256: {} } });
});

test('missing required binaries leave the previous packages intact', (context) => {
  const { output, run } = fixture(context);
  const result = run([]);
  assert.equal(result.status, 1, result.stderr);
  assert.match(result.stderr, /No built binary for .*win32-x64/);
  assertPreserved(output);
});

test('--allow-missing packages the available binary with the license and its notices', (context) => {
  const { output, run } = fixture(context);
  const result = run(['--allow-missing']);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /skipped \(no binary\): .*win32-x64/);
  assert.deepEqual(fs.readdirSync(output).sort(), ['engine-pins.json', 'linux-x64']);
  const folder = path.join(output, 'linux-x64');
  const manifest = JSON.parse(fs.readFileSync(path.join(folder, 'package.json'), 'utf8'));
  assert.deepEqual(manifest.files, ['bin/loadwise-engine', 'README.md', 'LICENSE', 'THIRD-PARTY-NOTICES.txt']);
  assert.equal(fs.readFileSync(path.join(folder, 'LICENSE'), 'utf8'), 'license text');
  assert.equal(
    fs.readFileSync(path.join(folder, 'THIRD-PARTY-NOTICES.txt'), 'utf8'),
    'notices of linux-x64/loadwise-engine',
  );
  const pins = JSON.parse(fs.readFileSync(path.join(output, 'engine-pins.json'), 'utf8'));
  assert.deepEqual(pins.optionalDependencies, { '@loadwise/engine-linux-x64': '1.0.0' });
  assert.deepEqual(Object.keys(pins.loadwiseEngine.sha256), ['linux-x64']);
});

const mockHash = createHash('sha256').update('mock binary').digest('hex');

function writeReleasePins(root, pins) {
  const complete = { version: '1.0.0', source: engineSourceDigest(root), sha256: { 'linux-x64': mockHash }, ...pins };
  writeFile(root, 'engine/release-pins.json', JSON.stringify(complete));
}

test('a tagged build ships only the binaries engine/release-pins.json names', (context) => {
  const { root, output, run } = fixture(context);
  const tagged = () => run(['--allow-missing'], { GITHUB_REF_TYPE: 'tag' });
  assert.match(tagged().stderr, /release-pins\.json is missing/);
  writeReleasePins(root, { sha256: { 'linux-x64': 'a'.repeat(64) } });
  const otherBinary = tagged();
  assert.equal(otherBinary.status, 1);
  assert.match(otherBinary.stderr, /linux-x64 binary built here/);
  assertPreserved(output);
  writeReleasePins(root, {});
  assert.equal(tagged().status, 0);
});

test('release pins stop matching when the engine sources or the version change', (context) => {
  const root = temporaryDirectory(context);
  writeFile(root, 'engine/main.go', 'package main\n');
  writeReleasePins(root, {});
  writeFile(root, 'engine/main_test.go', 'package main\n');
  writeFile(root, 'engine/bin/loadwise-engine', 'built');
  writeFile(root, 'engine/.tsgo/generated.go', 'package generated\n');
  writeFile(root, 'engine/main.go', 'package main\r\n');
  assert.equal(releasePinsProblem('1.0.0', {}, root), undefined);
  assert.match(releasePinsProblem('1.1.0', {}, root), /pins version 1\.0\.0/);
  writeFile(root, 'engine/main.go', 'package main // changed\n');
  assert.match(releasePinsProblem('1.0.0', {}, root), /engine\/ changed/);
});

test('release pins preserve every byte of the binary Go profile', (context) => {
  const root = temporaryDirectory(context);
  const profile = 'engine/cmd/loadwise-engine/default.pgo';
  writeFile(root, profile, Buffer.from([0, 13, 10, 255]));
  const digest = engineSourceDigest(root);
  writeFile(root, profile, Buffer.from([0, 10, 255]));
  assert.notEqual(engineSourceDigest(root), digest);
});

test('release pins ignore only the development tool directories', (context) => {
  const root = temporaryDirectory(context);
  writeFile(root, 'engine/main.go', 'package main\n');
  const digest = engineSourceDigest(root);
  for (const tool of ['cmd/yaml-dump', 'internal/lintcheck', 'internal/pgquery/parity'])
    writeFile(root, `engine/${tool}/tool.go`, 'package main\n');
  assert.equal(engineSourceDigest(root), digest);
  writeFile(root, 'engine/internal/pgquery/query.go', 'package pgquery\n');
  assert.notEqual(engineSourceDigest(root), digest);
});

test('nested licence headings identify which component supplied the text', (context) => {
  const root = temporaryDirectory(context);
  writeFile(root, 'LICENSE', 'root text');
  writeFile(root, 'lib/helper/LICENSE', 'helper text');
  const notices = section('example', [path.join(root, 'LICENSE'), path.join(root, 'lib/helper/LICENSE')], root);
  assert.match(notices, /--- LICENSE\n\nroot text/);
  assert.match(notices, /--- lib\/helper\/LICENSE\n\nhelper text/);
  assert.ok(!notices.includes(root));
});

test('the notices cover the modules the binary links, from their module cache folders', () => {
  const buildInfo = [
    'engine: go1.27.5',
    '\tpath\tgithub.com/loadwise-dev/loadwise/engine/cmd/loadwise-engine',
    '\tdep\tgithub.com/Azure/Thing\tv1.0.0\th1:hash',
    '\tdep\tgithub.com/loadwise-dev/loadwise/engine/internal/tsgo\tv0.0.0',
    '\t=>\t./.tsgo\t(devel)\t',
  ].join('\n');
  const [linked, ...rest] = linkedModules(buildInfo);
  assert.deepEqual(rest, []);
  assert.equal(moduleDirectory('cache', linked), path.join('cache', 'github.com', '!azure', '!thing@v1.0.0'));
});

test('a component without a licence text fails the notices', (context) => {
  const root = temporaryDirectory(context);
  writeFile(root, 'NOTICE', 'a notice is not a licence');
  writeFile(root, 'EMPTY/LICENSE', ' ');
  assert.throws(() => section('example', [path.join(root, 'NOTICE')]), /Missing licence text for example/);
  assert.throws(() => section('example', [path.join(root, 'EMPTY/LICENSE')]), /Empty licence file/);
});
