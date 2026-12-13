import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import assert from 'node:assert/strict';
import test from 'node:test';
import { tempDirectory, tempProject } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
const cli = path.join(import.meta.dirname, '../../bin/loadwise.js');

function runInWorkspace(context: TestContext, source: string, ...args: string[]) {
  const directory = tempDirectory(context, 'maintainability-text-');
  fs.writeFileSync(path.join(directory, 'ledger.ts'), source);
  return spawnSync(process.execPath, [cli, 'maint', ...args], { cwd: directory, encoding: 'utf8' });
}

const twoMutatingQueries = [
  'export class Ledger { balance = 0;',
  '/** @maintainabilityQuery */',
  'first() { this.balance++; return this.balance; }',
  '/** @maintainabilityQuery */',
  'second() { this.balance--; return this.balance; } }',
].join('\n');

test('text output prints the generic example block once per rule', (context) => {
  const result = runInWorkspace(context, twoMutatingQueries);
  // The two findings share one reason, so it prints once above their two locations.
  assert.match(result.stdout, /^\[query-mutates-state\] \w+: .*\(2 findings\)$/m);
  assert.equal(result.stdout.match(/^ {2}\S+:\d+:\d+ #\w+$/gm)?.length, 2);
  assert.equal(result.stdout.split('  Example (generic, adapt it to this code):').length - 1, 1);
  assert.ok(!result.stdout.includes('  Fix:'));
  assert.match(result.stdout, /    - \/\*\* @maintainabilityQuery \*\//);
  assert.match(result.stdout, /    \+ current\(\) \{ return this\.count; \}/);
});

test('JSON findings keep their fields and gain an additive example', (context) => {
  const result = runInWorkspace(context, twoMutatingQueries, '--json');
  const { findings } = JSON.parse(result.stdout);
  assert.equal(findings.length, 2);
  for (const finding of findings) {
    assert.equal(finding.ruleId, 'query-mutates-state');
    assert.match(finding.message, /@maintainabilityQuery/);
    assert.deepEqual(Object.keys(finding.example), ['before', 'after']);
  }
});

test('check reports nested-project locations relative to the terminal directory', (context) => {
  const directory = tempProject(context, { 'packages/core/ledger.ts': twoMutatingQueries });
  const result = spawnSync(process.execPath, [cli, 'check', 'packages/core', '--only', 'maint'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0', NO_COLOR: '1' },
  });
  assert.equal(result.status, 1, result.stderr);
  assert.equal(result.stdout.match(/^ {2}packages\/core\/ledger\.ts:\d+:\d+ #\w+$/gm)?.length, 2, result.stdout);
});
