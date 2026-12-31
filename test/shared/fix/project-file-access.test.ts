import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { packagePath } from '../../../lib/shared/package-root.js';
import type { TestContext } from 'node:test';

function folder(context: TestContext, prefix: string): string {
  const base = process.env.LOCALAPPDATA ? path.join(process.env.LOCALAPPDATA, 'Temp', 'AI-Work') : os.tmpdir();
  fs.mkdirSync(base, { recursive: true });
  const directory = fs.mkdtempSync(path.join(base, prefix));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }));
  return directory;
}

test('performance applies a generated first-line fix and keeps the byte order mark', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  const file = path.join(root, 'clone.ts');
  const sample = (copy: string) => `export function run(items: object[]) {\n  return items.map(() => ${copy});\n}\n`;
  const before = sample("JSON.parse(JSON.stringify({ active: true, tags: ['ready'] }))");
  const fixed = "return items.map(() => structuredClone({ active: true, tags: ['ready'] }));\n}\n";
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  const cli = (...args: string[]) =>
    spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'perf', ...args], {
      cwd: root,
      encoding: 'utf8',
    });
  const applyTheFix = (...args: string[]) => {
    fs.writeFileSync(file, '\uFEFF' + before);
    const scan = cli('--json', '--all-findings');
    const reported: { id: string; ruleId: string }[] = JSON.parse(scan.stdout).findings;
    const clone = reported.find((entry) => entry.ruleId === 'json-roundtrip-clone');
    assert.ok(clone, scan.stdout + scan.stderr);
    const applied = cli('--fix', '--only', clone.id, '--no-format', ...args);
    assert.equal(applied.status, 0, applied.stdout + applied.stderr);
    return fs.readFileSync(file, 'utf8');
  };

  const commented = applyTheFix();
  assert.ok(commented.startsWith('\uFEFF'), commented);
  assert.match(commented, /\/\/ Loadwise json-roundtrip-clone/);
  assert.ok(commented.endsWith(fixed), commented);
  assert.equal(commented.lastIndexOf('\uFEFF'), 0);
  assert.equal(applyTheFix('--no-comments'), '\uFEFF' + sample("structuredClone({ active: true, tags: ['ready'] })"));
});
