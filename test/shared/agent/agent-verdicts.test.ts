import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { createContextFingerprintReader } from '../../../lib/shared/analysis/context-fingerprint.js';
import { formatStats, formatVerdicts } from '../../../lib/shared/agent/agent-verdicts.js';
import { listVerdicts, sourceFingerprint, verdictStats } from '../../../lib/shared/agent/remembered-verdicts.js';
import { enableHistory, forgetReviewOutcomes, saveReviewOutcomes } from '../../../lib/shared/fix/fix-history.js';
import { agentOnlySuffix, readableHistory, storage } from '../../../lib/shared/fix/history-store.js';
import { loadSettings } from '../../../lib/shared/config.js';
import { applyBaselineOptions, baselineForScan } from '../../../lib/shared/reporting/baseline.js';
import { reasonPrefix } from '../../../lib/shared/agent/remembered-verdicts.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { BaselineDocument, BaselineFiltered, BaselineWritten } from '../../../lib/shared/types/baseline.js';
import type { ReviewOutcome } from '../../../lib/shared/types/review-history.js';
import { isolateHistory } from '../history-test-state.js';
import { tempProject } from '../temp-project.js';
isolateHistory();

const original = [
  'export function load(ids: string[]) {',
  '  const rows = fetchAll(ids, { limit: 10 });',
  '  return rows;',
  '}',
  '',
].join('\n');
const rewrapped = [
  'export function load(ids: string[]) {',
  '  const rows = fetchAll(',
  '    ids,',
  '    { limit: 10 },',
  '  );',
  '  return rows;',
  '}',
  '',
].join('\n');

function contextOf(file: string, line: number, alsoRequested: number[] = []): string | undefined {
  return createContextFingerprintReader(new Map([[file, new Set([line, ...alsoRequested])]]))(file, line);
}

// The baseline filter reports hidden findings; writing a baseline reports nothing to filter.
function filteredBy(result: BaselineWritten | BaselineFiltered | undefined): BaselineFiltered {
  assert.ok(result && 'findings' in result);
  return result;
}

function projectWith(context: TestContext, source: string): string {
  const directory = tempProject(context, { 'src/app.ts': source });
  fs.mkdirSync(path.join(directory, '.git'));
  enableHistory(directory);
  return directory;
}

const finding = (ruleId: string, line: number): Finding => ({
  id: ruleId + line,
  ruleId,
  file: 'src/app.ts',
  line,
  message: 'm',
});

function outcome(ruleId: string, line: number, status: string): ReviewOutcome {
  return { id: ruleId + line, checker: 'perf', ruleId, file: 'src/app.ts', line, status, evidence: 'because' };
}

test('the context fingerprint survives rewrapping and semicolons but not a changed statement or declaration', (context) => {
  const directory = projectWith(context, original);
  const file = path.join(directory, 'src/app.ts');
  const before = contextOf(file, 2);
  assert.ok(before);
  fs.writeFileSync(file, rewrapped);
  assert.equal(contextOf(file, 2), before);
  fs.writeFileSync(file, rewrapped.replace('{ limit: 10 }', '{ limit: 20 }'));
  assert.notEqual(contextOf(file, 2), before);
  fs.writeFileSync(file, original.replace('function load', 'function loadAll'));
  assert.notEqual(contextOf(file, 2), before);
  assert.equal(contextOf(path.join(directory, 'missing.ts'), 1), undefined);
});

test('a verdict survives a rewrap through the context fallback, but not a semantic edit', (context) => {
  const directory = projectWith(context, original);
  saveReviewOutcomes(directory, [outcome('array-repeated-find', 2, 'false-positive')]);
  const file = path.join(directory, 'src/app.ts');
  const reason = () =>
    loadSettings({ directory }).apply([finding('array-repeated-find', 2)], directory)[0].contextualReason;
  assert.equal(reason()?.startsWith(reasonPrefix), true);
  fs.writeFileSync(file, rewrapped);
  assert.equal(reason()?.startsWith(reasonPrefix), true);
  fs.writeFileSync(file, rewrapped.replace('{ limit: 10 }', '{ limit: 20 }'));
  assert.notEqual(reason()?.startsWith(reasonPrefix), true);
});

