import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import { tempProject } from './temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('a missing root file note stays on one line when the path has line breaks', (context) => {
  const breaks = '\r\n-\r-\n-\u{85}';
  const escapedBreaks = ['\\r\\n', '\\r', '\\n', '\\u0085'].join('-');
  const directory = tempProject(context, {
    'tsconfig.json': JSON.stringify({ files: [`missing${breaks}.ts`, 'kept.ts'] }),
    'kept.ts': 'export const kept = 1;\n',
  });
  const run = spawnSync(process.execPath, [bin, 'perf', '-p', 'tsconfig.json'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  assert.ok(run.stderr.includes(`missing${escapedBreaks}.ts, listed in the "files" of `), run.stderr);
});
