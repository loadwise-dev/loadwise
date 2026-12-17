// `loadwise rel` shares the performance source pass but owns its own findings, baseline section and fix commands.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { tempProject } from '../shared/temp-project.js';
import { showReviewFirst } from '../shared/show-review-first.js';
import { showUnprovenRulesInChildren } from '../shared/show-review-first.js';

showUnprovenRulesInChildren();

interface SourceReport {
  findings: Finding[];
  baselineHidden?: number;
  baselineStale?: number;
}

interface BaselineDocument {
  version: number;
  pillars: Record<string, { findings: unknown[] }>;
}

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
// One performance finding (sync fs in an async function) and one reliability finding (fetch without a timeout).
const handlerSource = [
  "import { readFileSync } from 'node:fs';",
  'export async function handle() {',
  "  const response = await fetch('https://a.test/x');",
  "  return [response, readFileSync('logo.png')];",
  '}',
  '',
].join('\n');
const tsconfig = JSON.stringify({
  compilerOptions: { target: 'ES2022', module: 'NodeNext', lib: ['ES2022', 'DOM'], types: [] },
  include: ['*.ts'],
});

function project(context: TestContext): string {
  return tempProject(
    context,
    { 'tsconfig.json': tsconfig, 'service.ts': handlerSource },
    { isolate: false, prefix: 'loadwise-rel-cli-' },
  );
}

