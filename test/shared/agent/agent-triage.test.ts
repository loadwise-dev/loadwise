import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { isolateHistory } from '../history-test-state.js';
import { tempProject } from '../temp-project.js';
import { enableHistory, forgetVerdicts, listVerdicts, saveVerdicts } from './save-verdicts.js';
import type { ReviewOutcome } from './save-verdicts.js';
isolateHistory();

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');

test('triage judges all five checkers by default and names them for an unknown --only checker', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true }, "include": ["src"] }',
    'src/a.ts': 'export const value = 1;\n',
  });
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [bin, 'agent', 'triage', ...args], {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_NO_CACHE: '1' },
    });
  const all = run('--json');
  assert.equal(all.status, 0, all.stderr);
  assert.deepEqual(JSON.parse(all.stdout).checkers, ['perf', 'rel', 'maint', 'sec', 'a11y']);
  const unknown = run('--only', 'style');
  assert.notEqual(unknown.status, 0);
  assert.match(unknown.stderr, /Unknown checker in --only: style\. Use perf, rel, maint, sec or a11y\./);
});

function rememberedProject(context: TestContext) {
  const source = [
    'const rows = loadRows();',
    'const match = rows.find((row) => row.id === id);',
    'await fetch(url);',
    'res.redirect(req.query.next);',
    'export {};',
  ].join('\n');
  const directory = tempProject(context, { 'src/app.ts': source });
  fs.mkdirSync(path.join(directory, '.git'));
  enableHistory(directory);
  return directory;
}

function outcome(ruleId: string, checker: string, line: number, status: string): ReviewOutcome {
  return { id: ruleId + '-' + line, checker, ruleId, file: 'src/app.ts', line, status, evidence: ruleId + ' is fine' };
}

test('a remembered verdict can be forgotten by rule and by file', (context) => {
  const directory = rememberedProject(context);
  saveVerdicts(directory, [
    outcome('array-repeated-find', 'perf', 2, 'false-positive'),
    outcome('open-redirect', 'sec', 4, 'false-positive'),
  ]);
  const remembered = () => listVerdicts(directory).map((verdict) => verdict.ruleId);
  assert.equal(forgetVerdicts(directory, '--rule', 'array-repeated-find'), 1);
  assert.deepEqual(remembered(), ['open-redirect']);
  assert.equal(forgetVerdicts(directory, '--file', 'src/app.ts'), 1);
  assert.deepEqual(remembered(), []);
});

test('agent triage --json reports review-first findings with checklists on a project', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true }, "include": ["src"] }',
    'src/a.ts': [
      'export function pick(ids: string[], rows: { id: string }[]) {',
      '  const found = [];',
      '  for (const id of ids) found.push(rows.find((row) => row.id === id));',
      '  return found;',
      '}',
      '',
    ].join('\n'),
  });
  const result = spawnSync(
    process.execPath,
    [bin, 'agent', 'triage', '--json', '--only', 'perf', '--include-review-first'],
    {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_NO_CACHE: '1' },
    },
  );
  assert.equal(result.status, 0, result.stderr);
  const triage = JSON.parse(result.stdout);
  assert.deepEqual(triage.checkers, ['perf']);
  const item = triage.findings.find((entry: { ruleId: string }) => entry.ruleId === 'array-repeated-find');
  assert.ok(item, result.stdout);
  assert.equal(item.reviewFirst, true);
  assert.equal(item.file, 'src/a.ts');
  assert.equal(item.checklist.length, 3);
  assert.ok(item.excerpt.lines.some((line: string) => line.includes('rows.find')));
});
