import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { watchesSourceReads } from '../shared/analysis/scan-cache-sources.js';
import { snapshotEntries } from '../shared/system/probe-snapshot.js';
import { goEngineSelected } from '../shared/system/go-binary.js';

export const canonicalFileName = ts.createCompilerHost({}).getCanonicalFileName;

// Limit filesystem probe reuse to a single one-shot run. Watch uses TypeScript's live host.
export function cachePathTest(test: (filename: string) => boolean) {
  const results = new Map<string, boolean>();
  return (filename: string): boolean => {
    let exists = results.get(filename);
    if (exists === undefined) {
      exists = test(filename);
      results.set(filename, exists);
    }
    return exists;
  };
}

const statConcurrency = 32;

// TypeScript's fileExists and getFileSize both stat the target, following links. Share that probe
// across root validation and batch sizing, keeping empty files distinct from missing paths.
export function cacheFileStats() {
  const sizes = new Map<string, number | null>();
  function fileBytes(filename: string): number | null {
    const known = sizes.get(filename);
    if (known !== undefined) return known;
    let bytes: number | null = null;
    try {
      const stat = fs.statSync(filename, { throwIfNoEntry: false });
      if (stat?.isFile()) bytes = stat.size;
    } catch {
      // The TypeScript system treats a failed stat as an absent file.
    }
    sizes.set(filename, bytes);
    return bytes;
  }
  async function prewarm(files: ReadonlySet<string>): Promise<void> {
    const pending = files.values();
    async function worker() {
      for (const filename of pending) {
        if (sizes.has(filename)) continue;
        try {
          const stat = await fs.promises.stat(filename);
          if (stat.isFile()) sizes.set(filename, stat.size);
        } catch {
          // Leave failed probes to the normal, ordered root validation pass.
        }
      }
    }
    await Promise.all(Array.from({ length: Math.min(statConcurrency, files.size) }, worker));
  }
  return {
    prewarm,
    fileExists: (filename: string) => fileBytes(filename) !== null,
    sizeOf: (filename: string) => fileBytes(filename) ?? 0,
  };
}

interface DirectoryEntries {
  files: string[];
  directories: string[];
}

interface DirectoryMatcher {
  matchFiles(
    root: string,
    extensions: readonly string[] | undefined,
    excludes: readonly string[] | undefined,
    includes: readonly string[] | undefined,
    caseSensitive: boolean,
    currentDirectory: string,
    depth: number | undefined,
    entries: (directory: string) => DirectoryEntries,
    realpath: (directory: string) => string,
  ): string[];
}

function exposesMatcher(compiler: typeof ts): compiler is typeof ts & DirectoryMatcher {
  return 'matchFiles' in compiler && typeof compiler.matchFiles === 'function';
}

// Config roots and the later JavaScript exclusion pass must use the same directory semantics.
export function configDirectoryReader(): ts.System['readDirectory'] {
  return goEngineSelected() && !watchesSourceReads() ? readConfigDirectory : ts.sys.readDirectory;
}

// TypeScript uses realpath to break directory cycles. A regular child already has a known real parent,
// so only the starting directories and links need a filesystem lookup. Keep the map local to this walk.
export const readConfigDirectory: ts.System['readDirectory'] = (root, extensions, excludes, includes, depth) => {
  const realpath = ts.sys.realpath;
  if (!realpath || !path.isAbsolute(root) || !exposesMatcher(ts))
    return ts.sys.readDirectory(root, extensions, excludes, includes, depth);
  const resolved = new Map<string, string>();
  function entries(directory: string): DirectoryEntries {
    const files: string[] = [];
    const directories: string[] = [];
    let children: fs.Dirent[];
    try {
      children = snapshotEntries(directory);
    } catch {
      return { files, directories };
    }
    const parent = resolved.get(directory);
    const prefix = directory.endsWith('/') ? directory : directory + '/';
    for (const child of children) {
      if (child.isSymbolicLink()) {
        const target = prefix + child.name;
        if (ts.sys.fileExists(target)) files.push(child.name);
        else if (ts.sys.directoryExists(target)) directories.push(child.name);
      } else if (child.isDirectory()) {
        directories.push(child.name);
        if (parent !== undefined) resolved.set(prefix + child.name, path.join(parent, child.name));
      } else if (child.isFile()) files.push(child.name);
    }
    return { files, directories };
  }
  return ts.matchFiles(
    root,
    extensions,
    excludes,
    includes,
    ts.sys.useCaseSensitiveFileNames,
    process.cwd(),
    depth,
    entries,
    (directory) => {
      const known = resolved.get(directory);
      if (known !== undefined) return known;
      const target = realpath(directory);
      resolved.set(directory, target);
      return target;
    },
  );
};

// Up to this many characters of file text stay cached, so a very large monorepo cannot exhaust the
// heap through it.
export const maximumCachedCharacters = 64 * 1024 * 1024;

// The text ts.sys.readFile returns for these bytes: byte order marks select UTF-16 (big-endian is swapped in
// place) or are stripped from UTF-8.
export function decodeSourceBuffer(buffer: Buffer): string {
  let length = buffer.length;
  if (length >= 2 && buffer[0] === 0xfe && buffer[1] === 0xff) {
    length &= ~1;
    for (let index = 0; index < length; index += 2) {
      const first = buffer[index];
      buffer[index] = buffer[index + 1];
      buffer[index + 1] = first;
    }
    return buffer.toString('utf16le', 2);
  }
  if (length >= 2 && buffer[0] === 0xff && buffer[1] === 0xfe) return buffer.toString('utf16le', 2);
  if (length >= 3 && buffer[0] === 0xef && buffer[1] === 0xbb && buffer[2] === 0xbf) return buffer.toString('utf8', 3);
  return buffer.toString('utf8');
}

// Reads `files` concurrently into `texts`, keyed by canonical name, as ts.sys.readFile would decode them. A file
// that fails to read is left out, so the synchronous reader meets it and its failure as before.
export async function preReadSourceTexts(files: Iterable<string>, texts: Map<string, string | undefined>) {
  const pending = files[Symbol.iterator]();
  let characters = 0;
  async function worker() {
    for (let next = pending.next(); !next.done && characters < maximumCachedCharacters; next = pending.next()) {
      const canonical = canonicalFileName(path.resolve(next.value));
      if (texts.has(canonical)) continue;
      try {
        const text = decodeSourceBuffer(await fs.promises.readFile(next.value));
        if (characters + text.length > maximumCachedCharacters) continue;
        characters += text.length;
        texts.set(canonical, text);
      } catch {
        // ts.sys.readFile reports this file when planning reads it.
      }
    }
  }
  await Promise.all(Array.from({ length: statConcurrency }, worker));
}

// Every config of a monorepo loads the shared packages again, so a one-shot run reads each file
// once. Files beyond the budget are read again on demand, which only costs time.
export function cacheFileText(
  read: (filename: string) => string | undefined,
  preRead?: ReadonlyMap<string, string | undefined>,
) {
  const texts = new Map<string, string | undefined>();
  let cachedCharacters = 0;
  return (filename: string): string | undefined => {
    if (texts.has(filename)) return texts.get(filename);
    if (preRead) {
      const canonical = canonicalFileName(path.resolve(filename));
      if (preRead.has(canonical)) {
        const preReadText = preRead.get(canonical);
        texts.set(filename, preReadText);
        return preReadText;
      }
    }
    const text = read(filename);
    if (text !== undefined && cachedCharacters + text.length > maximumCachedCharacters) return text;
    texts.set(filename, text);
    cachedCharacters += text?.length ?? 0;
    return text;
  };
}
