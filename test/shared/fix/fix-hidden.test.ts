import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { unprovenRuleReason } from '../../../lib/shared/review-first-rules.js';
import { tempProject } from '../temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');

const hashSource = (comment: string) =>
  [
    "import bcrypt from 'bcrypt';",
    '',
    'export function hash(password: string) {',
    ...(comment ? ['  ' + comment] : []),
    '  return bcrypt.hash(password, 4);',
    '}',
    '',
  ].join('\n');

// bcrypt-low-cost is hidden by default and its fix is safe.
const files: Readonly<Record<string, string>> = {
  'src/plain.ts': hashSource(''),
  'src/reviewed.ts': hashSource('// loadwise-reviewed bcrypt-low-cost -- fixture only'),
  'src/test/hash.test.ts': hashSource(''),
};
const names = Object.keys(files);

function project(context: TestContext): string {
  return tempProject(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true, "types": [] }, "include": ["src"] }',
    ...files,
  });
}

interface Report {
  applied: { file: string; id: string; contextualReason?: string }[];
  pendingReview: { file: string; id: string; contextualReason?: string }[];
}

function loadwise(root: string, ...args: string[]) {
  return spawnSync(process.execPath, [bin, ...args], {
    cwd: root,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
  });
}

function fix(root: string, ...args: string[]): Report {
  const run = loadwise(root, 'fix', '--only', 'sec', '--json', ...args);
  assert.equal(run.status, 0, run.stderr);
  return JSON.parse(run.stdout);
}

const changedFiles = (root: string) =>
  names.filter((name) => fs.readFileSync(path.join(root, name), 'utf8') !== files[name]);

const appliedFiles = ({ applied }: Report) => applied.map(({ file }) => file);

function idOf(root: string, file: string): string {
  const preview = fix(root, '--all-findings');
  const finding = [...preview.applied, ...preview.pendingReview].find((entry) => entry.file === file);
  assert.ok(finding);
  return finding.id;
}

test('a default fix proposes nothing for a hidden rule', (context) => {
  const root = project(context);
  assert.deepEqual(appliedFiles(fix(root, '--apply')), []);
  assert.deepEqual(changedFiles(root), []);
});

test('--all-findings fixes hidden findings and holds the doubtful ones for --id', (context) => {
  for (const option of ['--all-findings', '--include-contextual']) {
    const root = project(context);
    const report = fix(root, option, '--all', '--unsafe-fixes');
    assert.deepEqual(appliedFiles(report), ['src/plain.ts']);
    assert.equal(report.applied[0].contextualReason, unprovenRuleReason);
    assert.deepEqual(report.pendingReview.map(({ file }) => file).sort(), ['src/reviewed.ts', 'src/test/hash.test.ts']);
    assert.deepEqual(changedFiles(root), ['src/plain.ts']);
  }
});

test('the text of an --all-findings preview gives each reason and suggests the current option name', (context) => {
  const root = project(context);
  const run = loadwise(root, 'fix', '--only', 'sec', '--all-findings');
  assert.match(run.stdout, /Lower confidence: Reviewed in source: fixture only/);
  assert.match(run.stdout, /npx loadwise fix --apply --only sec --all-findings/);
});

test('--id finds a hidden or doubtful finding without --all-findings', (context) => {
  const root = project(context);
  for (const file of names) {
    const id = idOf(root, file);
    assert.deepEqual(appliedFiles(fix(root, '--id', id)), [file]);
  }
  assert.deepEqual(changedFiles(root), names);
  const absent = loadwise(root, 'fix', '--only', 'sec', '--id', '000000000000');
  assert.match(absent.stderr, /#000000000000 is absent from the selected scan/);
});

test('--rule naming a hidden rule fixes its findings but not the doubtful ones', (context) => {
  const root = project(context);
  const report = fix(root, '--rule', 'bcrypt-low-cost', '--apply');
  assert.deepEqual(appliedFiles(report), ['src/plain.ts']);
  assert.deepEqual(changedFiles(root), ['src/plain.ts']);
});
