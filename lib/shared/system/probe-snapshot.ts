// One source check lists the same tree several times: markup detection before the programs, then the left-out
// JavaScript and standalone sweeps after them. Within that check each path is probed once. A later check, a watch
// rescan or a rescan after applying fixes runs outside the snapshot and probes the disk again.
import { AsyncLocalStorage } from 'node:async_hooks';
import fs from 'node:fs';
import path from 'node:path';
import type { GitResult } from './git.js';

interface ProbeSnapshot {
  stats: Map<string, fs.Stats | undefined>;
  exists: Map<string, boolean>;
  siblings: Map<string, ReadonlySet<string>>;
  entries: Map<string, fs.Dirent[]>;
  listings: Map<string, GitResult>;
  realpaths: Map<string, string | Error>;
  roots: Map<string, string>;
}

const snapshots = new AsyncLocalStorage<ProbeSnapshot>();

function withProbeSnapshot<Result>(check: () => Result): Result {
  return snapshots.run(
    {
      stats: new Map(),
      exists: new Map(),
      siblings: new Map(),
      entries: new Map(),
      listings: new Map(),
      realpaths: new Map(),
      roots: new Map(),
    },
    check,
  );
}

function withoutProbeSnapshot<Result>(run: () => Result): Result {
  return snapshots.exit(run);
}

/** `fs.lstatSync` without throwing for a missing entry. Other errors are not remembered. */
function snapshotLstat(file: string): fs.Stats | undefined {
  const snapshot = snapshots.getStore();
  if (snapshot?.stats.has(file)) return snapshot.stats.get(file);
  const stat = fs.lstatSync(file, { throwIfNoEntry: false });
  snapshot?.stats.set(file, stat);
  return stat;
}

function snapshotExists(file: string): boolean {
  const snapshot = snapshots.getStore();
  const known = snapshot?.exists.get(file);
  if (known !== undefined) return known;
  const exists = fs.existsSync(file);
  snapshot?.exists.set(file, exists);
  return exists;
}

/** The answer of `read` for `directory`, which the caller may modify. */
function snapshotSiblings(directory: string, read: (directory: string) => Set<string>): Set<string> {
  const snapshot = snapshots.getStore();
  const known = snapshot?.siblings.get(directory);
  if (known) return new Set(known);
  const names = read(directory);
  snapshot?.siblings.set(directory, new Set(names));
  return names;
}

/** `fs.readdirSync` with file types. A failed read throws and is not remembered. */
function snapshotEntries(directory: string): fs.Dirent[] {
  const snapshot = snapshots.getStore();
  const known = snapshot?.entries.get(directory);
  if (known) return known;
  const entries = fs.readdirSync(directory, { withFileTypes: true });
  snapshot?.entries.set(directory, entries);
  return entries;
}

/** A Git listing `list` made earlier in this check, or a new one that is remembered when `complete` accepts it. */
function snapshotListing(key: string, list: () => GitResult, complete: (listing: GitResult) => boolean): GitResult {
  const snapshot = snapshots.getStore();
  const known = snapshot?.listings.get(key);
  if (known) return known;
  const listing = list();
  if (snapshot && complete(listing)) snapshot.listings.set(key, listing);
  return listing;
}

const lastingRealpathErrors = new Set(['ENOENT', 'ENOTDIR', 'ELOOP']);

/**
 * `fs.realpathSync.native` for an absolute path. A missing path throws the same error again; other errors, such as
 * running out of file handles, are not remembered.
 */
function snapshotRealpath(file: string): string {
  const snapshot = snapshots.getStore();
  if (!snapshot || !path.isAbsolute(file)) return fs.realpathSync.native(file);
  const key = file;
  const known = snapshot.realpaths.get(key);
  if (known instanceof Error) throw known;
  if (known !== undefined) return known;
  try {
    const real = fs.realpathSync.native(file);
    snapshot.realpaths.set(key, real);
    return real;
  } catch (error) {
    const code: unknown = error instanceof Error && 'code' in error ? error.code : undefined;
    if (error instanceof Error && typeof code === 'string' && lastingRealpathErrors.has(code))
      snapshot.realpaths.set(key, error);
    throw error;
  }
}

/** The project root `find` gives for `start` earlier in this check, or its new answer. */
function snapshotRoot(start: string, find: () => string): string {
  const snapshot = snapshots.getStore();
  if (!snapshot) return find();
  const key = path.resolve(start);
  const known = snapshot.roots.get(key);
  if (known !== undefined) return known;
  const root = find();
  snapshot.roots.set(key, root);
  return root;
}

export {
  snapshotEntries,
  snapshotExists,
  snapshotListing,
  snapshotLstat,
  snapshotRealpath,
  snapshotRoot,
  snapshotSiblings,
  withProbeSnapshot,
  withoutProbeSnapshot,
};
