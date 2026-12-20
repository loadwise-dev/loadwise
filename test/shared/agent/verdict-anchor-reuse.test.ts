import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { createContextFingerprintReader } from '../../../lib/shared/analysis/context-fingerprint.js';
import {
  createVerdictSourceReader,
  hashLine,
  sourceFingerprint,
  verdictAnchor,
} from '../../../lib/shared/agent/remembered-verdicts.js';
import { enableHistory, historyReport, saveReviewOutcomes } from '../../../lib/shared/fix/fix-history.js';
import type { ReviewOutcome } from '../../../lib/shared/types/review-history.js';
import { isolateHistory } from '../history-test-state.js';
import { tempProject } from '../temp-project.js';

isolateHistory();

const script = 'src/load.ts';
const source = [
  'export function load(ids: string[]) {',
  '  const rows = fetchAll(',
  '    ids,',
  '    { limit: 10 },',
  '  );',
  '  return rows;',
  '}',
].join('\r\n');

function review(id: string, line: number, column?: number): ReviewOutcome & { line: number } {
  return {
    checker: 'perf',
    ruleId: 'array-repeated-find',
    file: script,
    id,
    line,
    column,
    status: 'deferred',
    evidence: 'This lookup is under review.',
  };
}

test('one source read per decision keeps singleton statement ordinals and stable receipts', (context) => {
  const root = tempProject(context, { [script]: source });
  enableHistory(root);
  const file = fs.realpathSync.native(path.join(root, script));
  const reviews = [review('first', 2, 3), review('argument', 3, 5), review('options', 4, 7), review('return', 6)];
  const expected = reviews.map(({ line, column }) => sourceFingerprint(file, line, column));
  const baseline = createContextFingerprintReader(new Map([[file, new Set([2, 3, 4])]]));
  assert.ok(expected[1]?.contextHash);
  assert.notEqual(baseline(file, 3, 5), expected[1].contextHash);
  const reads = context.mock.method(fs, 'readFileSync');
  assert.equal(saveReviewOutcomes(root, reviews), reviews.length);
  assert.equal(reads.mock.calls.filter((call) => call.arguments[0] === file).length, reviews.length);
  const { reviews: saved } = historyReport(root, ['perf']);
  assert.deepEqual(
    saved.map(({ lineHash, contextHash }) => ({ lineHash, contextHash })),
    expected,
  );
  assert.equal(saveReviewOutcomes(root, reviews), 0);
});

test('an edit elsewhere in an unchanged-size file invalidates the declaration even with a restored timestamp', (context) => {
  const root = tempProject(context, { [script]: source });
  const file = path.join(root, script);
  const read = createVerdictSourceReader();
  const anchor = () => verdictAnchor(root, file, 3, 5, read);
  const original = anchor();
  assert.ok(original?.contextHash);
  const modified = fs.statSync(file).mtime;
  fs.writeFileSync(file, source.replace('function load', 'function list'));
  fs.utimesSync(file, modified, modified);
  const changed = anchor();
  assert.equal(changed?.lineHash, original.lineHash);
  assert.notEqual(changed?.contextHash, original.contextHash);
  assert.deepEqual(changed, { rootFile: script, ...sourceFingerprint(file, 3, 5) });
  const failed = context.mock.method(fs, 'readFileSync', () => {
    throw new Error('unreadable');
  });
  assert.equal(anchor(), undefined);
  failed.mock.restore();
  assert.deepEqual(anchor(), changed);
});

test('rechecking a directory link anchors the same source to its current target', (context) => {
  const root = tempProject(context, { [script]: source, 'other/load.ts': source });
  const link = path.join(root, 'current');
  const read = createVerdictSourceReader();
  const anchor = () => verdictAnchor(root, path.join(link, 'load.ts'), 3, 5, read);
  fs.symlinkSync(path.join(root, 'src'), link, 'junction');
  const original = anchor();
  assert.equal(original?.rootFile, script);
  fs.renameSync(link, path.join(root, 'previous'));
  assert.equal(anchor(), undefined);
  fs.symlinkSync(path.join(root, 'other'), link, 'junction');
  assert.deepEqual(anchor(), { ...original, rootFile: 'other/load.ts' });
});

test('a cached parse keeps diagnostic columns separate and falls back to line hashes for unsupported syntax', (context) => {
  const oneLine = 'function load() { return fetchAll(); }';
  const root = tempProject(context, { [script]: oneLine, 'component.vue': oneLine, 'invalid.ts': 'function {' });
  const file = path.join(root, script);
  const read = createVerdictSourceReader();
  const anchor = (name: string, line: number, column?: number) =>
    verdictAnchor(root, path.join(root, name), line, column, read);
  const column = oneLine.indexOf('fetchAll') + 1;
  assert.deepEqual(anchor(script, 1), { rootFile: script, ...sourceFingerprint(file, 1, undefined) });
  assert.deepEqual(anchor(script, 1, column), { rootFile: script, ...sourceFingerprint(file, 1, column) });
  assert.notEqual(anchor(script, 1)?.contextHash, anchor(script, 1, column)?.contextHash);
  assert.deepEqual(anchor('component.vue', 1), { rootFile: 'component.vue', lineHash: hashLine(oneLine) });
  assert.deepEqual(anchor('invalid.ts', 1), { rootFile: 'invalid.ts', lineHash: hashLine('function {') });
  assert.equal(anchor(script, 2), undefined);
});
