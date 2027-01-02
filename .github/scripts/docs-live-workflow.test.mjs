import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { parse } from 'yaml';
import { workflowTestBash } from './workflow-test-bash.mjs';

const release = parse(readFileSync(new URL('../workflows/release.yml', import.meta.url), 'utf8'));
const job = release.jobs['docs-live'];
const { run } = job.steps.find((step) => step.name === 'Move the docs-live branch');

test('only a stable release moves docs-live, after the GitHub release', () => {
  assert.deepEqual(job.needs, ['github-release']);
  assert.match(job.if, /needs\.github-release\.result == 'success'/);
  assert.match(job.if, /!contains\(inputs\.release-tag \|\| github\.ref_name, '-'\)/);
});

test('docs-live follows the newest release and never goes back', (context) => {
  const root = mkdtempSync(path.join(tmpdir(), 'loadwise-docs-live-'));
  context.after(() => rmSync(root, { recursive: true, force: true }));
  const git = (directory, ...args) =>
    execFileSync(
      'git',
      [
        '-c',
        'user.name=t',
        '-c',
        'user.email=t@example.com',
        '-c',
        'commit.gpgsign=false',
        '-c',
        'tag.gpgsign=false',
        ...args,
      ],
      { cwd: path.join(root, directory), encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] },
    ).trim();
  git('', 'init', '--quiet', '--bare', 'origin.git');
  git('', 'init', '--quiet', '--initial-branch=main', 'source');
  git('source', 'remote', 'add', 'origin', '../origin.git');
  const commits = {};
  for (const tag of ['v0.9.0', 'v0.10.0', 'v0.11.0-rc.1', 'v0.11.0']) {
    git('source', 'commit', '--quiet', '--allow-empty', '-m', tag);
    git('source', 'tag', tag);
    commits[tag] = git('source', 'rev-parse', 'HEAD');
  }
  git('source', 'push', '--quiet', '--tags', 'origin', 'main');
  const live = () => git('origin.git', 'rev-parse', 'refs/heads/docs-live');
  let checkouts = 0;
  const publish = (tag) => {
    checkouts += 1;
    const checkout = `checkout-${checkouts}`;
    git('', 'clone', '--quiet', 'origin.git', checkout);
    git(checkout, 'checkout', '--quiet', commits[tag]);
    const script = path.join(root, 'move.sh');
    writeFileSync(script, `gh() { :; }\n${run}`);
    execFileSync(workflowTestBash(), ['-e', '-o', 'pipefail', '../move.sh'], {
      cwd: path.join(root, checkout),
      env: { ...process.env, RELEASE_TAG: tag },
      stdio: 'pipe',
    });
  };

  publish('v0.9.0');
  assert.equal(live(), commits['v0.9.0'], 'the first release creates the branch');
  publish('v0.10.0');
  assert.equal(live(), commits['v0.10.0']);
  publish('v0.9.0');
  assert.equal(live(), commits['v0.10.0'], 'a late job of an older release leaves it alone');

  git('source', 'checkout', '--quiet', '-b', 'docs-live', commits['v0.10.0']);
  git('source', 'commit', '--quiet', '--allow-empty', '-m', 'docs fix');
  git('source', 'push', '--quiet', 'origin', 'docs-live');
  const fixed = live();
  publish('v0.9.0');
  assert.equal(live(), fixed, 'a docs fix keeps the release it is based on');
  publish('v0.11.0');
  assert.equal(live(), commits['v0.11.0'], 'the next release replaces the docs fix');
});
