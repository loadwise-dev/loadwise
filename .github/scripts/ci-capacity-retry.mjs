import { execFileSync } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// GitHub cancels a job when it cannot allocate a hosted runner (scarce macOS and Apple Silicon images in particular).
// The cancelled job never starts a step. A job that did start a step was cancelled by a person or a newer push.
export const MAX_RUN_ATTEMPTS = 5;
const capacityAnnotation = /not acquired by Runner of type hosted even after multiple attempts/i;
// A run without a summary job ends as cancelled, not failed, when only a runner allocation went wrong.
const retriedRunConclusions = new Set(['failure', 'cancelled']);
const settledConclusions = new Set(['success', 'skipped', 'neutral']);

/** True when the job was cancelled before any step ran, which is how a failed runner allocation looks. */
export function isCapacityCancellation(job, annotationMessages = []) {
  if (job.conclusion !== 'cancelled') return false;
  const startedAStep = (job.steps ?? []).some(
    (step) =>
      step.status !== 'queued' &&
      step.conclusion !== 'cancelled' &&
      step.conclusion !== 'skipped' &&
      step.conclusion != null,
  );
  if (startedAStep) return false;
  // A job cancelled by a newer push (concurrency) also never starts, so the allocation message itself is required.
  return annotationMessages.some((message) => capacityAnnotation.test(message));
}

/**
 * Decides whether a finished run should be re-run. Only a run whose every unsuccessful job was cancelled for
 * capacity is retried, so a real test failure is never hidden behind a re-run, and attempts are bounded.
 */
export function decideRetry({
  runConclusion,
  runAttempt,
  jobs,
  annotationsByJobId = {},
  maxAttempts = MAX_RUN_ATTEMPTS,
}) {
  if (!retriedRunConclusions.has(runConclusion)) return { retry: false, reason: `run concluded ${runConclusion}` };
  if (runAttempt >= maxAttempts)
    return { retry: false, reason: `attempt ${runAttempt} reached the limit of ${maxAttempts}` };
  const unsuccessful = jobs.filter((job) => !settledConclusions.has(job.conclusion));
  // The summary fails when a dependency fails. A cancelled summary can itself have lost its runner.
  const causes = unsuccessful.filter((job) => job.name !== 'CI passed' || job.conclusion !== 'failure');
  if (causes.length === 0) return { retry: false, reason: 'no unsuccessful job to retry' };
  const other = causes.filter((job) => !isCapacityCancellation(job, annotationsByJobId[job.id]));
  if (other.length > 0)
    return { retry: false, reason: `not a capacity failure: ${other.map((job) => job.name).join(', ')}` };
  return { retry: true, reason: `runner capacity: ${causes.map((job) => job.name).join(', ')}` };
}

function gh(args) {
  const executable = process.env.GH_PATH;
  if (!executable || !path.isAbsolute(executable)) throw new Error('GH_PATH must be the absolute path of the gh CLI.');
  return execFileSync(executable, args, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024, timeout: 60_000 });
}

function main() {
  const repository = process.env.GITHUB_REPOSITORY;
  const runId = process.env.RUN_ID;
  const attempt = Number(process.env.RUN_ATTEMPT);
  const runConclusion = process.env.RUN_CONCLUSION;
  const jobs = JSON.parse(
    gh(['api', `repos/${repository}/actions/runs/${runId}/attempts/${attempt}/jobs?per_page=100`]),
  ).jobs;
  const annotationsByJobId = {};
  for (const job of jobs.filter((candidate) => candidate.conclusion === 'cancelled')) {
    const annotations = JSON.parse(gh(['api', `repos/${repository}/check-runs/${job.id}/annotations`]));
    annotationsByJobId[job.id] = annotations.map((annotation) => annotation.message ?? '');
  }
  const decision = decideRetry({ runConclusion, runAttempt: attempt, jobs, annotationsByJobId });
  console.log(`${decision.retry ? 'Retrying' : 'Not retrying'}: ${decision.reason}`);
  if (decision.retry) gh(['run', 'rerun', runId, '--failed', '--repo', repository]);
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) main();