test('a verdict saved without a context hash keeps matching by its line hash only', (context) => {
  const directory = projectWith(context, original);
  saveReviewOutcomes(directory, [outcome('array-repeated-find', 2, 'false-positive')]);
  const [{ directory: historyDirectory }] = readableHistory(directory);
  for (const name of fs.readdirSync(historyDirectory).filter((entry) => entry.endsWith('.review.json'))) {
    const record = JSON.parse(fs.readFileSync(path.join(historyDirectory, name), 'utf8'));
    for (const saved of record.outcomes) delete saved.contextHash;
    fs.writeFileSync(path.join(historyDirectory, name), JSON.stringify(record));
  }
  const reason = () =>
    loadSettings({ directory }).apply([finding('array-repeated-find', 2)], directory)[0].contextualReason;
  assert.equal(reason()?.startsWith(reasonPrefix), true);
  fs.writeFileSync(path.join(directory, 'src/app.ts'), rewrapped);
  assert.notEqual(reason()?.startsWith(reasonPrefix), true);
});

test('verdicts list, revoke by id and rule, and per-rule stats', (context) => {
  const directory = projectWith(context, original);
  saveReviewOutcomes(directory, [
    outcome('array-repeated-find', 2, 'false-positive'),
    outcome('open-redirect', 3, 'intentional'),
    outcome('http-call-without-timeout', 1, 'fixed'),
    outcome('array-repeated-find', 4, 'verified'),
  ]);
  const listed = listVerdicts(directory);
  assert.deepEqual(
    listed.map((verdict) => [verdict.id, verdict.ruleId, verdict.status]),
    [
      ['array-repeated-find2', 'array-repeated-find', 'false-positive'],
      ['open-redirect3', 'open-redirect', 'intentional'],
    ],
  );
  assert.deepEqual(listVerdicts(directory, { rule: 'open-redirect' }).length, 1);
  assert.match(formatVerdicts(listed), /agent verdicts revoke <id>/);

  const stats = verdictStats(directory);
  const find = stats.find((entry) => entry.ruleId === 'array-repeated-find');
  assert.deepEqual([find?.reviewed, find?.falsePositive, find?.verified, find?.falsePositiveRate], [2, 1, 1, 0.5]);
  assert.match(formatStats(stats), /array-repeated-find {2}n=2 {2}false-positive 50%/);

  assert.equal(forgetReviewOutcomes(directory, { id: 'array-repeated-find2' }), 1);
  assert.equal(forgetReviewOutcomes(directory, { id: 'missing' }), 0);
  assert.equal(forgetReviewOutcomes(directory, { rule: 'open-redirect' }), 1);
  assert.deepEqual(listVerdicts(directory), []);
});

