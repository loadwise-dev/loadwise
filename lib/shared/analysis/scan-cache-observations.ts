// Git's inventory omits generated modules and other ignored sources. Record only paths the
// checker consulted, including unsuccessful resolution probes and directory listings.
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { realExistingPrefix } from '../project-root.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';
import { toPosixPath } from '../system/posix-path.js';
import type { ChildRun } from '../types/checker-run.js';
import { isFindingCount } from '../reporting/automatic-fix-signal.js';
import { readCacheBytes, readCacheEntry } from './scan-cache-storage.js';

type Observation = [name: string, stamp: string];
type ExtraInputs = { names: string[]; digest: string };

const observationKind = 'loadwise:repository-inputs';
const maxObservations = 200_000;
// Capture before the file watchers are installed so taking a stamp does not recurse.
const stat = fs.lstatSync;

function stamp(entry: fs.Stats | undefined, directoryProbe = false): string {
  if (directoryProbe && entry?.isDirectory()) return [entry.dev, entry.ino, entry.mode].join(':');
  return entry ? [entry.dev, entry.ino, entry.mode, entry.size, entry.mtimeMs, entry.ctimeMs].join(':') : 'missing';
}

function sendObservations(entries: Observation[]): void {
  if (process.send && process.connected)
    process.send({ kind: observationKind, entries }, undefined, undefined, () => {});
}

export function forwardObservations(message: unknown): void {
  if (
    process.send &&
    process.connected &&
    typeof message === 'object' &&
    message &&
    'kind' in message &&
    message.kind === observationKind
  )
    process.send(message, undefined, undefined, () => {});
}

// Keep IPC bounded even when the compiler loads tens of thousands of source files synchronously.
export function observeRepositoryInputs(disableCache: () => void) {
  const seen = new Set<string>();
  let pending: Observation[] = [];
  function flush() {
    if (pending.length) sendObservations(pending);
    pending = [];
  }
  return (root: string, resolved: string, probeOnly = false): void => {
    const relative = toPosixPath(path.relative(root, resolved)) || '.';
    if (/(?:^node_modules|(?:^|\/)\.git)(?:\/|$)/.test(relative)) return;
    // Report each nested install once. Only the parent knows which owners have keyed markers.
    const install = /^(.+?\/node_modules)(?:\/|$)/.exec(relative)?.[1];
    const name = install ?? relative;
    if (seen.has(name) || ((install || probeOnly) && seen.has(name + '/'))) return;
    const entry = stat(install ? path.join(root, install) : resolved, { throwIfNoEntry: false });
    if ((install || probeOnly) && entry?.isSymbolicLink()) return disableCache();
    // A trailing slash distinguishes a directory probe from a later listing of the same path.
    const directoryProbe = Boolean(install || probeOnly) && entry?.isDirectory();
    const key = directoryProbe ? name + '/' : name;
    if (seen.size >= maxObservations) return disableCache();
    seen.add(key);
    if (!pending.length) queueMicrotask(flush);
    pending.push([key, stamp(entry, directoryProbe)]);
    if (pending.length >= 256) flush();
  };
}

export function collectObservations(message: unknown, seen: Map<string, string>): boolean {
  if (!message || typeof message !== 'object' || !('kind' in message) || message.kind !== observationKind) return true;
  if (!('entries' in message) || !Array.isArray(message.entries)) return false;
  for (const entry of message.entries) {
    if (!Array.isArray(entry) || typeof entry[0] !== 'string' || typeof entry[1] !== 'string') return false;
    const [name, value] = entry;
    if (seen.has(name) && seen.get(name) !== value) return false;
    seen.set(name, value);
    if (seen.size > maxObservations) return false;
  }
  return true;
}

// The current time on the clock that stamps files. Date.now() can trail it: on Windows a file written just before
// a call to Date.now() was stamped up to a millisecond later, which would refuse an untouched file.
export function fileSystemNow(): number | undefined {
  try {
    const marker = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-clock-'));
    try {
      return stat(marker).mtimeMs;
    } finally {
      fs.rmdirSync(marker);
    }
  } catch {
    return undefined;
  }
}

