import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { parsedReport } from '../../lib/shared/check.js';
import { reviewFirstOptInConfig, showReviewFirst } from './show-review-first.js';
import { showUnprovenRulesInChildren } from './show-review-first.js';

showUnprovenRulesInChildren();

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const slowSource = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
const quietSource = 'export function double(value: number) {\n  return value * 2;\n}\n';
const tsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] });

function project(context: TestContext, files: FileMap) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-check-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  for (const [name, text] of Object.entries(files)) {
    const file = path.join(root, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, text);
  }
  return root;
}

function loadwise(root: string, ...args: string[]) {
  return loadwiseDefault(root, ...showReviewFirst(args));
}

// Runs without --include-contextual, for tests that assert the default output of a project that opts in by config.
function loadwiseDefault(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

test('check passes option-like project and workspace names through to its children', (context) => {
  const root = project(context, {
    '-repo/package.json': JSON.stringify({ workspaces: ['packages/*'] }),
    '-repo/packages/app/package.json': JSON.stringify({ name: '-app' }),
    '-repo/packages/app/tsconfig.json': tsconfig,
    '-repo/packages/app/index.ts': quietSource,
  });
  const run = loadwise(root, 'check', './-repo', '--only', 'perf,rel,maint', '--workspace=-app', '--json');
  assert.notEqual(run.code, 2, run.stderr);
  const report = JSON.parse(run.stdout);
  assert.equal(report.performance.scannedFiles, 1);
  assert.equal(report.reliability.scannedFiles, 1);
  assert.equal(report.maintainability.scannedFiles, 1);
});

test('combined JSON preserves the engine for every checker using the shared compiler', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'index.ts': quietSource,
    'frontend/index.html': '<!doctype html><html lang="en"><title>Fixture</title></html>',
  });
  const run = loadwise(root, 'check', '--only', 'perf,rel,maint,sec,a11y', '--json', '--include-contextual');
  assert.equal(run.code, 0, run.stderr);
  const report = JSON.parse(run.stdout);
  for (const key of ['performance', 'reliability', 'security', 'accessibility']) {
    assert.equal(report[key].engine, 'js', key);
  }
  assert.equal(report.maintainability.engine, undefined);
});

test('standalone JavaScript packages share inferred sources and respect staged-only scans', (context) => {
  const source = "process.env.NODE_TLS_REJECT_UNAUTHORIZED = '0';\n";
  const root = project(context, {
    'package.json': '{}',
    'connection.cjs': source,
    'entry.mjs': 'export const count = 1;\n',
  });
  fs.mkdirSync(path.join(root, 'dist'));
  fs.writeFileSync(path.join(root, 'dist', 'generated.ts'), 'export {};');
  const all = loadwise(root, 'check', '--json');
  const { performance, security } = JSON.parse(all.stdout);
  assert.equal(performance.scannedFiles, 2, all.stderr);
  assert.equal(security.scannedFiles, 2);
  assert.ok(security.findings.some(({ ruleId }: Finding) => ruleId === 'tls-verification-disabled'));
  const fix = loadwise(root, 'fix', '--all');
  assert.equal(fix.code, 0, fix.stderr);
  assert.equal(fs.existsSync(path.join(root, 'jsconfig.json')), false);
  assert.equal(fs.readFileSync(path.join(root, 'connection.cjs'), 'utf8'), source);
  const git = (...args: string[]) => assert.equal(spawnSync('git', args, { cwd: root }).status, 0);
  git('init', '--quiet');
  git('add', 'entry.mjs');
  const staged = loadwise(root, 'check', '--only', 'perf,sec', '--staged', '--json');
  assert.equal(staged.code, 0, staged.stderr);
  assert.deepEqual(JSON.parse(staged.stdout).security.findings, []);
});