test('a baseline without context entries still matches and one with them survives a rewrap', (context) => {
  const directory = projectWith(context, original);
  const file = path.join(directory, 'src/app.ts');
  const baselineFile = path.join(directory, 'loadwise-baseline.json');
  const run = (mode: 'baseline' | 'writeBaseline', line: number) =>
    applyBaselineOptions({
      options: baselineForScan({ [mode]: {} }, {}),
      pillar: 'performance',
      findings: [{ ruleId: 'array-repeated-find', file, line, message: 'm', id: 'x' }],
      projectRoot: directory,
      absoluteFileOf: (item) => item.file ?? '',
    });
  run('writeBaseline', 2);
  const document: BaselineDocument = JSON.parse(fs.readFileSync(baselineFile, 'utf8'));
  const [entry] = document.pillars.performance?.findings ?? [];
  assert.equal(entry.contexts?.length, 1);
  assert.equal(entry.context, undefined);
  assert.deepEqual(run('baseline', 2), { findings: [], hidden: 1, stale: 0 });

  // Rewrapping changes the primary fingerprint; the context fallback still hides it.
  fs.writeFileSync(file, rewrapped);
  assert.deepEqual(run('baseline', 2), { findings: [], hidden: 1, stale: 0 });
  // A changed statement is new.
  fs.writeFileSync(file, rewrapped.replace('{ limit: 10 }', '{ limit: 20 }'));
  assert.equal(filteredBy(run('baseline', 2)).findings.length, 1);

  // A baseline from before per-occurrence contexts recorded a single `context` and still matches a rewrap.
  entry.context = entry.contexts?.[0];
  delete entry.contexts;
  fs.writeFileSync(baselineFile, JSON.stringify(document));
  fs.writeFileSync(file, rewrapped);
  assert.deepEqual(run('baseline', 2), { findings: [], hidden: 1, stale: 0 });

  // An older baseline has no context field and matches exactly as before.
  delete entry.context;
  fs.writeFileSync(baselineFile, JSON.stringify(document));
  fs.writeFileSync(file, original);
  assert.deepEqual(run('baseline', 2), { findings: [], hidden: 1, stale: 0 });
  fs.writeFileSync(file, rewrapped);
  assert.equal(filteredBy(run('baseline', 2)).findings.length, 1);
});

test('lines of one multi-line statement and statements sharing a prefix get different context hashes', (context) => {
  const directory = projectWith(
    context,
    [
      'export function run(items: number[], first: boolean, second: boolean) {',
      '  const parsed = [',
      '    JSON.parse(trusted),',
      '    JSON.parse(userText),',
      '  ];',
      '  if (items.some((x) => { return x > 1; }) && first) {',
      '    return parsed;',
      '  }',
      '  if (items.some((x) => { return x > 1; }) && second) {',
      '    return parsed;',
      '  }',
      '}',
      '',
    ].join('\n'),
  );
  const file = path.join(directory, 'src/app.ts');
  assert.notEqual(contextOf(file, 3, [4]), contextOf(file, 4, [3]));
  assert.notEqual(contextOf(file, 6), contextOf(file, 9));
  assert.notEqual(contextOf(file, 6, [9]), contextOf(file, 9, [6]));
  const before = contextOf(file, 6);
  // A body edit keeps the fingerprint of the line that opens the statement.
  fs.writeFileSync(
    file,
    fs.readFileSync(file, 'utf8').replace('return parsed;\n  }\n  if (items.some', 'return [];\n  }\n  if (items.some'),
  );
  assert.equal(contextOf(file, 6), before);
});

test('one verdict hides one finding through the context fallback, not its twin', (context) => {
  const directory = projectWith(context, original);
  saveReviewOutcomes(directory, [outcome('array-repeated-find', 2, 'false-positive')]);
  const file = path.join(directory, 'src/app.ts');
  // Two identical statements after a rewrap would share a context only if the declaration and tokens match; here the
  // same finding is asked about at the rewrapped line and at a second, identical declaration body.
  fs.writeFileSync(file, rewrapped + rewrapped.replace('load', 'load'));
  const apply = loadSettings({ directory });
  const hidden = apply
    .apply([finding('array-repeated-find', 2), finding('array-repeated-find', 10)], directory)
    .map((item) => item.contextualReason?.startsWith(reasonPrefix) === true);
  assert.deepEqual(hidden, [true, false]);
});

test('a baseline entry hides one finding through the context fallback, not its twin', (context) => {
  const directory = projectWith(context, original);
  const file = path.join(directory, 'src/app.ts');
  const run = (mode: 'baseline' | 'writeBaseline', lines: number[]) =>
    applyBaselineOptions({
      options: baselineForScan({ [mode]: {} }, {}),
      pillar: 'performance',
      findings: lines.map((line) => ({ ruleId: 'array-repeated-find', file, line, message: 'm', id: 'x' })),
      projectRoot: directory,
      absoluteFileOf: (item) => item.file ?? '',
    });
  run('writeBaseline', [2]);
  fs.writeFileSync(file, rewrapped + rewrapped);
  const filtered = filteredBy(run('baseline', [2, 10]));
  assert.deepEqual([filtered.hidden, filtered.findings.length], [1, 1]);
});

