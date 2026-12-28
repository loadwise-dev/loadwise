import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { parsePruneArguments } from '../../lib/shared/baseline-command.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const tsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] });
const swallowing = (name: string) =>
  `export function ${name}(text: string) {\n  try { return JSON.parse(text); } catch {}\n}\n`;

function project(context: TestContext, files: Record<string, string>) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-prune-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  for (const [name, text] of Object.entries({ 'tsconfig.json': tsconfig, ...files }))
    fs.writeFileSync(path.join(root, name), text);
  return root;
}

function loadwise(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

function recordedCount(root: string): number {
  const baseline = JSON.parse(fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8'));
  const entries: { count: number }[] = Object.values<{ findings?: { count: number }[] }>(baseline.pillars).flatMap(
    (section) => section.findings ?? [],
  );
  return entries.reduce((total, { count }) => total + count, 0);
}

function writeBaseline(root: string): void {
  const written = loadwise(root, 'check', '--only', 'rel', '--include-contextual', '--write-baseline');
  assert.equal(written.code, 0, written.stderr);
}

test('baseline prune --dry-run reports stale entries and leaves the file alone', (context) => {
  const root = project(context, { 'one.ts': swallowing('one'), 'two.ts': swallowing('two') });
  writeBaseline(root);
  fs.writeFileSync(path.join(root, 'two.ts'), 'export const two = 2;\n');
  const before = fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8');
  const run = loadwise(root, 'baseline', 'prune', '--dry-run', '--only', 'rel');
  assert.equal(run.code, 0, run.stderr);
  assert.match(run.stdout, /Would remove 1 stale baseline finding \(1 entry\)/);
  assert.equal(fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8'), before);
});

test('baseline prune removes stale entries, keeps live ones, and is then a no-op', (context) => {
  const root = project(context, { 'one.ts': swallowing('one'), 'two.ts': swallowing('two') });
  writeBaseline(root);
  fs.writeFileSync(path.join(root, 'two.ts'), 'export const two = 2;\n');
  const run = loadwise(root, 'baseline', 'prune', '--only', 'rel');
  assert.match(run.stdout, /Removed 1 stale baseline finding \(1 entry\)/);
  const check = loadwise(root, 'check', '--only', 'rel', '--include-contextual', '--baseline', '--json');
  assert.equal(JSON.parse(check.stdout).reliability.baselineStale, 0);
  assert.equal(JSON.parse(check.stdout).reliability.findings.length, 0);
  assert.match(loadwise(root, 'baseline', 'prune', '--only', 'rel').stdout, /No stale entries/);
});

test('baseline prune reports a missing baseline once for all checkers', (context) => {
  const root = project(context, { 'one.ts': swallowing('one') });
  const run = loadwise(root, 'baseline', 'prune', '--dry-run', '--only', 'rel,maint');
  assert.equal(run.code, 2, run.stderr);
  assert.equal(run.stderr.match(/Baseline not found:/g)?.length, 1, run.stderr);
});

test('baseline prune lowers a count instead of dropping a row that still has copies', (context) => {
  const copies = ['a', 'b', 'c'].map(swallowing).join('\n');
  const root = project(context, { 'index.ts': copies });
  writeBaseline(root);
  const recorded = recordedCount(root);
  assert.equal(recorded, 3);
  fs.writeFileSync(path.join(root, 'index.ts'), ['a', 'b'].map(swallowing).join('\n'));
  const run = loadwise(root, 'baseline', 'prune', '--only', 'rel');
  assert.equal(run.code, 0, run.stderr);
  assert.equal(recordedCount(root), 2);
});

test('baseline prune needs a baseline, a full scan, and the prune subcommand', (context) => {
  const root = project(context, { 'one.ts': swallowing('one') });
  const missing = loadwise(root, 'baseline', 'prune', '--only', 'rel');
  assert.equal(missing.code, 2);
  assert.match(missing.stderr, /Baseline not found/);
  assert.match(loadwise(root, 'baseline', 'prune', '--min-impact=high').stderr, /needs a full scan/);
  assert.match(loadwise(root, 'baseline', 'frobnicate').stderr, /Unknown baseline command/);
});

test('baseline prune keeps an entry matched only by its context fingerprint and drops a stale one', (context) => {
  const root = project(context, { 'one.ts': swallowing('one'), 'two.ts': swallowing('two') });
  writeBaseline(root);
  // Rewrapping the statement changes the flagged line's text, so only the context fingerprint still matches.
  fs.writeFileSync(
    path.join(root, 'one.ts'),
    'export function one(text: string) {\n  try {\n    return JSON.parse(text);\n  } catch {}\n}\n',
  );
  fs.writeFileSync(path.join(root, 'two.ts'), 'export const two = 2;\n');
  const run = loadwise(root, 'baseline', 'prune', '--only', 'rel');
  assert.equal(run.code, 0, run.stderr);
  assert.match(run.stdout, /Removed 1 stale baseline finding \(1 entry\)/);
  assert.equal(recordedCount(root), 1);
  const check = loadwise(root, 'check', '--only', 'rel', '--include-contextual', '--baseline', '--json');
  assert.equal(JSON.parse(check.stdout).reliability.findings.length, 0);
});

test('baseline prune refuses a scan whose checker did not complete and writes nothing', (context) => {
  const root = project(context, { 'one.ts': swallowing('one') });
  writeBaseline(root);
  const before = fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8');
  fs.writeFileSync(path.join(root, 'broken.ts'), 'export const = ;\n');
  const run = loadwise(root, 'baseline', 'prune', '--only', 'rel');
  assert.equal(run.code, 2, run.stdout + run.stderr);
  assert.match(run.stderr, /scan did not complete|skipped/);
  assert.equal(fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8'), before);
});

test('baseline prune of one folder keeps the entries of sibling folders it never scanned', (context) => {
  const root = project(context, {});
  const nestedTsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] });
  for (const folder of ['a', 'b']) {
    fs.mkdirSync(path.join(root, folder));
    fs.writeFileSync(path.join(root, folder, 'tsconfig.json'), nestedTsconfig);
    fs.writeFileSync(path.join(root, folder, 'index.ts'), swallowing(folder));
  }
  fs.writeFileSync(
    path.join(root, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { strict: true }, include: ['**/*.ts'] }),
  );
  writeBaseline(root);
  assert.equal(recordedCount(root), 2);
  fs.writeFileSync(path.join(root, 'a', 'index.ts'), 'export const a = 1;\n');
  const run = loadwise(root, 'baseline', 'prune', 'a', '--baseline', 'loadwise-baseline.json', '--only', 'rel');
  assert.equal(run.code, 0, run.stdout + run.stderr);
  assert.match(run.stdout, /Removed 1 stale baseline finding/);
  assert.equal(recordedCount(root), 1);
});