test('a configless mixed project infers its JavaScript and TypeScript, unless a sub-folder config holds the TypeScript', (context) => {
  const root = project(context, { 'package.json': '{}', 'index.js': 'module.exports = {};', 'impl.ts': 'export {};' });
  const fix = loadwise(root, 'fix', '--all');
  assert.equal(fix.code, 0, fix.stdout + fix.stderr);
  assert.equal(fs.existsSync(path.join(root, 'jsconfig.json')), false);
  assert.equal(JSON.parse(loadwise(root, 'check', '--only', 'perf', '--json').stdout).performance.scannedFiles, 2);
  // The sub-folder is scanned as an inferred project, which only an explicit selection can fix.
  fs.mkdirSync(path.join(root, 'src'));
  fs.writeFileSync(path.join(root, 'src', 'tsconfig.json'), tsconfig);
  fs.renameSync(path.join(root, 'impl.ts'), path.join(root, 'src', 'impl.ts'));
  const nested = loadwise(root, 'fix', '--all');
  assert.equal(nested.code, 2, nested.stdout + nested.stderr);
  assert.match(nested.stderr, /To apply fixes, select an individual project/);
  // A config in a folder that is never inferred as a project would be missed, so the scan cannot authorize fixes.
  fs.renameSync(path.join(root, 'src'), path.join(root, 'examples'));
  const skipped = loadwise(root, 'fix', '--all');
  assert.equal(skipped.code, 2, skipped.stdout + skipped.stderr);
  assert.match(
    skipped.stderr,
    /No tsconfig\.json or jsconfig\.json in .+ Run loadwise fix from the project folder, or add a tsconfig\.json or jsconfig\.json there\./,
  );
});

test('quality workspace findings stay contextual while production findings remain active', (context) => {
  const helper = 'packages/quality/environments/containers/src/start.ts';
  const production = 'apps/api/quality/environments/containers/src/start.ts';
  const source = `export async function start(urls: string[], token: string) {
    for (const url of urls) { await fetch(url); }
    console.log(token);
  }`;
  const root = project(context, {
    'package.json': '{"workspaces":["packages/quality/**","apps/*"]}',
    'packages/quality/environments/containers/package.json': '{"name":"quality-containers"}',
    'packages/quality/environments/containers/tsconfig.json': '{"include":["src"]}',
    'apps/api/package.json': '{"name":"api"}',
    'apps/api/tsconfig.json': '{"include":["quality"]}',
    'apps/api/quality/environments/containers/package.json': '{"name":"production-containers"}',
    [helper]: source,
    [production]: source,
    // The rules are hidden by default; the test is about the quality-workspace context, so it opts in.
    'loadwise.config.json': JSON.stringify({ rules: { 'sequential-http-in-loop': 'error', 'secret-in-log': 'error' } }),
  });
  const check = ['check', '--only', 'perf,sec', '--json'];
  const run = loadwiseDefault(root, ...check, '--include-contextual');
  assert.equal(run.code, 1, run.stderr);
  const defaultRun = loadwiseDefault(root, ...check);
  assert.equal(defaultRun.code, 1, defaultRun.stderr);
  const report: Record<'performance' | 'security', { findings: Finding[] }> = JSON.parse(run.stdout);
  const defaultReport: typeof report = JSON.parse(defaultRun.stdout);
  for (const [pillar, ruleId] of [
    ['performance', 'sequential-http-in-loop'],
    ['security', 'secret-in-log'],
  ] as const) {
    const findings = report[pillar].findings.filter((finding) => finding.ruleId === ruleId);
    assert.equal(findings.length, 2, ruleId);
    assert.equal(Boolean(findings.find(({ file }) => file === helper)?.contextualReason), true, ruleId);
    const active = findings.find(({ file }) => file === production);
    assert.ok(active, ruleId);
    assert.equal(active.contextualReason, undefined, ruleId);
    const defaultPaths = defaultReport[pillar].findings
      .filter((finding) => finding.ruleId === ruleId)
      .map(({ file }) => file);
    assert.deepEqual(defaultPaths, [production], ruleId);
  }
});

