import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import {
  isSkippedFileRecorded,
  noteUnreadable,
  recordSkippedFile,
  resetCoverageNotes,
} from '../../../lib/shared/reporting/coverage-notes.js';
import type { SkippedFile } from '../../../lib/shared/types.js';

beforeEach(resetCoverageNotes);

function capture(action: () => void): string[] {
  const notes: string[] = [];
  const original = console.error;
  console.error = (message: string) => notes.push(message);
  try {
    action();
  } finally {
    console.error = original;
  }
  return notes;
}

const unreadable = (code: string) => Object.assign(new Error('boom'), { code });

test('an absent path is silent', () => {
  const notes = capture(() => {
    noteUnreadable({ error: unreadable('ENOENT'), location: 'a', consequence: 'skipped it' });
    noteUnreadable({ error: unreadable('ENOTDIR'), location: 'a', consequence: 'skipped it' });
  });
  assert.deepEqual(notes, []);
});

test('an extra absent code is silent', () => {
  const error = unreadable('MODULE_NOT_FOUND');
  assert.deepEqual(
    capture(() => noteUnreadable({ error, location: 'a', consequence: 'x', absentCodes: ['MODULE_NOT_FOUND'] })),
    [],
  );
});

test('a skipped file is recorded and noted once, also after the list was appended to or spliced', () => {
  const skippedFiles: SkippedFile[] = [];
  const distinctCount = 10_000;
  const notes = capture(() => {
    for (let index = 0; index < distinctCount; index++) {
      recordSkippedFile(skippedFiles, { file: `file-${index}.js`, reason: 'parse error' }, `skipped ${index}`);
    }
    recordSkippedFile(skippedFiles, { file: 'file-0.js', reason: 'parse error' }, 'again');
    recordSkippedFile(skippedFiles, { file: 'file-0.js', reason: 'too large' }, 'other reason');
  });
  assert.equal(skippedFiles.length, distinctCount + 1);
  assert.equal(notes.length, distinctCount + 1);
  assert.ok(!notes.includes('Note: again'));

  skippedFiles.push({ file: 'pushed.js', reason: 'polyglot' });
  assert.ok(isSkippedFileRecorded(skippedFiles, { file: 'pushed.js', reason: 'polyglot' }));
  skippedFiles.splice(1);
  skippedFiles.push({ file: 'regrown.js', reason: 'parse error' });
  assert.ok(!isSkippedFileRecorded(skippedFiles, { file: 'file-1.js', reason: 'parse error' }));
  assert.ok(isSkippedFileRecorded(skippedFiles, { file: 'regrown.js', reason: 'parse error' }));
  assert.ok(isSkippedFileRecorded(skippedFiles, { file: 'file-0.js', reason: 'parse error' }));
});

test('recording skipped files reads each listed entry a bounded number of times, not once per record', () => {
  const recordCount = 2_000;
  const maxReadsPerRecord = 10;
  let entryReads = 0;
  const skippedFiles = new Proxy<SkippedFile[]>([], {
    get(target, property, receiver) {
      if (typeof property === 'string' && /^\d+$/.test(property)) entryReads++;
      return Reflect.get(target, property, receiver);
    },
  });
  capture(() => {
    for (let index = 0; index < recordCount; index++) {
      recordSkippedFile(skippedFiles, { file: `file-${index}.js`, reason: 'parse error' }, 'skipped');
    }
  });
  assert.equal(skippedFiles.length, recordCount);
  assert.ok(entryReads <= recordCount * maxReadsPerRecord, `${entryReads} entry reads`);
});

test('an unreadable path notes once per cause and consequence', () => {
  const notes = capture(() => {
    noteUnreadable({ error: unreadable('EACCES'), location: 'a', consequence: 'skipped it' });
    noteUnreadable({ error: unreadable('EACCES'), location: 'b', consequence: 'skipped it' });
    noteUnreadable({ error: unreadable('EACCES'), location: 'c', consequence: 'ignored it' });
  });
  assert.deepEqual(notes, [
    'Note: could not read a (EACCES); skipped it.',
    'Note: could not read c (EACCES); ignored it.',
  ]);
});
