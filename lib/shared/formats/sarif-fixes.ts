import { isUtf8 } from 'node:buffer';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { needsFixReview } from '../fix/review-fix-mode.js';
import { isRecord } from '../system/is-record.js';
import type { FindingFix } from '../types.js';
import type { RanReportEntry, RepositoryPath } from '../types/report-formats.js';

const byteOrderMark = '\uFEFF';
const maxSourceBytes = 1 << 20;
const maxReportSourceBytes = 8 * maxSourceBytes;
const maxReportPathLookups = 256;
const lineBreak = /[\r\n\u2028\u2029]/u;

function createFixVerification() {
  return {
    bytes: maxReportSourceBytes,
    lookups: maxReportPathLookups,
    incomplete: false,
    paths: new Map<string, string | undefined>(),
    snapshots: new Map<string, SourceSnapshot | undefined>(),
  };
}

type FixVerification = ReturnType<typeof createFixVerification>;

interface FixTarget {
  path: string;
  uriPath: string;
}

interface SourceSnapshot {
  sha256: string;
  lines: string[];
}

type FixSource = FixTarget & SourceSnapshot;

interface VerifiedChange {
  source: FixSource;
  deletedRegion: { startLine: number; startColumn: number; endColumn: number };
  insertedContent?: { text: string };
}

interface VerifiedFix {
  description?: { text: string };
  changes: VerifiedChange[];
}

interface TouchedLines {
  file: string;
  first: number;
  last: number;
}

interface FixProposal {
  fix: VerifiedFix | undefined;
  touched: TouchedLines[];
}

function isInDirectory(relative: string): boolean {
  return Boolean(relative) && !path.isAbsolute(relative) && !relative.split(/[\\/]/).some((part) => part === '..');
}

function readVerifiedBytes(descriptor: number, size: number, verification: FixVerification): Buffer | undefined {
  // Reserve an extra byte to detect a file that grew after opening without reading the new content.
  const capacity = size + 1;
  if (capacity > verification.bytes) {
    verification.incomplete = true;
    return;
  }
  verification.bytes -= capacity;
  const bytes = Buffer.allocUnsafe(capacity);
  let offset = 0;
  while (offset < capacity) {
    const count = fs.readSync(descriptor, bytes, offset, capacity - offset, null);
    if (count === 0) break;
    offset += count;
  }
  if (offset === size) return bytes.subarray(0, size);
}

function readSource(file: string, verification: FixVerification): Buffer | undefined {
  const stat = fs.lstatSync(file, { bigint: true });
  if (!stat.isFile() || stat.nlink !== 1n || stat.size > maxSourceBytes) return;
  const descriptor = fs.openSync(
    file,
    fs.constants.O_RDONLY | (fs.constants.O_NOFOLLOW ?? 0) | (fs.constants.O_NONBLOCK ?? 0),
  );
  try {
    const opened = fs.fstatSync(descriptor, { bigint: true });
    if (
      !opened.isFile() ||
      opened.nlink !== 1n ||
      opened.dev !== stat.dev ||
      opened.ino !== stat.ino ||
      opened.size > maxSourceBytes ||
      fs.realpathSync.native(file) !== file
    )
      return;
    return readVerifiedBytes(descriptor, Number(opened.size), verification);
  } finally {
    fs.closeSync(descriptor);
  }
}

function canonicalPath(filename: string, verification: FixVerification): string | undefined {
  if (verification.paths.has(filename)) return verification.paths.get(filename);
  if (verification.lookups === 0) {
    verification.incomplete = true;
    return;
  }
  verification.lookups--;
  let canonical: string | undefined;
  try {
    canonical = fs.realpathSync.native(filename);
  } catch (error) {
    // Missing paths cannot identify an existing target. Other errors leave that identity unknown.
    if (!isRecord(error) || error.code !== 'ENOENT') verification.incomplete = true;
  }
  verification.paths.set(filename, canonical);
  return canonical;
}

