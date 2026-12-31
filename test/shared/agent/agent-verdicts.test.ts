import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { assignLineFindingIds } from '../../../lib/shared/reporting/finding-ids.js';
import type { Finding } from '../../../lib/shared/types.js';
import { isolateHistory } from '../history-test-state.js';
import { tempProject } from '../temp-project.js';
import {
  enableHistory,
  forgetVerdicts,
  historyDirectory,
  listVerdicts,
  revokeVerdict,
  saveVerdicts,
  verdictHistory,
  verdictStats,
} from './save-verdicts.js';
import type { ReviewOutcome } from './save-verdicts.js';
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

test('verdicts list, revoke by id and rule, and per-rule stats', (context) => {
  const directory = projectWith(context, original);
  saveVerdicts(directory, [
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
  assert.deepEqual(listVerdicts(directory, '--rule', 'open-redirect').length, 1);

  const stats = verdictStats(directory);
  const find = stats.find((entry) => entry.ruleId === 'array-repeated-find');
  assert.deepEqual([find?.reviewed, find?.falsePositive, find?.verified, find?.falsePositiveRate], [2, 1, 1, 0.5]);

  assert.equal(revokeVerdict(directory, 'array-repeated-find2'), 1);
  assert.equal(revokeVerdict(directory, 'missing'), 0);
  assert.equal(forgetVerdicts(directory, '--rule', 'open-redirect'), 1);
  assert.deepEqual(listVerdicts(directory), []);
});

test('a verdict judged on a report whose line has since changed is not remembered', (context) => {
  const directory = projectWith(context, original);
  const file = path.join(directory, 'src/app.ts');
  const decision = outcome('array-repeated-find', 2, 'false-positive');
  saveVerdicts(directory, [decision]);
  const [{ lineHash, contextHash }] = verdictHistory(directory, 'perf').reviews;
  assert.ok(lineHash && contextHash);
  const reported = { ...decision, lineHash, contextHash };
  const other = projectWith(context, original.replace('fetchAll(ids', 'fetchEvery(ids'));
  saveVerdicts(other, [reported]);
  assert.deepEqual(listVerdicts(other), []);
  // The same report against unchanged code is remembered.
  fs.writeFileSync(file, original);
  forgetVerdicts(directory, '--rule', 'array-repeated-find');
  saveVerdicts(directory, [reported]);
  assert.equal(listVerdicts(directory).length, 1);
});

test('a newer decision in the initialized store lifts an older agent-session verdict', (context) => {
  const directory = tempProject(context, { 'src/app.ts': original });
  fs.mkdirSync(path.join(directory, '.git'));
  enableHistory(directory, '.agent');
  saveVerdicts(directory, [outcome('array-repeated-find', 2, 'false-positive')]);
  assert.equal(listVerdicts(directory).length, 1);
  enableHistory(directory);
  saveVerdicts(directory, [{ ...outcome('array-repeated-find', 2, 'verified'), evidence: 'it was real' }]);
  assert.deepEqual(listVerdicts(directory), []);
  assert.equal(verdictStats(directory)[0].verified, 1);
});

test('a repository history preserves package-local verdicts until a later decision replaces them', (context) => {
  const root = tempProject(context, { 'packages/app/package.json': '{}', 'packages/app/src/app.vue': '<template />' });
  const directory = path.join(root, 'packages/app');
  const file = 'src/app.vue';
  const rule = 'example';
  enableHistory(directory);
  saveVerdicts(directory, [{ ...outcome(rule, 1, 'intentional'), file }]);
  fs.mkdirSync(path.join(root, '.git'));
  enableHistory(root);
  const repositoryFile = 'packages/app/' + file;
  assert.deepEqual(
    listVerdicts(directory).map((item) => item.file),
    [repositoryFile],
  );
  saveVerdicts(root, [{ ...outcome(rule, 1, 'verified'), file: repositoryFile }]);
  assert.deepEqual(listVerdicts(directory), []);
});

test('reviewing a rewrapped statement replaces both fingerprints of its older verdict', (context) => {
  const directory = projectWith(context, original);
  const file = path.join(directory, 'src/app.ts');
  const rule = 'array-repeated-find';
  saveVerdicts(directory, [outcome(rule, 2, 'false-positive')]);
  fs.writeFileSync(file, rewrapped);
  saveVerdicts(directory, [{ ...outcome(rule, 2, 'verified'), id: 'rewrapped' }]);
  assert.deepEqual(listVerdicts(directory), []);
});

test('a new review after a function rename replaces the previous verdict for the same id', (context) => {
  const directory = projectWith(context, original);
  const file = path.join(directory, 'src/app.ts');
  const rule = 'array-repeated-find';
  const current = () => assignLineFindingIds([{ ...finding(rule, 2), file }], directory)[0];
  const { id } = current();
  assert.ok(id);
  const reviewed = { ...outcome(rule, 2, 'false-positive'), id };
  saveVerdicts(directory, [reviewed]);
  fs.writeFileSync(file, original.replace('function load', 'function reload'));
  assert.equal(current().id, id);
  saveVerdicts(directory, [{ ...reviewed, status: 'verified' }]);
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
  const [first, second] = assignLineFindingIds(
    sites.map((site) => ({ ...finding(rule, site.line), ...site })),
    directory,
  );
  assert.ok(first.id && second.id);
  const left = { ...outcome(rule, 3, 'intentional'), id: first.id, column: 5 };
  const right = { ...outcome(rule, 4, 'false-positive'), id: second.id, column: 5 };
  saveVerdicts(directory, [left, right]);
  assert.deepEqual(
    listVerdicts(directory).map(({ line }) => line),
    [3, 4],
  );
  saveVerdicts(directory, [{ ...left, status: 'verified' }]);
  assert.deepEqual(
    listVerdicts(directory).map(({ id }) => id),
    [second.id],
  );
});

test('a later verdict without specific evidence neither hides the finding nor revives an earlier decision', (context) => {
  const directory = projectWith(context, original);
  const ruleId = 'array-repeated-find';
  saveVerdicts(directory, [outcome(ruleId, 2, 'false-positive')]);
  const store = historyDirectory(directory);
  const [receipt] = fs.readdirSync(store).filter((name) => name.endsWith('.review.json'));
  const saved = JSON.parse(fs.readFileSync(path.join(store, receipt), 'utf8')).outcomes[0];
  const later = path.join(store, '9999999999999-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json');
  for (const evidence of [undefined, null, '', '   ', '...', 'Reviewed!', 'n/a']) {
    const outcomes = [{ ...saved, status: 'intentional', evidence }];
    fs.writeFileSync(later, JSON.stringify({ outcomes }), { mode: 0o600 });
    assert.deepEqual(listVerdicts(directory), []);
  }
  assert.equal(forgetVerdicts(directory, '--rule', ruleId), 2);
});

test('a damaged history never applies only its earlier verdicts', (context) => {
  const directory = projectWith(context, original);
  saveVerdicts(directory, [outcome('array-repeated-find', 2, 'intentional')]);
  assert.equal(listVerdicts(directory).length, 1);
  const store = historyDirectory(directory);
  const later = '9999999999999-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json';
  fs.writeFileSync(path.join(store, later), '{', { mode: 0o600 });
  assert.deepEqual(listVerdicts(directory), []);
});