// Whether a file stamp was modified or changed after `startedAt`, a time from fileSystemNow().
function changedAfter(observed: string, startedAt: number): boolean {
  const [, , , , modified, changed] = observed.split(':');
  return [modified, changed].some((time) => time !== undefined && Number(time) > startedAt);
}

// A native reader can report a path after it read the file. A newer stamp could pair its
// old result with the new contents, even for ignored files outside the initial key.
// Listed files already have content hashes. Only extras need fingerprinting on every hit.
export function extraInputs(
  root: string,
  listed: ReadonlySet<string>,
  seen: Map<string, string>,
  keyStartedAt: number,
): ExtraInputs | undefined {
  const names: string[] = [];
  try {
    for (const [name, before] of seen) {
      if (changedAfter(before, keyStartedAt)) return;
      if (!listed.has(name)) {
        names.push(name);
        continue;
      }
      const file = path.resolve(root, name);
      if (!isPathInsideOrEqual(root, file) || stamp(stat(file, { throwIfNoEntry: false })) !== before) return;
    }
  } catch {
    return;
  }
  const digest = fingerprint(root, names, { seen, keyStartedAt });
  return digest === undefined ? undefined : { names, digest };
}

// A deletion before the native response leaves no file stamp. Check membership changes
// at the closest surviving directory once per parent, only when admitting a report.
function survivingDirectoryUnchanged(root: string, resolved: string, checked: Set<string>, keyStartedAt: number) {
  for (let directory = resolved; !checked.has(directory); directory = path.dirname(directory)) {
    const entry = stat(directory, { throwIfNoEntry: false });
    checked.add(directory);
    if (entry) return !changedAfter(stamp(entry), keyStartedAt);
    if (directory === root || directory === path.dirname(directory)) return false;
  }
  return true;
}

// Resolution often tries several extensions in the same folder. Each absent path still gets its
// own stat, but only its parent can resolve through a link. Never reuse this check across runs.
function missingParentInside(root: string, file: string, checked: Set<string>, keyStartedAt?: number): boolean {
  const parent = path.dirname(file);
  if (checked.has(parent)) return true;
  const resolved = realExistingPrefix(parent);
  if (!isPathInsideOrEqual(root, resolved)) return false;
  if (keyStartedAt !== undefined && !survivingDirectoryUnchanged(root, resolved, checked, keyStartedAt)) return false;
  checked.add(parent);
  return true;
}

const maxInputBytes = 16 * 1024 * 1024;

function fileDigest(file: string, expected: string): Buffer | undefined {
  const { O_RDONLY, O_NOFOLLOW, O_NONBLOCK } = fs.constants;
  const descriptor = fs.openSync(file, O_RDONLY | (O_NOFOLLOW ?? 0) | (O_NONBLOCK ?? 0));
  try {
    const opened = fs.fstatSync(descriptor);
    if (!opened.isFile() || opened.size > maxInputBytes || stamp(opened) !== expected) return;
    const contents = Buffer.allocUnsafe(opened.size);
    if (!readCacheBytes(descriptor, contents)) return;
    if (stamp(fs.fstatSync(descriptor)) !== expected) return;
    return crypto.createHash('sha256').update(contents).digest();
  } finally {
    fs.closeSync(descriptor);
  }
}

type CheckedInput =
  | { mode: undefined; stamp: 'missing' }
  | { mode: number; stamp: string; probe: string }
  | { mode: number; stamp: string; digest: Buffer };
type LaunchInputs = Map<string, CheckedInput>;
type Admission = { seen: ReadonlyMap<string, string>; keyStartedAt: number };

function inspectInput(
  root: string,
  file: string,
  checkedParents: Set<string>,
  keyStartedAt?: number,
): CheckedInput | undefined {
  const entry = stat(file, { throwIfNoEntry: false });
  if (!entry) {
    if (!missingParentInside(root, file, checkedParents, keyStartedAt)) return;
    return { mode: undefined, stamp: 'missing' };
  }
  if (entry.isDirectory()) {
    if (
      (keyStartedAt !== undefined || !checkedParents.has(file)) &&
      !isPathInsideOrEqual(root, realExistingPrefix(file))
    )
      return;
    const current = stamp(entry);
    return { mode: entry.mode, stamp: current, probe: stamp(entry, true) };
  }
  if (!entry.isFile()) return;
  // A regular file's real path depends only on its parent. Reuse checkedParents only on the
  // load path so admission still verifies enclosing directory timestamps for late deletions.
  if (keyStartedAt === undefined) {
    if (!missingParentInside(root, file, checkedParents)) return;
  } else if (!isPathInsideOrEqual(root, realExistingPrefix(file))) {
    return;
  }
  const current = stamp(entry);
  const digest = fileDigest(file, current);
  if (digest) return { mode: entry.mode, stamp: current, digest };
}

