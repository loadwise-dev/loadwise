import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import assert from 'node:assert/strict';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('a project whose package config base is missing is still checked', (context) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-missing-base-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const config = {
    extends: '@internal/missing-cfg/esm.json',
    compilerOptions: { module: 'commonjs', target: 'es2022', strict: true },
    include: ['index.ts'],
  };
  fs.writeFileSync(path.join(directory, 'tsconfig.json'), JSON.stringify(config));
  fs.writeFileSync(
    path.join(directory, 'index.ts'),
    'export async function load(ids: string[]) { for (const id of ids) { await fetch("https://x/" + id); } }\n',
  );
  const run = spawnSync(process.execPath, [bin, 'perf', '-p', 'tsconfig.json', '--json'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  assert.match(
    run.stderr,
    /Note: .*tsconfig\.json\(1,12\) File '@internal\/missing-cfg\/esm\.json' not found\. Checked with/,
  );
  assert.equal(JSON.parse(run.stdout).scannedFiles, 1);
});
