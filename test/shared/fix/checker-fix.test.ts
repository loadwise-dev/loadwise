import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { applyChosenFixes, applyFixes } from '../../../lib/shared/fix/checker-fix-maint.js';
import type { Finding } from '../../../lib/shared/types.js';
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

const files: Readonly<Record<string, string>> = {
  'src/plain.ts': hashSource(''),
  'src/reviewed.ts': hashSource('// loadwise-reviewed bcrypt-low-cost -- fixture only'),
  'src/helpers.mjs': [
    'const first = 1;',
    'const second = 2;',
    'const keep = 3;',
    'export { first, second, keep };',
    'console.log(first + second);',
  ].join('\n'),
  'src/index.mjs': "import { keep } from './helpers.mjs';\nconsole.log(keep);\n",
};

function project(context: TestContext): string {
  return tempProject(context, {
    'package.json': '{"name":"fixture-private-app","private":true,"type":"module"}',
    'tsconfig.json': '{ "compilerOptions": { "strict": true, "types": [] }, "include": ["src"] }',
    ...files,
  });
}

function loadwise(root: string, ...args: string[]) {
  return spawnSync(process.execPath, [bin, ...args], {
    cwd: root,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
  });
}

const changedFiles = (root: string) =>
  Object.keys(files).filter((name) => fs.readFileSync(path.join(root, name), 'utf8') !== files[name]);

interface Found {
  id: string;
  ruleId: string;
  file: string;
}

function findings(root: string, ...args: string[]): Found[] {
  const run = loadwise(root, ...args, '--json', '--all-findings');
  return JSON.parse(run.stdout).findings;
}

test('sec --fix --yes --all-findings holds a doubtful finding for --only', (context) => {
  const root = project(context);
  const run = loadwise(root, 'sec', '--fix', '--yes', '--all-findings', '--no-format');
  assert.match(run.stdout, /1 fix\(es\) require individual review/);
  assert.deepEqual(changedFiles(root), ['src/plain.ts']);
  const held = findings(root, 'sec').find(({ file }) => file === 'src/reviewed.ts');
  assert.ok(held);
  assert.equal(loadwise(root, 'sec', '--fix', '--only', held.id).status, 0);
  assert.deepEqual(changedFiles(root), ['src/plain.ts', 'src/reviewed.ts']);
});

test('maint --fix --only applies two exports of one list', (context) => {
  const root = project(context);
  const ids = findings(root, 'maint', '.')
    .filter(({ ruleId, file }) => ruleId === 'unused-export' && file === 'src/helpers.mjs')
    .map(({ id }) => id);
  assert.equal(ids.length, 2);
  const run = loadwise(root, 'maint', '.', '--fix', '--only', ids.join(','), '--json', '--no-format');
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const { applied, alreadyApplied } = JSON.parse(run.stdout);
  assert.deepEqual([...applied, ...alreadyApplied], ids);
  assert.match(fs.readFileSync(path.join(root, 'src/helpers.mjs'), 'utf8'), /export \{ keep \};/);
});

// A scan marks a finding with a saved verdict as contextual and still attaches its edit.
const judged = (file: string): Finding => ({
  id: file,
  file,
  line: 1,
  column: 1,
  ruleId: 'var-declaration',
  message: 'var is function-scoped.',
  contextualReason: 'Agent verdict: kept on purpose',
  fix: { changes: [{ file, line: 1, before: 'var total = 1;', after: 'let total = 1;' }] },
});

test('maint --fix --yes holds a doubtful finding for --only', async (context) => {
  const root = tempProject(context, { 'judged.ts': 'var total = 1;\n' });
  const printed = context.mock.method(console, 'log', () => undefined);
  await applyFixes([judged('judged.ts')], root, { all: true, format: false });
  assert.match(
    printed.mock.calls.map(({ arguments: [line] }) => String(line)).join('\n'),
    /1 fix\(es\) require individual/,
  );
  assert.equal(fs.readFileSync(path.join(root, 'judged.ts'), 'utf8'), 'var total = 1;\n');
  applyChosenFixes([judged('judged.ts')], ['judged.ts'], root, { format: false });
  assert.equal(fs.readFileSync(path.join(root, 'judged.ts'), 'utf8'), 'let total = 1;\n');
});

test('maint --fix without a terminal asks only when there is a fix to approve', (context) => {
  const clean = tempProject(context, {
    'package.json': '{"name":"fixture-clean-app","private":true,"type":"module"}',
    'src/index.mjs': 'const one = 1;\nconsole.log(one);\n',
  });
  const nothing = loadwise(clean, 'maint', '--fix');
  assert.equal(nothing.status, 0, nothing.stderr);

  const root = project(context);
  const asked = loadwise(root, 'maint', '--fix');
  assert.equal(asked.status, 2, asked.stdout);
  assert.match(asked.stderr, /use --fix --yes without a terminal/);
  assert.doesNotMatch(asked.stderr, /Unexpected Loadwise error/);
  assert.deepEqual(changedFiles(root), []);
});