test('reliability and maintainability respect declared quality roles', (context) => {
  const helper = 'packages/quality/testing/runner';
  const production = 'quality/testing';
  const standalone = 'export function save(write) { try { write(); } catch {} }';
  const nested =
    'export function visit(items: number[][][][][]) { for (const a of items) { for (const b of a) { for (const c of b) { for (const d of c) { for (const e of d) { return e; } } } } } }';
  const root = project(context, {
    'package.json': '{"workspaces":["packages/quality/testing/*"]}',
    'tsconfig.json': '{"include":["main.ts"]}',
    'main.ts': 'export {};',
    [helper + '/package.json']: '{"name":"runner"}',
    [helper + '/nested.ts']: nested,
    [helper + '/standalone.js']: standalone,
    [production + '/nested.ts']: nested,
    [production + '/standalone.js']: standalone,
  });
  const reliability = loadwise(root, 'rel', '--json');
  const reliabilityReport: { findings: Finding[] } = JSON.parse(reliability.stdout);
  const swallow = reliabilityReport.findings
    .filter(({ ruleId }) => ruleId === 'swallowed-error')
    .map(({ file }) => file);
  assert.deepEqual(swallow, [production + '/standalone.js']);
  const maintainability = loadwise(root, 'maint', '--json', '--include-contextual');
  const maintainabilityReport: { findings: Finding[] } = JSON.parse(maintainability.stdout);
  const deep = maintainabilityReport.findings
    .filter(({ ruleId }) => ruleId === 'deep-control-flow')
    .map(({ file, contextualReason }) => [file, Boolean(contextualReason)]);
  assert.deepEqual(deep, [
    [helper + '/nested.ts', true],
    [production + '/nested.ts', false],
  ]);
});

test('maintainability sees production code below a test-like parent folder', (context) => {
  const production = 'specs/service/src/server.ts';
  const testSource = 'specs/service/specs/server.ts';
  const source = [
    "import { createServer } from 'node:http';",
    'export function start(host: string, port: number, backlog: number, timeout: number, enabled: boolean, input: unknown) {',
    '  console.log(host, port, backlog, timeout, enabled);',
    '  return createServer(input as unknown as () => void);',
    '}',
  ].join('\n');
  const root = project(context, {
    'package.json': '{"private":true}',
    'specs/service/package.json': '{"name":"service"}',
    [production]: source,
    [testSource]: source,
  });
  const run = loadwise(root, 'check', '--only', 'maint', '--json');
  assert.ok(run.code === 0 || run.code === 1, run.stderr);
  const { maintainability }: { maintainability: { findings: Finding[] } } = JSON.parse(run.stdout);
  for (const ruleId of ['long-parameter-list', 'stray-console', 'double-type-assertion']) {
    assert.deepEqual(
      maintainability.findings.filter((finding) => finding.ruleId === ruleId).map(({ file }) => file),
      [production],
      ruleId,
    );
  }
});

test('plain loadwise checks the current folder with every checker in titled sections', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': quietSource });
  const run = loadwise(root);
  assert.equal(run.code, 0, run.stderr);
  assert.doesNotMatch(run.stderr, /agent instructions/);
  assert.match(
    run.stdout,
    /^Scope: \. \(all files\)\nCheckers: perf, rel, maint, sec, a11y\n\n== Performance ==\nPerformance: 1 file checked, 0 findings\.\n\n== Reliability ==\nReliability: 1 file checked, 0 findings\.\n\n== Maintainability ==\nMaintainability: 1 source file, 0 findings, 0 contract findings\.\n\n== Security ==\nSecurity: 1 file checked, 0 findings\.\n\n== Accessibility ==\n\nTotal: 0 findings\.\n$/,
  );
  assert.match(run.stderr, /no frontend sources/);
  assert.deepEqual(loadwise(root, 'check', '.'), run);
});

