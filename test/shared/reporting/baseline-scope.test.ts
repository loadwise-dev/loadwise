import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../../lib/shared/types.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../../types/project-files.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { tempProject } from '../temp-project.js';
import { withReviewFirstOptIn } from '../show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const cli = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const slowSource = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
const secretSource = [
  "import jwt from 'jsonwebtoken';",
  "export const token = (user: string) => jwt.sign({ user }, 'super-secret-key-value');",
  '',
].join('\n');
const tsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] });
const complexFunction = (name: string) =>
  [
    `export function ${name}(value) {`,
    ...Array.from({ length: 16 }, (_, index) => `if (value === ${index}) console.log(${index});`),
    '}',
    '',
  ].join('\n');

function project(context: TestContext, files: FileMap) {
  return optedInProject(context, files, { isolate: false, prefix: 'loadwise-baseline-scope-' });
}

function loadwise(cwd: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...args], { cwd, encoding: 'utf8', windowsHide: true });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

const readBaseline = (root: string) => JSON.parse(fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8'));
const recordedFiles = (root: string, pillar: string) => [
  ...new Set(readBaseline(root).pillars[pillar].findings.map(({ file }: Finding) => file)),
];

test('perf --write-baseline on named files keeps the entries of other files', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource, 'b.ts': slowSource });
  assert.equal(loadwise(root, 'perf', '--write-baseline').code, 0);
  const partial = loadwise(root, 'perf', 'a.ts', '--write-baseline');
  assert.equal(partial.code, 0, partial.stderr);
  assert.deepEqual(recordedFiles(root, 'performance'), ['a.ts', 'b.ts']);
  fs.writeFileSync(path.join(root, 'b.ts'), 'export const fine = 1;\n');
  assert.equal(loadwise(root, 'perf', '--write-baseline').code, 0);
  assert.deepEqual(recordedFiles(root, 'performance'), ['a.ts']);
});

test('sec --write-baseline on named files keeps the entries of other files', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': secretSource, 'b.ts': secretSource });
  assert.equal(loadwise(root, 'sec', '--write-baseline').code, 0);
  const partial = loadwise(root, 'sec', 'a.ts', '--write-baseline');
  assert.equal(partial.code, 0, partial.stderr);
  assert.deepEqual(recordedFiles(root, 'security'), ['a.ts', 'b.ts']);
  fs.writeFileSync(path.join(root, 'b.ts'), 'export const fine = 1;\n');
  assert.equal(loadwise(root, 'sec', '--write-baseline').code, 0);
  assert.deepEqual(recordedFiles(root, 'security'), ['a.ts']);
});

test('maint --write-baseline on a subfolder keeps the entries of other folders', (context) => {
  const root = project(context, { 'src/a.ts': complexFunction('dispatch'), 'lib/b.ts': complexFunction('route') });
  const complexityFiles = () =>
    readBaseline(root)
      .pillars.maintainability.findings.filter(({ ruleId }: Finding) => ruleId === 'high-branch-complexity')
      .map(({ file }: Finding) => file);
  assert.equal(loadwise(root, 'maint', '--write-baseline').code, 0);
  const partial = loadwise(root, 'maint', 'src', '--write-baseline', 'loadwise-baseline.json');
  assert.equal(partial.code, 0, partial.stderr);
  assert.deepEqual(complexityFiles(), ['lib/b.ts', 'src/a.ts']);
  fs.writeFileSync(path.join(root, 'lib/b.ts'), 'export const fine = 1;\n');
  assert.equal(loadwise(root, 'maint', '--write-baseline').code, 0);
  assert.deepEqual(complexityFiles(), ['src/a.ts']);
});

test('a baseline written from the project root matches a maint scan of a subfolder', (context) => {
  const root = project(context, { 'src/a.ts': complexFunction('dispatch'), 'lib/b.ts': complexFunction('route') });
  assert.equal(loadwise(root, 'maint', '--write-baseline').code, 0);
  const fromRoot = JSON.parse(
    loadwise(root, 'maint', 'src', '--json', '--fail-on', 'all', '--baseline', 'loadwise-baseline.json').stdout,
  );
  assert.equal(fromRoot.findings.length, 0);
  const fromSubfolder = JSON.parse(
    loadwise(path.join(root, 'src'), 'maint', '--json', '--fail-on', 'all', '--baseline', '../loadwise-baseline.json')
      .stdout,
  );
  assert.equal(fromSubfolder.findings.length, 0);
  // A partial scan cannot tell which recorded findings are gone.
  assert.equal(fromSubfolder.baselineStale, null);
});

test('a baseline keyed by the old scan-root fingerprint is still read', (context) => {
  const root = project(context, { 'src/a.ts': complexFunction('dispatch') });
  const scanned = JSON.parse(loadwise(root, 'maint', 'src', '--json', '--fail-on', 'all').stdout);
  const legacyEntries = scanned.findings.map(({ ruleId, id }: Finding) => ({
    ruleId,
    file: 'src/a.ts',
    fingerprint: (id ?? '').replace(/-\d+$/, ''),
    count: 1,
  }));
  fs.writeFileSync(
    path.join(root, 'loadwise-baseline.json'),
    JSON.stringify({ version: 1, pillars: { maintainability: { findings: legacyEntries } } }),
  );
  const report = JSON.parse(
    loadwise(root, 'maint', 'src', '--json', '--fail-on', 'all', '--baseline', 'loadwise-baseline.json').stdout,
  );
  assert.deepEqual([report.findings.length, report.baselineHidden], [0, scanned.findings.length]);
});

test('a changed line is still reported against a baseline read from a subfolder', (context) => {
  const root = project(context, { 'src/a.ts': complexFunction('dispatch') });
  assert.equal(loadwise(root, 'maint', '--write-baseline').code, 0);
  fs.writeFileSync(path.join(root, 'src/a.ts'), complexFunction('renamed'));
  const report = JSON.parse(
    loadwise(root, 'maint', 'src', '--json', '--fail-on', 'all', '--baseline', 'loadwise-baseline.json').stdout,
  );
  assert.deepEqual(
    report.findings.map(({ ruleId }: Finding) => ruleId),
    ['high-branch-complexity'],
  );
});
