import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { gitExecutable } from '../lib/shared/system/git.js';
import type { RecallCase } from './score-recall.js';

const GIT_TIMEOUT_MS = 10 * 60 * 1000;

// Resolved through the shared lookup, which skips PATH folders inside the project, instead of leaving it to spawn.
function gitProgram(directory: string): string {
  const executable = gitExecutable(directory);
  if (executable === undefined) throw new Error('git was not found');
  return executable;
}

// owner/repo of a GitHub-style URL, lower-cased; null when the URL has no such tail.
export function repoSlug(url: string): string | null {
  const text = url.trim().replaceAll('\\', '/');
  const trimmed = text.endsWith('/') ? text.slice(0, -1) : text;
  const separator = trimmed.lastIndexOf('/');
  const repo = trimmed.slice(separator + 1);
  if (separator < 0 || repo === '' || repo.includes(':')) return null;
  let ownerStart = separator;
  while (ownerStart > 0 && trimmed[ownerStart - 1] !== '/' && trimmed[ownerStart - 1] !== ':') ownerStart--;
  if (ownerStart === separator) return null;
  const name = repo.length > '.git'.length && repo.endsWith('.git') ? repo.slice(0, -'.git'.length) : repo;
  return `${trimmed.slice(ownerStart, separator)}/${name}`.toLowerCase();
}

// Advisory repos are arbitrary, so the directory carries the owner: two owners can publish the same repo name.
export function cloneDirectoryName(url: string): string {
  const slug = repoSlug(url);
  if (!slug) throw new Error(`cannot derive a clone directory from url ${url}`);
  return slug.replace('/', '__');
}

// The pilot clones live under their bare repo name; reuse one only when it really is that repository.
export function chooseCloneDirectory(
  miningDirectory: string,
  recallCase: Pick<RecallCase, 'repo' | 'url'>,
  legacyOriginUrl: string | undefined,
): string {
  const expected = repoSlug(recallCase.url);
  if (expected && legacyOriginUrl !== undefined && repoSlug(legacyOriginUrl) === expected)
    return path.join(miningDirectory, recallCase.repo);
  return path.join(miningDirectory, cloneDirectoryName(recallCase.url));
}

export function verifyCloneOrigin(url: string, origin: string | undefined): void {
  const expected = repoSlug(url);
  const actual = origin && repoSlug(origin);
  if (!expected || !actual) throw new Error('Could not verify the cached recall repository origin.');
  if (actual !== expected) throw new Error(`Cached recall checkout for ${expected} belongs to a different repository.`);
}

export function git(cwd: string, args: readonly string[], timeout = GIT_TIMEOUT_MS): string {
  return execFileSync(gitProgram(cwd), ['-C', cwd, ...args], {
    encoding: 'utf8',
    timeout,
    windowsHide: true,
    stdio: ['ignore', 'pipe', 'pipe'],
  });
}

export function gitObjectExists(clone: string, objectName: string): boolean {
  return (
    spawnSync(gitProgram(clone), ['-C', clone, 'cat-file', '-e', objectName], {
      timeout: GIT_TIMEOUT_MS,
      windowsHide: true,
    }).status === 0
  );
}

function remoteUrl(clone: string): string | undefined {
  const run = spawnSync(gitProgram(clone), ['-C', clone, 'remote', 'get-url', 'origin'], {
    encoding: 'utf8',
    timeout: GIT_TIMEOUT_MS,
    windowsHide: true,
  });
  return run.status === 0 ? run.stdout.trim() : undefined;
}

function publishClone(staging: string, clone: string, url: string): string {
  try {
    fs.renameSync(staging, clone);
  } catch (error) {
    if (!fs.existsSync(clone)) {
      fs.rmSync(staging, { recursive: true, force: true });
      throw error;
    }
    fs.rmSync(staging, { recursive: true, force: true });
    verifyCloneOrigin(url, remoteUrl(clone));
  }
  return clone;
}

