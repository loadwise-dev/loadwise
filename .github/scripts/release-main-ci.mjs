// Blocks a release tag unless the tagged commit is on main and its main `check`, `codeql` and `scorecard` runs are green,
// and every path-filtered workflow's newest main run at or before that commit is green too.
import { spawnSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';
import { requireProgram } from './find-program.mjs';

export const REQUIRED_WORKFLOWS = ['check', 'codeql', 'scorecard'];
// Name and file of the workflows that run on main only for commits their path filters match. The tagged commit may have
// no run of its own, so the newest run of an earlier commit answers for it: a failure there was never repeated.
export const PATH_FILTERED_WORKFLOWS = [
  { name: 'go-engine', file: 'go-engine' },
  { name: 'go-engine-platforms', file: 'go-engine-platforms' },
  { name: 'go-engine-cpu', file: 'go-engine-cpu' },
  { name: 'install smoke', file: 'install-smoke' },
  { name: 'composite action smoke', file: 'action-smoke' },
];
// A pull request from a fork's `main` also lists `main` as its head branch but runs its own copy of
// the workflow, so only runs of main's workflow file from these events count.
const MAIN_EVENTS = new Set(['push', 'schedule']);
// A manual run on main also counts for a path-filtered workflow: it is how a failure on an older commit is cleared.
const PATH_FILTERED_EVENTS = new Set([...MAIN_EVENTS, 'workflow_dispatch']);
// main replaces a pending run when a newer commit lands, so an older commit's run can end cancelled.
const CANCELLED_HINT =
  '; re-run that workflow run for this commit from the Actions tab, or tag the newest green main commit';
// The API can report a run's workflow file with its ref, as in `.github/workflows/check.yml@refs/heads/main`.
function workflowPath(run) {
  return String(run.path).split('@', 1)[0];
}

function runsOf(runs, name, file, events) {
  return runs
    .filter(
      (run) => run.name === name && events.has(run.event) && workflowPath(run) === `.github/workflows/${file}.yml`,
    )
    .sort((left, right) => String(right.created_at).localeCompare(String(left.created_at)));
}

function runProblem(name, latest) {
  if (latest.status !== 'completed') return `${name}: run ${latest.id} is ${latest.status}`;
  if (latest.conclusion === 'success') return undefined;
  const hint = latest.conclusion === 'cancelled' ? CANCELLED_HINT : '';
  return `${name}: run ${latest.id} concluded ${latest.conclusion}${hint}`;
}

/**
 * `runs` are workflow runs on main; `commits` lists the tagged commit and then its ancestors, newest first. The newest
 * run of each workflow for the newest of those commits decides.
 */
export function evaluateMainCi(
  runs,
  commits,
  requiredWorkflows = REQUIRED_WORKFLOWS,
  pathFilteredWorkflows = PATH_FILTERED_WORKFLOWS,
) {
  const age = new Map(commits.map((commit, index) => [commit, index]));
  const problems = [];
  for (const name of requiredWorkflows) {
    const latest = runsOf(runs, name, name, MAIN_EVENTS).find((run) => run.head_sha === commits[0]);
    if (!latest) problems.push(`${name}: no run on main for this commit`);
    else problems.push(runProblem(name, latest));
  }
  for (const { name, file } of pathFilteredWorkflows) {
    const [latest] = runsOf(runs, name, file, PATH_FILTERED_EVENTS)
      .filter((run) => age.has(run.head_sha))
      // Stable, so runs of one commit stay newest first.
      .sort((left, right) => age.get(left.head_sha) - age.get(right.head_sha));
    if (latest) problems.push(runProblem(name, latest));
  }
  const found = problems.filter(Boolean);
  return { ok: found.length === 0, problems: found };
}

function run(command, args) {
  const result = spawnSync(command, args, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  if (result.status !== 0) throw new Error(`${command} ${args.join(' ')} failed: ${result.stderr || result.stdout}`);
  return result.stdout;
}

// A tag may be older than the first page of main runs. Only a run on the tag itself can settle the
// result early, since a manual run on a more distant ancestor may be newer than the parent's run.
export function workflowHistory(workflow, sha, readPage) {
  const runs = [];
  for (let page = 1; ; page++) {
    const { workflow_runs: batch, total_count: count } = readPage(page);
    runs.push(...batch);
    if (runs.length >= count) return runs;
    if (runsOf(batch, workflow.name, workflow.file, PATH_FILTERED_EVENTS).some((entry) => entry.head_sha === sha))
      return runs;
    if (!batch.length) throw new Error(`Incomplete main history for ${workflow.name}.`);
  }
}

function main() {
  const sha = process.env.GITHUB_SHA;
  const repository = process.env.GITHUB_REPOSITORY;
  if (!sha || !repository) throw new Error('GITHUB_SHA and GITHUB_REPOSITORY are required.');
  const git = requireProgram('git');
  run(git, ['fetch', '--no-tags', 'origin', 'main']);
  const ancestor = spawnSync(git, ['merge-base', '--is-ancestor', sha, 'origin/main']);
  if (ancestor.status !== 0)
    throw new Error(`Release commit ${sha} is not on main. Tag a commit that has merged to main.`);
  const listing = JSON.parse(
    run('gh', [
      'api',
      '--paginate',
      '--slurp',
      `repos/${repository}/actions/runs?head_sha=${sha}&branch=main&per_page=100`,
    ]),
  );
  const runs = listing.flatMap((page) => page.workflow_runs ?? []);
  for (const workflow of PATH_FILTERED_WORKFLOWS) {
    const url = `repos/${repository}/actions/workflows/${workflow.file}.yml/runs?branch=main&per_page=100`;
    runs.push(...workflowHistory(workflow, sha, (page) => JSON.parse(run('gh', ['api', `${url}&page=${page}`]))));
  }
  const commits = run(git, ['rev-list', '--topo-order', sha]).trim().split('\n');
  const { ok, problems } = evaluateMainCi(runs, commits);
  if (!ok)
    throw new Error(`main CI is not green for ${sha}:\n${problems.map((problem) => `  - ${problem}`).join('\n')}`);
  console.log(`main CI is green for ${sha}.`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    main();
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    process.exitCode = 1;
  }
}
