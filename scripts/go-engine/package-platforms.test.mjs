import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

const licenses = {
  LICENSE: 'LICENSE',
  'engine/.typescript-go/LICENSE': 'TYPESCRIPT-GO-LICENSE',
  'engine/.typescript-go/NOTICE.txt': 'TYPESCRIPT-GO-NOTICE.txt',
};

function fixture(context, { missingLicense, includeBinary = true } = {}) {
  const scratch = path.join(os.tmpdir(), 'AI-Work');
  fs.mkdirSync(scratch, { recursive: true });
  const root = fs.mkdtempSync(path.join(scratch, 'loadwise-packages-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const scripts = path.join(root, 'scripts/go-engine');
  fs.mkdirSync(scripts, { recursive: true });
  for (const name of ['package-platforms.mjs', 'common.mjs', 'platform-binary.mjs'])
    fs.copyFileSync(path.join(import.meta.dirname, name), path.join(scripts, name));
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ version: '1.0.0', license: 'MIT' }));
  fs.mkdirSync(path.join(root, 'engine/.typescript-go'), { recursive: true });
  for (const name of Object.keys(licenses)) if (name !== missingLicense) fs.writeFileSync(path.join(root, name), name);
  if (includeBinary) {
    const binaryDirectory = path.join(root, 'engine/bin/linux-x64');
    fs.mkdirSync(binaryDirectory, { recursive: true });
    fs.writeFileSync(path.join(binaryDirectory, 'loadwise-engine'), 'mock binary');
  }
  const output = path.join(root, 'packages');
  fs.mkdirSync(output);
  fs.writeFileSync(path.join(output, 'engine-pins.json'), '{}');
  fs.writeFileSync(path.join(output, 'previous'), 'preserved');
  function run(...args) {
    return spawnSync(process.execPath, ['scripts/go-engine/package-platforms.mjs', '--out', output, ...args], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
    });
  }
  return { root, output, run };
}

function assertPreserved(output) {
  assert.deepEqual(fs.readdirSync(output).sort(), ['engine-pins.json', 'previous']);
  assert.equal(fs.readFileSync(path.join(output, 'previous'), 'utf8'), 'preserved');
}

for (const name of Object.keys(licenses)) {
  test(`--allow-missing still requires ${name} before replacing output`, (context) => {
    const { output, run } = fixture(context, { missingLicense: name });
    const result = run('--allow-missing');
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /required attribution file/);
    assert.ok(result.stderr.includes(path.normalize(name)), result.stderr);
    assertPreserved(output);
  });
}

test('an empty compiler notice leaves the previous packages intact', (context) => {
  const { root, output, run } = fixture(context);
  fs.writeFileSync(path.join(root, 'engine/.typescript-go/NOTICE.txt'), '');
  const result = run('--allow-missing');
  assert.equal(result.status, 1, result.stderr);
  assert.match(result.stderr, /empty .*NOTICE\.txt/);
  assertPreserved(output);
});

test('--allow-missing can still emit empty pins when there are no binaries to distribute', (context) => {
  const { output, run } = fixture(context, { missingLicense: 'engine/.typescript-go/LICENSE', includeBinary: false });
  const result = run('--allow-missing');
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(fs.readdirSync(output), ['engine-pins.json']);
  const pins = JSON.parse(fs.readFileSync(path.join(output, 'engine-pins.json'), 'utf8'));
  assert.deepEqual(pins, { optionalDependencies: {}, loadwiseEngine: { sha256: {} } });
});

test('missing required binaries leave the previous packages intact', (context) => {
  const { output, run } = fixture(context);
  const result = run();
  assert.equal(result.status, 1, result.stderr);
  assert.match(result.stderr, /No built binary for .*win32-x64/);
  assertPreserved(output);
});

test('--allow-missing packages the available binary with all three attribution files', (context) => {
  const { output, run } = fixture(context);
  const result = run('--allow-missing');
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /skipped \(no binary\): .*win32-x64/);
  assert.deepEqual(fs.readdirSync(output).sort(), ['engine-pins.json', 'linux-x64']);
  const folder = path.join(output, 'linux-x64');
  const manifest = JSON.parse(fs.readFileSync(path.join(folder, 'package.json'), 'utf8'));
  for (const [source, destination] of Object.entries(licenses)) {
    assert.ok(manifest.files.includes(destination));
    assert.equal(fs.readFileSync(path.join(folder, destination), 'utf8'), source);
  }
  const pins = JSON.parse(fs.readFileSync(path.join(output, 'engine-pins.json'), 'utf8'));
  assert.deepEqual(pins.optionalDependencies, { '@loadwise/engine-linux-x64': '1.0.0' });
  assert.deepEqual(Object.keys(pins.loadwiseEngine.sha256), ['linux-x64']);
});
