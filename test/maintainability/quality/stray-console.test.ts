import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { parseReport } from '../../types/cli-report.js';
import type { TestContext } from 'node:test';

const cli = path.join(import.meta.dirname, '../../../bin/loadwise.js');
const serverImport = "import http from 'node:http';\n";

// The classifier reads package.json, so each test project gets its own root with one.
function project(context: TestContext, manifest: object = {}): string {
  const root = tempDirectory(context, 'stray-console-');
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify(manifest));
  return root;
}

function writeSource(root: string, file: string, source: string): void {
  const absolute = path.join(root, file);
  fs.mkdirSync(path.dirname(absolute), { recursive: true });
  fs.writeFileSync(absolute, source);
}

test('a project checked out under a tools directory is still scanned', (context) => {
  const root = project(context);
  const nested = path.join(root, 'tools', 'app');
  fs.mkdirSync(nested, { recursive: true });
  fs.writeFileSync(path.join(nested, 'package.json'), '{}');
  const source = `${serverImport}console.log('x');\n`;
  fs.mkdirSync(path.join(nested, 'src'), { recursive: true });
  fs.writeFileSync(path.join(nested, 'src/app.ts'), source);
  const result = spawnSync(process.execPath, [cli, 'maint', nested, '--json'], { encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const strays = parseReport(result.stdout).findings.filter((finding) => finding.ruleId === 'stray-console');
  assert.deepEqual(
    strays.map((finding) => finding.file),
    ['src/app.ts'],
  );
});

test('maint CLI reports stray console calls in a server project', (context) => {
  const root = project(context, { dependencies: { express: '^4.0.0' } });
  writeSource(
    root,
    'src/app.ts',
    "import express from 'express';\nexport const app = express();\nconsole.log('listening');\n",
  );
  writeSource(root, 'scripts/seed.ts', "console.log('seeding');\n");
  const result = spawnSync(process.execPath, [cli, 'maint', root, '--json'], { encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const strays = parseReport(result.stdout).findings.filter((finding) => finding.ruleId === 'stray-console');
  assert.equal(strays.length, 1);
  assert.equal(strays[0].file, 'src/app.ts');
});

test('stray-console method allowances are validated and vary with file overrides', (context) => {
  const root = project(context);
  const source = `${serverImport}console.error('intentional');\nconsole.log('report');\n`;
  writeSource(root, 'src/handler.ts', source);
  writeSource(root, 'src/support/handler.ts', source);
  writeSource(root, 'scripts/tool.ts', source);
  const config = {
    rules: { 'stray-console': { level: 'warn', options: { allowedMethods: ['error'] } } },
    overrides: [
      { files: ['src/support/**'], rules: { 'stray-console': { level: 'warn', options: { allowedMethods: [] } } } },
    ],
  };
  const run = () => spawnSync(process.execPath, [cli, 'maint', root, '--json'], { encoding: 'utf8' });
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify(config));
  const allowed = run();
  assert.equal(allowed.status, 0, allowed.stderr);
  const stray = parseReport(allowed.stdout).findings.filter(({ ruleId }) => ruleId === 'stray-console');
  assert.deepEqual(
    stray.map(({ file, line }) => [file, line]),
    [
      ['src/handler.ts', 3],
      ['src/support/handler.ts', 2],
      ['src/support/handler.ts', 3],
    ],
  );
  config.rules['stray-console'].options.allowedMethods = ['unknown'];
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify(config));
  const invalid = run();
  assert.equal(invalid.status, 2, invalid.stderr);
  assert.match(invalid.stderr, /allowedMethods.*error/);
});
