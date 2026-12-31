// The TypeScript merge-base lookup. What `--changed-since` and `--staged` compare and refuse to run is covered by the
// Go tests of engine/internal/changes.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { mergeBaseSince } from '../../lib/shared/system/git-merge-base.js';
import { tempDirectory } from './temp-project.js';

function git(root: string, ...args: string[]): void {
  execFileSync('git', ['-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', ...args], {
    cwd: root,
    stdio: 'ignore',
    windowsHide: true,
  });
}

test('merge-base resolution preserves whitespace at the end of a repository name', (context) => {
  // A nonbreaking space is a valid final character on Windows too.
  const name = 'workspace\u00a0';
  const root = path.join(tempDirectory(context), name);
  fs.mkdirSync(root);
  git(root, 'init', '-q');
  git(root, 'commit', '--allow-empty', '-qm', 'base');
  assert.equal(path.basename(mergeBaseSince('HEAD', root).top), name);
});
