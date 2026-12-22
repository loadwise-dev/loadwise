// Both checkers read `--staged` and `--changed-since` through one git diff parser; these tests run the
// same real-repository scenarios against each checker's entry point.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { collectChangedLines, fileKey } from '../../lib/shared/reporting/changed-findings.js';
import { readChangedRanges } from '../../lib/maintainability/cli/changed-lines.js';
import { parseChangedRanges } from '../../lib/shared/changed-lines.js';
import type { LineRange } from '../../lib/shared/types/changed-lines.js';
import { tempDirectory } from './temp-project.js';

type Ranges = Record<string, LineRange[]>;
interface Selection {
  staged?: boolean;
  since?: string;
}

const fourLines = 'export const one = 1;\nexport const two = 2;\nexport const three = 3;\nexport const four = 4;\n';

function git(root: string, ...args: string[]): string {
  return execFileSync('git', ['-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
}

function write(root: string, file: string, text: string | Buffer) {
  fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
  fs.writeFileSync(path.join(root, file), text);
}

function sorted(ranges: Ranges): Ranges {
  return Object.fromEntries(Object.entries(ranges).sort(([left], [right]) => left.localeCompare(right)));
}

// Performance keys are resolved, case-folded paths on Windows; report them relative to the root.
function performanceRanges(root: string, { staged, since }: Selection, allFiles = false): Ranges {
  const prefix = fileKey(root) + path.sep;
  const entries = [...collectChangedLines({ staged, ref: since, allFiles }, root)].map(([key, ranges]) => [
    key.slice(prefix.length).split(path.sep).join('/'),
    ranges,
  ]);
  return sorted(Object.fromEntries(entries));
}

function maintainabilityRanges(root: string, selection: Selection): Ranges {
  return sorted(Object.fromEntries(readChangedRanges(root, selection)));
}

// Maintainability keeps a file moved without edits for file-placement; performance and security
// only keep findings on changed lines, so they leave it out.
// Performance also folds case on Windows, where its keys must match compiler paths.
const checkers: { name: string; read: (root: string, selection: Selection) => Ranges; movedFile: Ranges }[] = [
  { name: 'performance', read: performanceRanges, movedFile: {} },
  { name: 'maintainability', read: maintainabilityRanges, movedFile: { 'moved.ts': [] } },
];

function expectedFor(checker: string, ranges: Ranges): Ranges {
  if (checker !== 'performance' || process.platform !== 'win32') return sorted(ranges);
  return sorted(Object.fromEntries(Object.entries(ranges).map(([file, lines]) => [file.toLowerCase(), lines])));
}

// One commit, then every kind of change the diff can report.
function changedRepository(context: TestContext): string {
  const root = tempDirectory(context, 'loadwise-changed-lines-');
  git(root, 'init', '-q');
  write(root, 'edited.ts', fourLines);
  write(root, 'moved-source.ts', 'export const moved = true;\n');
  write(root, 'deleted.ts', 'export const deleted = true;\n');
  write(root, 'trimmed.ts', fourLines);
  write(root, 'Upper.TS', fourLines);
  write(root, 'crlf.ts', fourLines.replaceAll('\n', '\r\n'));
  write(root, 'space name.ts', fourLines);
  write(root, 'image.png', Buffer.from([0, 1, 2, 3]));
  git(root, 'add', '.');
  git(root, 'commit', '-qm', 'base');

  write(root, 'edited.ts', fourLines.replace('three = 3', 'three = 30'));
  git(root, 'mv', 'moved-source.ts', 'moved.ts');
  git(root, 'rm', '-q', 'deleted.ts');
  write(root, 'trimmed.ts', fourLines.replace('export const two = 2;\n', ''));
  write(root, 'Upper.TS', fourLines.replace('one = 1', 'one = 10'));
  write(root, 'crlf.ts', fourLines.replace('two = 2', 'two = 20').replaceAll('\n', '\r\n'));
  write(root, 'space name.ts', fourLines + 'export const five = 5;\n');
  write(root, 'added.ts', 'export const added = 1;\nexport const more = 2;\n');
  write(root, 'image.png', Buffer.from([0, 1, 2, 4]));
  git(root, 'add', '.');
  write(root, 'untracked.ts', 'export const untracked = 1;\n');
  return root;
}

const trackedChanges: Ranges = {
  'added.ts': [[1, Infinity]],
  'crlf.ts': [[2, 2]],
  'edited.ts': [[3, 3]],
  'space name.ts': [[5, 5]],
  'Upper.TS': [[1, 1]],
};
const untrackedChange: Ranges = { 'untracked.ts': [[1, Infinity]] };

test('staged type changes report replacement source but never a new symlink target', (context) => {
  const root = tempDirectory(context, 'loadwise-typechange-');
  git(root, 'init', '-q');
  write(root, 'entry.ts', 'target.ts');
  git(root, 'add', 'entry.ts');
  const target = git(root, 'rev-parse', ':entry.ts').trim();
  git(root, 'update-index', '--cacheinfo', '120000', target, 'entry.ts');
  git(root, 'commit', '-qm', 'link');
  write(root, 'entry.ts', fourLines);
  const source = git(root, 'hash-object', '-w', 'entry.ts').trim();
  git(root, 'update-index', '--cacheinfo', '100644', source, 'entry.ts');
  assert.deepEqual(performanceRanges(root, { staged: true }), { 'entry.ts': [[1, Infinity]] });
  git(root, 'commit', '-qm', 'source');
  git(root, 'update-index', '--cacheinfo', '120000', target, 'entry.ts');
  assert.deepEqual(performanceRanges(root, { staged: true }), {});
});

for (const { name, read, movedFile } of checkers) {
  test(`${name} --staged reads edits, additions, renames, CRLF and spaced names, not deletions or binaries`, (context) => {
    const root = changedRepository(context);
    assert.deepEqual(read(root, { staged: true }), expectedFor(name, { ...trackedChanges, ...movedFile }));
  });

  test(`${name} --changed-since also counts untracked files as wholly changed`, (context) => {
    const root = changedRepository(context);
    const expected = { ...trackedChanges, ...movedFile, ...untrackedChange };
    assert.deepEqual(read(root, { since: 'HEAD' }), expectedFor(name, expected));
  });

  test(`${name} reports a git failure with the flag that needed it`, (context) => {
    const root = tempDirectory(context, 'loadwise-changed-lines-');
    assert.throws(() => read(root, { staged: true }), /^Error: --staged could not read git changes: /);
    assert.throws(() => read(root, { since: 'HEAD' }), /^Error: --changed-since could not read git changes: /);
  });

  test(`${name} explains that git must be on PATH`, (context) => {
    const root = changedRepository(context);
    const originalPath = process.env.PATH;
    process.env.PATH = '';
    try {
      assert.throws(() => read(root, { staged: true }), /git must be on PATH/);
    } finally {
      process.env.PATH = originalPath;
    }
  });

  test(`${name} keeps nearby edits apart when git config sets diff.interHunkContext`, (context) => {
    const root = tempDirectory(context, 'loadwise-changed-lines-');
    git(root, 'init', '-q');
    git(root, 'config', 'diff.interHunkContext', '5');
    write(root, 'edited.ts', fourLines);
    git(root, 'add', '.');
    git(root, 'commit', '-qm', 'base');
    write(root, 'edited.ts', fourLines.replace('one = 1', 'one = 10').replace('four = 4', 'four = 40'));
    git(root, 'add', '.');
    const expected = expectedFor(name, {
      'edited.ts': [
        [1, 1],
        [4, 4],
      ],
    });
    assert.deepEqual(read(root, { staged: true }), expected);
    assert.deepEqual(read(root, { since: 'HEAD' }), expected);
  });

  test(`${name} rejects an empty ref or one that git would read as an option`, (context) => {
    const root = changedRepository(context);
    for (const since of ['', '--output=x'])
      assert.throws(() => read(root, { since }), /--changed-since needs a git ref/);
  });
}

test('every-file mode for security adds changed non-source text files but not binaries', (context) => {
  const root = changedRepository(context);
  write(root, '.env', 'TOKEN=1\n');
  const changes = performanceRanges(root, { since: 'HEAD' }, true);
  assert.deepEqual(changes['.env'], [[1, Infinity]]);
  assert.equal('image.png' in changes, false);
});

test('diff parsing reads headers without a diff line and keeps rename edits on the new path', () => {
  assert.deepEqual(
    [...parseChangedRanges('+++ b/src/with space.ts\t\n@@ -1 +1 @@\n+updated')],
    [['src/with space.ts', [[1, 1]]]],
  );
  const renamed = [
    'diff --git a/old.ts b/renamed.ts',
    'similarity index 90%',
    'rename from old.ts',
    'rename to renamed.ts',
    '--- a/old.ts',
    '+++ b/renamed.ts',
    '@@ -1 +1,2 @@',
    '+edit',
  ].join('\n');
  assert.deepEqual([...parseChangedRanges(renamed)], [['renamed.ts', [[1, 2]]]]);
});

test('diff parsing keeps the path of a pure copy like a pure rename', () => {
  const copied = [
    'diff --git a/old.ts b/copied.ts',
    'similarity index 100%',
    'copy from old.ts',
    'copy to copied.ts',
    'diff --git a/a.ts b/moved.ts',
    'similarity index 100%',
    'rename from a.ts',
    'rename to moved.ts',
  ].join('\n');
  assert.deepEqual(
    [...parseChangedRanges(copied)],
    [
      ['copied.ts', []],
      ['moved.ts', []],
    ],
  );
});
