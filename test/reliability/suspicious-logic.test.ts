import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';
import { tempDirectory } from '../shared/temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('rel --json reports a JavaScript finding with a fix', (context) => {
  const directory = tempDirectory(context, 'loadwise-suspicious-cli-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  const file = path.join(directory, 'check.js');
  fs.writeFileSync(file, 'export function isMissing(value) {\n  return value === NaN;\n}\n');
  const run = spawnSync(process.execPath, [bin, 'rel', file, '--json'], {
    cwd: directory,
    encoding: 'utf8',
    timeout: 120000,
  });
  assert.equal(run.status, 1, run.stderr);
  const report: { findings: Finding[] } = JSON.parse(run.stdout);
  const finding = report.findings.find(({ ruleId }) => ruleId === 'nan-comparison');
  assert.ok(finding, run.stdout);
  assert.equal(finding.line, 2);
  assert.deepEqual(
    finding.fix?.changes.map(({ after }) => after.split('\n').at(-1)),
    ['  return Number.isNaN(value);'],
  );
});
