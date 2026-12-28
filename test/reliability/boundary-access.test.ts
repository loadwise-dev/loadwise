import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { showReviewFirst, showUnprovenRulesInChildren } from '../shared/show-review-first.js';
import { tempDirectory } from '../shared/temp-project.js';

showUnprovenRulesInChildren();

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const ruleId = 'unguarded-boundary-access';

test('rel --json reports the finding through the CLI', (context) => {
  const directory = tempDirectory(context, 'loadwise-boundary-');
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { target: 'ES2022', module: 'NodeNext', types: [] }, include: ['*.ts'] }),
  );
  fs.writeFileSync(
    path.join(directory, 'handler.ts'),
    'export function handle(req, res) {\n  res.send(req.body.user.email);\n}\n',
  );
  const run = spawnSync(process.execPath, [bin, ...showReviewFirst(['rel', '--json'])], {
    cwd: directory,
    encoding: 'utf8',
    timeout: 120000,
  });
  assert.equal(run.status, 1, run.stderr);
  const report: { findings: Finding[] } = JSON.parse(run.stdout);
  const matches = report.findings.filter((finding) => finding.ruleId === ruleId);
  assert.equal(matches.length, 1);
  assert.equal(matches[0].line, 2);
});
