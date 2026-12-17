import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { tempProject } from '../shared/temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const source = 'export function double(value: number) {\n  return value * 2;\n}\n';

test('the same missing type libraries in every workspace package are noted once', (context) => {
  const packageConfig = JSON.stringify({ compilerOptions: { types: ['missing-library'] }, include: ['src'] });
  const files: Record<string, string> = {
    'package.json': JSON.stringify({ name: 'root', private: true, workspaces: ['packages/*'] }),
  };
  for (const name of ['one', 'two', 'three']) {
    files[`packages/${name}/package.json`] = JSON.stringify({ name, private: true });
    files[`packages/${name}/tsconfig.json`] = packageConfig;
    files[`packages/${name}/src/index.ts`] = source;
  }
  const root = tempProject(context, files, { isolate: false, prefix: 'loadwise-type-libraries-' });
  for (const checker of ['perf', 'rel', 'sec']) {
    const run = spawnSync(process.execPath, [cli, checker, '--json'], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
      env: { ...process.env, LOADWISE_AGENT: '0' },
      timeout: 120000,
    });
    const notes = run.stderr
      .split('\n')
      .filter((line) => line.includes('type libraries not installed (missing-library)'));
    assert.equal(notes.length, 1, `${checker}: ${run.stderr}`);
  }
});
