import fs from 'node:fs';
import path from 'node:path';

import { fileKey } from './file-key.js';
import { runGit } from './git.js';
import { snapshotListing } from './probe-snapshot.js';
import { toPosixPath } from './posix-path.js';
import type { GitEntries, GitEntrySource } from '../types/git-entry-source.js';

interface RepositoryInventory {
  entries: string[];
  links: string[];
  directoryCases: ReadonlyMap<string, string | null>;
}

const gitLocationOverrides = [
  'GIT_DIR',
  'GIT_WORK_TREE',
  'GIT_COMMON_DIR',
  'GIT_INDEX_FILE',
  'GIT_PREFIX',
  'GIT_CEILING_DIRECTORIES',
  'GIT_IMPLICIT_WORK_TREE',
];

const symbolicLinkMode = '120000';

const listingOverrides = [
  ...gitLocationOverrides,
  'GIT_LITERAL_PATHSPECS',
  'GIT_GLOB_PATHSPECS',
  'GIT_NOGLOB_PATHSPECS',
  'GIT_ICASE_PATHSPECS',
];

function listingOverridden(): boolean {
  return listingOverrides.some((name) => process.env[name] !== undefined);
}

// `-s -v` gives each tracked entry its mode and tags untracked ones `? `.
function listWorkingTree(directory: string) {
  return snapshotListing(
    path.resolve(directory),
    () =>
      runGit(directory, ['ls-files', '-s', '-v', '--cached', '--others', '--exclude-standard', '-z', '--', '.'], {
        maxBuffer: 128 * 1024 * 1024,
      }),
    (listing) => listing.ok && !listingOverridden(),
  );
}

// The paths of a listWorkingTree output, and which of them Git records as symbolic links. A checkout without
// symlink support, such as Windows with core.symlinks=false, writes a link as a small text file holding its target,
// so the recorded mode is what keeps it out of the scan just as a real link is.
function workingTreeEntries(stdout: string): { entries: string[]; links: string[] } {
  const entries: string[] = [];
  const links: string[] = [];
  for (const record of stdout.split('\0')) {
    if (!record) continue;
    if (record.startsWith('? ')) {
      entries.push(record.slice(2));
      continue;
    }
    // Tracked: "<tag> <mode> <object> <stage>\t<path>".
    const separator = record.indexOf('\t');
    if (separator < 0) continue;
    const name = record.slice(separator + 1);
    entries.push(name);
    if (record.slice(2, 2 + symbolicLinkMode.length) === symbolicLinkMode) links.push(name);
  }
  return { entries, links };
}

// The on-disk spelling of a directory, or undefined when it resolves elsewhere through a link, which keeps its own
// per-directory listing. A Windows path typed in another case, such as a lower-case drive letter, is the same folder.
function canonicalDirectory(directory: string): string | undefined {
  try {
    const canonical = fs.realpathSync.native(directory);
    return fileKey(canonical) === fileKey(directory) ? canonical : undefined;
  } catch {
    // The usual directory-scoped Git call should decide how to handle this path.
  }
}

function repositoryCandidate(directory: string): string | undefined {
  try {
    const device = fs.statSync(directory).dev;
    for (let folder = directory; ; folder = path.dirname(folder)) {
      if (fs.statSync(folder).dev !== device) return;
      const marker = fs.lstatSync(path.join(folder, '.git'), { throwIfNoEntry: false });
      if (marker) return marker.isDirectory() || marker.isFile() ? folder : undefined;
      if (folder === path.dirname(folder)) return;
    }
  } catch {
    // The usual directory-scoped Git call should decide how to handle this path.
  }
}

// macOS filesystem names can be NFD where Git records NFC, so the key ignores both form and case.
function foldedPrefix(prefix: string): string {
  return prefix.normalize('NFC').toUpperCase();
}

