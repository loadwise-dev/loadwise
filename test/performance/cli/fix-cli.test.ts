import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { spawnSync } from 'node:child_process';
import { reviewFirstOptInConfig } from '../../shared/show-review-first.js';
import { packagePath } from '../../../lib/shared/package-root.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const example = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');

function project(context: TestContext, source = example) {
  const root = tempDirectory(context, 'loadwise-fix-cli-');
  fs.writeFileSync(path.join(root, 'slow.ts'), source);
  // The sample's rules are hidden by default; the fixes and rescans below need them shown.
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  const run = (args: string[], command = 'perf') =>
    spawnSync(process.execPath, [bin, command, ...args], { cwd: root, encoding: 'utf8' });
  return Object.assign(run, { root });
}

test('--fix --yes applies the safe edits and leaves the Map snapshot for review', (context) => {
  const run = project(context);
  const fixed = run(['slow.ts', '--fix', '--yes']);
  assert.equal(fixed.status, 0, fixed.stderr);
  assert.match(fixed.stdout, /Applied 2 of 2 automatic fix\(es\); 1 fix\(es\) require individual review\./);
  const rescan = run(['slow.ts', '--json']);
  assert.equal(rescan.status, 1, rescan.stdout);
  const { findings } = JSON.parse(rescan.stdout);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].ruleId, 'array-repeated-find');
  assert.equal(findings[0].fix.safety, 'unsafe');
  assert.match(fs.readFileSync(path.join(run.root, 'slow.ts'), 'utf8'), /customers\.find\(/);
});

test('--fix --yes leaves findings below --min-impact unchanged', (context) => {
  const run = project(context);
  const skipped = run(['slow.ts', '--fix', '--yes', '--min-impact', 'high']);
  assert.equal(skipped.status, 0, skipped.stderr);
  assert.doesNotMatch(skipped.stdout, /Applied [1-9]/);
  assert.equal(JSON.parse(run(['slow.ts', '--json']).stdout).findings.length, 3);
});

test('--fix without a terminal asks for --yes instead of changing files', (context) => {
  const run = project(context);
  const refused = run(['slow.ts', '--fix']);
  assert.equal(refused.status, 2);
  assert.match(refused.stderr, /--fix --yes/);
  assert.doesNotMatch(refused.stderr, /Unexpected Loadwise error/);
  assert.equal(refused.stdout, '');
});

test('--fix without a terminal passes on a file with nothing to fix', (context) => {
  const run = project(context, 'export const answer = 42;\n');
  const clean = run(['slow.ts', '--fix']);
  assert.equal(clean.status, 0, clean.stderr);
  assert.doesNotMatch(clean.stderr, /--fix --yes/);
});

test('--fix rejects options that print a report instead', (context) => {
  const run = project(context);
  for (const args of [['--fix', '--json'], ['--yes']]) {
    const result = run(['slow.ts', ...args]);
    assert.equal(result.status, 2, result.stdout);
  }
});

test('usage mistakes exit 2 without the crash prompt', (context) => {
  const run = project(context);
  for (const args of [
    ['slow.ts', '--fix', '--json'],
    ['slow.ts', '--comments'],
    ['slow.ts', '--online'],
    ['slow.ts', '--with', 'maint'],
    ['-p', '.', '--baseline', '--watch'],
    ['plan'],
    ['polyglot'],
  ]) {
    const result = run(args);
    assert.equal(result.status, 2, args.join(' '));
    assert.doesNotMatch(result.stderr, /Unexpected Loadwise error/, args.join(' '));
  }
});

test('text reports and --fix print a control character from the scanned code as a placeholder', (context) => {
  const clear = '\u001b[2J';
  const marked = example.replace(
    'allowed.includes(order.customerId));',
    `allowed.includes(order.customerId)); // ${clear}`,
  );
  assert.notEqual(marked, example);
  const run = project(context, marked);
  fs.writeFileSync(path.join(run.root, 'package.json'), '{}');
  const json = run(['slow.ts', '--json']);
  assert.ok(json.stdout.includes('\\u001b[2J'), 'JSON keeps the exact text');
  for (const result of [run(['slow.ts']), run(['.', '--only', 'perf'], 'check'), run(['slow.ts', '--fix', '--yes'])]) {
    assert.ok(result.stdout.includes('\uFFFD[2J'), result.stdout);
    assert.ok(!result.stdout.includes('\u001b'), result.stdout);
  }
});

test('a folder passed where a source file belongs points to -p', (context) => {
  const run = project(context);
  fs.mkdirSync(path.join(run.root, 'app'));
  const result = run(['app']);
  assert.equal(result.status, 2);
  assert.match(result.stderr, /app is a directory; pass it with -p app to scan a project\./);
});
