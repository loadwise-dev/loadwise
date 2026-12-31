import assert from 'node:assert/strict';
import test from 'node:test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFileSync, spawnSync } from 'node:child_process';
import { verifyCloneOrigin } from '../../scripts/score-recall-git.js';
import {
  AMBIGUOUS_LINE,
  assertStrictlyInside,
  NotApplicableError,
  addWorktree,
  chooseCloneDirectory,
  classifyCase,
  classifyPostFix,
  cloneDirectoryName,
  countUncoveredByPillar,
  formatPostFix,
  formatUncovered,
  loadCaseFiles,
  mapLineAcrossDiff,
  parseRecallArgs,
  parseRecallReport,
  recallOutputMode,
  pillarIntervals,
  summarizePostFix,
  findingsForPillar,
  nearbyRuleIds,
  nearestPackageDirectory,
  sameFile,
  summarizeByPillar,
  validateRecallCase,
  type CaseResult,
  type RecallCase,
} from '../../scripts/score-recall.js';

const recallCase = { ruleId: 'sequential-http-in-loop', line: 20 };

test('a default finding for the case rule within three lines counts as found by default', () => {
  const findings = [
    { file: 'src/a.ts', line: 23, ruleId: 'sequential-http-in-loop', contextualReason: 'test helper' },
    { file: 'src/a.ts', line: 18, ruleId: 'sequential-http-in-loop' },
  ];
  assert.deepEqual(classifyCase(recallCase, 'src/a.ts', findings), { outcome: 'default', nearestLine: 18 });
});

test('a match that only appears with a contextual reason counts as contextual', () => {
  const findings = [{ file: 'src/a.ts', line: 21, ruleId: 'sequential-http-in-loop', contextualReason: 'cold path' }];
  assert.deepEqual(classifyCase(recallCase, 'src/a.ts', findings), {
    outcome: 'contextual',
    nearestLine: 21,
    contextualReason: 'cold path',
  });
});

test('recall reports the closest line within the preferred visibility regardless of result order', () => {
  const finding = { file: 'a.ts', ruleId: recallCase.ruleId };
  const contextual = [
    { ...finding, line: 22, contextualReason: 'background work' },
    { ...finding, line: 20, contextualReason: 'test helper' },
  ];
  const mixed = [...contextual, { ...finding, line: 23 }, { ...finding, line: 19 }];
  for (const findings of [mixed, mixed.toReversed()])
    assert.deepEqual(classifyCase(recallCase, 'a.ts', findings), { outcome: 'default', nearestLine: 19 });
  assert.deepEqual(classifyCase(recallCase, 'a.ts', contextual), {
    outcome: 'contextual',
    nearestLine: 20,
    contextualReason: 'test helper',
  });
});

test('another rule, another file or a distant line does not count', () => {
  const findings = [
    { file: 'src/a.ts', line: 20, ruleId: 'json-stringify-in-loop' },
    { file: 'src/b.ts', line: 20, ruleId: 'sequential-http-in-loop' },
    { file: 'src/a.ts', line: 24, ruleId: 'sequential-http-in-loop' },
  ];
  assert.deepEqual(classifyCase(recallCase, 'src/a.ts', findings), { outcome: 'missed' });
});

test('other rules reported near the case line are listed once each', () => {
  const findings = [
    { file: 'src/a.ts', line: 19, ruleId: 'json-stringify-in-loop' },
    { file: 'src/a.ts', line: 22, ruleId: 'json-stringify-in-loop' },
    { file: 'src/a.ts', line: 20, ruleId: 'floating-promise' },
    { file: 'src/a.ts', line: 30, ruleId: 'unbounded-promise-all' },
    { file: 'src/a.ts', line: 20, ruleId: 'sequential-http-in-loop' },
  ];
  assert.deepEqual(nearbyRuleIds(recallCase, 'src/a.ts', findings), ['floating-promise', 'json-stringify-in-loop']);
});

test('finding paths match case paths regardless of separators, and only exactly', () => {
  assert.equal(sameFile('src\\a.ts', 'src/a.ts'), true);
  assert.equal(sameFile('./src/a.ts', 'src/a.ts'), true);
  assert.equal(sameFile('examples/src/a.ts', 'src/a.ts'), false);
  assert.equal(sameFile('src/a.ts', 'packages/cli/src/a.ts'), false);
  assert.equal(sameFile('src/ba.ts', 'src/a.ts'), false);
  const findings = [{ ruleId: 'r', line: 21, file: 'examples/src/a.ts' }];
  assert.equal(classifyCase({ ruleId: 'r', line: 21 }, 'src/a.ts', findings).outcome, 'missed');
});

