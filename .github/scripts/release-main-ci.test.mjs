import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { parse } from 'yaml';
import { evaluateMainCi, PATH_FILTERED_WORKFLOWS } from './release-main-ci.mjs';

test('the release guard still runs from a path containing URL delimiters', (context) => {
  const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-release-'));
  const script = path.join(temporary, 'release #1%.mjs');
  context.after(() => fs.rmSync(temporary, { recursive: true, force: true }));
  fs.copyFileSync(new URL('./release-main-ci.mjs', import.meta.url), script);
  fs.copyFileSync(new URL('./find-program.mjs', import.meta.url), path.join(temporary, 'find-program.mjs'));
  const result = spawnSync(process.execPath, [script], {
    env: { ...process.env, GITHUB_SHA: '', GITHUB_REPOSITORY: '' },
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(result.status, 1);
  assert.match(result.stderr, /GITHUB_SHA and GITHUB_REPOSITORY are required/);
});

const tagged = 'tagged';
const history = [tagged, 'parent', 'grandparent'];
const evaluate = (runs) => evaluateMainCi(runs, history);
const run = (name, conclusion, extra = {}) => ({
  id: Math.floor(Math.random() * 1e6),
  name,
  status: 'completed',
  conclusion,
  created_at: '2026-12-04T10:00:00Z',
  event: 'push',
  head_sha: tagged,
  path: `.github/workflows/${name}.yml`,
  ...extra,
});

test('all required workflows green is accepted', () => {
  const result = evaluate([run('check', 'success'), run('codeql', 'success'), run('scorecard', 'success')]);
  assert.deepEqual(result, { ok: true, problems: [] });
});

test('a failed, cancelled, missing or running workflow blocks the release', () => {
  const failed = evaluate([run('check', 'failure'), run('codeql', 'success'), run('scorecard', 'success')]);
  assert.equal(failed.ok, false);
  assert.match(failed.problems[0], /check: run \d+ concluded failure/);
  const cancelled = evaluate([run('check', 'cancelled'), run('codeql', 'success'), run('scorecard', 'success')]);
  assert.match(cancelled.problems[0], /concluded cancelled; re-run that workflow run for this commit/);
  const missing = evaluate([run('check', 'success'), run('scorecard', 'success')]);
  assert.deepEqual(missing.problems, ['codeql: no run on main for this commit']);
  const running = evaluate([
    run('check', null, { status: 'in_progress' }),
    run('codeql', 'success'),
    run('scorecard', 'success'),
  ]);
  assert.match(running.problems[0], /is in_progress/);
});

test('a go-engine run on main must be green, and a commit its path filters skipped is accepted', () => {
  const green = [run('check', 'success'), run('codeql', 'success'), run('scorecard', 'success')];
  assert.deepEqual(evaluate([...green, run('go-engine', 'success')]), { ok: true, problems: [] });
  assert.deepEqual(evaluate(green), { ok: true, problems: [] });
  const failed = evaluate([...green, run('go-engine', 'failure')]);
  assert.equal(failed.ok, false);
  assert.match(failed.problems[0], /go-engine: run \d+ concluded failure/);
  const cancelled = evaluate([...green, run('go-engine', 'cancelled')]);
  assert.match(cancelled.problems[0], /go-engine: run \d+ concluded cancelled; re-run that workflow run/);
  const running = evaluate([...green, run('go-engine', null, { status: 'queued' })]);
  assert.match(running.problems[0], /go-engine: run \d+ is queued/);
  const rerun = evaluate([
    ...green,
    run('go-engine', 'failure', { created_at: '2026-12-04T10:00:00Z' }),
    run('go-engine', 'success', { created_at: '2026-12-04T11:00:00Z' }),
  ]);
  assert.equal(rerun.ok, true);
  // A pull request's run of the workflow says nothing about main.
  const pullRequest = evaluate([...green, run('go-engine', 'failure', { event: 'pull_request' })]);
  assert.equal(pullRequest.ok, true);
  assert.deepEqual(evaluate([run('go-engine', 'success')]).problems, [
    'check: no run on main for this commit',
    'codeql: no run on main for this commit',
    'scorecard: no run on main for this commit',
  ]);
});

test('the newest run of a workflow decides, so a green rerun clears an earlier failure', () => {
  const result = evaluate([
    run('check', 'failure', { created_at: '2026-12-04T10:00:00Z' }),
    run('check', 'success', { created_at: '2026-12-04T11:00:00Z' }),
    run('codeql', 'success'),
    run('scorecard', 'success'),
  ]);
  assert.equal(result.ok, true);
  const regressed = evaluate([
    run('check', 'success', { created_at: '2026-12-04T10:00:00Z' }),
    run('check', 'failure', { created_at: '2026-12-04T11:00:00Z' }),
    run('codeql', 'success'),
    run('scorecard', 'success'),
  ]);
  assert.equal(regressed.ok, false);
});

test('a newer pull request run on a branch named main does not decide the release', () => {
  const forkRun = { event: 'pull_request', head_branch: 'main', created_at: '2026-12-04T11:00:00Z' };
  const failedFork = evaluate([
    run('check', 'success'),
    run('check', 'failure', forkRun),
    run('codeql', 'success'),
    run('scorecard', 'success'),
  ]);
  assert.equal(failedFork.ok, true);
  const greenFork = evaluate([
    run('check', 'failure'),
    run('check', 'success', forkRun),
    run('codeql', 'success'),
    run('scorecard', 'success'),
  ]);
  assert.equal(greenFork.ok, false);
  const otherFile = evaluate([
    run('check', 'success', { path: '.github/workflows/renamed.yml' }),
    run('codeql', 'success'),
    run('scorecard', 'success'),
  ]);
  assert.deepEqual(otherFile.problems, ['check: no run on main for this commit']);
});

test('a workflow path reported with a ref suffix still counts as that workflow', () => {
  const withRef = evaluate([
    run('check', 'success', { path: '.github/workflows/check.yml@refs/heads/main' }),
    run('codeql', 'success', { path: '.github/workflows/codeql.yml@main' }),
    run('scorecard', 'success'),
  ]);
  assert.deepEqual(withRef, { ok: true, problems: [] });
  const otherFileWithRef = evaluate([
    run('check', 'success', { path: '.github/workflows/renamed.yml@refs/heads/main' }),
    run('codeql', 'success'),
    run('scorecard', 'success'),
  ]);
  assert.deepEqual(otherFileWithRef.problems, ['check: no run on main for this commit']);
});

const green = [run('check', 'success'), run('codeql', 'success'), run('scorecard', 'success')];
const filtered = (file, conclusion, extra = {}) => {
  const { name } = PATH_FILTERED_WORKFLOWS.find((workflow) => workflow.file === file);
  return run(name, conclusion, { path: `.github/workflows/${file}.yml`, ...extra });
};

test('each path-filtered workflow is the one its file declares, on main pushes', () => {
  for (const { name, file } of PATH_FILTERED_WORKFLOWS) {
    const source = parse(fs.readFileSync(new URL(`../workflows/${file}.yml`, import.meta.url), 'utf8'));
    assert.equal(source.name, name, file);
    assert.deepEqual(source.on.push.branches, ['main'], file);
  }
});

test('a path-filtered workflow that failed for an earlier commit blocks until a later run of it passes', () => {
  for (const { file } of PATH_FILTERED_WORKFLOWS) {
    const older = { head_sha: 'grandparent' };
    assert.match(evaluate([...green, filtered(file, 'failure', older)]).problems[0], /concluded failure/);
    assert.match(evaluate([...green, filtered(file, 'cancelled', older)]).problems[0], /concluded cancelled/);
    assert.match(
      evaluate([...green, filtered(file, null, { ...older, status: 'in_progress' })]).problems[0],
      /is in_progress/,
    );
    const fixed = [filtered(file, 'failure', older), filtered(file, 'success', { head_sha: 'parent' })];
    assert.equal(evaluate([...green, ...fixed]).ok, true, file);
    // Commit order decides, not when the run was created: a re-run of an old commit keeps its date.
    const lateRerun = [
      filtered(file, 'failure', { head_sha: 'parent', created_at: '2026-12-01T00:00:00Z' }),
      filtered(file, 'success', { head_sha: 'grandparent', created_at: '2026-12-09T00:00:00Z' }),
    ];
    assert.equal(evaluate([...green, ...lateRerun]).ok, false, file);
    // A run for a commit after the tag says nothing about it.
    assert.equal(evaluate([...green, filtered(file, 'failure', { head_sha: 'newer' })]).ok, true, file);
    const byHand = filtered(file, 'success', { event: 'workflow_dispatch', created_at: '2026-12-05T00:00:00Z' });
    assert.equal(evaluate([...green, filtered(file, 'failure'), byHand]).ok, true, file);
  }
});
