import fs from 'node:fs';
import path from 'node:path';

import { fileKey } from './file-key.js';
import { isRecord } from './is-record.js';
import { runGit, type GitResult } from './git.js';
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

type WorkingTreeListing = { directory: string; stdout: string };
type LaunchInventory = { listing?: WorkingTreeListing };
let launchInventory: LaunchInventory | undefined;

const workingTreeHandoffVariable = 'LOADWISE_INTERNAL_WORKING_TREE_HANDOFF';
const workingTreeListingKind = 'loadwise:working-tree-listing';
const workingTreeReadyKind = 'loadwise:working-tree-ready';
const handoffCommands = new Set(['perf', 'rel', 'maint', 'a11y']);
let handedWorkingTree: WorkingTreeListing | undefined;

// Only the synchronous launch may share a preflight listing. A later checker needs a fresh snapshot.
export function withSharedWorkingTree<Result>(launch: (gitEntries: GitEntrySource) => Result): Result {
  const previous = launchInventory;
  const inventory: LaunchInventory = {};
  launchInventory = inventory;
  try {
    return launch((directory) => {
      if (launchInventory !== inventory) return;
      const listing = preflightWorkingTree(directory);
      if (listing === undefined) return;
      const { entries, links, complete } = workingTreeEntries(listing);
      if (complete) return { entries, links: new Set(links) };
    });
  } finally {
    launchInventory = previous;
  }
}

function listingOverridden(): boolean {
  return listingOverrides.some((name) => process.env[name] !== undefined);
}

function ipcConnected(): boolean {
  return Boolean(process.send && process.connected);
}

function cleanListing(stdout: string): boolean {
  if (stdout && !stdout.endsWith('\0')) return false;
  return workingTreeEntries(stdout).complete;
}

function rememberLaunchListing(directory: string, result: GitResult): void {
  if (!launchInventory) return;
  const complete = result.ok && !result.stderr && (!result.stdout || result.stdout.endsWith('\0'));
  launchInventory.listing =
    complete && !listingOverridden() ? { directory: path.resolve(directory), stdout: result.stdout } : undefined;
}

function handedWorkingTreeResult(directory: string): GitResult | undefined {
  const handed = handedWorkingTree;
  // A subsequent listing can be a post-edit rescan, even in the same child.
  handedWorkingTree = undefined;
  if (!handed || handed.directory !== path.resolve(directory) || listingOverridden()) return;
  return { ok: true, status: 0, stdout: handed.stdout, stderr: '', notFound: false };
}

// Copy the in-process preflight listing for this launch only. Callers must not keep it past that launch.
export function peekLaunchWorkingTree(): WorkingTreeListing | undefined {
  const listing = launchInventory?.listing;
  if (!listing || listingOverridden()) return;
  return listing;
}

export function shareableWorkingTree(
  command: string | undefined,
  cwd: string,
  listing: WorkingTreeListing | undefined,
): listing is WorkingTreeListing {
  return Boolean(
    listing &&
    handoffCommands.has(command ?? '') &&
    listing.directory === path.resolve(cwd) &&
    !listingOverridden() &&
    cleanListing(listing.stdout),
  );
}

export function rememberHandedWorkingTree(directory: string, stdout: string): boolean {
  handedWorkingTree = undefined;
  if (listingOverridden() || path.resolve(directory) !== process.cwd() || !cleanListing(stdout)) return false;
  handedWorkingTree = { directory: path.resolve(directory), stdout };
  return true;
}

export function clearHandedWorkingTree(): void {
  handedWorkingTree = undefined;
}

function receiveWorkingTreeListing(message: unknown): void {
  if (!ipcConnected() || process.env[workingTreeHandoffVariable] !== '1') return;
  if (!isRecord(message) || message.kind !== workingTreeListingKind) return;
  const { directory, stdout } = message;
  if (typeof directory !== 'string' || typeof stdout !== 'string') return;
  rememberHandedWorkingTree(directory, stdout);
}

// Wait only for a marked parent check. A broken or absent channel falls back to Git.
const handoffWaitMs = 2000;

export async function acceptWorkingTreeHandoff(): Promise<void> {
  if (process.env[workingTreeHandoffVariable] !== '1' || !ipcConnected()) return;
  if (!handoffCommands.has(process.argv[2] ?? '')) return;
  await new Promise<void>((resolve) => {
    const timeout = setTimeout(finish, handoffWaitMs);
    function finish(): void {
      clearTimeout(timeout);
      process.off('message', receive);
      process.off('disconnect', finish);
      delete process.env[workingTreeHandoffVariable];
      resolve();
    }
    function receive(message: unknown): void {
      if (!isRecord(message) || message.kind !== workingTreeListingKind) return;
      receiveWorkingTreeListing(message);
      finish();
    }
    process.on('message', receive);
    process.once('disconnect', finish);
    process.send?.({ kind: workingTreeReadyKind }, (error: Error | null) => {
      if (error) finish();
    });
  });
}

// The preflight's `-- .` covers exactly this directory. The cache requests the repository top level.
export function preflightWorkingTree(directory: string): string | undefined {
  const listing = launchInventory?.listing;
  if (listing && listing.directory === path.resolve(directory) && !listingOverridden()) return listing.stdout;
}

// `-s -v` gives each tracked entry its mode and tags untracked ones `? `.
function listWorkingTree(directory: string) {
  const result = snapshotListing(
    path.resolve(directory),
    () =>
      handedWorkingTreeResult(directory) ??
      runGit(directory, ['ls-files', '-s', '-v', '--cached', '--others', '--exclude-standard', '-z', '--', '.'], {
        maxBuffer: 128 * 1024 * 1024,
      }),
    (listing) => listing.ok && !listingOverridden(),
  );
  rememberLaunchListing(directory, result);
  return result;
}

// The paths of a listWorkingTree output, and which of them Git records as symbolic links. A checkout without
// symlink support, such as Windows with core.symlinks=false, writes a link as a small text file holding its target,
// so the recorded mode is what keeps it out of the scan just as a real link is.
function workingTreeEntries(stdout: string) {
  const entries: string[] = [];
  const links: string[] = [];
  let complete = true;
  for (const record of stdout.split('\0')) {
    if (!record) continue;
    if (record.startsWith('? ')) {
      if (record.length === 2) complete = false;
      entries.push(record.slice(2));
      continue;
    }
    // Tracked: "<tag> <mode> <object> <stage>\t<path>".
    const separator = record.indexOf('\t');
    if (record[1] !== ' ' || separator < 0 || separator === record.length - 1) complete = false;
    if (separator < 0) continue;
    const name = record.slice(separator + 1);
    entries.push(name);
    if (record.slice(2, 2 + symbolicLinkMode.length) === symbolicLinkMode) links.push(name);
  }
  return { entries, links, complete };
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

export {
  listNonLinkFiles,
  listWorkingTree,
  parsedWorkingTree,
  workingTreeHandoffVariable,
  workingTreeListingKind,
  workingTreeReadyKind,
  workspaceGitEntries,
};
