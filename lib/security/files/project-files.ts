// Lists tracked files in Git, plus nonignored untracked files when a changed-file scan requests them.
// Outside Git, the directory walk never opens .env files.
import fs from 'node:fs';
import path from 'node:path';
import { isBuildOutputFolder } from '../../shared/system/build-output.js';
import { errorCode } from '../../shared/system/error-code.js';
import { runGit } from '../../shared/system/git.js';
import { nativeRealpaths } from '../../shared/system/parallel-realpath.js';
import { parsedWorkingTree } from '../../shared/system/git-inventory.js';
import { relativePosix } from '../../shared/system/posix-path.js';
import type { GitResult } from '../../shared/system/git.js';
import type { PathPredicate, ProjectFiles } from '../types/project-files.js';

const skippedDirectories = new Set(['.git', '.next', '.nuxt', '.turbo', '.venv', 'node_modules']);
const gitListBuffer = 1 << 28;
const gitTimeoutMs = 60_000;
const maxGitExclusionBytes = 16 * 1024;

function git(directory: string, args: readonly string[]) {
  return runGit(directory, args, { maxBuffer: gitListBuffer, timeoutMs: gitTimeoutMs });
}

function splitNames(directory: string, run: GitResult) {
  return run.stdout
    .split('\0')
    .filter(Boolean)
    .map((name) => path.resolve(directory, name));
}

// Paths are listed relative to `directory`, so they stay in the spelling the caller used for it. Files Git records
// as symbolic links are left out, as the scan skips links on disk, even where the checkout wrote them as plain files.
function gitFiles(directory: string, pathspec: string, includeUntracked: boolean) {
  const untracked = includeUntracked ? ['--others', '--exclude-standard'] : [];
  const run = git(directory, ['ls-files', '-s', '-v', '-z', '--cached', ...untracked, '--', pathspec]);
  if (run.status !== 0) return undefined;
  const { entries, links } = parsedWorkingTree(run.stdout);
  return entries.filter((name) => !links.has(name)).map((name) => path.resolve(directory, name));
}

// The git top-level when it is a different folder than `root`, spelled relative to `root`.
function enclosingTopLevel(root: string) {
  const run = git(root, ['rev-parse', '--show-cdup']);
  const upward = run.status === 0 ? run.stdout.trim() : '';
  return upward ? path.resolve(root, upward) : undefined;
}

function isSkippedFolder(root: string, relativeFolder: string) {
  return skippedDirectories.has(path.posix.basename(relativeFolder)) || isBuildOutputFolder(root, relativeFolder);
}

function walk(root: string, directory: string, files: string[], isIgnored?: PathPredicate) {
  let entries: fs.Dirent[];
  try {
    entries = fs.readdirSync(directory, { withFileTypes: true });
  } catch {
    return files;
  }
  for (const entry of entries) {
    const absolute = path.join(directory, entry.name);
    if (entry.isDirectory()) {
      if (!isIgnored?.(absolute, true) && !isSkippedFolder(root, relativePosix(root, absolute)))
        walk(root, absolute, files, isIgnored);
    } else if (entry.isFile() && !isIgnored?.(absolute) && !isEnvFileName(entry.name)) files.push(absolute);
  }
  return files;
}

function isEnvFileName(name: string) {
  return /^\.env(?:\..+)?$/i.test(name);
}

// The first skipped folder holding the file; the file's own name is not a folder.
function skippedParent(root: string, absolute: string): string | undefined {
  const segments = path.relative(root, absolute).split(path.sep).slice(0, -1);
  let relative = '';
  for (const segment of segments) {
    relative = relative ? relative + '/' + segment : segment;
    if (isSkippedFolder(root, relative)) return path.join(root, relative);
  }
}

function isMissing(code: string | undefined): boolean {
  return code === 'ENOENT' || code === 'ENOTDIR';
}

function canonicalDirectory(directory: string): string | undefined {
  try {
    return fs.realpathSync.native(directory);
  } catch (error) {
    if (isMissing(errorCode(error))) return undefined;
    throw error;
  }
}

// The same lookup as canonicalDirectory for every parent folder at once, which Git lists by the thousand.
function canonicalParents(root: string, files: readonly string[]) {
  const parents = new Set<string>();
  for (const file of files) {
    const parent = path.dirname(file);
    if (containsDirectory(root, parent)) parents.add(parent);
  }
  const resolved = nativeRealpaths([...parents]);
  return (directory: string): string | undefined => {
    const known = resolved.get(directory);
    if (!known) return canonicalDirectory(directory);
    if ('path' in known) return known.path;
    if (isMissing(known.code)) return undefined;
    throw new Error(`Could not resolve ${directory} (${known.code ?? 'unknown error'}).`);
  };
}