function targetResolver(
  root: string,
  projectDirectory: string,
  repositoryPath: RepositoryPath,
  verification: FixVerification,
) {
  const project = path.resolve(projectDirectory);
  return (file: string): FixTarget | undefined => {
    if (verification.incomplete || file.includes('\0') || !file.isWellFormed()) return;
    const absolute = path.resolve(root, file);
    const canonicalProject = canonicalPath(project, verification);
    if (!canonicalProject) return;
    if (!isInDirectory(path.relative(project, absolute)) && !isInDirectory(path.relative(canonicalProject, absolute)))
      return;
    const real = canonicalPath(absolute, verification);
    if (!real || !isInDirectory(path.relative(canonicalProject, real))) return;
    const uriPath = repositoryPath(real, 'canonical');
    // Never publish a replacement against repository internals or a relative URI that can escape.
    if (!isInDirectory(uriPath) || uriPath.split('/').some((part) => part.toLowerCase() === '.git')) return;
    return { path: real, uriPath };
  };
}

function readSnapshot(file: string, verification: FixVerification): SourceSnapshot | undefined {
  if (verification.snapshots.has(file)) return verification.snapshots.get(file);
  let snapshot: SourceSnapshot | undefined;
  try {
    const bytes = readSource(file, verification);
    if (bytes && isUtf8(bytes)) {
      const text = bytes.toString('utf8');
      if (!text.includes('\0') && !/[\u2028\u2029]|\r(?!\n)/u.test(text))
        snapshot = { sha256: createHash('sha256').update(bytes).digest('hex'), lines: text.split(/\r?\n/) };
    }
  } catch {
    // No verified fix can use unreadable source, but its resolved path can still reserve lines.
  }
  verification.snapshots.set(file, snapshot);
  return snapshot;
}

function isLowSurrogate(value: number): boolean {
  return value >= 0xdc00 && value <= 0xdfff;
}

// Trim the shared prefix and suffix without splitting a Unicode code point.
function changedColumns(before: string, after: string) {
  let start = 0;
  let beforeEnd = before.length;
  let afterEnd = after.length;
  while (start < beforeEnd && start < afterEnd && before[start] === after[start]) start++;
  if (isLowSurrogate(before.charCodeAt(start)) || isLowSurrogate(after.charCodeAt(start))) start--;
  while (beforeEnd > start && afterEnd > start && before[beforeEnd - 1] === after[afterEnd - 1]) {
    beforeEnd--;
    afterEnd--;
  }
  if (isLowSurrogate(before.charCodeAt(beforeEnd)) || isLowSurrogate(after.charCodeAt(afterEnd))) {
    beforeEnd++;
    afterEnd++;
  }
  return { start, beforeEnd, afterEnd };
}

function verifyChange(change: unknown, read: (file: string) => FixSource | undefined): VerifiedChange | undefined {
  if (!isRecord(change)) return;
  const { file, create, line, before, after } = change;
  if (
    create ||
    typeof file !== 'string' ||
    !file ||
    typeof line !== 'number' ||
    !Number.isSafeInteger(line) ||
    line < 1 ||
    typeof before !== 'string' ||
    !before ||
    typeof after !== 'string' ||
    before === after ||
    lineBreak.test(before) ||
    lineBreak.test(after) ||
    !after.isWellFormed() ||
    after.includes('\0')
  )
    return;
  const source = read(file);
  const current = source?.lines[line - 1];
  if (!source || current === undefined) return;
  if (line === 1 && before.startsWith(byteOrderMark) !== after.startsWith(byteOrderMark)) return;
  const sourceHasBom = line === 1 && current.startsWith(byteOrderMark);
  const changeHasBom = sourceHasBom && before.startsWith(byteOrderMark);
  const sourceLine = sourceHasBom ? current.slice(byteOrderMark.length) : current;
  const preimage = changeHasBom ? before.slice(byteOrderMark.length) : before;
  const replacement = changeHasBom ? after.slice(byteOrderMark.length) : after;
  if (sourceLine !== preimage || !preimage) return;
  const { start, beforeEnd, afterEnd } = changedColumns(preimage, replacement);
  const inserted = replacement.slice(start, afterEnd);
  return {
    source,
    deletedRegion: { startLine: line, startColumn: start + 1, endColumn: beforeEnd + 1 },
    ...(inserted && { insertedContent: { text: inserted } }),
  };
}

