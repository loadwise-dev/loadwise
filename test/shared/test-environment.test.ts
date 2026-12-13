import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { eventDeadlineMilliseconds, eventDeadlineScaleVariable } from './event-deadline.js';
import { tempDirectory, tempProject, temporaryRoot } from './temp-project.js';
import { nodeModulesAncestor, nodeModulesAncestorMessage, strictTestEnvironmentVariable } from './test-environment.js';

function git(cwd: string, args: readonly string[]) {
  const result = spawnSync('git', args, { cwd, encoding: 'utf8', windowsHide: true });
  assert.equal(result.status, 0, result.stderr);
  return result.stdout;
}

test('test Git reads only the repository and command-line config', (context) => {
  const root = tempProject(context, { 'notes.txt': 'one\n' });
  git(root, ['init', '-q']);
  const origins = git(root, ['-c', 'example.flag=1', 'config', '--show-origin', '--list'])
    .split('\n')
    .filter(Boolean)
    .map((line) => line.split('\t')[0]);
  assert.ok(origins.length > 0);
  assert.deepEqual(
    [...new Set(origins)].filter((origin) => origin !== 'command line:' && origin !== 'file:.git/config'),
    [],
  );
});

test('test Git commits without a configured identity or signing key', (context) => {
  const root = tempProject(context, { 'notes.txt': 'one\n' });
  git(root, ['init', '-q']);
  git(root, ['add', '.']);
  git(root, ['commit', '-q', '-m', 'Fixture']);
  assert.match(git(root, ['log', '-1', '--format=%ae %G?']), /^test@example\.test N$/m);
});

test('nodeModulesAncestor finds node_modules above a folder and ignores the folder itself', (context) => {
  const base = fs.realpathSync(tempDirectory(context, 'loadwise-ancestor-'));
  const project = path.join(base, 'outer', 'project');
  fs.mkdirSync(path.join(project, 'node_modules'), { recursive: true });
  const found = nodeModulesAncestor(project);
  assert.ok(found === undefined || !found.startsWith(project), 'the folder itself is not its own ancestor');
  fs.mkdirSync(path.join(base, 'outer', 'node_modules'));
  assert.equal(nodeModulesAncestor(project), path.join(base, 'outer'));
});

// The skip reason shows in every run's report; LOADWISE_STRICT_TEST_ENV=1 turns it into a failure.
test('test projects resolve no packages from a node_modules folder above them', (context) => {
  const root = temporaryRoot();
  const ancestor = nodeModulesAncestor(root);
  if (ancestor === undefined) return;
  const message = nodeModulesAncestorMessage(root, ancestor);
  if (process.env[strictTestEnvironmentVariable] !== '1') return context.skip(message);
  assert.fail(message);
});

test('event deadlines are generous and scale for slow machines', () => {
  assert.equal(eventDeadlineMilliseconds({}), 120_000);
  assert.equal(eventDeadlineMilliseconds({ [eventDeadlineScaleVariable]: '2.5' }), 300_000);
  assert.throws(() => eventDeadlineMilliseconds({ [eventDeadlineScaleVariable]: '0' }), /positive number/);
});
