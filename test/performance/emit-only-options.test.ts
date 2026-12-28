import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { showReviewFirst } from '../shared/show-review-first.js';
import type { TestContext } from 'node:test';
import assert from 'node:assert/strict';
import type { Finding } from '../../lib/shared/types.js';
import { packageRoot } from '../../lib/shared/package-root.js';

const root = packageRoot;
const bin = path.join(root, 'dist/bin/loadwise.js');
const source = [
  'export function check(keys: string[], payload: string) {',
  '  const ids: string[] = JSON.parse(payload);',
  '  return keys.map((key) => ids.includes(key));',
  '}',
].join('\n');

function scan(context: TestContext, compilerOptions: object, include: string[]) {
  const directory = tempDirectory(context, 'loadwise-emit-options-');
  const files = {
    'src/index.ts': source,
    'scripts/tool.ts': source,
    'tsconfig.json': JSON.stringify({ compilerOptions, include }),
  };
  for (const [name, contents] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(directory, name)), { recursive: true });
    fs.writeFileSync(path.join(directory, name), contents);
  }
  const result = spawnSync(process.execPath, [bin, ...showReviewFirst(['perf', '-p', 'tsconfig.json', '--json'])], {
    cwd: directory,
    encoding: 'utf8',
  });
  assert.ok(result.status !== null && [0, 1].includes(result.status), result.stderr);
  return JSON.parse(result.stdout);
}

test('scans files outside rootDir', (context) => {
  const report = scan(context, { rootDir: 'src', outDir: 'dist', strict: true }, ['src', 'scripts']);
  assert.equal(report.scannedFiles, 2);
  assert.ok(report.findings.length > 0);
});

test('scans emitDeclarationOnly without declaration', (context) => {
  const report = scan(context, { emitDeclarationOnly: true, strict: true }, ['src']);
  assert.ok(report.findings.some((finding: Finding) => (finding.file ?? '').endsWith('src/index.ts')));
});

// Outline's tsconfig kept this TypeScript 5 option, and the whole scan stopped over it.
test('scans a config with options TypeScript 6 removed', (context) => {
  const compilerOptions = { ignoreDeprecations: '5.0', suppressImplicitAnyIndexErrors: true, strict: true };
  const report = scan(context, compilerOptions, ['src']);
  assert.ok(report.findings.some((finding: Finding) => (finding.file ?? '').endsWith('src/index.ts')));
});