function directoryCases(entries: readonly string[]): Map<string, string | null> {
  const cases = new Map<string, string | null>();
  let previous = '';
  for (const entry of entries) {
    for (let separator = entry.lastIndexOf('/'); separator >= 0; separator = entry.lastIndexOf('/', separator - 1)) {
      const prefix = entry.slice(0, separator + 1);
      // The sorted entries sharing a directory prefix are contiguous.
      if (previous.startsWith(prefix)) break;
      const folded = foldedPrefix(prefix);
      cases.set(folded, cases.has(folded) ? null : prefix);
    }
    previous = entry;
  }
  return cases;
}

function repositoryEntries(root: string, scope: string): RepositoryInventory | undefined {
  const top = runGit(scope, ['rev-parse', '--show-toplevel']);
  if (top.status !== 0 || path.normalize(top.stdout.replace(/\r?\n$/, '')) !== root) return;
  const result = listWorkingTree(scope);
  // A warning can mean one directory was unreadable. Keep the original per-directory behavior.
  if (result.status === 0 && !result.stderr && (!result.stdout || result.stdout.endsWith('\0'))) {
    const byName = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
    const { entries, links } = workingTreeEntries(result.stdout);
    entries.sort(byName);
    links.sort(byName);
    return { entries, links, directoryCases: directoryCases(entries) };
  }
}

function entriesUnder(entries: readonly string[], prefix: string): string[] {
  let first = 0;
  let end = entries.length;
  while (first < end) {
    const middle = first + Math.floor((end - first) / 2);
    if (entries[middle] < prefix) first = middle + 1;
    else end = middle;
  }
  const matches: string[] = [];
  while (entries[first]?.startsWith(prefix)) matches.push(entries[first++].slice(prefix.length));
  return matches;
}

// The raw Git listing is shared only during one discovery. Package-specific excludes, symlink
// checks and nested repository handling still happen after each package's entries are selected.
function workspaceGitEntries(workspace: string): GitEntrySource {
  const scope = path.resolve(workspace);
  const repositories = new Map<string, RepositoryInventory | undefined>();
  return (absolute) => {
    if (gitLocationOverrides.some((name) => process.env[name] !== undefined)) return;
    const directory = canonicalDirectory(path.resolve(absolute));
    if (!directory) return;
    const root = repositoryCandidate(directory);
    if (!root) return;
    const relative = path.relative(root, scope);
    const scopeInRepository = !path.isAbsolute(relative) && relative !== '..' && !relative.startsWith('..' + path.sep);
    const listingRoot = scopeInRepository ? scope : root;
    const underListingRoot = path.relative(listingRoot, directory);
    if (path.isAbsolute(underListingRoot) || underListingRoot === '..' || underListingRoot.startsWith('..' + path.sep))
      return;
    if (!repositories.has(root)) repositories.set(root, repositoryEntries(root, listingRoot));
    const inventory = repositories.get(root);
    if (!inventory) return;
    if (!underListingRoot) return { entries: inventory.entries, links: new Set(inventory.links) };
    const prefix = toPosixPath(underListingRoot) + '/';
    const foundCase = inventory.directoryCases.get(foldedPrefix(prefix));
    // Git may spell a directory differently: old casing after a case-only rename, or another Unicode form.
    if (foundCase !== undefined && foundCase !== prefix) return;
    return { entries: entriesUnder(inventory.entries, prefix), links: new Set(entriesUnder(inventory.links, prefix)) };
  };
}

function parsedWorkingTree(stdout: string): GitEntries {
  const { entries, links } = workingTreeEntries(stdout);
  return { entries, links: new Set(links) };
}

// Tracked and untracked, not ignored, files under a directory without the ones Git records as symbolic links, or
// undefined when Git cannot list the directory.
function listNonLinkFiles(directory: string): string[] | undefined {
  const result = listWorkingTree(directory);
  if (result.status !== 0) return;
  const { entries, links } = parsedWorkingTree(result.stdout);
  return entries.filter((entry) => !links.has(entry));
}

export { listNonLinkFiles, listWorkingTree, parsedWorkingTree, workspaceGitEntries };
