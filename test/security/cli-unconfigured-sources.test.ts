// `loadwise sec -p <folder>` on sources with no tsconfig.json, jsconfig.json or package.json says the
// sources were not checked instead of passing silently.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { test } from 'node:test';
import { tempProject } from '../shared/temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const unconfiguredNote =
  /has no tsconfig\.json, jsconfig\.json or package\.json, so its JavaScript and TypeScript sources were not checked/;

function sec(root: string) {
  const run = spawnSync(process.execPath, [bin, 'sec', '-p', root], { cwd: root, encoding: 'utf8', windowsHide: true });
  return { code: run.status, stderr: run.stderr };
}

test('a folder of sources without any project file reports that its sources were not checked', (context) => {
  const root = tempProject(
    context,
    { 'src/a.ts': 'export const value = 1;\n' },
    { isolate: false, prefix: 'loadwise-sec-' },
  );
  assert.match(sec(root).stderr, unconfiguredNote);
});

for (const config of ['tsconfig.json', 'jsconfig.json']) {
  test(config + ' without a package manifest skips the unconfigured warning', (context) => {
    const root = tempProject(
      context,
      { [config]: '{}', 'src/a.ts': 'export const value = 1;\n' },
      { isolate: false, prefix: 'loadwise-sec-' },
    );
    const run = sec(root);
    assert.doesNotMatch(run.stderr, unconfiguredNote);
    assert.equal(run.code, 0, run.stderr);
  });
}

test('a package.json lets the sources be inferred, so no note is printed', (context) => {
  const root = tempProject(
    context,
    { 'package.json': '{"name":"fixture"}', 'src/a.ts': 'export const value = 1;\n' },
    { isolate: false, prefix: 'loadwise-sec-' },
  );
  const run = sec(root);
  assert.doesNotMatch(run.stderr, unconfiguredNote);
  assert.equal(run.code, 0, run.stderr);
});