test('an absolute or root-level file does not loop the package search', () => {
  assert.equal(
    nearestPackageDirectory('/etc/passwd', () => false),
    '.',
  );
  assert.equal(
    nearestPackageDirectory('/a/b.ts', () => false),
    '.',
  );
});

const validCase: RecallCase = {
  repo: 'r',
  url: 'https://github.com/o/r.git',
  commit: 'a'.repeat(40),
  fixCommit: 'b'.repeat(40),
  pillar: 'reliability',
  ruleId: 'react-list-missing-key',
  file: 'src/a.tsx',
  line: 4,
  note: '',
};

test('malformed cases are rejected before any worktree path is built', () => {
  validateRecallCase(validCase);
  for (const bad of [
    { commit: '../../etc' },
    { fixCommit: 'abc123' },
    { commit: 'A'.repeat(40) },
    { file: '/etc/passwd' },
    { file: 'C:\\Windows\\a.ts' },
    { file: '../outside/a.ts' },
    { file: 'src//a.ts' },
    { line: 0 },
    { pillar: 'performance' as const },
    { ruleId: 'no-such-rule' },
  ])
    assert.throws(() => validateRecallCase({ ...validCase, ...bad }), /case r /);
});

test('every covered recall case names a valid commit pair, file and the checker that owns its rule', () => {
  const directory = path.join('bench', 'corpus', 'recall');
  const files = fs.readdirSync(directory).filter((file) => file.endsWith('.json'));
  const cases = loadCaseFiles(files.map((file) => path.join(directory, file))).filter(
    (recallCase) => recallCase.covered !== 'none',
  );
  assert.ok(cases.length > 100);
  for (const recallCase of cases) validateRecallCase(recallCase);
});

test('the scan directory is the nearest ancestor holding a package.json', () => {
  const packages = new Set(['packages/cli', 'packages']);
  assert.equal(
    nearestPackageDirectory('packages/cli/src/server.ts', (directory) => packages.has(directory)),
    'packages/cli',
  );
  assert.equal(
    nearestPackageDirectory('apps/web/page.tsx', (directory) => packages.has(directory)),
    '.',
  );
  assert.equal(
    nearestPackageDirectory('root.ts', () => true),
    '.',
  );
});

test('findings are read from the pillar section of a check report', () => {
  const report = { performance: { findings: [{ ruleId: 'x', line: 1 }] }, accessibility: null };
  assert.deepEqual(findingsForPillar(report, 'performance'), [{ ruleId: 'x', line: 1 }]);
});

test('historical recall refuses readable but failed scans and unreadable successful scans', () => {
  const report = { performance: { findings: [] } };
  const result = { stdout: JSON.stringify(report), stderr: '' };
  for (const status of [0, 1]) assert.deepEqual(parseRecallReport({ ...result, status }), report);
  for (const status of [2, null]) assert.throws(() => parseRecallReport({ ...result, status }), /exit (2|signal)/);
  assert.throws(() => parseRecallReport({ status: 0, stdout: 'not JSON', stderr: '' }), /exit 0/);
});

test('a checker that produced no section is a scan error, not a miss', () => {
  const report = { accessibility: null, _coverage: { accessibility: { status: 'incomplete', exitCode: 2 } } };
  assert.throws(() => findingsForPillar(report, 'accessibility'), /accessibility checker produced no findings section/);
  assert.throws(() => findingsForPillar(null, 'security'), /security checker/);
});

test('an incomplete checker section is a scan error, with or without findings', () => {
  const coverage = { performance: { status: 'incomplete', exitCode: 2, reason: 'skipped-files' } };
  for (const findings of [[], [{ ruleId: 'x', line: 1 }]])
    assert.throws(
      () => findingsForPillar({ performance: { findings }, _coverage: coverage }, 'performance'),
      /performance checker scan was incomplete/,
    );
});

test('absolute finding paths are made relative to the scan directory', () => {
  const root = path.resolve('scan-root');
  const report = { performance: { findings: [{ ruleId: 'x', line: 1, file: path.join(root, 'src', 'a.ts') }] } };
  assert.equal(findingsForPillar(report, 'performance', root)[0].file, path.join('src', 'a.ts'));
});

test('recall rejects skipped files even when an older checker omitted the coverage block', () => {
  const findings = [{ file: 'a.ts', line: 20, ruleId: recallCase.ruleId }];
  for (const skippedFiles of [1, [{ file: 'a.ts' }]])
    assert.throws(
      () => findingsForPillar({ performance: { findings, skippedFiles } }, 'performance'),
      /performance checker scan was incomplete/,
    );
  for (const skippedFiles of [0, []])
    assert.deepEqual(findingsForPillar({ performance: { findings, skippedFiles } }, 'performance'), findings);
});

