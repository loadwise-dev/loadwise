import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { boundaryManifest, tempDirectory, tempProject, temporaryRoot } from './temp-project.js';

function nearestManifest(start: string): string | undefined {
  for (let directory = start; ; directory = path.dirname(directory)) {
    const candidate = path.join(directory, 'package.json');
    if (fs.existsSync(candidate)) return candidate;
    if (path.dirname(directory) === directory) return undefined;
  }
}

test('a project holds its files, nested folders included, under the shared root with the prefix', (context) => {
  const directory = tempProject(context, { 'a.ts': 'a();\n', 'src/deep/b.ts': 'b();\n' }, { prefix: 'temp-project-' });
  assert.equal(path.dirname(directory), temporaryRoot());
  assert.match(path.basename(directory), /^temp-project-/);
  assert.equal(fs.readFileSync(path.join(directory, 'a.ts'), 'utf8'), 'a();\n');
  assert.equal(fs.readFileSync(path.join(directory, 'src', 'deep', 'b.ts'), 'utf8'), 'b();\n');
});

test('markerless projects stay under the active temporary directory when it is redirected', (context) => {
  const redirected = tempDirectory(context, 'redirected-');
  const previous = process.env.LOCALAPPDATA;
  context.after(() => {
    if (previous === undefined) delete process.env.LOCALAPPDATA;
    else process.env.LOCALAPPDATA = previous;
  });
  process.env.LOCALAPPDATA = redirected;
  context.mock.method(os, 'tmpdir', () => redirected);
  const directory = tempProject(context, {}, { isolate: false });
  assert.equal(path.dirname(directory), fs.realpathSync.native(path.join(redirected, 'AI-Work')));
});

test('an isolated project gets a boundary package.json that ends the manifest lookup', (context) => {
  const directory = tempProject(context, { 'src/deep/b.ts': 'b();\n' });
  assert.equal(fs.readFileSync(path.join(directory, 'package.json'), 'utf8'), boundaryManifest);
  assert.deepEqual(JSON.parse(boundaryManifest), { private: true });
  assert.equal(nearestManifest(path.join(directory, 'src', 'deep')), path.join(directory, 'package.json'));
});

test('a package.json in the files is kept instead of the boundary', (context) => {
  const manifest = '{"name":"shop","type":"module"}';
  const directory = tempProject(context, { 'package.json': manifest });
  assert.equal(fs.readFileSync(path.join(directory, 'package.json'), 'utf8'), manifest);
});

test('without isolation, and for an empty folder, no package.json is written', (context) => {
  const project = tempProject(context, { 'a.ts': 'a();\n' }, { isolate: false });
  assert.deepEqual(fs.readdirSync(project), ['a.ts']);
  const empty = tempDirectory(context, 'temp-empty-');
  assert.match(path.basename(empty), /^temp-empty-/);
  assert.deepEqual(fs.readdirSync(empty), []);
});

test('the folder is removed when the test ends, with retries for Windows locks', (context) => {
  const cleanups: (() => void)[] = [];
  const directory = tempProject({ after: (cleanup) => cleanups.push(cleanup) }, { 'src/a.ts': 'a();\n' });
  assert.equal(cleanups.length, 1);
  assert.ok(fs.existsSync(directory));
  const remove = context.mock.method(fs, 'rmSync');
  for (const cleanup of cleanups) cleanup();
  assert.deepEqual(
    remove.mock.calls.map((call) => call.arguments),
    [[directory, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }]],
  );
  assert.equal(fs.existsSync(directory), false);
});
