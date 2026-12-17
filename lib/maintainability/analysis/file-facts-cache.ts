// A per-file cache for the part of the source analysis that depends only on one file's text, never on how
// imports resolve (see `FileFacts`). A rescan of a mostly unchanged project re-analyses only the changed
// files' facts. Resolution-dependent results (edges, usages, data access, unused bindings) and every
// cross-file analysis still run in full on each scan, so the findings are the same with the cache on, cold,
// warm or off.
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import v8 from 'node:v8';
import ts from 'typescript';
import { packageManifest, packagePath } from '../../shared/package-root.js';
import { isRecord } from '../../shared/system/is-record.js';
import { compareText } from '../../shared/system/compare-text.js';
import { trustedCacheDirectory } from '../../shared/analysis/scan-cache-storage.js';
import { unwatchedFileSystem } from '../../shared/analysis/scan-cache-sources.js';
import { renameWithRetry, temporarySibling, unlinkWithRetry } from '../../shared/system/atomic-write.js';
import { defaultCacheDirectory } from '../../security/deps/osv.js';
import type { AnalysisOptions, CachedFileFacts, DiskFacts } from '../types/source-analysis.js';

const STORE_KIND = 'loadwise-maint-file-facts/v1';
const STORE_EXTENSION = '.v8';
const CACHE_FOLDER = 'maint-file-facts';
// One store per scanned folder; the least recently written ones are removed beyond this.
const MAX_STORES = 16;
const MAX_STORE_BYTES = 512 * 1024 * 1024;
// A crashed writer leaves a temporary file behind; nobody still writes to one this old.
const ABANDONED_TEMPORARY_MS = 60 * 60 * 1000;
// Files whose content decides which package, workspace or project a source file belongs to.
const SCOPE_MARKERS = ['package.json', 'tsconfig.json', 'jsconfig.json', 'pnpm-workspace.yaml', 'lerna.json'];
// Only these LOADWISE_ variables leave the analysis untouched.
const IGNORED_ENVIRONMENT = new Set([
  'LOADWISE_NO_CACHE',
  'LOADWISE_SCAN_CACHE_DEBUG',
  'LOADWISE_SCAN_CACHE_ROOT',
  'LOADWISE_SCAN_CACHE_MAX_ENTRIES',
  'LOADWISE_MAINT_WORKERS',
  // Free memory sets this share, so it changes every run while the facts stay the same.
  'LOADWISE_CONCURRENCY_BUDGET',
]);

interface FactsStore {
  kind: typeof STORE_KIND;
  environment: string;
  entries: Map<string, CachedFileFacts>;
}

interface FactsCache {
  /** Everything outside a single file that its facts depend on; part of every key. */
  environment: string;
  /** The stored facts of one project-relative file. */
  lookup(file: string): CachedFileFacts | undefined;
  /** Stores the facts of the scanned files: the entries of files that were not recomputed are kept. */
  save(scannedFiles: readonly string[], fresh: ReadonlyMap<string, CachedFileFacts>): void;
}

function sha256(...parts: (string | Buffer)[]): string {
  const hash = crypto.createHash('sha256');
  for (const part of parts) hash.update(part).update('\0');
  return hash.digest('hex');
}

// The key of one file's facts: its text and the options that shape them, under the environment.
function factsKey(environment: string, text: string, disk: DiskFacts, options: AnalysisOptions): string {
  const policy = JSON.stringify([options.limits, options.declarativeRules]);
  return sha256(environment, String(disk.size), String(disk.utf16), policy, text);
}

function cacheRoot(): string {
  const configured = process.env.LOADWISE_SCAN_CACHE_ROOT;
  return path.join(configured && path.isAbsolute(configured) ? configured : defaultCacheDirectory(), CACHE_FOLDER);
}

function listCompiledSources(directory: string, files: string[] = []): string[] {
  for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
    const absolute = path.join(directory, entry.name);
    if (entry.isDirectory()) listCompiledSources(absolute, files);
    else if (entry.name.endsWith('.js')) files.push(absolute);
  }
  return files;
}

// Editing loadwise itself must invalidate every entry, also between releases; size and mtime of the compiled
// sources are enough for that. Undefined when loadwise runs from sources, which have no such evidence.
function toolFingerprint(): string | undefined {
  try {
    const hash = crypto.createHash('sha256').update(`${packageManifest.version}\0${ts.version}\n`);
    for (const file of listCompiledSources(packagePath('dist/lib')).sort(compareText)) {
      const { size, mtimeMs } = fs.statSync(file);
      hash.update(`${file}\0${size}\0${mtimeMs}\n`);
    }
    return hash.digest('hex');
  } catch {
    return undefined;
  }
}

// The markers only key this cache, whose facts match a fresh analysis, so reading them above the repository must not
// stop the scan cache from storing the report.
function markerContent(directory: string, marker: string): string {
  try {
    return unwatchedFileSystem.readFileSync(path.join(directory, marker), 'utf8');
  } catch {
    return '';
  }
}

