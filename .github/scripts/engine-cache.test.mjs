import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {
  buildFiles,
  engineBuildDigest,
  engineProblem,
  recordEngine,
} from '../actions/build-scan-engine/engine-cache.mjs';

function checkout(context) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-engine-cache-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const write = (file, contents) => {
    fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
    fs.writeFileSync(path.join(root, file), contents);
  };
  const engineInputs = [
    'engine/cmd/loadwise-engine/main.go',
    'engine/cmd/loadwise-engine/default.pgo',
    'engine/internal/rule/rule.go',
    'engine/internal/plan/lwconfig/registry.json',
    'engine/go.mod',
    'engine/go.sum',
    'engine/typescript-go.pin.json',
    'engine/libpg-query.pin.json',
    'engine/patches/0001-host.patch',
    'engine/_tsgo-additions/ast/pool.go',
    'engine/third_party/parser/parser.go',
  ];
  for (const file of [...engineInputs, ...buildFiles]) write(file, `original ${file}\n`);
  return { root, write, engineInputs };
}

test('changing anything the engine is built from changes its cache key', (context) => {
  const { root, write, engineInputs } = checkout(context);
  const original = engineBuildDigest(root);
  assert.equal(engineBuildDigest(root), original);
  for (const file of [...engineInputs, ...buildFiles]) {
    write(file, 'changed\n');
    assert.notEqual(engineBuildDigest(root), original, file);
    write(file, `original ${file}\n`);
    assert.equal(engineBuildDigest(root), original, file);
  }
  write('engine/internal/rule/added.go', 'package rule\n');
  assert.notEqual(engineBuildDigest(root), original, 'a new source file');
});

test('a toolchain bump rebuilds every cached engine and compiled package', () => {
  assert.ok(buildFiles.includes('.go-version'));
  for (const name of ['prepare-go-tests', 'build-scan-engine']) {
    const action = fs.readFileSync(new URL(`../actions/${name}/action.yml`, import.meta.url), 'utf8');
    assert.match(action, /hashFiles\('\.go-version'/, name);
  }
});

test('files the engine is not built from leave its cache key alone', (context) => {
  const { root, write } = checkout(context);
  const original = engineBuildDigest(root);
  for (const file of [
    'README.md',
    'lib/shared/check.ts',
    'engine/README.md',
    'engine/internal/rule/rule_test.go',
    'engine/internal/rule/testdata/case.json',
  ])
    write(file, 'changed\n');
  assert.equal(engineBuildDigest(root), original);
});

test('the build scripts import no file the cache key leaves out', () => {
  const folder = new URL('../../scripts/go-engine/', import.meta.url);
  for (const file of buildFiles.filter((name) => name.endsWith('.mjs'))) {
    const source = fs.readFileSync(new URL(path.posix.basename(file), folder), 'utf8');
    for (const [, imported] of source.matchAll(/from '\.\/([^']+)'/g))
      assert.ok(buildFiles.includes(`scripts/go-engine/${imported}`), `${file} imports ${imported}`);
  }
});

test('engine records hash the full binary without loading it in one read', (context) => {
  const { root, write } = checkout(context);
  const binary = 'engine/bin/linux-x64/loadwise-engine';
  const bytes = Buffer.alloc(512 * 1024 + 1, 0xab);
  bytes[bytes.length - 1] = 0xcd;
  write(binary, bytes);
  const readFile = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (file, ...options) => {
    assert.notEqual(file, path.join(root, binary));
    return readFile(file, ...options);
  });
  recordEngine('linux-x64', root);
  const record = JSON.parse(fs.readFileSync(path.join(root, 'engine/bin/linux-x64.json'), 'utf8'));
  assert.equal(record.sha256, createHash('sha256').update(bytes).digest('hex'));
  assert.equal(engineProblem('linux-x64', root), undefined);
  bytes[bytes.length - 1] = 0;
  write(binary, bytes);
  assert.match(engineProblem('linux-x64', root), /differs from the one that was built/);
});

test('a restored engine is used only when it is the binary built from this checkout', (context) => {
  const { root, write } = checkout(context);
  assert.match(engineProblem('linux-x64', root), /no linux-x64 engine/);
  write('engine/bin/linux-x64/loadwise-engine', 'binary');
  assert.match(engineProblem('linux-x64', root), /no linux-x64 engine/);
  recordEngine('linux-x64', root);
  assert.equal(engineProblem('linux-x64', root), undefined);

  write('engine/bin/linux-x64/loadwise-engine', 'damaged');
  assert.match(engineProblem('linux-x64', root), /differs from the one that was built/);
  recordEngine('linux-x64', root);
  write('engine/patches/0001-host.patch', 'another patch\n');
  assert.match(engineProblem('linux-x64', root), /built from other sources/);

  write('engine/bin/win32-x64/loadwise-engine.exe', 'binary');
  fs.copyFileSync(path.join(root, 'engine/bin/linux-x64.json'), path.join(root, 'engine/bin/win32-x64.json'));
  assert.match(engineProblem('win32-x64', root), /is for linux-x64/);
  assert.throws(() => engineProblem('../elsewhere', root), /Unknown engine target/);
});
