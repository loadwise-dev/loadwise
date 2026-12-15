import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { isRecord } from '../system/is-record.js';
import { realTarget } from '../system/real-target.js';
import type { FileUpdate, ProjectEdit } from '../types/fix-run.js';
import { currentText } from './read-fix-text.js';
import { relativePosix } from '../system/posix-path.js';

interface ReverseEdit {
  start: number;
  end: number;
  original: string;
  beforeHash: string;
}

interface RecordedTarget {
  file: string;
  afterHash: string;
}

type RecordedFile = RecordedTarget & ({ kind: 'created' } | { kind: 'updated'; edit: ReverseEdit });

interface ReversalProof {
  version: 1;
  files: RecordedFile[];
  manifestHash: string;
}

const digestPattern = /^[a-f0-9]{64}$/;

function digest(text: string): string {
  return createHash('sha256').update(text).digest('hex');
}

function withinProject(root: string, relative: string): boolean {
  return (
    relative.length > 0 &&
    !path.isAbsolute(relative) &&
    relative.split('/').every((part) => part && part !== '..' && part !== '.' && part.toLowerCase() !== '.git') &&
    !relative.includes('\\') &&
    !relative.includes('\0') &&
    (process.platform !== 'win32' || !relative.includes(':')) &&
    !path.relative(root, path.resolve(root, relative)).startsWith('..' + path.sep)
  );
}

function undoEdit(before: string, after: string): ReverseEdit {
  const overlap = Math.min(before.length, after.length);
  let start = 0;
  while (start < overlap && before.charCodeAt(start) === after.charCodeAt(start)) start++;
  let suffix = 0;
  while (
    suffix < overlap - start &&
    before.charCodeAt(before.length - 1 - suffix) === after.charCodeAt(after.length - 1 - suffix)
  )
    suffix++;
  return {
    start,
    end: after.length - suffix,
    original: before.slice(start, before.length - suffix),
    beforeHash: digest(before),
  };
}

function reversalProof(directory: string, updates: readonly FileUpdate[]): ReversalProof {
  const root = realTarget(directory);
  const files = updates.map(({ file, before, after }): RecordedFile => {
    const relative = relativePosix(root, file);
    if (!withinProject(root, relative) || realTarget(file) !== file)
      throw new Error('Cannot record reversal evidence outside this project: ' + file);
    const target = { file: relative, afterHash: digest(after) };
    return before === undefined
      ? { ...target, kind: 'created' }
      : { ...target, kind: 'updated', edit: undoEdit(before, after) };
  });
  return { version: 1, files, manifestHash: digest(JSON.stringify(files)) };
}

function readInverse(edit: unknown): ReverseEdit {
  if (
    !isRecord(edit) ||
    typeof edit.start !== 'number' ||
    !Number.isSafeInteger(edit.start) ||
    typeof edit.end !== 'number' ||
    !Number.isSafeInteger(edit.end) ||
    edit.start < 0 ||
    edit.end < edit.start ||
    typeof edit.original !== 'string' ||
    typeof edit.beforeHash !== 'string' ||
    !digestPattern.test(edit.beforeHash)
  )
    throw new Error('This receipt contains an invalid inverse edit.');
  return { start: edit.start, end: edit.end, original: edit.original, beforeHash: edit.beforeHash };
}

function reverseTarget(directory: string, proof: unknown, recovering = false): ProjectEdit[] {
  if (
    !isRecord(proof) ||
    proof.version !== 1 ||
    !Array.isArray(proof.files) ||
    !proof.files.length ||
    proof.manifestHash !== digest(JSON.stringify(proof.files))
  )
    throw new Error('This receipt lacks supported reversal evidence.');
  const root = realTarget(directory);
  const visited = new Set<string>();
  const changedFiles: string[] = [];
  const updates = proof.files.map((entry: unknown): ProjectEdit | undefined => {
    if (
      !isRecord(entry) ||
      typeof entry.file !== 'string' ||
      !withinProject(root, entry.file) ||
      typeof entry.afterHash !== 'string' ||
      !digestPattern.test(entry.afterHash)
    )
      throw new Error('This receipt contains invalid reversal evidence.');
    const file = path.resolve(root, entry.file);
    const key = process.platform === 'win32' ? file.toLowerCase() : file;
    const stat = fs.lstatSync(file, { throwIfNoEntry: false });
    if (visited.has(key) || realTarget(file) !== file || (stat && (!stat.isFile() || stat.nlink !== 1)))
      throw new Error('Reversal target is duplicated or linked: ' + entry.file);
    visited.add(key);
    const created = entry.kind === 'created' && !Object.hasOwn(entry, 'edit');
    if (!created && entry.kind !== 'updated') throw new Error('This receipt contains an invalid inverse edit.');
    const edit = created ? undefined : readInverse(entry.edit);
    const before = currentText(file);
    if (
      recovering &&
      (edit ? before !== undefined && digest(before) === edit.beforeHash : !stat && before === undefined)
    )
      return;
    if (before === undefined || digest(before) !== entry.afterHash) {
      // Keep going so the refusal names every changed file, not only the first.
      changedFiles.push(entry.file);
      return;
    }
    if (!edit) return { file, before, after: undefined };
    if (edit.end > before.length) throw new Error('This receipt contains an invalid inverse edit.');
    const after = before.slice(0, edit.start) + edit.original + before.slice(edit.end);
    if (after === before || digest(after) !== edit.beforeHash)
      throw new Error('The inverse edit does not reconstruct the recorded original: ' + entry.file);
    return { file, before, after };
  });
  if (changedFiles.length)
    throw new Error('Reversal target changed since the recorded fix: ' + changedFiles.join(', '));
  return updates.filter((update): update is ProjectEdit => update !== undefined);
}

export { reversalProof, reverseTarget };
export type { ReversalProof };
