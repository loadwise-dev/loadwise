// Content hash of a labelled source line, so a label survives line shifts in a pinned checkout.
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { runGit } from '../lib/shared/system/git.js';

const CODE_HASH_LENGTH = 12;
const GIT_TIMEOUT_MS = 30 * 1000;
const MAX_SOURCE_BYTES = 64 * 1024 * 1024;

/** Trim and collapse whitespace so reindenting or reflowing spaces keeps the same hash. */
export function normalizeLabelLine(text: string): string {
  return text.replaceAll(/\s+/g, ' ').trim();
}

export function hashLabelLine(text: string): string {
  return createHash('sha1').update(normalizeLabelLine(text)).digest('hex').slice(0, CODE_HASH_LENGTH);
}

function readSource(root: string, absolute: string, commit: string | undefined): string | undefined {
  if (commit === undefined) {
    try {
      return fs.readFileSync(absolute, 'utf8');
    } catch {
      return undefined;
    }
  }
  const treePath = path.relative(root, absolute).split(path.sep).join('/');
  const result = runGit(root, ['cat-file', 'blob', `${commit}:${treePath}`], {
    timeoutMs: GIT_TIMEOUT_MS,
    maxBuffer: MAX_SOURCE_BYTES,
  });
  return result.ok ? result.stdout : undefined;
}

/**
 * Lazily reads and caches the lines of repository files under one checkout. With `commit`, reads the committed
 * blobs instead of the working tree, so uncommitted edits in the checkout cannot change a line hash.
 */
export function createLineReader(repoDir: string, commit?: string): (file: string) => readonly string[] | undefined {
  const root = path.resolve(repoDir);
  const cache = new Map<string, readonly string[] | undefined>();
  return (file) => {
    if (cache.has(file)) return cache.get(file);
    const absolute = path.resolve(root, file);
    // Labels and findings are data: never read outside the checkout.
    const lines = absolute.startsWith(root + path.sep)
      ? readSource(root, absolute, commit)?.split(/\r\n|\n|\r/)
      : undefined;
    cache.set(file, lines);
    return lines;
  };
}

/** Hash of the 1-based `line`, or undefined when the file or line does not exist. */
export function codeAtLine(lines: readonly string[] | undefined, line: number): string | undefined {
  if (!lines || !Number.isInteger(line) || line < 1 || line > lines.length) return undefined;
  return hashLabelLine(lines[line - 1]);
}
