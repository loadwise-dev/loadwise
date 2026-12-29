import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { spawn } from 'node:child_process';
import {
  appendConsultation,
  budgetWarning,
  readConsultationLog,
  todayUtc,
} from '../../scripts/holdout-consultations.js';
import { main, recordHoldoutConsultation } from '../../scripts/score-corpus.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { removeTempDirectory, type CleanupContext } from './temp-project.js';

function tempLog(context: CleanupContext, budget = 2): string {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'holdout-log-'));
  context.after(() => removeTempDirectory(directory));
  const file = path.join(directory, 'consultations.json');
  fs.writeFileSync(file, JSON.stringify({ budget, consultations: [] }));
  return file;
}

const entry = (purpose: string, manifestDigest = 'set-1') => ({
  date: '2026-12-16',
  purpose,
  build: 'abc',
  manifestDigest,
});

test('appendConsultation keeps earlier entries and counts uses of the same pinned set', (context) => {
  const file = tempLog(context);
  assert.deepEqual(appendConsultation(file, entry('first')), { used: 1, budget: 2 });
  assert.deepEqual(appendConsultation(file, entry('other set', 'set-2')), { used: 1, budget: 2 });
  assert.deepEqual(appendConsultation(file, entry('second')), { used: 2, budget: 2 });
  assert.deepEqual(
    readConsultationLog(file).consultations.map(({ purpose }) => purpose),
    ['first', 'other set', 'second'],
  );
});

test('budgetWarning fires only past the budget', () => {
  assert.equal(budgetWarning({ used: 2, budget: 2 }), undefined);
  assert.match(budgetWarning({ used: 3, budget: 2 }) ?? '', /exceeds the budget of 2/);
});

test('readConsultationLog rejects a malformed log', (context) => {
  const file = tempLog(context);
  fs.writeFileSync(file, JSON.stringify({ consultations: [] }));
  assert.throws(() => readConsultationLog(file), /budget/);
});

test('todayUtc is a calendar day', () => {
  assert.equal(todayUtc(new Date('2026-12-16T23:30:00Z')), '2026-12-16');
});

test('recordHoldoutConsultation logs purpose, build and the pinned set', (context) => {
  const file = tempLog(context, 5);
  recordHoldoutConsultation('rule gate', packagePath(), 'digest-x', file);
  const [logged] = readConsultationLog(file).consultations;
  assert.equal(logged.purpose, 'rule gate');
  assert.equal(logged.manifestDigest, 'digest-x');
  assert.match(logged.date, /^\d{4}-\d{2}-\d{2}$/);
  assert.ok(logged.build.length > 0);
});

test('a holdout run without a purpose is refused before anything is logged', async () => {
  const committed = packagePath('bench', 'corpus', 'holdout', 'consultations.json');
  const before = fs.readFileSync(committed, 'utf8');
  assert.equal(await main(['--holdout', '--from', 'unused', '--json']), 1);
  assert.equal(fs.readFileSync(committed, 'utf8'), before);
});

test('simultaneous consultations all land in the log and each counts the others', async (context) => {
  const file = tempLog(context, 10);
  const moduleUrl = new URL('../../scripts/holdout-consultations.js', import.meta.url).href;
  const script = `import { appendConsultation } from ${JSON.stringify(moduleUrl)};
    console.log(JSON.stringify(appendConsultation(process.argv[1], { date: '2026-12-16', purpose: process.argv[2], build: 'b', manifestDigest: 's' })));`;
  const runs = ['a', 'b', 'c', 'd'].map(
    (purpose) =>
      new Promise<number>((resolve, reject) => {
        const child = spawn(process.execPath, ['--input-type=module', '-e', script, file, purpose]);
        let output = '';
        child.stdout.on('data', (chunk) => (output += chunk));
        child.on('error', reject);
        child.on('close', (code) =>
          code === 0 ? resolve(JSON.parse(output).used) : reject(new Error(`exit ${code}`)),
        );
      }),
  );
  const used = (await Promise.all(runs)).sort();
  assert.deepEqual(used, [1, 2, 3, 4]);
  assert.equal(readConsultationLog(file).consultations.length, 4);
  assert.equal(fs.existsSync(`${file}.lock`), false);
});

test('a replay records the build that saved the reports, not the scoring checkout', (context) => {
  const file = tempLog(context, 5);
  const reports = fs.mkdtempSync(path.join(os.tmpdir(), 'holdout-reports-'));
  context.after(() => removeTempDirectory(reports));
  recordHoldoutConsultation('replay', packagePath(), 'digest-y', file, reports);
  const [logged] = readConsultationLog(file).consultations;
  assert.equal(logged.build, 'unknown');
  assert.ok((logged.scorer ?? '').length > 0);
});