function loadwise(directory: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [bin, ...showReviewFirst([...args])], {
    cwd: directory,
    encoding: 'utf8',
    timeout: 120000,
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

function ruleIds(report: SourceReport): string[] {
  return report.findings.map(({ ruleId }) => ruleId);
}

test('pg acquisition timeout fixes use an explicit project budget and require review', (context) => {
  const directory = tempProject(context, {
    'package.json': '{"type":"module"}',
    'tsconfig.json': tsconfig,
    'node_modules/pg/package.json': '{"name":"pg","types":"index.d.ts"}',
    'node_modules/pg/index.d.ts':
      'export declare class Pool { constructor(config: { max?: number; connectionTimeoutMillis?: number }); }\n' +
      'export declare class Client { constructor(config: object); }',
    'node_modules/pg-pool/package.json': '{"name":"pg-pool","types":"index.d.ts"}',
    'node_modules/pg-pool/index.d.ts':
      'export declare class Pool { constructor(config: { kind: "other"; connectionTimeoutMillis?: number } | { kind: "fixed"; connectionTimeoutMillis?: 0 }); }',
    'pool.ts': [
      "import { Client, Pool as PgPool } from 'pg';",
      "import { Pool as FixedBudgetPool } from 'pg-pool';",
      'export const unset = new PgPool({ max: 2 });',
      'export const zero = new PgPool({ connectionTimeoutMillis: 0 /* fixture comment */ });',
      'export const bounded = new PgPool({ connectionTimeoutMillis: 5000 });',
      'const defaults = { max: 2 };',
      'export const spread = new PgPool({ ...defaults, connectionTimeoutMillis: 0 });',
      'export const commented = new PgPool({ max: 2 /* keep this with max */ });',
      'class Pool { constructor(_options: object) {} }',
      'export const unrelated = new Pool({ max: 2 });',
      'export const restricted = new PgPool(({ max: 2 } satisfies { max: number }));',
      'export const missingOption = new Client({ max: 2 });',
      'export const wrongBudget = new FixedBudgetPool({ kind: "fixed" });',
      'export const cast = new PgPool({ max: 2 } as { max: number });',
      'export const wrappedZero = new PgPool({ connectionTimeoutMillis: 0 satisfies 0 });',
    ].join('\n'),
  });
  const engine = process.env.PERF_CHECK_TEST_NATIVE === '1' ? ['--engine', 'native'] : [];
  const unconfigured = loadwise(directory, 'rel', ...engine, '--json');
  const plain: SourceReport = JSON.parse(unconfigured.stdout);
  const rule = 'pool-without-connection-timeout';
  const warnings = plain.findings.filter(({ ruleId }) => ruleId === rule);
  assert.deepEqual(
    warnings.map(({ line, column }) => [line, column]),
    [
      [3, 22],
      [4, 21],
      [7, 23],
      [8, 26],
      [11, 27],
      [12, 30],
      [13, 28],
      [14, 21],
      [15, 28],
    ],
  );
  assert.ok(warnings.every(({ fix }) => !fix));

  fs.writeFileSync(
    path.join(directory, 'loadwise.config.json'),
    JSON.stringify({
      rules: { [rule]: { level: 'warn', options: { connectionTimeoutMillis: 2500 } } },
      overrides: [
        { files: ['pool.ts'], rules: { [rule]: { level: 'warn', options: { connectionTimeoutMillis: 3200 } } } },
      ],
    }),
  );
  const configured = loadwise(directory, 'rel', ...engine, '--json');
  assert.equal(configured.code, 0, configured.stderr);
  const report: SourceReport = JSON.parse(configured.stdout);
  const configuredWarnings = report.findings.filter(({ ruleId }) => ruleId === rule);
  assert.deepEqual(
    configuredWarnings.map(({ line, column }) => [line, column]),
    warnings.map(({ line, column }) => [line, column]),
  );
  const previews = configuredWarnings.filter(({ fix }) => fix);
  assert.deepEqual(
    previews.map(({ line, column }) => [line, column]),
    [
      [3, 22],
      [4, 21],
      [14, 21],
    ],
  );
  const fixes = previews.flatMap(({ fix }) => (fix ? [fix] : []));
  for (const fix of fixes) {
    assert.equal(fix.requiresReview, true);
    assert.match(fix.note ?? '', /connectionTimeoutMillis to 3200 ms/);
    assert.ok(fix.changes.some(({ after }) => after.includes('connectionTimeoutMillis: 3200')));
  }
  assert.ok(fixes.some(({ changes }) => changes.some(({ after }) => after.includes('3200 /* fixture comment */'))));

  const filename = path.join(directory, 'pool.ts');
  const before = fs.readFileSync(filename, 'utf8');
  const applied = loadwise(directory, 'rel', ...engine, '--fix', '--yes', '--no-format');
  assert.equal(applied.code, 0, applied.stderr);
  assert.equal(fs.readFileSync(filename, 'utf8'), before);
});

test('rel and perf split one source pass by pillar, and check reports the same findings', (context) => {
  const directory = project(context);
  const reliability = loadwise(directory, 'rel', '--json');
  assert.equal(reliability.code, 1, reliability.stderr);
  const performance = loadwise(directory, 'perf', '--json');
  assert.equal(performance.code, 1, performance.stderr);
  const relReport: SourceReport = JSON.parse(reliability.stdout);
  assert.deepEqual(ruleIds(relReport), ['http-call-without-timeout']);
  assert.deepEqual(ruleIds(JSON.parse(performance.stdout)), ['node-sync-fs-in-async']);
  const combined = JSON.parse(loadwise(directory, 'check', '--only', 'perf,rel', '--json').stdout);
  assert.deepEqual(Object.keys(combined), ['performance', 'reliability']);
  assert.deepEqual(
    combined.reliability.findings.map(({ id }: Finding) => id),
    relReport.findings.map(({ id }) => id),
  );
});

test('rel text output names the reliability fix command', (context) => {
  const directory = project(context);
  const run = loadwise(directory, 'rel');
  assert.equal(run.code, 1, run.stderr);
  assert.match(run.stdout, /\[http-call-without-timeout #[0-9a-f]{12}\]/);
  assert.match(run.stdout, /Fix all: npx loadwise rel .*--fix --only [0-9a-f]{12}\n/);
});

test('rel --help lists its own commands', (context) => {
  const run = loadwise(project(context), 'rel', '--help');
  assert.equal(run.code, 0, run.stderr);
  for (const command of ['rel migrations', 'rel contracts', 'rel polyglot']) {
    assert.match(run.stdout, new RegExp(`loadwise ${command} `));
  }
});

test('rel --ignore accepts any registered rule and rejects unknown ones', (context) => {
  const directory = project(context);
  assert.equal(loadwise(directory, 'rel', '--ignore', 'http-call-without-timeout').code, 0);
  assert.equal(loadwise(directory, 'rel', '--ignore', 'node-sync-fs-in-async').code, 1);
  const unknown = loadwise(directory, 'rel', '--ignore', 'no-such-rule');
  assert.equal(unknown.code, 2);
  assert.match(unknown.stderr, /Unknown source rule: no-such-rule/);
});

test('a baseline written before the reliability pillar still hides moved findings without going stale', (context) => {
  const directory = project(context);
  assert.equal(loadwise(directory, 'check', '--only', 'perf,rel', '--write-baseline').code, 0);
  const baselineFile = path.join(directory, 'loadwise-baseline.json');
  const document: BaselineDocument = JSON.parse(fs.readFileSync(baselineFile, 'utf8'));
  assert.equal(document.pillars.reliability.findings.length, 1);
  // Before the split, the performance section recorded the moved rule's entry.
  document.pillars.performance.findings.push(...document.pillars.reliability.findings);
  delete document.pillars.reliability;
  fs.writeFileSync(baselineFile, JSON.stringify(document));

  const reliability: SourceReport = JSON.parse(loadwise(directory, 'rel', '--baseline', '--json').stdout);
  assert.deepEqual([reliability.findings.length, reliability.baselineHidden], [0, 1]);
  const performance: SourceReport = JSON.parse(loadwise(directory, 'perf', '--baseline', '--json').stdout);
  assert.deepEqual([performance.findings.length, performance.baselineHidden, performance.baselineStale], [0, 1, 0]);
  const saved = fs.readFileSync(baselineFile, 'utf8');
  fs.writeFileSync(path.join(directory, 'service.ts'), 'export function { , ;');
  const partial = loadwise(directory, 'rel', '--write-baseline');
  assert.equal(partial.code, 2, partial.stderr);
  assert.match(partial.stderr, /Cannot refresh the reliability baseline.*service\.ts/);
  assert.equal(fs.readFileSync(baselineFile, 'utf8'), saved);
});

test('perf --fix --only still applies a moved rule, with a note naming rel', (context) => {
  const directory = project(context);
  const [finding] = JSON.parse(loadwise(directory, 'rel', '--json').stdout).findings;
  const fix = loadwise(directory, 'perf', '--fix', '--only', finding.id, '--json', '--no-format', '--no-comments');
  assert.equal(fix.code, 0, fix.stderr);
  assert.match(
    fix.stderr,
    /now belong to the reliability checker; fixing them anyway\. Use `loadwise rel --fix --only`/,
  );
  assert.deepEqual(JSON.parse(fix.stdout).applied, [finding.id]);
  assert.notEqual(fs.readFileSync(path.join(directory, 'service.ts'), 'utf8'), handlerSource);
  assert.deepEqual(ruleIds(JSON.parse(loadwise(directory, 'rel', '--json').stdout)), []);
});

test('rel scans process listeners and pool timeouts with the selected compiler', (context) => {
  const directory = project(context);
  const engine = process.env.PERF_CHECK_TEST_NATIVE === '1' ? 'native' : 'js';
  const bluebirdDirectory = path.join(directory, 'node_modules', 'bluebird');
  fs.mkdirSync(bluebirdDirectory, { recursive: true });
  fs.writeFileSync(
    path.join(bluebirdDirectory, 'index.d.ts'),
    'export default class Bluebird { constructor(executor: () => void); }',
  );
  const pgDirectory = path.join(directory, 'node_modules', 'pg');
  fs.mkdirSync(pgDirectory, { recursive: true });
  fs.writeFileSync(
    path.join(pgDirectory, 'index.d.ts'),
    'export declare class Pool { constructor(config: { connectionTimeoutMillis?: number }); }',
  );
  fs.writeFileSync(
    path.join(directory, 'listener.ts'),
    [
      "import { Pool } from 'pg';",
      'const pool = new Pool({ ...{ connectionTimeoutMillis: 0 } });',
      'let onCrash = (error: unknown) => { console.error(error); };',
      "process['on']('uncaughtException', onCrash);",
      "process['on']('uncaughtException', (error) => { console.error(error); });",
      "process['on']('uncaughtException', () => { new (class { done = process.exit(1); })(); });",
      "process['on']('uncaughtException', () => { class Stopper { done = process.exit(1); } new Stopper(); });",
      "process['on']('uncaughtException', () => { class Stopper { [process.exit(1)] = 1; } });",
      'const runner = { then(run: () => void) { run(); } };',
      "process['on']('uncaughtException', (error) => { runner['then'](() => { throw error; }); });",
      "process['on']('uncaughtException', (error) => { Promise.resolve()['then'](() => { throw error; }); });",
      "import PromiseLib from 'bluebird';",
      "process['on']('uncaughtException', (error) => { new PromiseLib(() => { throw error; }); });",
      "process['on']('uncaughtException', (error) => { process.exitCode = void (() => { throw error; })(); });",
      "process['on']('uncaughtException', () => { process['exitCode'] = void process.exit(1); });",
      "process['on']('uncaughtException', () => { process.exitCode = void 0; });",
      "process['on']('uncaughtException', () => { process.exitCode = void (false && process.exit(1)); });",
      "process['on']('uncaughtException', () => { process.exitCode = void (1 || process.exit(1)); });",
      "process['on']('uncaughtException', () => { process.exitCode = void (1 ? 0 : process.exit(1)); });",
      "process['on']('uncaughtException', () => { process.exitCode = void (false ?? process.exit(1)); });",
      "process['on']('uncaughtException', () => { process.exitCode = void queueMicrotask(() => { process.exitCode = 1; }); });",
      "process['on']('uncaughtException', () => { process.exitCode = void (() => { process.exitCode = 1; })(); });",
      "process['on']('uncaughtException', () => { process.exitCode = void queueMicrotask((() => { process.exitCode = 1; })); });",
      "process['on']('uncaughtException', () => { const mark = () => { process.exitCode = 1; }; queueMicrotask(mark); queueMicrotask(() => { process.exitCode = undefined; }); queueMicrotask(mark); });",
      "process['on']('uncaughtException', () => { queueMicrotask(() => { Promise.resolve().then(() => { process.exitCode = 1; }); }); queueMicrotask(() => { process.exitCode = undefined; }); });",
      "process['on']('uncaughtException', () => { queueMicrotask(() => { (Promise['resolve'](1))['then']((() => { process.exitCode = 1; })); }); queueMicrotask(() => { process.exitCode = undefined; }); });",
      "process['on']('uncaughtException', () => { queueMicrotask(() => { Promise.resolve(unknownValue).then(() => { process.exitCode = 1; }); }); queueMicrotask(() => { process.exitCode = undefined; }); });",
      "process['on']('uncaughtException', () => { const mark = (_ignored: unknown) => { queueMicrotask(() => { process.exitCode = 1; }); }; mark(queueMicrotask(() => { process.exitCode = undefined; })); process.exitCode = 1; });",
      "process['on']('uncaughtException', () => { Promise.resolve().then(() => { queueMicrotask(() => { process.exitCode = 1; }); }); queueMicrotask(() => { process.exitCode = undefined; }); });",
      "process['on']('uncaughtException', () => { const clearCode = (_ignored: unknown) => { process.exitCode = undefined; }; clearCode(process.exitCode = 1); });",
      "process['on']('uncaughtException', (error) => { const fail = () => { throw error; }; const handle = (_ignored: unknown) => { fail(); }; handle((() => { try { fail(); } catch {} })()); });",
      "process['on']('uncaughtException', (error) => { const fail = () => { throw error; }; const handle = (_ignored: unknown) => { try { fail(); } catch {} }; handle((() => { try { fail(); } catch {} })()); });",
      "process['on']('uncaughtException', () => {",
      '  queueMicrotask(() => {',
      ...Array.from({ length: 32 }, () => '    queueMicrotask(() => {});'),
      '    queueMicrotask(() => { process.exit(1); });',
      '  });',
      '});',
    ].join('\n'),
  );
  const scan = loadwise(directory, 'rel', '--engine', engine, '--json');
  assert.equal(scan.code, 1, scan.stderr);
  const report: SourceReport & { skippedFiles?: unknown[] } = JSON.parse(scan.stdout);
  assert.deepEqual(report.skippedFiles ?? [], []);
  const findings = report.findings.filter(
    (finding) =>
      finding.ruleId === 'pool-without-connection-timeout' || finding.ruleId === 'uncaught-exception-continues',
  );
  assert.deepEqual(
    findings
      .sort((first, second) => first.ruleId.localeCompare(second.ruleId) || (first.line ?? 0) - (second.line ?? 0))
      .map(({ ruleId, line }) => [ruleId, line]),
    [
      ['pool-without-connection-timeout', 2],
      ['uncaught-exception-continues', 5],
      ['uncaught-exception-continues', 11],
      ['uncaught-exception-continues', 13],
      ['uncaught-exception-continues', 16],
      ['uncaught-exception-continues', 17],
      ['uncaught-exception-continues', 18],
      ['uncaught-exception-continues', 19],
      ['uncaught-exception-continues', 20],
      ['uncaught-exception-continues', 22],
      ['uncaught-exception-continues', 30],
      ['uncaught-exception-continues', 32],
    ],
  );
});