// Clones are blobless and checked out on demand; a failed clone throws a message naming the repository.
export function ensureClone(miningDirectory: string, recallCase: RecallCase): string {
  const legacyClone = path.join(miningDirectory, recallCase.repo);
  const legacyOrigin = fs.existsSync(legacyClone) ? remoteUrl(legacyClone) : undefined;
  const clone = chooseCloneDirectory(miningDirectory, recallCase, legacyOrigin);
  if (fs.existsSync(clone)) {
    verifyCloneOrigin(recallCase.url, clone === legacyClone ? legacyOrigin : remoteUrl(clone));
    return clone;
  }
  fs.mkdirSync(miningDirectory, { recursive: true });
  // Cloned into a directory this call owns and published by rename, so a concurrent run that loses the race removes
  // only its own copy and never the winner's clone.
  const staging = fs.mkdtempSync(path.join(miningDirectory, '.clone-'));
  const run = spawnSync(
    gitProgram(miningDirectory),
    ['-c', 'core.longpaths=true', 'clone', '-q', '--filter=blob:none', '--no-checkout', recallCase.url, staging],
    {
      encoding: 'utf8',
      timeout: GIT_TIMEOUT_MS * 3,
      windowsHide: true,
      env: { ...process.env, GIT_TERMINAL_PROMPT: '0' },
    },
  );
  if (run.status === 0) return publishClone(staging, clone, recallCase.url);
  fs.rmSync(staging, { recursive: true, force: true });
  const reason = run.error ? run.error.message : run.stderr;
  throw new Error(`could not clone ${recallCase.url}: ${String(reason).slice(0, 300)}`);
}

// The whole commit is checked out: a monorepo package resolves its ORM client, repositories and shared helpers from
// sibling workspace packages, and a checkout limited to the scanned package hides them and drops findings.
// The first checkout of a blobless clone downloads every file of the commit, as long as a clone.
// Long paths let Windows check out monorepo files nested past 260 characters, such as cal.com's migrations.
// An interrupted earlier run leaves the worktree registered (sometimes locked) or its directory behind, and git then
// refuses to add the same path again, so the target is cleared first.
export function addWorktree(clone: string, worktree: string, commit: string): void {
  removeWorktree(clone, worktree);
  git(clone, ['-c', 'core.longpaths=true', 'worktree', 'add', '-q', '--detach', worktree, commit], GIT_TIMEOUT_MS * 3);
}

// Throws unless target is strictly below owner, so cleanup can never remove the owner or anything outside it.
// A scan directory may be the worktree itself (allowSame), but a cleanup target never may be its owner.
export function assertStrictlyInside(owner: string, target: string, allowSame = false): void {
  const relative = path.relative(path.resolve(owner), path.resolve(target));
  if ((relative === '' && !allowSame) || relative.startsWith('..') || path.isAbsolute(relative))
    throw new Error(`refusing to touch ${target}: it is not inside ${owner}`);
}

// A file still held open on Windows must not abort the whole run; the next group uses its own directory.
// A locked registration survives both prune and remove, so it is unlocked first (a no-op when it is not locked).
export function removeWorktree(clone: string, worktree: string): void {
  spawnSync(gitProgram(clone), ['-C', clone, 'worktree', 'unlock', worktree], {
    timeout: GIT_TIMEOUT_MS,
    windowsHide: true,
  });
  spawnSync(gitProgram(clone), ['-C', clone, 'worktree', 'prune'], { timeout: GIT_TIMEOUT_MS, windowsHide: true });
  spawnSync(gitProgram(clone), ['-C', clone, '-c', 'core.longpaths=true', 'worktree', 'remove', '--force', worktree], {
    timeout: GIT_TIMEOUT_MS,
    windowsHide: true,
  });
  try {
    fs.rmSync(worktree, { recursive: true, force: true, maxRetries: 5, retryDelay: 1000 });
  } catch (error) {
    process.stderr.write(`could not remove ${worktree}: ${error instanceof Error ? error.message : String(error)}\n`);
  }
  spawnSync(gitProgram(clone), ['-C', clone, 'worktree', 'prune'], { timeout: GIT_TIMEOUT_MS, windowsHide: true });
}
