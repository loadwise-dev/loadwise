// The release documentation check, on a small project of its own.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { releaseDocs, type HistoryEntry } from '../../scripts/release-docs.js';
import { tempProject, type CleanupContext } from './temp-project.js';

const HISTORY: HistoryEntry[] = [{ file: /^README\.md$/, phrase: /since 0\.9\.0/g, reason: 'Introduction.' }];

const README = [
  'npm install loadwise@0.14.0',
  'rev: v0.14.0',
  'Loadwise 0.14.0 requires Node.js 22.24.0 or later.',
  'Watch mode exists since 0.9.0.',
  'Neovim 0.13.0 works, a scan takes 0.49 s on 127.0.0.1 and `Math.random() < 0.5` is fine.',
  '',
].join('\r\n');

const SECURITY = [
  '| Version | Supported |',
  '| ------- | --------- |',
  '| 0.14.x  | Yes       |',
  '| < 0.14.0 | No |',
  '',
];

function project(context: CleanupContext, version: string, files: Record<string, string> = {}): string {
  return tempProject(context, {
    'package.json': JSON.stringify({ version, engines: { node: '>=22.24.0' } }),
    'README.md': README,
    'SECURITY.md': SECURITY.join('\r\n'),
    'CHANGELOG.md': '## [Unreleased]\n\n## [0.15.0-rc.1] - 2027-01-02\n\n## [0.14.0] - 2026-12-31\n',
    ...files,
  });
}

const read = (root: string, file: string): string => fs.readFileSync(path.join(root, file), 'utf8');

test('documentation of the current release passes', (context) => {
  assert.deepEqual(releaseDocs(project(context, '0.14.0'), false, HISTORY), { rewritten: [], problems: [] });
});

test('a version bump updates pins and the supported line, keeping history, the cutoff and CRLF', (context) => {
  const root = project(context, '0.15.0');
  const checked = releaseDocs(root, false, HISTORY);
  assert.deepEqual(checked.rewritten, ['README.md', 'SECURITY.md']);
  assert.ok(checked.problems.some((problem) => problem.startsWith('README.md:1: stale current reference')));
  assert.equal(read(root, 'README.md'), README);
  assert.deepEqual(releaseDocs(root, true, HISTORY).problems, []);
  assert.equal(read(root, 'README.md'), README.replaceAll('0.14.0', '0.15.0'));
  assert.equal(
    read(root, 'SECURITY.md'),
    [...SECURITY.slice(0, 2), '| 0.15.x  | Yes       |', ...SECURITY.slice(2)].join('\r\n'),
  );
});

test('a claim about an older release fails with its line and is never rewritten', (context) => {
  const claim = 'Intro.\nLoadwise 0.14.0 found 950 of 1,361 known problems. Coming from 0.12?\n';
  const root = project(context, '0.15.0', { 'docs/accuracy.mdx': claim });
  const { problems } = releaseDocs(root, true, HISTORY);
  assert.equal(problems.length, 2);
  assert.match(problems[0], /^docs\/accuracy\.mdx:2: names 0\.14\.0, but the release is 0\.15\.0\. Re-verify/);
  assert.match(problems[1], /^docs\/accuracy\.mdx:2: names 0\.12,/);
  assert.equal(read(root, 'docs/accuracy.mdx'), claim);
});

test('a prerelease leaves stable pins and the supported versions alone', (context) => {
  const root = project(context, '0.15.0-rc.1');
  assert.deepEqual(releaseDocs(root, true, HISTORY), { rewritten: [], problems: [] });
});

test('results quoted from an older release are a claim, not history', (context) => {
  const root = project(context, '0.15.0', { 'docs/accuracy.mdx': 'These numbers come from 0.14.0.\n' });
  const { problems } = releaseDocs(root, true);
  assert.ok(problems.some((problem) => problem.startsWith('docs/accuracy.mdx:1: names 0.14.0')));
});

test('a history entry that matches nothing fails', (context) => {
  const unused = { file: /^README\.md$/, phrase: /since 0\.6\.0/g, reason: 'Gone.' };
  const { problems } = releaseDocs(project(context, '0.14.0'), false, [...HISTORY, unused]);
  assert.deepEqual(problems, ['scripts/release-docs.ts: HISTORY entry matches nothing, remove it: Gone.']);
});