test('a performance finding exits 1 and ends with one automatic fix preview', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'a.ts': slowSource,
    '-scan config.json': reviewFirstOptInConfig,
    'loadwise.config.json': reviewFirstOptInConfig,
  });
  const run = loadwiseDefault(root, 'check');
  assert.equal(run.code, 1, run.stderr);
  assert.match(run.stdout, /^a\.ts:6:\d+ \[array-repeated-membership #[0-9a-f]+\] medium\n  Why: Each includes\(\)/m);
  assert.match(run.stdout, /\n\na\.ts:7:\d+ \[array-repeated-find /);
  assert.match(run.stdout, /\n\nPerformance: 1 file checked, 3 findings\.\n\n== Reliability ==/);
  assert.match(run.stdout, /Preview automatic fixes:\nnpx loadwise fix\n\nTotal: 3 findings\.\n$/);
  assert.doesNotMatch(run.stdout, /^Fix all:/m);
  assert.equal(fs.readFileSync(path.join(root, 'a.ts'), 'utf8'), slowSource);

  const filtered = loadwiseDefault(root, 'check', '--only', 'perf', '--ignore', 'array-repeated-membership');
  assert.equal(filtered.code, 1, filtered.stderr);
  assert.match(filtered.stdout, /^Checkers: perf$/m);
  assert.match(filtered.stdout, /^Fix all: npx loadwise perf .* --fix --only [0-9a-f,]+$/m);
  assert.doesNotMatch(filtered.stdout, /^npx loadwise fix/m);
  assert.doesNotMatch(filtered.stdout, /^Total:/m);

  const scoped = loadwiseDefault(root, 'check', '--only', 'perf', '--config=-scan config.json');
  assert.equal(scoped.code, 1, scoped.stderr);
  assert.match(scoped.stdout, /\nnpx loadwise fix --only perf '--config=-scan config\.json'\n$/);
  const preview = loadwiseDefault(root, 'fix', '--only', 'perf', '--config=-scan config.json');
  assert.equal(preview.code, 0, preview.stderr);
  assert.match(preview.stdout, /^Previewing fixes\nScope: \. \(all files\) \| Config: -scan config\.json\n/);
  assert.equal(fs.readFileSync(path.join(root, 'a.ts'), 'utf8'), slowSource);
});

test('a combined folder check includes standalone reliability sources', (context) => {
  const root = project(context, {
    'tsconfig.json': '{"compilerOptions":{"allowJs":true},"include":["src"]}',
  });
  fs.mkdirSync(path.join(root, 'src'));
  fs.mkdirSync(path.join(root, 'tools'));
  fs.writeFileSync(path.join(root, 'src/a.ts'), 'export {};\n');
  fs.writeFileSync(path.join(root, 'tools/script.js'), 'export function run(work) { try { work(); } catch {} }\n');
  const run = loadwise(root, 'check', '--only', 'perf,rel', '--json');
  assert.equal(run.code, 1, run.stderr);
  assert.ok(
    JSON.parse(run.stdout).reliability.findings.some(
      ({ file, ruleId }: { file: string; ruleId: string }) =>
        file === 'tools/script.js' && ruleId === 'swallowed-error',
    ),
  );
});

test('combined check reports standalone syntax skips only for reliability', (context) => {
  const root = project(context, {
    'tsconfig.json': '{"compilerOptions":{"allowJs":true},"include":["src"]}',
    'src/valid.ts': quietSource,
    'src/broken.ts': 'export const configured = ;',
    'tools/broken.ts': 'export const standalone = ;',
    'frontend/index.html': '<!doctype html><html lang="en"><title>Fixture</title></html>',
  });
  const run = loadwise(root, 'check', '--only', 'perf,rel,sec,a11y', '--json');
  assert.equal(run.code, 2, run.stderr);
  const combined = JSON.parse(run.stdout);
  for (const [name, key] of [
    ['perf', 'performance'],
    ['rel', 'reliability'],
    ['sec', 'security'],
    ['a11y', 'accessibility'],
  ]) {
    const standalone = loadwise(root, 'check', '--only', name, '--json');
    assert.equal(standalone.code, 2, standalone.stderr);
    const { skippedFiles } = JSON.parse(standalone.stdout)[key];
    const fileNames = (entries: { file: string }[]) => entries.map(({ file }) => file).sort();
    assert.deepEqual(fileNames(combined[key].skippedFiles), fileNames(skippedFiles), key);
    assert.deepEqual(
      fileNames(skippedFiles),
      name === 'rel' ? ['src/broken.ts', 'tools/broken.ts'] : ['src/broken.ts'],
      key,
    );
  }
});

test('--json prints one key per checker', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  const run = loadwise(root, '--json');
  const report = JSON.parse(run.stdout);
  assert.deepEqual(Object.keys(report), [
    'performance',
    'reliability',
    'maintainability',
    'security',
    'accessibility',
    '_coverage',
  ]);
  assert.equal(report.performance.findings.length, 3);
  assert.deepEqual(report.maintainability.findings, []);
  assert.deepEqual(report.security.findings, []);
  assert.equal(report.accessibility, null, 'a project without frontend sources skips accessibility');
});