test('an empty revoke or forget selector is refused instead of matching every verdict', (context) => {
  const directory = projectWith(context, original);
  saveReviewOutcomes(directory, [outcome('array-repeated-find', 2, 'false-positive')]);
  assert.throws(() => forgetReviewOutcomes(directory, { rule: '' }), /cannot be empty/);
  assert.throws(() => forgetReviewOutcomes(directory, { id: ' ' }), /cannot be empty/);
  assert.throws(() => forgetReviewOutcomes(directory, { file: '' }), /cannot be empty/);
  assert.equal(listVerdicts(directory).length, 1);
});

const twinHandlers = [
  'export function trusted(res: Response) {',
  '  const target = config.home;',
  '  res.redirect(target);',
  '}',
  'export function untrusted(res: Response, req: Request) {',
  '  const target = req.query.next;',
  '  res.redirect(target);',
  '}',
  '',
].join('\n');

test('a verdict for one of two identical lines hides only that line, whichever is asked first', (context) => {
  const directory = projectWith(context, twinHandlers);
  saveReviewOutcomes(directory, [outcome('open-redirect', 3, 'intentional')]);
  const hidden = (lines: number[]) =>
    loadSettings({ directory })
      .apply(
        lines.map((line) => finding('open-redirect', line)),
        directory,
      )
      .map((item) => [item.line, item.contextualReason?.startsWith(reasonPrefix) === true]);
  assert.deepEqual(hidden([7, 3]), [
    [7, false],
    [3, true],
  ]);
  assert.deepEqual(hidden([3, 7]), [
    [3, true],
    [7, false],
  ]);
});

test('a verdict judged on a report whose line has since changed is not remembered', (context) => {
  const directory = projectWith(context, original);
  const file = path.join(directory, 'src/app.ts');
  const reported = sourceFingerprint(file, 2, undefined);
  assert.ok(reported);
  fs.writeFileSync(file, original.replace('fetchAll(ids', 'fetchEvery(ids'));
  saveReviewOutcomes(directory, [{ ...outcome('array-repeated-find', 2, 'false-positive'), ...reported }]);
  assert.deepEqual(listVerdicts(directory), []);
  const reason = loadSettings({ directory }).apply([finding('array-repeated-find', 2)], directory)[0].contextualReason;
  assert.notEqual(reason?.startsWith(reasonPrefix), true);
  // The same report against unchanged code is remembered.
  fs.writeFileSync(file, original);
  saveReviewOutcomes(directory, [{ ...outcome('array-repeated-find', 2, 'false-positive'), ...reported }]);
  assert.equal(listVerdicts(directory).length, 1);
});

test('the context fingerprint keeps the block holding the diagnostic and operand-separating commas', (context) => {
  const directory = projectWith(context, 'function handle(req) { return JSON.parse(req.body.first) }\n');
  const file = path.join(directory, 'src/app.ts');
  const column = 'function handle(req) { return '.length + 1;
  const first = contextOf(file, 1);
  const withColumn = createContextFingerprintReader(new Map([[file, new Set([1])]]))(file, 1, column);
  fs.writeFileSync(file, 'function handle(req) { return JSON.parse(req.body.second) }\n');
  assert.notEqual(createContextFingerprintReader(new Map([[file, new Set([1])]]))(file, 1, column), withColumn);
  // Without a column the body stays elided, as before.
  assert.equal(contextOf(file, 1), first);

  fs.writeFileSync(file, 'const pair = [a, +b];\n');
  const separated = contextOf(file, 1);
  fs.writeFileSync(file, 'const pair = [a + b];\n');
  assert.notEqual(contextOf(file, 1), separated);
  fs.writeFileSync(file, 'const pair = [\n  a,\n  +b,\n];\n');
  assert.equal(contextOf(file, 1), separated);
});