test('results are counted per pillar and outcome', () => {
  const base = { repo: 'r', fixCommit: 'f', ruleId: 'x', file: 'a.ts', line: 1 };
  const results: CaseResult[] = [
    { ...base, pillar: 'security', outcome: 'default' },
    { ...base, pillar: 'security', outcome: 'missed' },
    { ...base, pillar: 'reliability', outcome: 'contextual' },
  ];
  assert.deepEqual(summarizeByPillar(results), {
    security: { total: 2, default: 1, contextual: 0, missed: 1, 'scan-error': 0, 'not-applicable': 0 },
    reliability: { total: 1, default: 0, contextual: 1, missed: 0, 'scan-error': 0, 'not-applicable': 0 },
  });
});

const base = { repo: 'r', fixCommit: 'f', ruleId: 'x', file: 'a.ts', line: 1 };

test('a pure insertion before the line shifts it, a rewrite of the line maps to its replacement', () => {
  const insertion = '@@ -4,0 +5,2 @@\n+a\n+b';
  assert.equal(mapLineAcrossDiff(insertion, 10), 12);
  assert.equal(mapLineAcrossDiff(insertion, 4), 4);
  const rewrite = '@@ -10,2 +10,3 @@\n-x\n-y\n+p\n+q\n+r';
  assert.equal(mapLineAcrossDiff(rewrite, 11), 10);
  assert.equal(mapLineAcrossDiff(rewrite, 12), 13);
  assert.equal(mapLineAcrossDiff(rewrite, 9), 9);
  assert.equal(mapLineAcrossDiff('', 7), 7);
});

test('a replacement keeps relative position, and one too wide to follow is not judged', () => {
  const sameSize = '@@ -12,10 +12,10 @@';
  assert.equal(mapLineAcrossDiff(sameSize, 21), 21);
  assert.equal(mapLineAcrossDiff(sameSize, 12), 12);
  assert.equal(mapLineAcrossDiff('@@ -12,2 +12,9 @@', 13), AMBIGUOUS_LINE);
  assert.deepEqual(classifyPostFix(recallCase, AMBIGUOUS_LINE, 'a.ts', []), { postFix: 'unjudged' });
});

test('hunks accumulate and a deleted file maps to null', () => {
  const diff = '@@ -2,3 +2 @@\n@@ -20 +19,2 @@';
  assert.equal(mapLineAcrossDiff(diff, 30), 29);
  assert.equal(mapLineAcrossDiff('deleted file mode 100644\n@@ -1,3 +0,0 @@', 2), null);
});

test('post-fix: a gone finding is silent, a remaining one persists, a removed file is not judged', () => {
  const caseAtLine = { ruleId: 'r1', line: 10 };
  const remaining = [{ file: 'a.ts', line: 12, ruleId: 'r1', contextualReason: 'why' }];
  assert.deepEqual(classifyPostFix(caseAtLine, 12, 'a.ts', []), { postFix: 'silent', postFixLine: 12 });
  assert.deepEqual(classifyPostFix(caseAtLine, 12, 'a.ts', remaining), { postFix: 'persists', postFixLine: 12 });
  assert.deepEqual(classifyPostFix(caseAtLine, null, 'a.ts', remaining), { postFix: 'file-removed' });
});

test('silence rate ignores removed files and scan errors', () => {
  const results: CaseResult[] = [
    { ...base, pillar: 'security', outcome: 'default', postFix: 'silent' },
    { ...base, pillar: 'security', outcome: 'default', postFix: 'persists' },
    { ...base, pillar: 'security', outcome: 'default', postFix: 'file-removed' },
    { ...base, pillar: 'security', outcome: 'default', postFix: 'scan-error' },
    { ...base, pillar: 'security', outcome: 'missed' },
    { ...base, pillar: 'reliability', outcome: 'contextual', postFix: 'file-removed' },
  ];
  const summary = summarizePostFix(results);
  assert.equal(summary.security.checked, 4);
  assert.equal(summary.security.silenceRate, 0.5);
  assert.equal(summary.reliability.silenceRate, null);
  assert.match(formatPostFix(summary, pillarIntervals(results)), /\| security \| 4 \| 1 \| 1 \| 1 \| 0 \| 1 \| 50%/);
});

