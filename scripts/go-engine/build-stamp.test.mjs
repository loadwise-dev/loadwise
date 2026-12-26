import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { buildStampProblem, writeBuildStamp } from './build-stamp.mjs';
import { engineSourceDigest } from './release-pins.mjs';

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
