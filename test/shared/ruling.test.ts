import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import {
  buildSnapshot,
  diffSnapshots,
  formatDiff,
  hasDifferences,
  isRecordable,
  normalizeFindings,
  parseRulingArgs,
  RULING_REPOS,
} from '../../scripts/ruling.js';
import type { RulingSnapshot } from '../../scripts/ruling.js';
import { hashLabelLine } from '../../scripts/score-corpus-label-code.js';
import { tempDirectory, type CleanupContext } from './temp-project.js';

// Fixture checkout: <root>/corpus/demo/src/a.ts, scanned from <root>.
function fixture(context: CleanupContext) {
  const root = tempDirectory(context, 'ruling-');
  const repoDir = path.join(root, 'corpus', 'demo');
  fs.mkdirSync(path.join(repoDir, 'src'), { recursive: true });
  fs.writeFileSync(path.join(repoDir, 'src', 'a.ts'), ['const a = 1;', '  JSON.stringify(x);', 'done();'].join('\n'));
  return { root, repoDir };
}

const repo = { name: 'demo', commit: 'c0ffee' };

test('normalizeFindings stores repo-relative files, line hashes and flags, never absolute paths', (context) => {
  const { root, repoDir } = fixture(context);
  const likelyFinding = {
    ruleId: 'json-stringify-in-loop',
    file: path.join('corpus', 'demo', 'src', 'a.ts'),
    line: 2,
    confidence: 'likely',
  };
  const entries = normalizeFindings(
    [
      likelyFinding,
      {
        ruleId: 'json-stringify-in-loop',
        file: path.join(repoDir, 'src', 'a.ts'),
        line: 99,
        contextualReason: 'test file',
      },
      { ruleId: 'outside', file: path.join(root, 'elsewhere.ts'), line: 1 },
    ],
    { repo: 'demo', checker: 'perf', loadwiseDir: root, repoDir },
  );
  const snapshot = buildSnapshot(repo, 'perf', { findings: [], skippedFiles: 0 }, entries);
  assert.deepEqual(snapshot.findings, [
    {
      rule: 'json-stringify-in-loop',
      file: 'src/a.ts',
      lineHash: hashLabelLine('JSON.stringify(x);'),
      contextual: false,
      confidence: 'likely',
    },
    { rule: 'json-stringify-in-loop', file: 'src/a.ts', lineHash: 'missing', contextual: true, confidence: null },
    { rule: 'outside', file: '(outside repo)', lineHash: 'missing', contextual: false, confidence: null },
  ]);
  assert.equal(JSON.stringify(snapshot).includes(root), false);
  assert.equal(snapshot.status, 'complete');
});

test('buildSnapshot records incomplete and missing scans', () => {
  assert.equal(
    buildSnapshot(
      repo,
      'a11y',
      { findings: [], skippedFiles: 0, incompleteReason: 'not applicable (no frontend sources)' },
      [],
    ).status,
    'not applicable (no frontend sources)',
  );
  assert.equal(buildSnapshot(repo, 'rel', null, []).status, 'no report');
  assert.equal(isRecordable({ status: 'complete' }), true);
  assert.equal(isRecordable({ status: 'incomplete scan (3 skipped files)' }), true);
  assert.equal(isRecordable({ status: 'incomplete scan (no source configuration)' }), true);
  assert.equal(isRecordable({ status: 'not applicable (no frontend sources)' }), true);
  assert.equal(isRecordable({ status: 'incomplete scan (exit status 2)' }), false);
  assert.equal(isRecordable({ status: 'incomplete scan (invalid checker findings)' }), false);
  assert.equal(isRecordable({ status: 'no report' }), false);
  assert.equal(isRecordable({ status: 'loadwise check on C:\\x timed out' }), false);
});

const entry = (rule: string, lineHash: string, contextual = false) => ({
  rule,
  file: 'src/a.ts',
  lineHash,
  contextual,
  confidence: null,
});

const snapshot = (findings: RulingSnapshot['findings'], overrides: Partial<RulingSnapshot> = {}): RulingSnapshot => ({
  repo: 'demo',
  commit: 'c0ffee',
  checker: 'perf',
  status: 'complete',
  skippedFiles: 0,
  findings,
  ...overrides,
});