test('one checker with invalid configuration makes check exit 2 and its JSON report null', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'a.ts': slowSource,
    'loadwise.config.json': JSON.stringify({ maintainability: { exclude: 'generated' } }),
  });
  const run = loadwise(root, '--json');
  assert.equal(run.code, 2);
  assert.match(run.stderr, /exclude must be an array/);
  const report = JSON.parse(run.stdout);
  assert.equal(report.maintainability, null);
  assert.equal(report.performance.findings.length, 3);
  assert.deepEqual(report._coverage, {
    maintainability: { status: 'incomplete', exitCode: 2 },
    accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' },
  });
});

test('combined check reports each uninstalled TypeScript base once per scan', (context) => {
  const bases = ['@example/missing-base', '@example/missing-other'];
  const root = project(context, {
    'tsconfig.json': JSON.stringify({ extends: bases, include: ['*.ts', '*.tsx'] }),
    'a.ts': "import { double } from './b';\nexport const result = double(2);\n",
    'b.ts': quietSource,
    'view.tsx': 'export const view = <main />;',
  });
  for (const format of [[], ['--json']]) {
    const result = loadwise(root, 'check', '--only', 'perf,maint', ...format);
    assert.notEqual(result.code, 2, result.stderr);
    for (const base of bases) {
      const notes = result.stderr.split('\n').filter((line) => line.includes(`File '${base}' not found`));
      assert.equal(notes.length, 1, result.stderr);
      assert.match(notes[0], /and JSX enabled/);
    }
  }
});

test('without a tsconfig or jsconfig the performance, reliability and security checkers are skipped with a note', (context) => {
  const root = project(context, { 'a.ts': quietSource });
  const run = loadwise(root, '--json');
  assert.equal(run.code, 0, run.stderr);
  assert.match(
    run.stderr,
    /no tsconfig\.json or jsconfig\.json in .*; skipped the performance, reliability and security checkers\./,
  );
  const report = JSON.parse(run.stdout);
  assert.equal(report.performance, null);
  assert.equal(report.reliability, null);
  assert.equal(report.security, null);
  assert.deepEqual(report._coverage, {
    performance: { status: 'incomplete', reason: 'no-source-config' },
    reliability: { status: 'incomplete', reason: 'no-source-config' },
    security: { status: 'incomplete', reason: 'no-source-config' },
    accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' },
  });
});

test('a checker named with --only that cannot run is listed in _coverage and leaves the exit code alone', (context) => {
  const root = project(context, { 'a.ts': quietSource });
  const run = loadwise(root, 'check', '--only', 'perf', '--json');
  assert.equal(run.code, 0, run.stderr);
  assert.deepEqual(JSON.parse(run.stdout), {
    performance: null,
    _coverage: { performance: { status: 'incomplete', reason: 'no-source-config' } },
  });
});

test('a missing project path is named, and a file path keeps the generic message', (context) => {
  const root = project(context, { 'a.ts': quietSource });
  const missing = loadwise(root, 'check', 'does-not-exist', '--json');
  assert.equal(missing.code, 2);
  assert.match(missing.stderr, /No such project directory: does-not-exist/);
  const file = loadwise(root, 'check', 'a.ts', '--json');
  assert.equal(file.code, 2);
  assert.match(file.stderr, /Expected a project directory\./);
});

test('parsedReport treats unreadable output from a clean exit as a missing report', () => {
  let unreadable = 0;
  const run = { code: 0, stdout: 'stray line\n{"findings":[]}', stderr: '' };
  assert.equal(
    parsedReport(run, false, () => unreadable++),
    null,
  );
  assert.equal(unreadable, 1);
  assert.equal(
    parsedReport({ ...run, code: 2 }, false, () => unreadable++),
    null,
  );
  assert.equal(unreadable, 1, 'an exit 2 run is already a failure');
});

test('parsedReport validates findings before adding confidence and exempts inapplicable checkers', () => {
  for (const code of [0, 1]) {
    for (const stdout of ['', 'null', '{}', '{"findings":[null]}', '{"findings":[{}]}']) {
      let unreadable = false;
      assert.equal(
        parsedReport({ code, stdout, stderr: '' }, true, () => {
          unreadable = true;
        }),
        null,
      );
      assert.ok(unreadable);
    }
  }
  const skipped = { code: 0, stdout: '', stderr: '', notApplicable: 'no-frontend-sources' } as const;
  assert.equal(
    parsedReport(skipped, true, () => assert.fail('inapplicable checker')),
    null,
  );
});

