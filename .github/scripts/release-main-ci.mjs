// Blocks a release tag unless the tagged commit is on main and its main `check`, `codeql` and `scorecard` runs are green,
// and its `go-engine` run too when main ran one for the commit.
import { spawnSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';
import { requireProgram } from './find-program.mjs';

export const REQUIRED_WORKFLOWS = ['check', 'codeql', 'scorecard'];
// These run on main only for commits that touch their path filters, so a commit without a run is accepted here. It is
// still verified: release.yml runs the same workflow for the tagged commit and needs it before anything is published.
export const PATH_FILTERED_WORKFLOWS = ['go-engine'];
// A pull request from a fork's `main` also lists `main` as its head branch but runs its own copy of
// the workflow, so only runs of main's workflow file from these events count.
const MAIN_EVENTS = new Set(['push', 'schedule']);
// main replaces a pending run when a newer commit lands, so an older commit's run can end cancelled.
const CANCELLED_HINT =
  '; re-run that workflow run for this commit from the Actions tab, or tag the newest green main commit';
// The API can report a run's workflow file with its ref, as in `.github/workflows/check.yml@refs/heads/main`.
function workflowPath(run) {
  return String(run.path).split('@', 1)[0];
}

/** `runs` are workflow runs for one commit on main; the newest run of each workflow decides. */
export function evaluateMainCi(
  runs,
  requiredWorkflows = REQUIRED_WORKFLOWS,
  pathFilteredWorkflows = PATH_FILTERED_WORKFLOWS,
) {
  const problems = [];
  for (const name of [...requiredWorkflows, ...pathFilteredWorkflows]) {
    const named = runs
      .filter(
        (run) =>
          run.name === name && MAIN_EVENTS.has(run.event) && workflowPath(run) === `.github/workflows/${name}.yml`,
      )
      .sort((left, right) => String(right.created_at).localeCompare(String(left.created_at)));
    const latest = named[0];
    if (!latest) {
      if (requiredWorkflows.includes(name)) problems.push(`${name}: no run on main for this commit`);
    } else if (latest.status !== 'completed') problems.push(`${name}: run ${latest.id} is ${latest.status}`);
    else if (latest.conclusion !== 'success')
      problems.push(
        `${name}: run ${latest.id} concluded ${latest.conclusion}${latest.conclusion === 'cancelled' ? CANCELLED_HINT : ''}`,
      );
  }
  return { ok: problems.length === 0, problems };
}

function run(command, args) {
  const result = spawnSync(command, args, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  if (result.status !== 0) throw new Error(`${command} ${args.join(' ')} failed: ${result.stderr || result.stdout}`);
  return result.stdout;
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
  const { ok, problems } = evaluateMainCi(runs);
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