function fingerprint(
  root: string,
  names: readonly string[],
  check: Admission | { shared?: LaunchInputs },
): string | undefined {
  const admission = 'seen' in check ? check : undefined;
  const shared = 'shared' in check ? check.shared : undefined;
  const hash = crypto.createHash('sha256');
  const checkedParents = new Set<string>();
  try {
    for (const name of names) {
      const file = path.resolve(root, name);
      const cached = shared?.get(file);
      // Shared entries already passed both containment checks for this root.
      if (!cached && !isPathInsideOrEqual(root, file)) return;
      const input = cached ?? inspectInput(root, file, checkedParents, admission?.keyStartedAt);
      if (!input) return;
      if (!cached && shared && shared.size < maxObservations) shared.set(file, input);
      // Replay has already resolved this directory inside the root. Admission still
      // checks the parent's membership timestamp for deletions before the response.
      if (!admission && 'probe' in input) checkedParents.add(file);
      // One directory can be probed and listed. Only listings depend on membership.
      const current = name.endsWith('/') && 'probe' in input ? input.probe : input.stamp;
      if (admission && admission.seen.get(name) !== current) return;
      // Restoring identical file contents can reuse the original report.
      hash.update(JSON.stringify([name, input.mode]));
      if ('digest' in input) hash.update(input.digest);
      else if ('probe' in input) hash.update(current);
    }
    return hash.digest('hex');
  } catch {
    return;
  }
}

function matchesExtraInputs(root: string, inputs: unknown, shared?: LaunchInputs): inputs is ExtraInputs {
  return Boolean(
    inputs &&
    typeof inputs === 'object' &&
    'names' in inputs &&
    'digest' in inputs &&
    Array.isArray(inputs.names) &&
    inputs.names.length <= maxObservations &&
    inputs.names.every((name) => typeof name === 'string') &&
    typeof inputs.digest === 'string' &&
    fingerprint(root, inputs.names, { shared }) === inputs.digest,
  );
}

function isStoredRun(value: unknown): value is ChildRun {
  return (
    typeof value === 'object' &&
    value !== null &&
    'code' in value &&
    typeof value.code === 'number' &&
    'stdout' in value &&
    typeof value.stdout === 'string' &&
    'stderr' in value &&
    typeof value.stderr === 'string' &&
    (!('hasAutomaticFixes' in value) || value.hasAutomaticFixes === true) &&
    (!('findingCount' in value) || isFindingCount(value.findingCount))
  );
}

// Return only the checker response once the extra inputs match the current working tree.
function readValidatedRun(filename: string, root: string, shared?: LaunchInputs): ChildRun | undefined {
  const stored = readCacheEntry(
    filename,
    (value): value is ChildRun & { inputs: ExtraInputs } =>
      isStoredRun(value) && 'inputs' in value && matchesExtraInputs(root, value.inputs, shared),
  );
  if (!stored) return undefined;
  const { inputs: _inputs, ...result } = stored;
  return result;
}

export function readObservedRun(filename: string, root: string): ChildRun | undefined {
  return readValidatedRun(filename, root, new Map());
}

// The caller owns one synchronous launch. Reports can share checked paths, but each
// must match its own digest. A different root can put the same path outside a link boundary.
export function createObservedRunReader() {
  const shared: LaunchInputs = new Map();
  let launchRoot: string | undefined;
  return (filename: string, root: string): ChildRun | undefined => {
    const absolute = path.resolve(root);
    if (absolute !== launchRoot) shared.clear();
    launchRoot = absolute;
    const result = readValidatedRun(filename, absolute, shared);
    if (!result) shared.clear();
    return result;
  };
}