test('--only and --skip select checkers, and --json keys follow the selection', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  const keys = (...args: string[]) => Object.keys(JSON.parse(loadwise(root, '--json', ...args).stdout));
  assert.deepEqual(keys('--only', 'maint,performance,maintainability'), ['performance', 'maintainability']);
  assert.deepEqual(keys('--skip', 'performance'), [
    'reliability',
    'maintainability',
    'security',
    'accessibility',
    '_coverage',
  ]);
  const maintOnly = loadwise(root, '--only', 'maint');
  assert.equal(maintOnly.code, 0, 'the performance findings are not checked');
  assert.match(maintOnly.stdout, /1 source file, 0 findings, 0 contract findings\./);
  assert.doesNotMatch(maintOnly.stdout, /== Performance ==/);
});

test('an invalid checker name exits 2 and names the valid checkers', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': quietSource });
  const unknown = loadwise(root, '--only', 'perf,lint');
  assert.equal(unknown.code, 2);
  assert.match(unknown.stderr, /Unknown --only name "lint"; use perf, rel, maint, sec, a11y\./);
});

test('perf and sec selected together share one child whose envelope splits into two reports', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  const run = loadwise(root, 'perf', '-p', 'tsconfig.json', '--with', 'sec', '--json');
  assert.equal(run.code, 1, run.stderr);
  const envelope = JSON.parse(run.stdout);
  assert.deepEqual(Object.keys(envelope), ['performance', 'security']);
  assert.equal(envelope.performance.code, 1);
  assert.equal(JSON.parse(envelope.performance.stdout).findings.length, 3);
  assert.deepEqual(envelope.security, {
    code: 0,
    stdout: JSON.stringify({ scannedFiles: 1, findings: [], engine: 'js' }, null, 2) + '\n',
  });
  const check = JSON.parse(loadwise(root, '--json', '--only', 'perf,sec').stdout);
  assert.deepEqual(check, {
    performance: JSON.parse(envelope.performance.stdout),
    security: JSON.parse(envelope.security.stdout),
  });
  assert.equal(loadwise(root, 'perf', '--with', 'maint').code, 2);
});

test('changed-only scans use the selected project repository and keep caller-relative paths', (context) => {
  const caller = project(context, {});
  const selected = project(context, {
    'tsconfig.json': tsconfig,
    'app with spaces.ts': quietSource,
    'loadwise.config.json': reviewFirstOptInConfig,
  });
  function git(...args: string[]) {
    const run = spawnSync(
      'git',
      [
        '-C',
        selected,
        '-c',
        'user.name=Loadwise Test',
        '-c',
        'user.email=loadwise@example.invalid',
        '-c',
        'commit.gpgsign=false',
        ...args,
      ],
      { encoding: 'utf8' },
    );
    assert.equal(run.status, 0, run.stderr);
  }
  git('init', '-q');
  git('config', 'diff.noprefix', 'true');
  git('add', '--', 'tsconfig.json', 'app with spaces.ts');
  git('commit', '-qm', 'initial files');
  fs.writeFileSync(path.join(selected, 'app with spaces.ts'), slowSource);
  fs.writeFileSync(path.join(selected, 'Dockerfile'), 'FROM node:latest\nUSER node\n');
  git('add', '--', 'app with spaces.ts', 'Dockerfile');
  const relative = (file: string) => path.relative(caller, path.join(selected, file)).split(path.sep).join('/');
  for (const change of [['--staged'], ['--changed-since', 'HEAD']]) {
    const run = loadwiseDefault(caller, 'check', selected, '--only', 'perf,sec', '--json', ...change);
    assert.equal(run.code, 1, `${change.join(' ')}\n${run.stderr}\n${run.stdout}`);
    const { performance, security } = JSON.parse(run.stdout);
    assert.equal(performance.findings[0].file, relative('app with spaces.ts'));
    assert.deepEqual(
      security.findings.map(({ file }: Finding) => file),
      [relative('Dockerfile')],
    );
  }
  const text = loadwiseDefault(caller, 'check', selected, '--skip', 'rel,maint,a11y', '--staged');
  assert.equal(text.code, 1, text.stderr);
  assert.match(text.stdout, /^Scope: \.\.\/loadwise-check-\S+ \(staged lines\)\nCheckers: perf, sec\n/);
  assert.match(
    text.stdout,
    /app with spaces\.ts:6 \[array-repeated-membership #[0-9a-f]+\] medium\n  Why: Each includes\(\)/,
  );
  assert.match(text.stdout, /\nSecurity: 1 new finding in changed lines\./);
  assert.match(
    text.stdout,
    /\nnpx loadwise fix \.\.\/loadwise-check-\S+ --only 'perf,sec' --staged\n\nTotal: 4 findings\.\n$/,
  );

  const manual = loadwiseDefault(caller, 'check', selected, '--only', 'sec', '--staged');
  assert.equal(manual.code, 1, manual.stderr);
  assert.match(manual.stdout, /Run npx loadwise explain <rule-id> for rule details/);
  assert.doesNotMatch(manual.stdout, /Preview automatic fixes/);
});

test('perf, maint and sec pass their arguments to the full checker CLIs', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  const perf = loadwise(root, 'perf', '-p', 'tsconfig.json', '--json');
  assert.equal(perf.code, 1, perf.stderr);
  assert.deepEqual(
    JSON.parse(perf.stdout).findings.map(({ ruleId }: Finding) => ruleId),
    ['array-repeated-membership', 'array-repeated-find', 'reduce-copy-accumulator'],
  );
  assert.match(loadwise(root, 'perf', '--help').stdout, /loadwise perf /);
  assert.match(loadwise(root, 'maint', '--help').stdout, /loadwise maint /);
  assert.match(loadwise(root, 'sec', '--help').stdout, /loadwise sec /);
  assert.equal(loadwise(root, 'sec', '--json').code, 0);
  assert.equal(loadwise(root, 'maint', '.').code, 0);
});