test('pillar intervals leave scan errors out of recall and cluster by repo', () => {
  const results: CaseResult[] = [
    { ...base, repo: 'a', pillar: 'security', outcome: 'default', postFix: 'silent' },
    { ...base, repo: 'a', pillar: 'security', outcome: 'missed' },
    { ...base, repo: 'b', pillar: 'security', outcome: 'contextual' },
    { ...base, repo: 'b', pillar: 'security', outcome: 'scan-error' },
  ];
  const { security } = pillarIntervals(results);
  assert.equal(security.defaultRecall?.n, 3);
  assert.equal(security.defaultRecall?.estimate, 0.3333);
  assert.equal(security.anyRecall?.estimate, 0.6667);
  assert.equal(security.defaultRecall?.clusters, 2);
  assert.equal(security.silence?.n, 1);
  assert.equal(pillarIntervals([{ ...base, pillar: 'security', outcome: 'scan-error' }]).security.defaultRecall, null);
});

test('clone directories carry the owner and reuse a legacy clone only for the same repository', () => {
  assert.equal(cloneDirectoryName('https://github.com/twbs/bootstrap.git'), 'twbs__bootstrap');
  assert.equal(cloneDirectoryName('git@github.com:Org/Repo'), 'org__repo');
  assert.throws(() => cloneDirectoryName('nonsense'), /cannot derive/);
  const recallCase = { repo: 'n8n', url: 'https://github.com/n8n-io/n8n.git' };
  assert.equal(chooseCloneDirectory('m', recallCase, 'https://github.com/n8n-io/n8n'), path.join('m', 'n8n'));
  assert.equal(
    chooseCloneDirectory('m', recallCase, 'https://github.com/other/n8n.git'),
    path.join('m', 'n8n-io__n8n'),
  );
  assert.equal(chooseCloneDirectory('m', recallCase, undefined), path.join('m', 'n8n-io__n8n'));
  assert.throws(() => chooseCloneDirectory('m', { repo: 'demo', url: 'invalid' }, 'unknown'), /cannot derive/);
});

test('a cached recall checkout requires an available, matching origin', () => {
  const expected = 'https://github.com/example/project.git';
  assert.doesNotThrow(() => verifyCloneOrigin(expected, 'git@github.com:Example/Project'));
  assert.doesNotThrow(() => verifyCloneOrigin(expected, '/local/example/project.git'));
  assert.doesNotThrow(() => verifyCloneOrigin(expected, 'C:\\mirrors\\example\\project.git'));
  assert.throws(() => verifyCloneOrigin(expected, undefined), /could not verify/i);
  assert.throws(() => verifyCloneOrigin(expected, 'invalid'), /could not verify/i);
  assert.throws(() => verifyCloneOrigin(expected, 'https://github.com/other/project'), /different/i);
});

test('recall reports accept the documented report or stdout and reject arbitrary output paths', () => {
  assert.equal(recallOutputMode(undefined), 'summary');
  assert.equal(recallOutputMode('-'), 'stdout');
  assert.equal(recallOutputMode('recall.json'), 'file');
  assert.throws(() => recallOutputMode('package.json'), /--out/);
  assert.throws(() => recallOutputMode('../recall.json'), /--out/);
});

test('uncovered cases are counted per pillar and never scored', () => {
  const cases = [
    { ...base, url: 'u', commit: 'c', pillar: 'security' as const, note: '', covered: 'none' },
    { ...base, url: 'u', commit: 'c', pillar: 'security' as const, note: '', covered: 'dom-xss-sink' },
    { ...base, url: 'u', commit: 'c', pillar: 'accessibility' as const, note: '' },
  ];
  assert.deepEqual(countUncoveredByPillar(cases), { security: 1 });
  assert.equal(formatUncovered({ security: 1 }), 'No rule covers (not scored, not misses): security 1\n');
  assert.equal(formatUncovered({}), '');
});

test('historical recall rejects malformed scope flags before starting a full run', () => {
  for (const args of [['--cases'], ['--limit-per-file'], ['--cases', '--post-fix'], ['--limt-per-file', '2']])
    assert.throws(() => parseRecallArgs(args));
  const options = parseRecallArgs(['--loadwise', '.', '--post-fix', '--cases', 'demo.json', '--limit-per-file', '1']);
  assert.equal(options['post-fix'], true);
  assert.equal(options.cases, 'demo.json');
  assert.equal(options['limit-per-file'], '1');
});