function containsDirectory(root: string, directory: string): boolean {
  const relative = path.relative(root, directory);
  return relative !== '..' && !relative.startsWith('..' + path.sep) && !path.isAbsolute(relative);
}

// { files, tracked, topLevelFiles }: files are absolute; tracked says whether they come from git;
// topLevelFiles are the files directly in the git top-level above `root`, which a monorepo keeps
// its Dockerfile and compose files in.
function listProjectFiles(root: string, isIgnored?: PathPredicate, includeUntracked = false): ProjectFiles {
  const files = gitFiles(root, '.', includeUntracked);
  if (!files) return { files: walk(root, root, [], isIgnored), tracked: false, topLevelFiles: [] };
  const top = enclosingTopLevel(root);
  const topLevelFiles = top ? (gitFiles(top, ':(glob)*', includeUntracked) ?? []) : [];
  const exclusions = new Set<string>();
  const trackedDirectories = new Map<string, string | null | undefined>();
  const canonicalRoot = canonicalDirectory(root);
  const resolvedRoot = path.resolve(root);
  if (canonicalRoot) trackedDirectories.set(resolvedRoot, canonicalRoot);
  const unverifiedTrackedFiles: string[] = [];
  let unsafeTrackedDirectories = false;
  const canonicalParent = canonicalRoot ? canonicalParents(root, files) : canonicalDirectory;
  function resolveTrackedParent(parent: string): string | null | undefined {
    if (!canonicalRoot || !containsDirectory(root, parent)) return null;
    try {
      const canonical = canonicalParent(parent);
      return canonical && !containsDirectory(canonicalRoot, canonical) ? null : canonical;
    } catch {
      return null;
    }
  }
  let remainingExclusionBytes = maxGitExclusionBytes;
  function excludeFromGrep(excluded: string): boolean {
    const exclusion = ':(exclude,literal)' + relativePosix(root, excluded);
    if (exclusions.has(exclusion)) return true;
    const bytes = Buffer.byteLength(exclusion) + 3;
    if (bytes > remainingExclusionBytes) return false;
    exclusions.add(exclusion);
    remainingExclusionBytes -= bytes;
    return true;
  }
  const selectedFiles = files.filter((file) => {
    let excluded = skippedParent(root, file);
    if (!excluded && isIgnored?.(file)) {
      // Coalesce siblings when the ignore rules exclude the entire folder.
      excluded = file;
      while (excluded !== resolvedRoot) {
        const parent = path.dirname(excluded);
        if (parent === excluded || !isIgnored(parent, true)) break;
        excluded = parent;
      }
    }
    // A successful exclusion keeps this path out of grep. If the argument budget is exhausted,
    // grep can still reach it and needs the same parent check as an eligible file.
    if (excluded && excludeFromGrep(excluded)) return false;

    const parent = path.dirname(file);
    if (!trackedDirectories.has(parent)) trackedDirectories.set(parent, resolveTrackedParent(parent));
    const canonical = trackedDirectories.get(parent);
    if (canonical === null) {
      // Grep can touch unselected index paths too, but coverage concerns only eligible files.
      unsafeTrackedDirectories = true;
      if (!excluded) unverifiedTrackedFiles.push(file);
    }
    return !!canonical && !excluded;
  });
  const canonicalTop = top && canonicalDirectory(top);
  if (top && canonicalTop) trackedDirectories.set(top, canonicalTop);
  const sharedFiles =
    top && canonicalTop
      ? topLevelFiles.filter((file) => path.relative(top, path.dirname(file)) === '' && !isIgnored?.(file))
      : [];
  return {
    files: selectedFiles,
    tracked: true,
    topLevelFiles: sharedFiles,
    trackedDirectories,
    unverifiedTrackedFiles,
    unsafeTrackedDirectories,
    exclusions,
  };
}

// Tracked text files that contain one of the token formats, found by git's native search (binary
// files are skipped). Undefined outside git.
function searchTrackedText(root: string, pattern: string, exclusions: Iterable<string> = []) {
  const run = git(root, ['grep', '-I', '-l', '-z', '-E', '-e', pattern, '--', '.', ...exclusions]);
  if (run.status === 1) return new Set<string>();
  return run.status === 0 ? new Set(splitNames(root, run)) : undefined;
}

export { listProjectFiles, searchTrackedText, isEnvFileName };
