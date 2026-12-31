import assert from 'node:assert/strict';
import test from 'node:test';
import {
  classifyCommitMessage,
  compileRuleFamilies,
  defaultRuleFamilies,
  isSourcePath,
  parseGitLog,
  parseUnifiedDiff,
} from '../../scripts/mine-fix-commits.js';

const compiled = compileRuleFamilies(defaultRuleFamilies);

test('commit messages map to every rule family whose keywords they mention', () => {
  assert.deepEqual(classifyCommitMessage('fix(core): avoid N+1 queries when loading workflows', compiled), [
    'n-plus-one',
  ]);
  assert.deepEqual(classifyCommitMessage('fix: add timeout to webhook requests', compiled), ['timeout']);
  assert.deepEqual(classifyCommitMessage('Fix unhandled promise rejection in queue', compiled), [
    'unhandled-rejection',
  ]);
  assert.deepEqual(classifyCommitMessage('fix: missing await on save', compiled), ['missing-await']);
  assert.deepEqual(classifyCommitMessage('Prevent open redirect after login (GHSA-abcd-1234-wxyz)', compiled), [
    'open-redirect',
    'advisory',
  ]);
  assert.deepEqual(classifyCommitMessage('a11y: add alt text to avatars', compiled), ['accessibility']);
  assert.deepEqual(classifyCommitMessage('fix memory leak from window event listener', compiled), [
    'memory-leak',
    'event-listener',
  ]);
});

test('commit messages without fix keywords map to no family', () => {
  assert.deepEqual(classifyCommitMessage('chore: bump dependencies', compiled), []);
  assert.deepEqual(classifyCommitMessage('feat: labelled release notes', compiled), []);
});

test('custom keyword maps replace the default families', () => {
  const custom = compileRuleFamilies({ retry: { pillar: 'reliability', patterns: ['\\bretry\\b'] } });
  assert.deepEqual(classifyCommitMessage('add retry to uploads', custom), ['retry']);
  assert.deepEqual(classifyCommitMessage('fix N+1 query', custom), []);
});

test('only non-test JavaScript, TypeScript, HTML, Vue and Svelte sources count', () => {
  assert.equal(isSourcePath('packages/cli/src/server.ts'), true);
  assert.equal(isSourcePath('web/src/lib/Modal.svelte'), true);
  assert.equal(isSourcePath('app/components/Button.vue'), true);
  assert.equal(isSourcePath('apps/web/pages/index.html'), true);
  assert.equal(isSourcePath('packages/cli/src/server.test.ts'), false);
  assert.equal(isSourcePath('packages/cli/test/server.ts'), false);
  assert.equal(isSourcePath('src/__tests__/server.js'), false);
  assert.equal(isSourcePath('types/index.d.ts'), false);
  assert.equal(isSourcePath('README.md'), false);
});

test('diff hunks record removed ranges and insertion points on the pre-fix side', () => {
  const diff = [
    'diff --git a/src/a.ts b/src/a.ts',
    'index 1111111..2222222 100644',
    '--- a/src/a.ts',
    '+++ b/src/a.ts',
    '@@ -10,3 +10,2 @@ function load() {',
    '-  for (const id of ids) {',
    '-    await db.find(id);',
    '+  await db.findMany(ids);',
    '   return;',
    '@@ -40,0 +40,1 @@',
    '+  clearTimeout(timer);',
    'diff --git a/src/new.ts b/src/new.ts',
    'new file mode 100644',
    '--- /dev/null',
    '+++ b/src/new.ts',
    '@@ -0,0 +1 @@',
    '+export {};',
  ].join('\n');
  assert.deepEqual(parseUnifiedDiff(diff), [
    {
      file: 'src/a.ts',
      ranges: [
        { start: 10, end: 11, kind: 'removed' },
        { start: 40, end: 40, kind: 'insertion' },
      ],
    },
  ]);
});

test('context lines split one hunk into separate removed ranges', () => {
  const diff = ['--- a/x.js', '+++ b/x.js', '@@ -5,5 +5,3 @@', '-a', ' b', ' c', '-d', '+e', ' f'].join('\n');
  assert.deepEqual(parseUnifiedDiff(diff)[0].ranges, [
    { start: 5, end: 5, kind: 'removed' },
    { start: 8, end: 8, kind: 'removed' },
  ]);
});

test('git log records split into sha, parents, date, subject and body', () => {
  const output =
    'abc\x1fdef\x1f2024-01-02\x1ffix: leak\x1fbody line\n\x1e\nghi\x1fjkl mno\x1f2024-01-03\x1fmerge\x1f\x1e';
  assert.deepEqual(parseGitLog(output), [
    { sha: 'abc', parents: ['def'], date: '2024-01-02', subject: 'fix: leak', body: 'body line' },
    { sha: 'ghi', parents: ['jkl', 'mno'], date: '2024-01-03', subject: 'merge', body: '' },
  ]);
});

test('changed lines that look like file headers stay part of their hunk', () => {
  const diff = [
    'diff --git a/src/query.ts b/src/query.ts',
    '--- a/src/query.ts',
    '+++ b/src/query.ts',
    '@@ -3,2 +3,2 @@',
    '--- slow: one query per row',
    '-select * from orders',
    '+++ total;',
    '+select id from orders',
  ].join('\n');

  assert.deepEqual(parseUnifiedDiff(diff), [{ file: 'src/query.ts', ranges: [{ start: 3, end: 4, kind: 'removed' }] }]);
});

test('a path with a space keeps its extension', () => {
  const diff = [
    'diff --git a/src/my page.ts b/src/my page.ts',
    '--- a/src/my page.ts\t',
    '+++ b/src/my page.ts\t',
    '@@ -1 +1 @@',
    '-old',
    '+new',
  ].join('\n');

  assert.equal(parseUnifiedDiff(diff)[0].file, 'src/my page.ts');
});
