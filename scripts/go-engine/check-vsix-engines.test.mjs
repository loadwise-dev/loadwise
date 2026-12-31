import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { vsixEngineProblems } from './check-vsix-engines.mjs';

const published = () => Buffer.from('engine');

test('matching engines pass', () => {
  assert.deepEqual(vsixEngineProblems('vsix', 'packages', '1.2.3', { vsix: published, tarball: published }), []);
});

test('a different engine or an unreadable package fails, naming the target', () => {
  const vsix = (archive, entry) => {
    if (archive.includes('darwin-x64')) throw new Error('no such entry');
    return Buffer.from(entry.endsWith('.exe') && archive.includes('win32-arm64') ? 'rebuilt' : 'engine');
  };
  const problems = vsixEngineProblems('vsix', 'packages', '1.2.3', { vsix, tarball: published });
  assert.equal(problems.length, 2);
  assert.match(problems.join('\n'), /loadwise-1\.2\.3-win32-arm64\.vsix carries an engine/);
  assert.match(problems.join('\n'), /Cannot compare loadwise-1\.2\.3-darwin-x64\.vsix/);
});

test('the release publishes nothing before the VSIX engines are matched', () => {
  const workflow = fs.readFileSync(path.join(import.meta.dirname, '../../.github/workflows/release.yml'), 'utf8');
  const check = workflow.indexOf('check-vsix-engines.mjs');
  assert.ok(check > 0 && check < workflow.indexOf('npm publish'));
});
