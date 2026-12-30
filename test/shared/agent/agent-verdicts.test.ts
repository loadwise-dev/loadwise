import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { formatStats, formatVerdicts, runAgentVerdicts } from '../../../lib/shared/agent/agent-verdicts.js';
import {
  listVerdicts,
  primeVerdictContexts,
  sourceFingerprint,
  verdictStats,
} from '../../../lib/shared/agent/remembered-verdicts.js';
import { enableHistory, forgetReviewOutcomes, saveReviewOutcomes } from '../../../lib/shared/fix/fix-history.js';
import { agentOnlySuffix, readableHistory, storage } from '../../../lib/shared/fix/history-store.js';
import { loadSettings } from '../../../lib/shared/config.js';
import { applyBaselineOptions } from '../../../lib/shared/reporting/baseline.js';
import { assignLineFindingIds } from '../../../lib/shared/reporting/finding-ids.js';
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

function contextOf(file: string, line: number, column?: number): string | undefined {
  return sourceFingerprint(file, line, column)?.contextHash;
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

test('saving a fixed finding after editing its line does not request another review', (context) => {
  const directory = projectWith(context, 'const items = [];\n');
  const warn = context.mock.method(console, 'error', () => {});
  const changed = { ...outcome('array-repeated-find', 1, 'fixed'), lineHash: 'previous' };
  assert.equal(saveReviewOutcomes(directory, [changed]), 1);
  assert.equal(warn.mock.callCount(), 0);
  saveReviewOutcomes(directory, [{ ...changed, status: 'intentional' }]);
  assert.equal(warn.mock.callCount(), 1);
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
      options: { [mode]: {}, partialScan: false },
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
      options: { [mode]: {}, partialScan: false },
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

test('removing the reviewed declaration does not transfer its verdict to the surviving copy', (context) => {
  const declaration = (name: string) => 'function ' + name + '() {\n  return rows.find(match);\n}\n';
  const directory = projectWith(context, declaration('left') + declaration('right'));
  const file = path.join(directory, 'src/app.ts');
  const rule = 'array-repeated-find';
  const occurrence = (line: number) => ({ ...finding(rule, line), file, column: 10 });
  const [reviewed] = assignLineFindingIds([occurrence(2), occurrence(5)], directory, () => (_file, line) => [
    line === 2 ? 'left' : 'right',
  ]);
  assert.ok(reviewed.id);
  saveReviewOutcomes(directory, [{ ...outcome(rule, 2, 'intentional'), id: reviewed.id, column: 10 }]);
  fs.writeFileSync(file, declaration('right'));
  const [remaining] = assignLineFindingIds([occurrence(2)], directory);
  assert.notEqual(reviewed.id, remaining.id);
  const [result] = loadSettings({ directory }).apply([remaining], directory);
  assert.notEqual(result.contextualReason?.startsWith(reasonPrefix), true);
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
  const withColumn = contextOf(file, 1, column);
  fs.writeFileSync(file, 'function handle(req) { return JSON.parse(req.body.second) }\n');
  assert.notEqual(contextOf(file, 1, column), withColumn);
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

test('a repository history preserves package-local verdicts until a later decision replaces them', (context) => {
  const root = tempProject(context, { 'packages/app/package.json': '{}', 'packages/app/src/app.vue': '<template />' });
  const directory = path.join(root, 'packages/app');
  const file = 'src/app.vue';
  const rule = 'example';
  enableHistory(directory);
  saveReviewOutcomes(directory, [{ ...outcome(rule, 1, 'intentional'), file }]);
  fs.mkdirSync(path.join(root, '.git'));
  enableHistory(root);
  const repositoryFile = 'packages/app/' + file;
  assert.deepEqual(
    listVerdicts(directory).map((item) => item.file),
    [repositoryFile],
  );
  const [reviewed] = loadSettings({ directory }).apply([{ ...finding(rule, 1), file }], directory);
  assert.ok(reviewed.contextualReason?.startsWith(reasonPrefix));
  saveReviewOutcomes(root, [{ ...outcome(rule, 1, 'verified'), file: repositoryFile }]);
  assert.deepEqual(listVerdicts(directory), []);
});

test('reviewing a rewrapped statement replaces both fingerprints of its older verdict', (context) => {
  const directory = projectWith(context, original);
  const file = path.join(directory, 'src/app.ts');
  const rule = 'array-repeated-find';
  saveReviewOutcomes(directory, [outcome(rule, 2, 'false-positive')]);
  fs.writeFileSync(file, rewrapped);
  saveReviewOutcomes(directory, [{ ...outcome(rule, 2, 'verified'), id: 'rewrapped' }]);
  assert.deepEqual(listVerdicts(directory), []);
  for (const source of [rewrapped, original]) {
    fs.writeFileSync(file, source);
    const [reviewed] = loadSettings({ directory }).apply([finding(rule, 2)], directory);
    assert.notEqual(reviewed.contextualReason?.startsWith(reasonPrefix), true);
  }
});

test('a new review after a function rename replaces the previous verdict for the same id', (context) => {
  const directory = projectWith(context, original);
  const file = path.join(directory, 'src/app.ts');
  const rule = 'array-repeated-find';
  const current = () => assignLineFindingIds([{ ...finding(rule, 2), file }], directory)[0];
  const { id } = current();
  assert.ok(id);
  const before = contextOf(file, 2);
  assert.ok(before);
  const reviewed = { ...outcome(rule, 2, 'false-positive'), id };
  saveReviewOutcomes(directory, [reviewed]);
  fs.writeFileSync(file, original.replace('function load', 'function reload'));
  assert.equal(current().id, id);
  assert.notEqual(contextOf(file, 2), before);
  saveReviewOutcomes(directory, [{ ...reviewed, status: 'verified' }]);
  const [result] = loadSettings({ directory }).apply([current()], directory);
  assert.notEqual(result.contextualReason?.startsWith(reasonPrefix), true);
  assert.deepEqual(listVerdicts(directory), []);
});

test('reviewing one line again keeps a separately reviewed sibling in the same statement', (context) => {
  const directory = projectWith(
    context,
    'function load() {\n  return [\n    rows.find(left),\n    rows.find(right)\n  ];\n}',
  );
  const rule = 'array-repeated-find';
  const file = path.join(directory, 'src/app.ts');
  const sites = [3, 4].map((line) => ({ file, line, column: 5 }));
  primeVerdictContexts(sites);
  assert.ok(contextOf(file, 3, 5));
  assert.equal(contextOf(file, 3, 5), contextOf(file, 4, 5));
  const [first, second] = assignLineFindingIds(
    sites.map((site) => ({ ...finding(rule, site.line), ...site })),
    directory,
  );
  assert.ok(first.id && second.id);
  const left = { ...outcome(rule, 3, 'intentional'), id: first.id, column: 5 };
  const right = { ...outcome(rule, 4, 'false-positive'), id: second.id, column: 5 };
  saveReviewOutcomes(directory, [left, right]);
  assert.deepEqual(
    listVerdicts(directory).map(({ line }) => line),
    [3, 4],
  );
  saveReviewOutcomes(directory, [{ ...left, status: 'verified' }]);
  assert.deepEqual(
    listVerdicts(directory).map(({ id }) => id),
    [second.id],
  );
});

test('a later verdict without specific evidence neither hides the finding nor revives an earlier decision', (context) => {
  const directory = projectWith(context, original);
  const ruleId = 'array-repeated-find';
  saveReviewOutcomes(directory, [outcome(ruleId, 2, 'false-positive')]);
  const [store] = readableHistory(directory);
  const [receipt] = fs.readdirSync(store.directory).filter((name) => name.endsWith('.review.json'));
  const saved = JSON.parse(fs.readFileSync(path.join(store.directory, receipt), 'utf8')).outcomes[0];
  const later = path.join(
    store.directory,
    '9999999999999-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json',
  );
  for (const evidence of [undefined, null, '', '   ', '...', 'Reviewed!', 'n/a']) {
    const outcomes = [{ ...saved, status: 'intentional', evidence }];
    fs.writeFileSync(later, JSON.stringify({ outcomes }), { mode: 0o600 });
    assert.deepEqual(listVerdicts(directory), []);
  }
  assert.equal(forgetReviewOutcomes(directory, { rule: ruleId }), 2);
});

test('a damaged history never applies only its earlier verdicts', (context) => {
  const directory = projectWith(context, original);
  saveReviewOutcomes(directory, [outcome('array-repeated-find', 2, 'intentional')]);
  assert.equal(listVerdicts(directory).length, 1);
  const [store] = readableHistory(directory);
  const later = '9999999999999-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json';
  fs.writeFileSync(path.join(store.directory, later), '{', { mode: 0o600 });
  assert.deepEqual(listVerdicts(directory), []);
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
      options: { [mode]: {}, partialScan: false },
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

test('a same-line verdict follows the reviewed call in either order and after reindentation', (context) => {
  const source = 'const pair = [rows.find(left), rows.find(right)];';
  const directory = projectWith(context, source);
  const file = path.join(directory, 'src/app.ts');
  const rule = 'array-repeated-find';
  const occurrences = (text: string) => {
    const columns = [text.indexOf('rows.find') + 1, text.lastIndexOf('rows.find') + 1];
    return assignLineFindingIds(
      columns.map((column) => ({ ...finding(rule, 1), file, column })),
      directory,
    );
  };
  const reasons = (items: Finding[]) =>
    loadSettings({ directory })
      .apply(
        items.map((item) => ({ ...item })),
        directory,
      )
      .map((item) => {
        const reason = item.contextualReason ?? '';
        return reason.startsWith(reasonPrefix) ? reason.slice(reasonPrefix.length) : undefined;
      });
  const [first, second] = occurrences(source);
  assert.ok(first.id && second.id && first.column && second.column);
  assert.equal(second.id, first.id + '-2');
  saveReviewOutcomes(directory, [
    { ...outcome(rule, 1, 'false-positive'), id: second.id, column: second.column, evidence: 'second call' },
  ]);
  assert.deepEqual(reasons([first, second]), [undefined, 'second call']);
  assert.deepEqual(reasons([second, first]), ['second call', undefined]);
  assert.deepEqual(reasons([{ ...second, id: 'another-root' }]), ['second call']);
  // The unreviewed call moves into the old column of the reviewed one.
  const indented = ' '.repeat(second.column - first.column) + source;
  fs.writeFileSync(file, indented);
  assert.deepEqual(reasons(occurrences(indented)), [undefined, 'second call']);
  fs.writeFileSync(file, source);
  saveReviewOutcomes(directory, [
    { ...outcome(rule, 1, 'intentional'), id: first.id, column: first.column, evidence: 'left' },
    { ...outcome(rule, 1, 'false-positive'), id: second.id, column: second.column, evidence: 'right' },
  ]);
  assert.deepEqual(reasons([second, first]), ['right', 'left']);
  assert.equal(listVerdicts(directory).length, 2);
  saveReviewOutcomes(directory, [{ ...outcome(rule, 1, 'verified'), id: first.id, column: first.column }]);
  assert.deepEqual(reasons([first, second]), [undefined, 'right']);
  assert.deepEqual(
    listVerdicts(directory).map((entry) => entry.id),
    [second.id],
  );
});

test('a rewrap keeps a verdict on the second call and leaves ambiguous split calls visible', (context) => {
  const directory = projectWith(context, '');
  const file = path.join(directory, 'src/app.ts');
  const rule = 'array-repeated-find';
  const calls = (body: string) => {
    const source = 'function load() {\n' + body + '\n}';
    fs.writeFileSync(file, source);
    const sites = source
      .split('\n')
      .flatMap((text, index) =>
        [...text.matchAll(/rows\.find/g)].map((match) => ({ file, line: index + 1, column: match.index + 1 })),
      );
    primeVerdictContexts(sites);
    return assignLineFindingIds(
      sites.map((site) => ({ ...finding(rule, site.line), ...site })),
      directory,
    );
  };
  const hidden = (...items: Finding[]) =>
    loadSettings({ directory })
      .apply(
        items.map((item) => ({ ...item })),
        directory,
      )
      .map((item) => item.contextualReason?.startsWith(reasonPrefix) === true);
  const [originalFirst, reviewed] = calls('  return [rows.find(left), rows.find(right)];');
  assert.ok(originalFirst.id && originalFirst.column && reviewed.id && reviewed.id.endsWith('-2') && reviewed.column);
  saveReviewOutcomes(directory, [{ ...outcome(rule, 2, 'intentional'), id: reviewed.id, column: reviewed.column }]);
  const [first, second] = calls('  return [\n    rows.find(left), rows.find(right)\n  ];');
  assert.ok(second.id?.endsWith('-2'));
  assert.notEqual(second.id, reviewed.id);
  assert.deepEqual(hidden(first, second), [false, true]);
  assert.deepEqual(hidden(second, first), [true, false]);
  const [left, right] = calls('  return [\n    rows.find(left),\n    rows.find(right)\n  ];');
  assert.deepEqual(hidden(left, right), [false, false]);
  assert.deepEqual(hidden(right, left), [false, false]);
  calls('  return [rows.find(left), rows.find(right)];');
  saveReviewOutcomes(directory, [
    { ...outcome(rule, 2, 'intentional'), id: originalFirst.id, column: originalFirst.column },
  ]);
  calls('  return [\n    rows.find(left),\n    rows.find(right)\n  ];');
  assert.deepEqual(hidden(left, right), [false, false]);
  assert.deepEqual(hidden(right, left), [false, false]);
  // An unsuffixed id on the second line cannot safely transfer to the first call when those lines are joined.
  forgetReviewOutcomes(directory, { rule });
  assert.ok(right.id && right.column);
  saveReviewOutcomes(directory, [{ ...outcome(rule, 4, 'intentional'), id: right.id, column: right.column }]);
  calls('  return [\n    rows.find(left), rows.find(right)\n  ];');
  assert.deepEqual(hidden(first, second), [false, false]);
  assert.deepEqual(hidden(second, first), [false, false]);
});

test('the verdict list replaces control characters in saved evidence', () => {
  const evidence = 'a\u001b]0;x';
  const listed = formatVerdicts([
    { id: 'f1', checker: 'perf', ruleId: 'r', file: 'src/app.ts', line: 1, status: 'intentional', evidence },
  ]);
  assert.ok(listed.includes('a\uFFFD]0;x'));
});

test('runAgentVerdicts exits 2 when no subcommand is given and 0 for --help', (context) => {
  const logged: string[] = [];
  const originalLog = console.log;
  console.log = (...values: unknown[]) => logged.push(values.join(' '));
  context.after(() => {
    console.log = originalLog;
  });
  assert.equal(runAgentVerdicts([]), 2);
  assert.equal(runAgentVerdicts(['--help']), 0);
  assert.match(logged[0], /Usage: loadwise agent verdicts list/);
});
