import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

// A maintainability run over `directory` that reads its policy from `policyFile`.
export function maintPolicyRun(directory: string, policyFile: string) {
  // A run with no source file ends before it judges anything.
  fs.writeFileSync(path.join(directory, 'entry.ts'), 'export const entry = 1;\n');
  return spawnSync(process.execPath, [bin, 'maint', directory, '--config', policyFile], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
}

// A performance run over `directory` that reads its query policy from `policyFile`.
export function queryPolicyRun(directory: string, policyFile: string) {
  fs.writeFileSync(path.join(directory, 'entry.ts'), 'export const entry = 1;\n');
  fs.writeFileSync(path.join(directory, 'tsconfig.json'), '{ "include": ["entry.ts"] }');
  return spawnSync(process.execPath, [bin, 'perf', '-p', directory, '--policy', policyFile], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
}
