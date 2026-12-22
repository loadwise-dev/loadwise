import fs from 'node:fs';
import path from 'node:path';
import { isBuildOutputFolder } from './build-output.js';
import { errorCode } from './error-code.js';
import { listWorkingTree, parsedWorkingTree } from './git-inventory.js';
import { snapshotEntries, snapshotExists, snapshotLstat, snapshotSiblings } from './probe-snapshot.js';
import { noteUnreadable, recordSkippedFile } from '../reporting/coverage-notes.js';
import type { SkippedFile } from '../types.js';
import type { GitEntries, GitEntrySource } from '../types/git-entry-source.js';
import { normalizeSlashes } from './posix-path.js';

const ignoredFolders = new Set([
  '.git',
  '.hg',
  '.svn',
  'node_modules',
  '.next',
  '.nuxt',
  '.turbo',
  '.yarn',
  '.cache',
  '.worktrees',
  '.venv',
  '__pycache__',
  '.tox',
  '.pytest_cache',
]);

// Files a tool writes, which nobody edits: minified bundles, source maps and Yarn Plug'n'Play's loaders.
const generatedFile = /(?:\.min\.(?:[cm]?js|css)|\.map|(?:^|\/)\.pnp\.(?:cjs|js|loader\.mjs))$/i;

// A child can vanish after its parent was listed. Unreadable subtrees must not hide readable siblings.
export function readChildDirectory(directory: string, skippedFiles?: SkippedFile[]): fs.Dirent[] {
  try {
    return snapshotEntries(directory);
  } catch (error) {
    const code = errorCode(error);
    if (code !== 'ENOENT' && code !== 'ENOTDIR' && code !== 'EACCES' && code !== 'EPERM') throw error;
    const location = JSON.stringify(directory);
    if (skippedFiles) {
      const reason = `Could not list directory (${code})`;
      recordSkippedFile(skippedFiles, { file: directory, reason }, `${reason}: ${location}`);
    } else {
      noteUnreadable({ error, location, consequence: 'skipped this directory' });
    }
    return [];
  }
}

export function listFiles(
  root: string,
  exclude: readonly string[] = [],
  isIgnored: (file: string, subtree?: boolean) => boolean = () => false,
  gitEntries?: GitEntrySource,
  coverage?: InventoryOptions['coverage'],
): string[] {
  const files = new Set<string>();
  visitFiles(root, { exclude, isIgnored, gitEntries, coverage }, (file) => {
    files.add(file);
    return false;
  });
  return [...files].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
}

interface InventoryOptions {
  exclude?: readonly string[];
  isIgnored: (file: string, subtree?: boolean) => boolean;
  gitEntries?: GitEntrySource;
  coverage?: { skippedLink: boolean; skippedFiles?: SkippedFile[] };
}

/** Use the same Git, ignore and link checks for a presence probe, stopping at the first match. */
export function someProjectFile(
  root: string,
  matches: (file: string) => boolean,
  isIgnored: InventoryOptions['isIgnored'],
  coverage?: InventoryOptions['coverage'],
): boolean {
  return visitFiles(root, { isIgnored, coverage }, matches);
}

// Windows can list a group of siblings faster than it can open each one for
// lstat. Limit the probe since an ignored subtree can have many untracked files.
const siblingBatchSize = 256;

function regularSiblings(directory: string): Set<string> {
  const names = new Set<string>();
  try {
    const handle = fs.opendirSync(directory, { bufferSize: siblingBatchSize });
    try {
      for (let index = 0; index < siblingBatchSize; index++) {
        const entry = handle.readSync();
        if (!entry) break;
        if (entry.isFile()) names.add(entry.name);
      }
    } finally {
      handle.closeSync();
    }
  } catch {
    // Traversal can be permitted even if listing is denied. Fall back to lstat.
    names.clear();
  }
  return names;
}