test('root help leads with common workflows and points to specialist help', () => {
  const run = loadwise(os.tmpdir(), '--help');
  assert.equal(run.code, 0, run.stderr);
  for (const text of [
    'loadwise check',
    'loadwise check --uncommitted',
    'loadwise fix --apply',
    'loadwise explain',
    'loadwise agent --help',
    'loadwise perf --help',
    'loadwise rel --help',
    'loadwise maint --help',
    'loadwise sec --help',
    'loadwise a11y --help',
  ]) {
    assert.ok(run.stdout.includes(text), text);
  }
  assert.match(run.stdout, /^  loadwise fix +Preview automatic fixes$/m);
  assert.doesNotMatch(run.stdout, /--write-baseline/);
});

test('check help covers scan options without loading project settings', (context) => {
  const root = project(context, { 'loadwise.config.json': '{' });
  const run = loadwise(root, 'check', '--help');
  assert.equal(run.code, 0, run.stderr);
  assert.equal(loadwise(root, 'check', '-h').stdout, run.stdout);
  assert.equal(loadwise(root, 'check', '--only', 'perf', '--help').code, 0);
  assert.equal(loadwise(root, 'check', '--only', 'perf', '--help').stdout, run.stdout);
  assert.equal(loadwise(root, 'check', './missing-dir', '--help').code, 0);
  assert.equal(loadwise(root, 'check', './missing-dir', '--help').stdout, run.stdout);
  assert.equal(loadwise(root, '.', '--staged', '--help').stdout, run.stdout);
  assert.equal(loadwise(root, 'check', '--', '--help').code, 2);
  assert.equal(loadwise(root, 'check', '--workspace', '-h').code, 2);
  assert.equal(loadwise(root, 'check', '--only', 'perf').code, 2);
  assert.equal(loadwise(root, 'check', './missing-dir').code, 2);
  assert.match(run.stdout, /^Usage: loadwise check /);
  for (const flag of ['--only', '--skip', '--uncommitted', '--changed-since', '--review', '--write-baseline']) {
    assert.ok(run.stdout.includes(flag), flag);
  }
  assert.doesNotMatch(run.stdout, /loadwise agent verify/);
});

