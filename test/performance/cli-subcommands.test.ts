import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { spawnSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';
import { pillarOfRule } from '../../lib/shared/rule-registry.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { MAX_EVIDENCE_BYTES } from '../../lib/performance/evidence/read-evidence-file.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const root = packageRoot;
const bin = path.join(root, 'dist/bin/loadwise.js');
const fakeSubcommands = pathToFileURL(path.join(import.meta.dirname, 'fake-subcommands.js')).href;

function run(args: string[], nodeOptions: string[] = [], checker = 'perf') {
  // The fake modules replace the Node commands, which the Go engine would otherwise answer.
  const env = { ...process.env, LOADWISE_ENGINE: 'js' };
  return spawnSync(process.execPath, [...nodeOptions, bin, checker, ...args], { cwd: root, encoding: 'utf8', env });
}

// A config that shows the rules hidden by default, for scans of the repository's examples.
function optInConfig(context: TestContext) {
  const filename = path.join(tempDirectory(context, 'loadwise-subcommands-config-'), 'loadwise.config.json');
  fs.writeFileSync(filename, reviewFirstOptInConfig);
  return ['--loadwise-config', filename];
}

function snapshotFile(context: TestContext, contents: object) {
  const directory = tempDirectory(context, 'loadwise-subcommands-');
  const filename = path.join(directory, 'snapshot.json');
  fs.writeFileSync(filename, JSON.stringify(contents));
  return filename;
}

test('rel migrations and perf db dispatch to their modules with the remaining arguments', () => {
  for (const [checker, command] of [
    ['rel', 'migrations'],
    ['perf', 'db'],
  ]) {
    const result = run([command, '--json', 'extra'], ['--import', fakeSubcommands], checker);
    assert.equal(result.status, 3, result.stderr);
    assert.equal(result.stderr, 'fake loaded: ' + command + '\n');
    assert.deepEqual(JSON.parse(result.stdout), { command, argv: ['--json', 'extra'] });
  }
});

test('perf migrations still dispatches, after a note naming rel migrations', () => {
  const result = run(['migrations', '--json', 'extra'], ['--import', fakeSubcommands]);
  assert.equal(result.status, 3, result.stderr);
  assert.equal(
    result.stderr,
    'Note: `loadwise perf migrations` is now `loadwise rel migrations`.\nfake loaded: migrations\n',
  );
  assert.deepEqual(JSON.parse(result.stdout), { command: 'migrations', argv: ['--json', 'extra'] });
});

test('source scans never load the migrations or db modules', (context) => {
  const result = run(['examples/slow.ts', ...optInConfig(context)], ['--import', fakeSubcommands]);
  assert.equal(result.status, 1, result.stderr);
  assert.doesNotMatch(result.stderr, /fake loaded/);
});

// The messages themselves are asserted in evidence-file.test.ts; this proves the command reports them.
test('perf traces exits 2 with the reader message for an oversized export', (context) => {
  const oversized = path.join(tempDirectory(context, 'loadwise-evidence-cli-'), 'trace.json');
  fs.writeFileSync(oversized, '');
  fs.truncateSync(oversized, MAX_EVIDENCE_BYTES + 1);
  const tooLarge = run(['traces', oversized]);
  assert.equal(tooLarge.status, 2, tooLarge.stderr);
  assert.match(tooLarge.stderr, /Trace file is 128\.0 MiB, over the 128\.0 MiB limit/);
});

test('usage lists the new commands and the schema flag', () => {
  const help = run(['--help']);
  assert.equal(help.status, 0, help.stderr);
  assert.match(help.stdout, /moved to loadwise rel migrations and loadwise rel contracts/);
  assert.match(run(['--help'], [], 'rel').stdout, /loadwise rel migrations /);
  assert.match(help.stdout, /loadwise perf db /);
  assert.match(help.stdout, /--schema snapshot\.json/);
});

test('file-based specialist help shows options for the selected command', () => {
  const traces = run(['traces', '--help']);
  assert.equal(traces.status, 0, traces.stderr);
  assert.match(traces.stdout, /^Usage: loadwise perf traces .*--threshold/);
  const plan = run(['plan', '--help']);
  assert.equal(plan.status, 0, plan.stderr);
  assert.match(plan.stdout, /^Usage: loadwise perf plan .*--json/);
  const polyglot = run(['polyglot', '--help'], [], 'rel');
  assert.equal(polyglot.status, 0, polyglot.stderr);
  assert.match(polyglot.stdout, /^Usage: loadwise rel polyglot .*--loadwise-config/);
});

test('--ignore accepts index, migration, database and new source rule ids', () => {
  for (const ruleId of [
    'index-missing-foreign-key',
    'index-unusable-expression',
    'migration-index-not-concurrent',
    'migration-mysql-lock-unspecified',
    'db-unused-index',
    'mongo-collection-scan-observed',
    'redis-command-in-loop',
    'password-hash-sync-in-async',
  ]) {
    assert.ok(pillarOfRule(ruleId), ruleId);
  }
  const result = run(['examples/indexed.ts', '--ignore', 'migration-breaking-drop', '--ignore', 'db-missing-index']);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(run(['examples/indexed.ts', '--ignore', 'migration-everything']).status, 2);
});

test('--schema validates the snapshot before scanning', (context) => {
  const valid = snapshotFile(context, { version: 1, dialect: 'postgres', tables: {} });
  assert.equal(run(['examples/indexed.ts', '--schema', valid]).status, 0);
  const future = run(['examples/indexed.ts', '--schema', snapshotFile(context, { version: 2, tables: {} })]);
  assert.equal(future.status, 2);
  assert.match(future.stderr, /Unsupported schema snapshot version/);
  assert.equal(run(['examples/indexed.ts', '--schema', path.join(root, 'missing-snapshot.json')]).status, 2);
});

test('findings carry a rewrite of the flagged code in text and JSON', (context) => {
  const optIn = optInConfig(context);
  const json = run(['examples/slow.ts', '--json', ...optIn]);
  assert.equal(json.status, 1, json.stderr);
  const [membership] = JSON.parse(json.stdout).findings;
  assert.equal(membership.ruleId, 'array-repeated-membership');
  assert.equal(membership.example.language, 'typescript');
  assert.match(membership.example.code, /new Set\(allowedIds\)/);
  assert.equal(typeof membership.example.note, 'string');
  const text = run(['examples/slow.ts', ...optIn]);
  assert.deepEqual(membership.fix.changes, [
    {
      file: 'examples/slow.ts',
      line: 6,
      before: '  const visible = orders.filter(order => allowed.includes(order.customerId));',
      after:
        '  // Loadwise array-repeated-membership: A Set answers each membership test in\n  // constant time, where includes scanned the whole array.\n  const allowedSet = new Set(allowed);\n  const visible = orders.filter(order => allowedSet.has(order.customerId));',
    },
  ]);
  assert.match(
    text.stdout,
    /\[array-repeated-membership #[0-9a-f]+] .*\n {2}Fix \(examples\/slow\.ts:6\):\n {4}- const visible = orders\.filter\(order => allowed\.includes\(order\.customerId\)\);\n {4}\+ \/\/ Loadwise array-repeated-membership: .*\n {4}\+ \/\/ .*\n {4}\+ const allowedSet = new Set\(allowed\);\n/,
  );
  assert.doesNotMatch(text.stdout, /Example \(generic/, 'a site fix replaces the generic example');
  assert.doesNotMatch(text.stdout, /Impact:/, 'no impact without a loop rule');
});
