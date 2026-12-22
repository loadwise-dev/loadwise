import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';
import { tempDirectory } from '../shared/temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('rel --json reports a leaked file handle with a reviewable fix', (context) => {
  const directory = tempDirectory(context, 'loadwise-leak-cli-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', lib: ['ES2022'], types: [] },
      include: ['*.ts'],
    }),
  );
  fs.writeFileSync(
    path.join(directory, 'reader.ts'),
    [
      "import { open } from 'node:fs/promises';",
      'export async function size(file: string) {',
      '  const handle = await open(file);',
      '  const info = await handle.stat();',
      '  return info.size;',
      '}',
    ].join('\n'),
  );
  const run = spawnSync(process.execPath, [bin, 'rel', '--json'], {
    cwd: directory,
    encoding: 'utf8',
    timeout: 120000,
  });
  const report: { findings: Finding[] } = JSON.parse(run.stdout);
  const finding = report.findings.find(({ ruleId }) => ruleId === 'file-handle-not-closed');
  assert.ok(finding, run.stderr);
  assert.equal(finding.line, 3);
  assert.equal(finding.fix?.requiresReview, true);
});