test('a newer decision in the initialized store lifts an older agent-session verdict', (context) => {
  const directory = tempProject(context, { 'src/app.ts': original });
  fs.mkdirSync(path.join(directory, '.git'));
  storage(directory, agentOnlySuffix);
  saveReviewOutcomes(directory, [outcome('array-repeated-find', 2, 'false-positive')]);
  assert.equal(listVerdicts(directory).length, 1);
  enableHistory(directory);
  saveReviewOutcomes(directory, [{ ...outcome('array-repeated-find', 2, 'verified'), evidence: 'it was real' }]);
  assert.deepEqual(listVerdicts(directory), []);
  const reason = loadSettings({ directory }).apply([finding('array-repeated-find', 2)], directory)[0].contextualReason;
  assert.notEqual(reason?.startsWith(reasonPrefix), true);
  assert.equal(verdictStats(directory)[0].verified, 1);
});

test('a baseline row for a line repeated in two functions keeps the context of each occurrence', (context) => {
  const twin = (name: string) => [
    `export function ${name}(ids: string[]) {`,
    '  const rows = fetchAll(ids, { limit: 10 });',
    '  return rows;',
    '}',
  ];
  const directory = projectWith(context, [...twin('first'), ...twin('second'), ''].join('\n'));
  const file = path.join(directory, 'src/app.ts');
  const run = (mode: 'baseline' | 'writeBaseline', lines: number[]) =>
    applyBaselineOptions({
      options: baselineForScan({ [mode]: {} }, {}),
      pillar: 'performance',
      findings: lines.map((line) => ({ ruleId: 'array-repeated-find', file, line, message: 'm', id: 'x' })),
      projectRoot: directory,
      absoluteFileOf: (item) => item.file ?? '',
    });
  run('writeBaseline', [2, 6]);
  const document: BaselineDocument = JSON.parse(
    fs.readFileSync(path.join(directory, 'loadwise-baseline.json'), 'utf8'),
  );
  const [entry] = document.pillars.performance?.findings ?? [];
  assert.deepEqual([entry.count, entry.contexts?.length], [2, 2]);
  // Only the second function's statement is rewrapped; its own context still accounts for it.
  const rewrappedSecond = [
    'export function second(ids: string[]) {',
    '  const rows = fetchAll(',
    '    ids,',
    '    { limit: 10 },',
    '  );',
    '  return rows;',
    '}',
  ];
  fs.writeFileSync(file, [...twin('first'), ...rewrappedSecond, ''].join('\n'));
  assert.deepEqual(run('baseline', [2, 6]), { findings: [], hidden: 2, stale: 0 });
});

// Review fix: the claim key had no column, so a verdict for one finding also hid a second finding of the same rule
// on the same line.
test('a verdict for one of two same-rule findings on a line hides only one of them', (context) => {
  const directory = projectWith(context, original);
  const atColumn = (column: number, evidence: string): ReviewOutcome => ({
    ...outcome('array-repeated-find', 2, 'false-positive'),
    id: 'c' + column,
    column,
    evidence,
  });
  const reasons = (columns: number[]) =>
    loadSettings({ directory })
      .apply(
        columns.map((column) => ({ ...finding('array-repeated-find', 2), id: 'c' + column, column })),
        directory,
      )
      .map((item) => {
        const reason = item.contextualReason ?? '';
        return [item.column, reason.startsWith(reasonPrefix) ? reason.slice(reasonPrefix.length) : undefined];
      });
  saveReviewOutcomes(directory, [atColumn(16, 'first')]);
  assert.deepEqual(reasons([16, 30]), [
    [16, 'first'],
    [30, undefined],
  ]);
});

test('the verdict list replaces control characters in saved evidence', () => {
  const evidence = 'a\u001b]0;x';
  const listed = formatVerdicts([
    { id: 'f1', checker: 'perf', ruleId: 'r', file: 'src/app.ts', line: 1, status: 'intentional', evidence },
  ]);
  assert.ok(listed.includes('a\uFFFD]0;x'));
});
