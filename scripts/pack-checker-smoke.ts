import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { gitExecutable } from '../lib/shared/system/git.js';

const polyglotRules = {
  perf: 'python-copy-growing-list',
  rel: 'python-bare-except',
  sec: 'python-insecure-deserialization',
};

export const checkerCommands = [
  'perf db',
  'perf plan',
  'perf traces',
  ...Object.keys(polyglotRules).map((checker) => checker + ' polyglot'),
  'sec deps',
  'sec dockerfile',
  'maint --graph',
  'perf agent init',
  'maint agent init',
  'rel contracts',
  'perf contracts',
  'rel migrations',
  'perf migrations',
];

type Run = (args: string[], expected?: number, cwd?: string) => string;

export function expectRule(output: string, rule: string): void {
  const { findings } = JSON.parse(output);
  assert.ok(Array.isArray(findings), 'Expected a findings array for ' + rule);
  assert.ok(
    findings.some((finding: { ruleId: string }) => finding.ruleId === rule),
    'Missing packaged finding ' + rule,
  );
}

function checkComparisonCommands(project: string, run: Run): void {
  const cwd = fs.mkdtempSync(path.join(project, 'contracts-'));
  const document = path.join(cwd, 'openapi.json');
  const baseline = { openapi: '3.0.0', paths: { '/items': { get: { responses: {} } } } };
  fs.writeFileSync(document, JSON.stringify(baseline));

  // Keep this baseline independent of the developer's Git identity, signing settings and hooks.
  const inherited = Object.entries(process.env).filter(([name]) => !name.toUpperCase().startsWith('GIT_'));
  const env = {
    ...Object.fromEntries(inherited),
    GIT_CONFIG_GLOBAL: path.join(cwd, 'empty.gitconfig'),
    GIT_CONFIG_NOSYSTEM: '1',
  };
  const executable = gitExecutable(cwd);
  assert.ok(executable, 'Package smoke requires Git');
  const gitTimeoutMs = 60_000;
  const git = (...args: string[]) => execFileSync(executable, args, { cwd, env, stdio: 'pipe', timeout: gitTimeoutMs });
  git('init', '--quiet');
  git('add', 'openapi.json');
  git('-c', 'user.name=Smoke', '-c', 'user.email=smoke@example.invalid', 'commit', '-qm', 'Add API baseline');
  fs.writeFileSync(document, JSON.stringify({ ...baseline, paths: {} }));
  fs.writeFileSync(path.join(cwd, '001_create.sql'), 'CREATE TABLE items (id INTEGER);');

  for (const checker of ['rel', 'perf']) {
    expectRule(run([checker, 'contracts', '--json'], 1, cwd), 'api-removed-operation');
    const migrations = run([checker, 'migrations', '001_create.sql', '--dialect', 'sqlite', '--json'], 0, cwd);
    assert.equal(JSON.parse(migrations).scannedFiles, 1);
  }
}

function checkDatabase(project: string, run: Run): void {
  const database = new DatabaseSync(path.join(project, 'sample.sqlite'));
  try {
    database.exec('CREATE TABLE items (id INTEGER PRIMARY KEY);');
  } finally {
    database.close();
  }
  fs.writeFileSync(path.join(project, 'queries.sql'), 'SELECT id FROM items WHERE id = 1;');
  verifySqlitePlan(
    run(['perf', 'db', '--engine', 'sqlite', '--sqlite-file', 'sample.sqlite', '--queries', 'queries.sql', '--json']),
  );
}

export function verifySqlitePlan(output: string): void {
  const report = JSON.parse(output);
  assert.equal(report.engine, 'sqlite');
  const plans = report.plans;
  assert.ok(Array.isArray(plans), 'Expected SQLite plans');
  assert.equal(plans.length, 1);
  assert.match(plans[0]?.details?.[0] ?? '', /SEARCH.*PRIMARY KEY/);
}

export function checkCheckerCommands(project: string, run: Run): void {
  checkComparisonCommands(project, run);
  for (const [checker, rule] of Object.entries(polyglotRules)) {
    expectRule(run([checker, 'polyglot', 'src/load.py', '--json'], 1), rule);
  }
  fs.writeFileSync(path.join(project, 'Dockerfile'), 'FROM alpine:3.20\nUSER root\n');
  expectRule(run(['sec', 'dockerfile', 'Dockerfile', '--json'], 1), 'dockerfile-runs-as-root');

  const plan = [{ Plan: { 'Node Type': 'Index Scan', 'Actual Rows': 1, 'Actual Loops': 1 } }];
  fs.writeFileSync(path.join(project, 'plan.json'), JSON.stringify(plan));
  assert.equal(JSON.parse(run(['perf', 'plan', 'plan.json', '--json'])).engine, 'postgresql');
  fs.writeFileSync(
    path.join(project, 'trace.json'),
    JSON.stringify([{ traceId: 'abcdef0123456789', id: 'abcdef0123456789', name: 'GET /' }]),
  );
  assert.equal(JSON.parse(run(['perf', 'traces', 'trace.json', '--json'])).scannedSpans, 1);

  const files = ['domain/order.ex', 'http/handler.dart'];
  const edges = [{ from: files[0], to: files[1], line: 1, column: 1 }];
  fs.writeFileSync(path.join(project, 'graph.json'), JSON.stringify({ files, edges }));
  assert.equal(JSON.parse(run(['maint', '--graph', 'graph.json', '--json'])).graphEdges, 1);

  for (const checker of ['perf', 'maint']) {
    assert.deepEqual(JSON.parse(run([checker, 'agent', 'init', '--print-config'])).rules, {});
  }

  checkDatabase(project, run);
  // Do not send any dependency names to OSV.
  assert.match(run(['sec', 'deps', '--help']), /loadwise sec deps --online/);
  run(['sec', 'deps']);
}
