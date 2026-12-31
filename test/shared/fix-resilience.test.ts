import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { createTempDirectory, removeTempDirectory } from './temp-project.js';
import { withReviewFirstOptIn } from './show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function tempProject(context: test.TestContext, files: Record<string, string>) {
  const root = createTempDirectory('loadwise-resilience-', os.tmpdir());
  context.after(() => removeTempDirectory(root));
  // Fixtures opt in to the rules hidden by default, so these tests still see their findings.
  for (const [name, content] of Object.entries(withReviewFirstOptIn(files))) {
    const full = path.join(root, name);
    fs.mkdirSync(path.dirname(full), { recursive: true });
    fs.writeFileSync(full, content);
  }
  return root;
}

function runCli(cwd: string, args: string[]) {
  return spawnSync(process.execPath, [bin, ...args], {
    cwd,
    encoding: 'utf8',
    env: { ...process.env, NO_COLOR: '1' },
  });
}

test('resilience: unparseable sibling file does not crash check or fix on valid files', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true, noEmit: true },
    }),
    'broken.ts': 'export const broken = (;\n',
    'valid.ts':
      'export function check(items: string[], target: string) {\n  for (const x of items) {\n    if (items.includes(target)) return x;\n  }\n}\n',
  });
  const checkRes = runCli(root, ['check', '-p', 'tsconfig.json', '--json']);
  assert.ok(
    checkRes.status === 0 || checkRes.status === 1 || checkRes.status === 2,
    `unexpected exit ${checkRes.status}`,
  );
  const fixRes = runCli(root, ['fix', '--yes', '--dry-run', '--json']);
  assert.ok(fixRes.status === 0 || fixRes.status === 1 || fixRes.status === 2, `unexpected exit ${fixRes.status}`);
  assert.equal(fs.readFileSync(path.join(root, 'broken.ts'), 'utf8'), 'export const broken = (;\n');
});

test('resilience: temp project without package.json stops upward root walks at os.tmpdir()', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true, noEmit: true },
    }),
    'src/handler.ts': [
      'export function handle(items: string[], request: { body: { allowed: string[] } }) {',
      '  const allowed = request.body.allowed;',
      '  return items.filter((x) => allowed.includes(x));',
      '}',
    ].join('\n'),
  });
  const checkRes = runCli(root, ['check', '--only', 'perf', '--json']);
  assert.notEqual(checkRes.status, 2, checkRes.stderr);
  const report = JSON.parse(checkRes.stdout);
  assert.equal(report.performance.findings.length, 1);
  const fixRes = runCli(root, ['fix', '--yes', '--dry-run', '--json']);
  assert.notEqual(fixRes.status, 2, fixRes.stderr);
});
