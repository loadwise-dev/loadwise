import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { parse } from 'yaml';
import { decideRetry, isCapacityCancellation, MAX_RUN_ATTEMPTS } from './ci-capacity-retry.mjs';

const capacityMessage = 'The job was not acquired by Runner of type hosted even after multiple attempts';
const job = (id, name, conclusion, steps = []) => ({ id, name, conclusion, steps });
const ranStep = { name: 'Run npm ci', status: 'completed', conclusion: 'cancelled' };
const doneStep = { name: 'Set up job', status: 'completed', conclusion: 'success' };

test('only the runner allocation message marks a capacity cancellation, not a newer push', () => {
  assert.equal(isCapacityCancellation(job(1, 'macos', 'cancelled'), [capacityMessage]), true);
  assert.equal(
    isCapacityCancellation(job(1, 'macos', 'cancelled'), [
      'Canceling since a higher priority waiting request for check-refs/pull/1/merge exists',
    ]),
    false,
  );
  assert.equal(isCapacityCancellation(job(1, 'macos', 'cancelled')), false);
});

test('a job that started running is not a capacity cancellation', () => {
  assert.equal(isCapacityCancellation(job(1, 'macos', 'cancelled', [doneStep, ranStep]), [capacityMessage]), false);
  assert.equal(isCapacityCancellation(job(1, 'macos', 'failure'), [capacityMessage]), false);
});

test('retries a failed run whose only causes are capacity cancellations', () => {
  const jobs = [
    job(1, 'build', 'success', [doneStep]),
    job(2, 'VSIX', 'cancelled'),
    job(3, 'CI passed', 'failure', [doneStep]),
  ];
  const decision = decideRetry({
    runConclusion: 'failure',
    runAttempt: 1,
    jobs,
    annotationsByJobId: { 2: [capacityMessage] },
  });
  assert.equal(decision.retry, true);
  assert.match(decision.reason, /VSIX/);
});

test('retries a run without a summary job, which ends as cancelled, but not one a person or a newer push stopped', () => {
  const run = { runConclusion: 'cancelled', runAttempt: 1, jobs: [job(2, 'macos', 'cancelled')] };
  assert.equal(decideRetry({ ...run, annotationsByJobId: { 2: [capacityMessage] } }).retry, true);
  assert.equal(decideRetry(run).retry, false);
});

test('never hides a real failure', () => {
  const jobs = [
    job(1, 'tests', 'failure', [doneStep]),
    job(2, 'VSIX', 'cancelled'),
    job(3, 'CI passed', 'failure', [doneStep]),
  ];
  assert.equal(decideRetry({ runConclusion: 'failure', runAttempt: 1, jobs }).retry, false);
});

test('a cancelled CI summary still needs its own hosted-runner capacity annotation', () => {
  const summary = job(3, 'CI passed', 'cancelled');
  const run = { runConclusion: 'cancelled', runAttempt: 1 };
  const summaryOnly = decideRetry({
    ...run,
    jobs: [job(1, 'tests', 'success', [doneStep]), summary],
    annotationsByJobId: { 3: [capacityMessage] },
  });
  assert.equal(summaryOnly.retry, true);
  assert.match(summaryOnly.reason, /CI passed/);
  const manualCancellation = decideRetry({
    ...run,
    jobs: [job(2, 'macos', 'cancelled'), summary],
    annotationsByJobId: { 2: [capacityMessage] },
  });
  assert.equal(manualCancellation.retry, false);
});

test('the workflow starts the retry job up to the same attempt limit as the script', () => {
  const workflow = parse(fs.readFileSync(new URL('../workflows/ci-capacity-retry.yml', import.meta.url), 'utf8'));
  const limit = /github\.event\.workflow_run\.run_attempt\s*<\s*(\d+)/.exec(workflow.jobs.retry.if);
  assert.equal(Number(limit?.[1]), MAX_RUN_ATTEMPTS);
});

test('the workflow listens to workflows that exist', () => {
  const folder = new URL('../workflows/', import.meta.url);
  const read = (file) => parse(fs.readFileSync(new URL(file, folder), 'utf8'));
  const names = new Set(fs.readdirSync(folder).map((file) => read(file).name));
  for (const name of read('ci-capacity-retry.yml').on.workflow_run.workflows) assert.ok(names.has(name), name);
});

test('retries up to attempt 4, stops at attempt 5, and ignores runs that passed', () => {
  const jobs = [job(2, 'VSIX', 'cancelled')];
  const annotationsByJobId = { 2: [capacityMessage] };
  assert.equal(decideRetry({ runConclusion: 'failure', runAttempt: 3, jobs, annotationsByJobId }).retry, true);
  assert.equal(decideRetry({ runConclusion: 'failure', runAttempt: 4, jobs, annotationsByJobId }).retry, true);
  const stopped = decideRetry({ runConclusion: 'failure', runAttempt: 5, jobs, annotationsByJobId });
  assert.equal(stopped.retry, false);
  assert.match(stopped.reason, /limit of 5/);
  assert.equal(decideRetry({ runConclusion: 'success', runAttempt: 1, jobs: [] }).retry, false);
});
