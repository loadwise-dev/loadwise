import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { spawnSync } from 'node:child_process';
import { packagePath } from '../../lib/shared/package-root.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const example = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');

function projectWithBrokenFile(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-fix-skipped-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  fs.writeFileSync(path.join(root, 'slow.ts'), example);
  fs.writeFileSync(path.join(root, 'broken.ts'), 'export const broken = ;');
  fs.writeFileSync(
    path.join(root, 'tsconfig.json'),
    '{"compilerOptions":{"target":"ES2022","strict":true},"files":["slow.ts","broken.ts"]}',
  );
  return root;
}

test('perf --fix --yes applies safe edits in valid files, names the skipped file and exits 2', (context) => {
  const root = projectWithBrokenFile(context);
  const result = spawnSync(process.execPath, [bin, 'perf', '-p', 'tsconfig.json', '--fix', '--yes'], {
    cwd: root,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
    timeout: 120000,
  });
  assert.equal(result.status, 2, result.stderr);
  assert.match(result.stderr, /broken\.ts.*Skipped that file, which does not parse/);
  assert.match(result.stdout, /Applied 2 of 2 automatic fix\(es\); 1 fix\(es\) require individual review\./);
  const edited = fs.readFileSync(path.join(root, 'slow.ts'), 'utf8');
  assert.match(edited, /new Set\(allowed\)/);
  assert.match(edited, /labels\.push\(name\)/);
  assert.match(edited, /customers\.find\(/);
  assert.equal(fs.readFileSync(path.join(root, 'broken.ts'), 'utf8'), 'export const broken = ;');
});