test('baseline prune refuses a successful scan that left a workspace package unchecked', (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-prune-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const files: Record<string, string> = {
    'package.json': JSON.stringify({ workspaces: ['packages/*'] }),
    'packages/typed/package.json': JSON.stringify({ name: 'typed' }),
    'packages/typed/tsconfig.json': tsconfig,
    'packages/typed/index.ts': swallowing('typed'),
    'packages/nested/package.json': JSON.stringify({ name: 'nested' }),
    'packages/nested/src/tsconfig.json': tsconfig,
    'packages/nested/src/index.ts': swallowing('nested'),
    'loadwise-baseline.json': JSON.stringify({ version: 1, pillars: { reliability: { findings: [] } } }),
  };
  for (const [name, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), text);
  }
  const before = fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8');
  const run = loadwise(root, 'baseline', 'prune', '--only', 'rel');
  assert.equal(run.code, 2, run.stdout + run.stderr);
  assert.match(run.stderr, /missing a source config: nested/);
  assert.equal(fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8'), before);
});

test('parsePruneArguments stops consuming prune flags after --', () => {
  const parsed = parsePruneArguments([
    '--baseline',
    'custom.json',
    '--',
    '--dry-run',
    '--help',
    '--baseline=other.json',
  ]);
  assert.equal(parsed.dryRun, false);
  assert.equal(parsed.help, false);
  assert.equal(parsed.file, 'custom.json');
  assert.deepEqual(parsed.scanArgs, ['--', '--dry-run', '--help', '--baseline=other.json']);
});

test('baseline prune scans a directory named like an output flag after --', (context) => {
  const root = project(context, { 'parent.ts': 'export const = ;\n' });
  const directory = path.join(root, '--json');
  fs.mkdirSync(directory);
  fs.writeFileSync(path.join(directory, 'tsconfig.json'), tsconfig);
  fs.writeFileSync(path.join(directory, 'index.ts'), swallowing('child'));
  writeBaseline(directory);
  assert.equal(recordedCount(directory), 1);

  const run = loadwise(root, 'baseline', 'prune', '--dry-run', '--only', 'rel', '--', '--json');
  assert.equal(run.code, 0, run.stdout + run.stderr);
  assert.match(run.stdout, /No stale entries/);
});