test('diffSnapshots is a multiset diff in both directions', () => {
  const expected = snapshot([entry('r', 'h1'), entry('r', 'h1'), entry('r', 'h2')]);
  const actual = snapshot([entry('r', 'h1'), entry('r', 'h3')]);
  const diff = diffSnapshots('demo perf', expected, actual);
  assert.deepEqual(diff.added, [entry('r', 'h3')]);
  assert.deepEqual(diff.removed, [entry('r', 'h1'), entry('r', 'h2')]);
  assert.equal(hasDifferences(diff), true);
});

test('a contextual flip shows as one removal and one addition', () => {
  const diff = diffSnapshots('demo perf', snapshot([entry('r', 'h1')]), snapshot([entry('r', 'h1', true)]));
  assert.equal(diff.added.length, 1);
  assert.equal(diff.removed.length, 1);
});

test('identical snapshots have no differences', () => {
  const findings = [entry('r', 'h1')];
  assert.equal(hasDifferences(diffSnapshots('demo perf', snapshot(findings), snapshot(findings))), false);
});

test('status, commit and skipped-file changes are differences', () => {
  const diff = diffSnapshots(
    'demo perf',
    snapshot([]),
    snapshot([], { status: 'incomplete scan (exit status 3)', skippedFiles: 2 }),
  );
  assert.deepEqual(diff.changes, ['status: complete -> incomplete scan (exit status 3)', 'skippedFiles: 0 -> 2']);
  assert.equal(hasDifferences(diff), true);
});

test('formatDiff prints readable lines with the current line number for additions', () => {
  const diff = diffSnapshots('demo perf', snapshot([entry('gone', 'h9')]), snapshot([entry('new', 'h1')]), [
    { ...entry('new', 'h1'), line: 12 },
  ]);
  assert.equal(
    formatDiff(diff),
    [
      'demo perf: 1 added, 1 removed',
      '  + new src/a.ts:12 #h1 (default, no confidence)',
      '  - gone src/a.ts #h9 (default, no confidence)',
    ].join('\n'),
  );
});

test('a missing expected snapshot is a difference with an update hint', () => {
  const diff = diffSnapshots('demo perf', undefined, snapshot([entry('r', 'h1')]));
  assert.equal(hasDifferences(diff), true);
  assert.match(formatDiff(diff), /no expected snapshot \(1 findings\).*bench:ruling -- --bootstrap/);
});

test('parseRulingArgs limits repos to the ruling set', () => {
  assert.deepEqual(parseRulingArgs([]).repos, RULING_REPOS);
  assert.deepEqual(parseRulingArgs(['--repos', 'NodeGoat']).repos, ['NodeGoat']);
  assert.throws(() => parseRulingArgs(['--repos', 'n8n']), /Not a ruling repo/);
  assert.throws(() => parseRulingArgs(['--concurrency', '0']), /positive integer/);
  assert.equal(parseRulingArgs(['--update']).update, true);
  assert.equal(parseRulingArgs(['--bootstrap']).bootstrap, true);
  assert.throws(() => parseRulingArgs(['--update', '--bootstrap']), /exclude each other/);
});

test('ruling options retain mixed forms and space-containing snapshot paths', () => {
  const options = parseRulingArgs([
    '--update',
    '--repos=outline, rallly',
    '--corpus',
    'fixture corpus',
    '--concurrency=2',
    '--expected=fixture snapshots',
  ]);
  assert.deepEqual(options.repos, ['outline', 'rallly']);
  assert.equal(options.update, true);
  assert.equal(options.concurrency, 2);
  assert.equal(options.corpus, path.resolve('fixture corpus'));
  assert.equal(options.expected, path.resolve('fixture snapshots'));
});

test('ruling refuses ambiguous or empty selections before an update can fall back to defaults', () => {
  for (const flag of ['--expected', '--corpus', '--repos', '--concurrency']) {
    assert.throws(() => parseRulingArgs(['--update', flag]), new RegExp(flag));
    assert.throws(() => parseRulingArgs([flag, '--update']), new RegExp(flag));
    assert.throws(() => parseRulingArgs(['--update', flag, '  ']), new RegExp(flag));
  }
  assert.throws(() => parseRulingArgs(['--repos', ' , ']), /--repos/);
  assert.throws(() => parseRulingArgs(['--repos', 'outline,outline']), /--repos/);
  assert.throws(() => parseRulingArgs(['--repos', 'outline', '--repos=rallly']), /--repos/);
  assert.throws(() => parseRulingArgs(['--update', '--expcted', 'somewhere']), /--expcted/);
  assert.throws(() => parseRulingArgs(['--update', 'somewhere']), /somewhere/);
});