function visitFiles(
  root: string,
  { exclude = [], isIgnored, gitEntries, coverage }: InventoryOptions,
  stopAt: (file: string) => boolean,
): boolean {
  const directory = path.resolve(root);
  const exclusions = new Set(exclude.map((value) => path.posix.normalize(normalizeSlashes(value)).replace(/\/$/, '')));
  const folders = new Map<string, boolean>([['.', true]]);

  function noteLink(entry: fs.Dirent | fs.Stats | undefined): void {
    if (coverage && entry?.isSymbolicLink()) coverage.skippedLink = true;
  }

  function ignoredFolder(relative: string): boolean {
    const name = path.posix.basename(relative);
    return (
      isIgnored(relative, true) ||
      ignoredFolders.has(name) ||
      isBuildOutputFolder(directory, relative) ||
      (name === 'venv' && fs.existsSync(path.join(directory, relative, 'pyvenv.cfg')))
    );
  }

  // Git can still list an indexed child after its parent directory was replaced by a symlink.
  function safeFolder(relative: string): boolean {
    const known = folders.get(relative);
    if (known !== undefined) return known;
    const visible = !ignoredFolder(relative) && !exclusions.has(relative) && safeFolder(path.posix.dirname(relative));
    const stat = visible ? snapshotLstat(path.join(directory, relative)) : undefined;
    noteLink(stat);
    const permitted = stat?.isDirectory() === true;
    folders.set(relative, permitted);
    return permitted;
  }
  function ignoredPath(relative: string, subtree = false): boolean {
    return exclusions.has(relative) || isIgnored(relative, subtree) || generatedFile.test(relative);
  }
  function addGitEntries(relative: string, { entries, links }: GitEntries): boolean {
    // A directory read in a cache-observed child records its membership and
    // timestamps, including changes to unrelated ignored files.
    const observed = process.env.LOADWISE_INTERNAL_SCAN_CACHE_TOP_LEVEL && process.send;
    const batchSiblings = process.platform === 'win32' && !observed;
    let previousParent: string | undefined;
    let siblings: Set<string> | undefined;
    for (let index = 0; index < entries.length; index++) {
      const name = entries[index];
      if (!name) continue;
      const file = path.posix.join(relative, name);
      const ignored = ignoredPath(file);
      const parent = path.posix.dirname(file);
      if ((ignored && ignoredPath(file, true)) || !safeFolder(parent)) continue;
      // A link Git records is skipped like one on disk, even where the checkout wrote it as a plain file.
      if (links.has(name)) {
        if (coverage) coverage.skippedLink = true;
        continue;
      }
      if (batchSiblings && parent !== previousParent) {
        previousParent = parent;
        const next = entries[index + 1];
        siblings =
          next && path.posix.dirname(next) === path.posix.dirname(name)
            ? snapshotSiblings(path.join(directory, parent), regularSiblings)
            : undefined;
      }
      // Keep the per-path lookup for links, directories and case mismatches.
      if (siblings?.delete(path.posix.basename(file))) {
        if (!ignored && stopAt(file)) return true;
        continue;
      }
      const absolute = path.join(directory, file);
      const stat = snapshotLstat(absolute);
      noteLink(stat);
      if (stat?.isFile() && !ignored && stopAt(file)) return true;
      if (stat?.isDirectory() && safeFolder(file) && snapshotExists(path.join(absolute, '.git')) && scan(file, true))
        return true;
    }
    return false;
  }
  function scan(relative: string, probeGit: boolean): boolean {
    const absolute = path.join(directory, relative);
    if (probeGit) {
      const known = gitEntries?.(absolute);
      if (known) return addGitEntries(relative, known);
      const result = listWorkingTree(absolute);
      if (result.status === 0) return addGitEntries(relative, parsedWorkingTree(result.stdout));
      const spawnCode = result.error && 'code' in result.error ? result.error.code : undefined;
      if (spawnCode !== 'ENOENT' && !/not a git repository/i.test(result.stderr || '')) {
        throw result.error || new Error('Cannot inventory Git working tree ' + absolute + ': ' + result.stderr.trim());
      }
    }
    const entries = relative === '.' ? snapshotEntries(absolute) : readChildDirectory(absolute, coverage?.skippedFiles);
    for (const entry of entries) {
      const file = path.posix.join(relative, entry.name);
      if (ignoredPath(file, entry.isDirectory())) continue;
      if (entry.isSymbolicLink() && !ignoredFolder(file)) noteLink(entry);
      if (entry.isFile() && stopAt(file)) return true;
      if (entry.isDirectory() && !ignoredFolder(file)) {
        if (scan(file, snapshotExists(path.join(directory, file, '.git')))) return true;
      }
    }
    return false;
  }
  return !exclusions.has('.') && scan('.', true);
}