test('case files are loaded with their set name and an optional per-file limit', () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'score-recall-'));
  try {
    const file = path.join(directory, 'advisory-cases.json');
    fs.writeFileSync(file, JSON.stringify({ cases: [{ repo: 'a' }, { repo: 'b' }] }));
    assert.deepEqual(
      loadCaseFiles([file]).map((c) => [c.repo, c.caseSet]),
      [
        ['a', 'advisory-cases'],
        ['b', 'advisory-cases'],
      ],
    );
    assert.equal(loadCaseFiles([file], 1).length, 1);
    for (const limit of [0, -1, 0.5, NaN, Infinity])
      assert.throws(() => loadCaseFiles([file], limit), /--limit-per-file/);
    fs.writeFileSync(file, '{}');
    assert.throws(() => loadCaseFiles([file]), /no cases array/);
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test('a skipped checker is not-applicable with its reason, counted as a recall miss and not as a scan error', () => {
  const report = {
    accessibility: null,
    _coverage: { accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' } },
  };
  assert.throws(
    () => findingsForPillar(report, 'accessibility'),
    (error) => error instanceof NotApplicableError && error.reason === 'no-frontend-sources',
  );
  const results: CaseResult[] = [
    { ...base, repo: 'a', pillar: 'accessibility', outcome: 'default' },
    {
      ...base,
      repo: 'b',
      pillar: 'accessibility',
      outcome: 'not-applicable',
      notApplicableReason: 'no-frontend-sources',
    },
    { ...base, repo: 'c', pillar: 'accessibility', outcome: 'scan-error' },
  ];
  assert.equal(summarizeByPillar(results).accessibility['not-applicable'], 1);
  const { accessibility } = pillarIntervals(results);
  assert.equal(accessibility.defaultRecall?.n, 2);
  assert.equal(accessibility.anyRecall?.estimate, 0.5);
});

function gitIn(directory: string, args: string[]): string {
  return execFileSync('git', ['-C', directory, ...args], { encoding: 'utf8' });
}

test('addWorktree succeeds over a locked registered worktree whose directory was deleted, and over a leftover directory', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'recall-worktree-'));
  try {
    const clone = path.join(root, 'clone');
    fs.mkdirSync(clone);
    gitIn(clone, ['init', '-q']);
    fs.writeFileSync(path.join(clone, 'a.txt'), 'a');
    gitIn(clone, ['add', 'a.txt']);
    gitIn(clone, ['-c', 'user.name=t', '-c', 'user.email=t@t', 'commit', '-q', '-m', 'init']);
    const commit = gitIn(clone, ['rev-parse', 'HEAD']).trim();
    const worktree = path.join(root, 'wt');

    gitIn(clone, ['worktree', 'add', '-q', '--detach', worktree, commit]);
    gitIn(clone, ['worktree', 'lock', worktree]);
    fs.rmSync(worktree, { recursive: true, force: true });
    addWorktree(clone, worktree, commit);
    assert.ok(fs.existsSync(path.join(worktree, 'a.txt')));

    fs.rmSync(worktree, { recursive: true, force: true });
    gitIn(clone, ['worktree', 'prune']);
    fs.mkdirSync(worktree);
    fs.writeFileSync(path.join(worktree, 'leftover.txt'), 'x');
    addWorktree(clone, worktree, commit);
    assert.ok(fs.existsSync(path.join(worktree, 'a.txt')));
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test('a root-level scan of an owner__repo worktree is inside its worktree, and the owner itself is never a target', () => {
  const owned = path.join('mining', '.recall-worktrees', 'loadwise-x');
  const worktree = path.join(owned, 'swagger-api__swagger-ui-c8ad396301ca');
  assertStrictlyInside(owned, worktree);
  assertStrictlyInside(worktree, path.join(worktree, '.'), true);
  assertStrictlyInside(worktree, path.join(worktree, 'packages', 'a'), true);
  assert.throws(() => assertStrictlyInside(owned, owned), /not inside/);
  assert.throws(() => assertStrictlyInside(worktree, path.join(worktree, '..'), true), /not inside/);
});

test('a run in which every case scan failed exits 2 instead of passing', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-recall-'));
  try {
    const cases = path.join(root, 'cases.json');
    const recallCase = {
      repo: 'gone',
      url: path.join(root, 'owner', 'gone.git'),
      commit: 'a'.repeat(40),
      fixCommit: 'b'.repeat(40),
      pillar: 'reliability',
      ruleId: 'react-list-missing-key',
      file: 'src/view.tsx',
      line: 1,
      note: '',
    };
    fs.writeFileSync(cases, JSON.stringify({ cases: [recallCase] }));
    const script = path.resolve(import.meta.dirname, '../../scripts/score-recall.js');
    const args = [script, '--loadwise', root, '--cases', cases, '--mining', path.join(root, 'mining'), '--out', '-'];
    const run = spawnSync(process.execPath, args, { cwd: root, encoding: 'utf8', timeout: 60_000 });
    assert.equal(run.status, 2, run.stderr);
    assert.equal(JSON.parse(run.stdout).results[0].outcome, 'scan-error');
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});
