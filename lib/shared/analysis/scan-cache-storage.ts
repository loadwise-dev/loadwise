import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { writeResolvedFileAtomic } from '../system/atomic-write.js';
import { errorCode } from '../system/error-code.js';

const cacheFilename = /^[0-9a-f]{64}\.json$/;
const temporaryCacheFilename = /^\.[0-9a-f]{64}\.json\.[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\.tmp$/;

function recordPrefix(name: string): string {
  return `{"kind":"loadwise-scan-cache/v1","key":"${name.slice(0, -'.json'.length)}","report":`;
}

function isGeneratedCacheFile(filename: string): boolean {
  const name = path.basename(filename);
  return temporaryCacheFilename.test(name) || (cacheFilename.test(name) && ownedCacheRecord(filename) !== undefined);
}

function trustedAncestor(
  entry: fs.Stats,
  uid: number | undefined,
  cacheOwned: boolean,
  isCacheDirectory: boolean,
): boolean {
  // System-owned path aliases such as macOS /var are allowed above the selected root.
  if (!entry.isDirectory()) return entry.isSymbolicLink() && uid !== undefined && entry.uid === 0 && !cacheOwned;
  if (uid === undefined) return true;
  if (entry.uid !== uid && (cacheOwned || entry.uid !== 0)) return false;
  // Sticky shared ancestors such as /tmp protect user-owned children against replacement.
  if (entry.mode & 0o022 && (cacheOwned || !(entry.mode & 0o1000))) return false;
  return !isCacheDirectory || (entry.mode & 0o077) === 0;
}

// The nearest folder, from the cache directory up, that another user could replace.
function untrustedCacheAncestor(directory: string): string | undefined {
  const uid = process.getuid?.();
  const customRoot = path.dirname(directory);
  for (let current = directory; ; current = path.dirname(current)) {
    const entry = fs.lstatSync(current, { throwIfNoEntry: false });
    const isCacheDirectory = current === directory;
    const cacheOwned = isCacheDirectory || current === customRoot;
    if (entry && !trustedAncestor(entry, uid, cacheOwned, isCacheDirectory)) return current;
    if (path.dirname(current) === current) return undefined;
  }
}

function trustedCacheAncestors(directory: string): boolean {
  return untrustedCacheAncestor(directory) === undefined;
}

function realProfileRoot(root: string | undefined): string[] {
  if (!root || !path.isAbsolute(root)) return [];
  try {
    return [fs.realpathSync.native(root)];
  } catch {
    return [];
  }
}

// Windows exposes no owner or permission bits through fs.Stats, so a cache there is trusted only inside the
// user's own profile, whose default ACL keeps other standard users out. Returns the folder to report otherwise.
function outsideWindowsProfile(canonical: string): string | undefined {
  if (process.platform !== 'win32') return;
  const profileRoots = [os.homedir(), process.env.LOCALAPPDATA].flatMap(realProfileRoot);
  // Both sides come from realpath, which spells existing folders as stored, so an exact prefix match also
  // rejects a differently cased sibling in a case-sensitive folder.
  const inside = (root: string) => canonical.startsWith(root.endsWith(path.sep) ? root : root + path.sep);
  return profileRoots.some(inside) ? undefined : path.dirname(canonical);
}

function createCacheDirectories(parent: string, missing: readonly string[], canonical: string): boolean {
  for (const name of missing) {
    parent = path.join(parent, name);
    try {
      fs.mkdirSync(parent, { mode: 0o700 });
    } catch (error) {
      if (errorCode(error) !== 'EEXIST') return false;
    }
    if (!fs.lstatSync(parent).isDirectory() || !trustedCacheAncestors(canonical)) return false;
  }
  return true;
}

// onUntrusted receives the folder that made the cache directory unsafe to use.
function trustedCacheDirectory(
  requested: string,
  create = false,
  onUntrusted?: (folder: string) => void,
): string | undefined {
  const directory = path.resolve(requested);
  const rejectedBy = (folder: string | undefined): boolean => {
    if (folder !== undefined) onUntrusted?.(folder);
    return folder !== undefined;
  };
  try {
    if (rejectedBy(untrustedCacheAncestor(directory))) return;
    // Resolve existing parents even before the first report has created its cache directory.
    const missing: string[] = [];
    let current = directory;
    while (!fs.lstatSync(current, { throwIfNoEntry: false })) {
      missing.unshift(path.basename(current));
      current = path.dirname(current);
    }
    const parent = fs.realpathSync.native(current);
    const canonical = path.join(parent, ...missing);
    if (rejectedBy(outsideWindowsProfile(canonical))) return;
    if (canonical !== directory && rejectedBy(untrustedCacheAncestor(canonical))) return;
    if (create && !createCacheDirectories(parent, missing, canonical)) return;
    return canonical;
  } catch {
    return;
  }
}

function trustedCacheEntry(entry: fs.BigIntStats): boolean {
  const uid = process.getuid?.();
  return (
    entry.isFile() &&
    entry.nlink === 1n &&
    (uid === undefined || (entry.uid === BigInt(uid) && (entry.mode & 0o077n) === 0n))
  );
}

function openCacheFile(filename: string, updateTimestamp: boolean): number {
  const { O_RDONLY, O_RDWR, O_NOFOLLOW, O_NONBLOCK } = fs.constants;
  const flags = (O_NOFOLLOW ?? 0) | (O_NONBLOCK ?? 0);
  // Windows needs a writable handle for retention timestamps, but not for replay.
  if (updateTimestamp && process.platform === 'win32') {
    try {
      return fs.openSync(filename, O_RDWR | flags);
    } catch (error) {
      const code = errorCode(error);
      if (code !== 'EACCES' && code !== 'EPERM' && code !== 'EROFS') throw error;
    }
  }
  return fs.openSync(filename, O_RDONLY | flags);
}

function withTrustedCacheFile<Result>(
  filename: string,
  updateTimestamp: boolean,
  visit: (descriptor: number, opened: fs.BigIntStats) => Result | undefined,
): Result | undefined {
  try {
    const entry = fs.lstatSync(filename, { throwIfNoEntry: false, bigint: true });
    if (!entry || !trustedCacheEntry(entry)) return;
    const descriptor = openCacheFile(filename, updateTimestamp);
    try {
      const opened = fs.fstatSync(descriptor, { bigint: true });
      if (!trustedCacheEntry(opened) || opened.dev !== entry.dev || opened.ino !== entry.ino) return;
      const prefix = Buffer.from(recordPrefix(path.basename(filename)));
      const header = Buffer.alloc(prefix.length);
      if (!readCacheBytes(descriptor, header) || !header.equals(prefix)) return;
      return visit(descriptor, opened);
    } finally {
      fs.closeSync(descriptor);
    }
  } catch {
    return;
  }
}

// Positional reads leave the descriptor at the start for the subsequent JSON read.
export function readCacheBytes(descriptor: number, buffer: Buffer): boolean {
  let offset = 0;
  while (offset < buffer.length) {
    const count = fs.readSync(descriptor, buffer, offset, buffer.length - offset, offset);
    if (count === 0) return false;
    offset += count;
  }
  return true;
}

function ownedCacheRecord(filename: string): fs.BigIntStats | undefined {
  // Retention only needs the bounded ownership header. The full report can be large.
  return withTrustedCacheFile(filename, false, (_descriptor, opened) => opened);
}

function readCacheEntry<Result>(filename: string, isValid: (value: unknown) => value is Result): Result | undefined {
  return withTrustedCacheFile(filename, true, (descriptor) => {
    let record: unknown;
    try {
      record = JSON.parse(fs.readFileSync(descriptor, 'utf8'));
    } catch {
      return;
    }
    if (!record || typeof record !== 'object' || !('report' in record) || !isValid(record.report)) return;
    const now = new Date();
    try {
      fs.futimesSync(descriptor, now, now);
    } catch {
      // The timestamp only orders retention; a read-only cache mount still serves a valid hit.
    }
    return record.report;
  });
}

function writeCacheEntry(
  directory: string,
  name: string,
  report: unknown,
  maxEntries: number,
  protectedEntries: (directory: string) => ReadonlySet<string> | undefined,
): void {
  try {
    // The cache directory may have changed while the checker ran.
    if (trustedCacheDirectory(directory, true) !== directory) return;
    const tracked = protectedEntries(directory);
    if (!tracked || tracked.has(name)) return;
    const filename = path.join(directory, name);
    const entry = fs.lstatSync(filename, { throwIfNoEntry: false, bigint: true });
    // A trusted entry with a missing or foreign header, such as one truncated by a full disk, is replaced
    // so the key does not stay uncached.
    if (entry && !trustedCacheEntry(entry)) return;
    writeResolvedFileAtomic(filename, recordPrefix(name) + JSON.stringify(report) + '}', 0o600);
    const candidates = fs.readdirSync(directory).filter((file) => cacheFilename.test(file) && !tracked.has(file));
    if (candidates.length <= maxEntries) return;
    const entries = candidates
      .flatMap((file) => {
        const target = path.join(directory, file);
        const stat = ownedCacheRecord(target);
        return stat ? [{ target, stat }] : [];
      })
      .sort((first, second) => Number(second.stat.mtimeNs - first.stat.mtimeNs));
    for (const { target, stat } of entries.slice(maxEntries)) {
      const current = fs.lstatSync(target, { throwIfNoEntry: false, bigint: true });
      if (current && trustedCacheEntry(current) && current.dev === stat.dev && current.ino === stat.ino)
        fs.rmSync(target, { force: true });
    }
  } catch {
    // A cache that cannot be written only costs speed.
  }
}

export { isGeneratedCacheFile, readCacheEntry, trustedCacheDirectory, writeCacheEntry };