test('agent help lists all agent subcommands and works through the existing aliases', () => {
  const run = loadwise(os.tmpdir(), 'agent', '--help');
  assert.equal(run.code, 0, run.stderr);
  for (const command of ['init', 'instructions', 'prompt', 'mcp', 'pending', 'history', 'verify']) {
    assert.ok(run.stdout.includes(`loadwise agent ${command}`), command);
  }
  for (const checker of ['perf', 'maint']) {
    const alias = loadwise(os.tmpdir(), checker, 'agent', '-h');
    assert.equal(alias.code, 0, alias.stderr);
    assert.equal(alias.stdout, run.stdout);
  }
});

test('--min-impact reaches the checkers: it filters their findings and an invalid level exits 2', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  assert.equal(loadwise(root, 'check').code, 1);
  const critical = loadwise(root, 'check', '--min-impact', 'critical', '--json');
  assert.equal(critical.code, 0, critical.stderr);
  assert.deepEqual(JSON.parse(critical.stdout).performance.findings, []);
  const invalid = loadwise(root, 'check', '--min-impact', 'severe');
  assert.equal(invalid.code, 2);
  assert.match(invalid.stderr, /--min-impact must be one of/);
});

test('parallel source failure preserves verified API contract findings in reliability report', (context) => {
  const openApi = (paths: string) =>
    JSON.stringify({
      openapi: '3.0.3',
      info: { title: 'Users', version: '1.0.0' },
      paths: JSON.parse(paths),
    });
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'a.ts': quietSource,
    'openapi.json': openApi('{"/users":{"delete":{"responses":{"204":{"description":"Deleted"}}}}}'),
  });
  const git = (...args: string[]) => assert.equal(spawnSync('git', args, { cwd: root }).status, 0);
  git('init', '--quiet');
  git('config', 'user.name', 'Test');
  git('config', 'user.email', 'test@example.com');
  git('add', '.');
  git('commit', '-m', 'init', '--quiet');

  fs.writeFileSync(path.join(root, 'openapi.json'), openApi('{}'));
  const validRun = loadwise(root, 'check', '--only', 'perf,rel', '--changed-since', 'HEAD', '--json');
  assert.equal(validRun.code, 1, validRun.stderr);
  const validJson = JSON.parse(validRun.stdout);
  assert.ok(validJson.reliability.findings.some(({ ruleId }: Finding) => ruleId === 'api-removed-operation'));

  fs.writeFileSync(
    path.join(root, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { module: 'definitely-bad' }, include: ['*.ts'] }),
  );
  const partialRun = loadwise(root, 'check', '--only', 'perf,rel', '--changed-since', 'HEAD', '--json');
  assert.equal(partialRun.code, 2, partialRun.stderr);
  const partialJson = JSON.parse(partialRun.stdout);
  assert.equal(partialJson.performance, null);
  assert.ok(partialJson.reliability.findings.some(({ ruleId }: Finding) => ruleId === 'api-removed-operation'));
  const partialText = loadwise(root, 'check', '--only', 'perf,rel', '--changed-since', 'HEAD');
  assert.equal(partialText.code, 2, partialText.stderr);
  assert.match(partialText.stdout, /\nReliability: \d+ files? compared, 1 breaking change\./);
  assert.match(partialText.stdout, /\nTotal: 1 finding reported \(scan incomplete\)\.\n$/);

  fs.writeFileSync(path.join(root, 'openapi.json'), '{not-json');
  const bothFailed = loadwise(root, 'check', '--only', 'perf,rel', '--changed-since', 'HEAD', '--json');
  assert.equal(bothFailed.code, 2);
  const bothFailedJson = JSON.parse(bothFailed.stdout);
  assert.equal(bothFailedJson.performance, null);
  assert.deepEqual(bothFailedJson.reliability, { findings: [], incomplete: true });
  assert.equal(bothFailedJson._coverage?.reliability?.status, 'incomplete');
});

test('checkers skipped for a missing tsconfig get a next step, and an inapplicable one its own heading', (context) => {
  const root = project(context, { 'a.ts': quietSource });
  const run = loadwise(root, 'check');
  assert.match(run.stderr, /skipped the .*checker/);
  assert.match(
    run.stdout,
    /\nTo include the skipped checkers, run loadwise from the folder that holds the tsconfig\.json/,
  );
  assert.match(run.stdout, /^== Accessibility ==$/m);
  assert.match(run.stderr, /no frontend sources/);
});
