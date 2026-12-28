import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { tempProject } from '../shared/temp-project.js';
import { parseReport } from '../types/cli-report.js';
import type { Finding } from '../../lib/shared/types.js';

test('the maint CLI builds the strictness preview only when a fix is requested', (context) => {
  const config = '{"compilerOptions":{"types":[],"strict":false},"files":["main.ts"]}';
  const root = tempProject(context, {
    'tsconfig.json': config,
    'main.ts': 'export const value: number = 1;',
  });
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const scan = spawnSync(process.execPath, [bin, 'maint', '--json'], { cwd: root, encoding: 'utf8' });
  assert.equal(scan.error, undefined);
  const finding = parseReport(scan.stdout).findings.find(({ ruleId }) => ruleId === 'tsconfig-strict-disabled');
  assert.ok(finding?.id, scan.stderr);
  // An ordinary scan does not typecheck the project to preview the edit.
  assert.equal(finding.fix, undefined);

  const bulk = spawnSync(process.execPath, [bin, 'maint', '--fix', '--yes'], { cwd: root, encoding: 'utf8' });
  assert.equal(bulk.status, 0, bulk.stderr);
  assert.match(bulk.stdout, /1 fix\(es\) require individual review/);
  assert.equal(fs.readFileSync(path.join(root, 'tsconfig.json'), 'utf8'), config);

  const chosen = spawnSync(process.execPath, [bin, 'maint', '--fix', '--only', finding.id], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.equal(chosen.status, 0, chosen.stderr);
  assert.match(chosen.stdout, /0 before, 0 after/);
  assert.equal(fs.readFileSync(path.join(root, 'tsconfig.json'), 'utf8'), config.replace('false', 'true'));
});

test('loadwise fix builds the strictness preview again, while a plain check does not', (context) => {
  const config = '{"compilerOptions":{"types":[],"strict":false},"files":["main.ts"]}';
  const root = tempProject(context, {
    'tsconfig.json': config,
    'main.ts': 'export const value: number = 1;',
  });
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const run = (...args: string[]) => spawnSync(process.execPath, [bin, ...args], { cwd: root, encoding: 'utf8' });
  const strictness = (findings: readonly Finding[]) =>
    findings.find(({ ruleId }) => ruleId === 'tsconfig-strict-disabled');

  const check = run('check', '--only', 'maint', '--json');
  const checked: { maintainability: { findings: Finding[] } } = JSON.parse(check.stdout);
  const finding = strictness(checked.maintainability.findings);
  assert.ok(finding?.id, check.stderr);
  assert.equal(finding.fix, undefined);

  const preview = run('fix', '--only', 'maint', '--json');
  assert.equal(preview.status, 0, preview.stderr);
  const previewed: { pendingReview: Finding[] } = JSON.parse(preview.stdout);
  assert.match(strictness(previewed.pendingReview)?.fix?.note ?? '', /0 before, 0 after/);
  assert.equal(fs.readFileSync(path.join(root, 'tsconfig.json'), 'utf8'), config);

  const chosen = run('fix', '--only', 'maint', '--id', finding.id, '--json');
  assert.equal(chosen.status, 0, chosen.stdout + chosen.stderr);
  assert.equal(fs.readFileSync(path.join(root, 'tsconfig.json'), 'utf8'), config.replace('false', 'true'));
});
