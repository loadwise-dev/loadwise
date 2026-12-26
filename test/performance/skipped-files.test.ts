import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import type { Finding, SkippedFile } from '../../lib/shared/types.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const findingFile =
  'export function check(keys: string[], raw: string) { const ids: string[] = JSON.parse(raw); return keys.map(key => ids.includes(key)); }';

function createProject(context: TestContext) {
  const directory = tempDirectory(context, 'loadwise-skipped-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  fs.writeFileSync(path.join(directory, 'flag.ts'), findingFile);
  fs.writeFileSync(path.join(directory, 'clean.ts'), 'export const message = "ok";');
  fs.writeFileSync(path.join(directory, 'broken.ts'), 'export const broken = ;');
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    '{"compilerOptions":{"target":"ES2022","strict":true},"files":["flag.ts","clean.ts","broken.ts"]}',
  );
  return directory;
}

// The JSON of a scan that skipped files.
interface SkippedFilesReport {
  findings: Finding[];
  skippedFiles: SkippedFile[];
}

function run(directory: string, command: string, args: readonly string[]) {
  return spawnSync(process.execPath, [bin, command, ...args], { cwd: directory, encoding: 'utf8' });
}

for (const command of ['perf', 'sec']) {
  test(`${command} skips a file with a syntax error, lists it and exits 2`, (context) => {
    const directory = createProject(context);
    const result = run(directory, command, ['-p', 'tsconfig.json', '--json']);
    const report: SkippedFilesReport = JSON.parse(result.stdout);
    assert.equal(result.status, 2, result.stderr);
    assert.equal(report.skippedFiles.length, 1);
    assert.equal(report.skippedFiles[0].file, 'broken.ts');
    assert.match(report.skippedFiles[0].reason, /broken\.ts\(1,\d+\)/);
    assert.match(result.stderr, /Note: .*broken\.ts.* Skipped that file, which does not parse\./);
    if (command === 'perf')
      assert.deepEqual(
        report.findings.map((finding: Finding) => finding.file),
        ['flag.ts'],
      );
  });
}

test('the finding of a valid file is reported in the text output next to a skipped file', (context) => {
  const directory = createProject(context);
  const result = run(directory, 'perf', ['-p', 'tsconfig.json']);
  assert.equal(result.status, 2, result.stderr);
  assert.match(result.stdout, /flag\.ts/);
  assert.match(result.stderr, /broken\.ts/);
});

test('--write-baseline with a skipped file still writes the baseline and exits 2', (context) => {
  const directory = createProject(context);
  const baselineFile = path.join(directory, 'baseline.json');
  const result = run(directory, 'perf', ['-p', 'tsconfig.json', '--write-baseline', baselineFile]);
  assert.equal(result.status, 2, result.stderr);
  assert.ok(fs.existsSync(baselineFile), result.stderr);
  assert.match(fs.readFileSync(baselineFile, 'utf8'), /flag\.ts/);
});