function verifyFix(
  fix: FindingFix | undefined,
  read: (file: string) => FixSource | undefined,
): VerifiedFix | undefined {
  if (!Array.isArray(fix?.changes) || !fix.changes.length || fix.safety === 'unsafe' || needsFixReview(fix)) return;
  const changes: VerifiedChange[] = [];
  for (const change of fix.changes) {
    const verified = verifyChange(change, read);
    if (!verified) return;
    changes.push(verified);
  }
  return { ...(typeof fix.note === 'string' && fix.note && { description: { text: fix.note } }), changes };
}

function touchedLines(change: unknown, targetFor: (file: string) => FixTarget | undefined): TouchedLines | undefined {
  if (!isRecord(change)) return;
  const { file, line, before, create } = change;
  if (typeof file !== 'string' || !file || typeof line !== 'number' || !Number.isSafeInteger(line) || line < 1) return;
  if (typeof before !== 'string') return;
  const target = targetFor(file);
  if (!target) return;
  return {
    file: target.path,
    first: create ? 1 : line,
    last: create ? Infinity : line + before.split('\n').length - 1,
  };
}

// Each hunk verifies the full preimage line. Within one proposal only its changed
// columns are replaced, so distinct edits can share a line. Other proposals still
// reserve their entire preimage lines, including any unverifiable changes.
function verifiedLines(fix: VerifiedFix): TouchedLines[] | undefined {
  const lines = new Map<string, TouchedLines>();
  const previous = new Map<string, VerifiedChange['deletedRegion']>();
  const ordered = [...fix.changes].sort(
    (left, right) => left.deletedRegion.startColumn - right.deletedRegion.startColumn,
  );
  for (const { source, deletedRegion } of ordered) {
    const file = process.platform === 'win32' ? source.path.toLowerCase() : source.path;
    const line = deletedRegion.startLine;
    const key = `${file}\0${line}`;
    const prior = previous.get(key);
    if (prior && (prior.startColumn === deletedRegion.startColumn || prior.endColumn > deletedRegion.startColumn))
      return;
    previous.set(key, deletedRegion);
    lines.set(key, { file, first: line, last: line });
  }
  return [...lines.values()];
}

function proposeFixes(
  entry: RanReportEntry,
  repositoryPath: RepositoryPath,
  verification: FixVerification,
): FixProposal[] {
  const targetFor = targetResolver(entry.root, entry.repositoryDirectory ?? entry.root, repositoryPath, verification);
  function read(file: string): FixSource | undefined {
    const target = targetFor(file);
    const snapshot = target && readSnapshot(target.path, verification);
    return target && snapshot && { ...target, ...snapshot };
  }
  return entry.report.findings.map(({ fix }) => {
    const verified = verifyFix(fix, read);
    const changes = Array.isArray(fix?.changes) ? fix.changes : [];
    const touched = verified && verifiedLines(verified);
    if (touched) return { fix: verified, touched };
    return {
      fix: undefined,
      touched: changes.map((change) => touchedLines(change, targetFor)).filter((range) => range !== undefined),
    };
  });
}

// Reserve preimage lines even for fixes that require review or cannot be represented in SARIF.
function conflictingFixes(proposals: readonly FixProposal[]): Set<VerifiedFix> {
  const byFile = new Map<string, { first: number; last: number; fix: VerifiedFix | undefined }[]>();
  const conflicts = new Set<VerifiedFix>();
  for (const { fix, touched } of proposals) {
    for (const { file, first, last } of touched) {
      const key = process.platform === 'win32' ? file.toLowerCase() : file;
      const ranges = byFile.get(key) ?? [];
      ranges.push({ first, last, fix });
      byFile.set(key, ranges);
    }
  }
  for (const ranges of byFile.values()) {
    // Sorted starts make the furthest prior end sufficient to detect an overlap.
    ranges.sort((left, right) => left.first - right.first);
    let furthest = ranges[0];
    for (let index = 1; index < ranges.length; index++) {
      const current = ranges[index];
      const overlaps = current.first <= furthest.last;
      if (overlaps && furthest.fix) conflicts.add(furthest.fix);
      if (overlaps && current.fix) conflicts.add(current.fix);
      if (current.last > furthest.last) furthest = current;
    }
  }
  return conflicts;
}

export { conflictingFixes, createFixVerification, proposeFixes };
export type { VerifiedFix, VerifiedChange };