// Every folder from `directory` up to the filesystem root, which package and workspace lookups also walk.
function folderChain(directory: string): string[] {
  const chain: string[] = [];
  for (let current = directory; ; current = path.dirname(current)) {
    chain.push(current);
    if (path.dirname(current) === current) return chain;
  }
}

// Scope detection (test folders, workspace roles) reads the manifests around a file, so their content and a
// repository marker above the scan belong to the environment.
function projectFingerprint(root: string, inventory: readonly string[]): string {
  const folders = new Set<string>(folderChain(root));
  for (const file of inventory) {
    for (let folder = path.dirname(path.join(root, file)); !folders.has(folder); folder = path.dirname(folder)) {
      folders.add(folder);
    }
  }
  const hash = crypto.createHash('sha256');
  for (const folder of [...folders].sort(compareText)) {
    const content = SCOPE_MARKERS.map((marker) => markerContent(folder, marker)).join('\0');
    if (content.replaceAll('\0', '')) hash.update(`${folder}\0${content}\n`);
  }
  for (const folder of folderChain(root)) hash.update(fs.existsSync(path.join(folder, '.git')) ? '1' : '0');
  return hash.digest('hex');
}

function analysisEnvironment(): string {
  return Object.keys(process.env)
    .filter((name) => name.startsWith('LOADWISE_') && !IGNORED_ENVIRONMENT.has(name))
    .sort(compareText)
    .map((name) => `${name}=${process.env[name]}`)
    .join('\n');
}

function isStore(value: unknown): value is FactsStore {
  return (
    isRecord(value) &&
    value.kind === STORE_KIND &&
    typeof value.environment === 'string' &&
    value.entries instanceof Map
  );
}

function readStore(filename: string, environment: string): Map<string, CachedFileFacts> {
  try {
    const stored: unknown = v8.deserialize(fs.readFileSync(filename));
    return isStore(stored) && stored.environment === environment ? stored.entries : new Map();
  } catch {
    return new Map();
  }
}

function removeQuietly(filename: string): void {
  try {
    unlinkWithRetry(filename);
  } catch {
    // Another process may have removed it already; retention only costs disk space.
  }
}

// Keeps the newest stores and drops temporary files that no writer owns any more.
function evictOldStores(directory: string): void {
  const now = Date.now();
  const stores: { filename: string; modified: number }[] = [];
  // Listing the store folder outside the repository is bookkeeping, not a source read.
  for (const name of unwatchedFileSystem.readdirSync(directory)) {
    const filename = path.join(directory, name);
    const modified = fs.statSync(filename, { throwIfNoEntry: false })?.mtimeMs;
    if (modified === undefined) continue;
    if (name.endsWith('.tmp')) {
      if (now - modified > ABANDONED_TEMPORARY_MS) removeQuietly(filename);
    } else if (name.endsWith(STORE_EXTENSION)) {
      stores.push({ filename, modified });
    }
  }
  stores.sort((first, second) => second.modified - first.modified);
  for (const { filename } of stores.slice(MAX_STORES)) removeQuietly(filename);
}

// Writing to a temporary file in the same folder and renaming keeps concurrent scans from ever reading a
// half-written store; the last writer wins, and the loser's entries are only recomputed next time.
function writeStore(directory: string, filename: string, store: FactsStore): void {
  if (trustedCacheDirectory(directory, true) !== directory) return;
  const bytes = v8.serialize(store);
  if (bytes.length > MAX_STORE_BYTES) return;
  const temporary = temporarySibling(filename);
  try {
    fs.writeFileSync(temporary, bytes, { mode: 0o600, flag: 'wx' });
    renameWithRetry(temporary, filename);
  } catch (error) {
    removeQuietly(temporary);
    throw error;
  }
  evictOldStores(directory);
}

// Undefined when the cache is off (LOADWISE_NO_CACHE=1), when its folder is not trusted, or when loadwise
// has no compiled sources to fingerprint.
function openFactsCache(root: string, inventory: readonly string[]): FactsCache | undefined {
  if (process.env.LOADWISE_NO_CACHE === '1') return;
  const directory = trustedCacheDirectory(cacheRoot());
  const tool = toolFingerprint();
  if (!directory || !tool) return;
  const resolvedRoot = path.resolve(root);
  const environment = sha256(tool, resolvedRoot, projectFingerprint(resolvedRoot, inventory), analysisEnvironment());
  const filename = path.join(directory, sha256(resolvedRoot).slice(0, 32) + STORE_EXTENSION);
  const stored = readStore(filename, environment);
  return {
    environment,
    lookup: (file) => stored.get(file),
    save(scannedFiles, fresh) {
      const scanned = new Set(scannedFiles);
      if (!fresh.size && [...stored.keys()].every((file) => scanned.has(file))) return;
      const entries = new Map<string, CachedFileFacts>();
      for (const file of scannedFiles) {
        const entry = fresh.get(file) ?? stored.get(file);
        if (entry) entries.set(file, entry);
      }
      try {
        writeStore(directory, filename, { kind: STORE_KIND, environment, entries });
      } catch {
        // A cache that cannot be written only costs speed.
      }
    },
  };
}

export { factsKey, openFactsCache };
export type { FactsCache };
