import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';
import { tempProject } from '../shared/temp-project.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const tsconfig = JSON.stringify({ compilerOptions: { strict: true, types: [] }, include: ['*.ts'] });
const dynamicQuery = [
  "import type { Pool } from 'pg';",
  'export const load = (pool: Pool, table: string) => pool.query(`SELECT * FROM ${table}`);',
].join('\n');

function project(context: TestContext, files: FileMap) {
  const all = {
    'tsconfig.json': tsconfig,
    'node_modules/@types/pg/index.d.ts': 'export class Pool { query(text: string): Promise<unknown> }',
    ...files,
  };
  return tempProject(context, all, { isolate: false, prefix: 'loadwise-sec-' });
}

function sec(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [bin, 'sec', ...args], { cwd: root, encoding: 'utf8', windowsHide: true });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

const unresolvedPod = 'apiVersion: v1\nkind: Pod\nmetadata: {{ .Values.metadata }}\n';
// Two-byte characters put the component above the 1 MiB byte limit.
const oversizedComponent = 'é'.repeat((1 << 19) + 1);
const emptySecurityBaseline = JSON.stringify({ version: 1, pillars: { security: { findings: [] } } });

test('shared check reports Svelte component coverage limits for performance and security', (context) => {
  const root = project(context, {
    'index.ts': 'export const count = 1;\n',
    'Large.svelte': oversizedComponent,
    'loadwise-baseline.json': emptySecurityBaseline,
  });
  const scan = spawnSync(process.execPath, [bin, 'check', '--only', 'perf,sec', '--baseline', '--json'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(scan.status, 2, scan.stderr);
  const { performance, security } = JSON.parse(scan.stdout);
  assert.deepEqual(performance.skippedFiles, [
    { file: 'Large.svelte', reason: 'Svelte source exceeds the 1 MiB size limit' },
  ]);
  assert.deepEqual(security.skippedFiles, JSON.parse(sec(root, '--json').stdout).skippedFiles);
  assert.equal(security.skippedFiles[0].file, 'Large.svelte');
  assert.equal(security.baselineStale, null);
});

test('incomplete component coverage prevents first security baseline write and refresh', (context) => {
  const root = project(context, { 'index.ts': 'export const count = 1;\n', 'Large.svelte': oversizedComponent });
  const baseline = path.join(root, 'loadwise-baseline.json');
  const firstWrite = sec(root, '--write-baseline');
  assert.equal(firstWrite.code, 2, firstWrite.stderr);
  assert.equal(fs.existsSync(baseline), false);

  for (const previous of [
    JSON.stringify({ version: 1, pillars: { performance: { findings: [] } } }),
    emptySecurityBaseline,
  ]) {
    fs.writeFileSync(baseline, previous);
    const blocked = sec(root, '--write-baseline');
    assert.equal(blocked.code, 2, blocked.stderr);
    assert.match(blocked.stderr, /Cannot write the security baseline.*Large\.svelte/);
    assert.equal(fs.readFileSync(baseline, 'utf8'), previous);
  }

  fs.writeFileSync(path.join(root, 'Large.svelte'), '<p>Preview</p>\n');
  const complete = sec(root, '--write-baseline');
  assert.equal(complete.code, 0, complete.stderr);
});

test('disabled Kubernetes checks leave other security diagnostics and path overrides available', (context) => {
  const ruleId = 'kubernetes-privileged-container';
  const root = project(context, {
    'index.ts': 'export const count = 1;\n',
    'pod.yaml': unresolvedPod,
    Dockerfile: 'FROM alpine:3.20\nUSER root\n',
  });
  const check = (...args: string[]) => sec(root, '--json', '--fail-on', 'contract', ...args);
  const renderingNote = /pod\.yaml: A Kubernetes workload template needs rendering/;
  const noted = check();
  assert.equal(noted.code, 0, noted.stderr);
  assert.equal(JSON.parse(noted.stdout).skippedFiles, undefined);
  assert.match(noted.stderr, renderingNote);
  // The Dockerfile rule is hidden by default, so it is listed only as a contextual finding.
  const ignored = check('--ignore', ruleId, '--include-contextual');
  assert.equal(ignored.code, 0, ignored.stderr);
  assert.doesNotMatch(ignored.stderr, renderingNote);
  assert.ok(
    JSON.parse(ignored.stdout).findings.some(
      (finding: { ruleId: string }) => finding.ruleId === 'dockerfile-runs-as-root',
    ),
  );

  const settings = path.join(root, 'loadwise.config.json');
  fs.writeFileSync(settings, JSON.stringify({ rules: { [ruleId]: 'off' } }));
  const off = check();
  assert.equal(off.code, 0, off.stderr);
  assert.doesNotMatch(off.stderr, renderingNote);

  fs.writeFileSync(
    settings,
    JSON.stringify({
      rules: { [ruleId]: 'off' },
      overrides: [{ files: ['pod.yaml'], rules: { [ruleId]: 'warn' } }],
    }),
  );
  const enabled = check();
  assert.equal(enabled.code, 0, enabled.stderr);
  assert.match(enabled.stderr, renderingNote);
  assert.doesNotMatch(check('--ignore', ruleId).stderr, renderingNote);
});

test('incomplete component coverage blocks bulk fixes and reports explicitly chosen edits', (context) => {
  const original = 'export const database = { ssl: { rejectUnauthorized: false } };\n';
  const root = project(context, {
    'database.config.ts': original,
    'Large.svelte': oversizedComponent,
    'loadwise.config.json': reviewFirstOptInConfig,
  });
  const filename = path.join(root, 'database.config.ts');
  const ignored = ['--ignore', 'template-raw-html-binding', '--ignore', 'template-javascript-url'];
  const listed = sec(root, '--json', ...ignored);
  assert.equal(listed.code, 1, listed.stderr);
  const [finding] = JSON.parse(listed.stdout).findings;
  assert.equal(finding.ruleId, 'tls-verification-disabled');
  const blocked = sec(root, '--fix', '--yes');
  assert.equal(blocked.code, 2, blocked.stderr);
  assert.match(blocked.stderr, /Cannot apply security fixes.*Large\.svelte/);
  assert.equal(fs.readFileSync(filename, 'utf8'), original);
  const args = ['--fix', '--only', finding.id, '--no-comments', '--no-format', '--json'];
  const fixed = sec(root, ...args);
  assert.equal(fixed.code, 2, fixed.stderr);
  assert.match(fixed.stderr, /Large\.svelte.*1 MiB/);
  assert.deepEqual(JSON.parse(fixed.stdout), {
    applied: [finding.id],
    alreadyApplied: [],
    failed: [],
    skippedFiles: [{ file: 'Large.svelte', reason: 'Component exceeds the 1 MiB analysis limit.' }],
  });
  assert.match(fs.readFileSync(filename, 'utf8'), /rejectUnauthorized: true/);
  fs.writeFileSync(filename, original);
  const complete = sec(root, ...args, ...ignored);
  assert.equal(complete.code, 0, complete.stderr);
  assert.deepEqual(JSON.parse(complete.stdout), { applied: [finding.id], alreadyApplied: [], failed: [] });
  assert.match(fs.readFileSync(filename, 'utf8'), /rejectUnauthorized: true/);
});

test('combined baseline updates report which checker is incomplete', (context) => {
  const root = project(context, {
    'index.ts': 'export const count = 1;\n',
    'Large.svelte': oversizedComponent,
    'loadwise-baseline.json': emptySecurityBaseline,
  });
  const scan = spawnSync(process.execPath, [bin, 'check', '--only', 'perf,sec', '--write-baseline', '--json'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(scan.status, 2, scan.stderr);
  const receipt = JSON.parse(scan.stdout);
  assert.deepEqual(receipt._coverage.security, { status: 'incomplete', exitCode: 2 });
  assert.match(scan.stderr, /Cannot write the security baseline.*Large\.svelte/);
  const baseline = JSON.parse(fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8'));
  assert.deepEqual(baseline.pillars.security, { findings: [] });
  assert.deepEqual(baseline.pillars.performance, { findings: [] });
});

test('a security finding exits 1 with an id, an example and a fix command for sec', (context) => {
  const root = project(context, { 'query.ts': dynamicQuery, 'loadwise.config.json': reviewFirstOptInConfig });
  const text = sec(root);
  assert.equal(text.code, 1, text.stderr);
  assert.match(text.stdout, /^query\.ts:2:\d+ \[pg-dynamic-query-text #[0-9a-f]{12}\] /);
  assert.match(text.stdout, /1 file\(s\) checked, 1 finding\(s\)\.\n$/);
  const report = JSON.parse(sec(root, '--json').stdout);
  assert.deepEqual(Object.keys(report), ['scannedFiles', 'findings', 'engine']);
  const [finding] = report.findings;
  assert.equal(finding.ruleId, 'pg-dynamic-query-text');
  assert.equal(finding.example.language, 'typescript');
  assert.equal(finding.pillar, undefined);
});

test('--ignore jwt-weak-secret-literal leaves a weak JWT key to hardcoded-secret', (context) => {
  const root = project(context, {
    'node_modules/jsonwebtoken/index.d.ts':
      'declare const jwt: { sign(payload: object, key: string): string }; export default jwt;',
    'token.ts': "import jwt from 'jsonwebtoken';\nexport const token = jwt.sign({ sub: 1 }, 'secret');\n",
  });
  const secretRules = (...args: string[]) =>
    JSON.parse(sec(root, '--json', '--include-contextual', ...args).stdout)
      .findings.filter(({ ruleId }: { ruleId: string }) => ruleId.includes('secret'))
      .map(({ ruleId, line }: { ruleId: string; line: number }) => [ruleId, line]);
  assert.deepEqual(secretRules(), [['jwt-weak-secret-literal', 2]]);
  assert.deepEqual(secretRules('--ignore', 'jwt-weak-secret-literal'), [['hardcoded-secret', 2]]);
  assert.deepEqual(secretRules('--min-impact', 'critical'), [['hardcoded-secret', 2]]);
  assert.deepEqual(secretRules('--min-impact', 'high'), [['jwt-weak-secret-literal', 2]]);
});

test('--ignore accepts every checker and project rule, --fail-on contract passes and bad input exits 2', (context) => {
  const root = project(context, { 'query.ts': dynamicQuery, 'loadwise.config.json': reviewFirstOptInConfig });
  assert.equal(sec(root, '--ignore', 'pg-dynamic-query-text').code, 0);
  assert.equal(sec(root, '--ignore', 'array-repeated-find').code, 1);
  fs.writeFileSync(
    path.join(root, 'loadwise.config.json'),
    JSON.stringify({ ...JSON.parse(reviewFirstOptInConfig), rulePacks: ['team.loadwise-rules.json'] }),
  );
  fs.writeFileSync(
    path.join(root, 'team.loadwise-rules.json'),
    JSON.stringify({
      version: 1,
      namespace: 'team',
      rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the current library.' }],
    }),
  );
  const otherRules = ['floating-promise', 'large-class', 'a11y-img-missing-alt', 'project-team--no-legacy'];
  const result = sec(root, ...otherRules.flatMap((rule) => ['--ignore', rule]));
  assert.equal(result.code, 1, result.stderr);
  assert.match(result.stdout, /pg-dynamic-query-text/);
  assert.equal(sec(root, '--ignore', 'project-team--unknown').code, 2);
  // Without the opt-in the finding is hidden by default, and a hidden finding never counts.
  fs.writeFileSync(
    path.join(root, 'loadwise.config.json'),
    JSON.stringify({ rulePacks: ['team.loadwise-rules.json'] }),
  );
  assert.equal(sec(root, '--fail-on', 'contract').code, 0);
  const unknown = sec(root, '--ignore', 'sql-everything');
  assert.equal(unknown.code, 2);
  assert.equal(unknown.stderr, 'Unknown source rule: sql-everything\n');
  assert.equal(sec(root, '--engine', 'turbo').code, 2);
  assert.equal(sec(root, '--policy', 'missing.json').code, 2);
});

test('a reviewed comment moves the finding to the contextual count', (context) => {
  const reviewed = dynamicQuery.replace(
    'export const',
    '// loadwise-reviewed pg-dynamic-query-text -- the table comes from a fixed enum\nexport const',
  );
  const root = project(context, { 'query.ts': reviewed });
  const run = sec(root);
  assert.equal(run.code, 0, run.stderr);
  assert.match(
    run.stdout,
    /1 lower-confidence finding\(s\) hidden: add --all-findings to show them, or run `loadwise agent triage` to have them checked\./,
  );
});

function checkSecurity(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [bin, 'check', '--only', 'sec', ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

function projectWithDefaultAndReviewedFindings(context: TestContext) {
  const reviewed = dynamicQuery.replace(
    'export const',
    '// loadwise-reviewed pg-dynamic-query-text -- the table comes from a fixed enum\nexport const',
  );
  const insecureTls = 'export const database = { ssl: { rejectUnauthorized: false } };\n';
  return project(context, {
    'a-default.ts': insecureTls,
    'b-reviewed.ts': reviewed,
    'loadwise.config.json': reviewFirstOptInConfig,
  });
}

test('--all-findings lists the same findings and exit code as --include-contextual', (context) => {
  const root = projectWithDefaultAndReviewedFindings(context);
  const hidden = sec(root, '--json');
  const alias = sec(root, '--json', '--include-contextual');
  const primary = sec(root, '--json', '--all-findings');
  assert.equal(primary.code, alias.code);
  assert.equal(primary.stdout, alias.stdout);
  assert.ok(JSON.parse(primary.stdout).findings.length > JSON.parse(hidden.stdout).findings.length);
  const checkAlias = checkSecurity(root, '--json', '--include-contextual');
  const checkPrimary = checkSecurity(root, '--json', '--all-findings');
  assert.equal(checkPrimary.code, checkAlias.code);
  assert.equal(checkPrimary.stdout, checkAlias.stdout);
});

test('text output lists lower-confidence findings after the default ones under their own heading', (context) => {
  const root = projectWithDefaultAndReviewedFindings(context);
  const { stdout } = sec(root, '--all-findings');
  const heading = stdout.indexOf('Needs review (lower confidence): 1 finding(s)');
  assert.ok(heading > 0, stdout);
  assert.ok(stdout.indexOf('a-default.ts') < heading, stdout);
  assert.ok(stdout.indexOf('b-reviewed.ts') > heading, stdout);
  assert.ok(!sec(root).stdout.includes('Needs review'));
});

test('check names the hidden lower-confidence findings and how to show them', (context) => {
  const root = projectWithDefaultAndReviewedFindings(context);
  assert.match(
    checkSecurity(root).stdout,
    /Security: 1 lower-confidence finding hidden: add --all-findings to show them, or run `loadwise agent triage` to have them checked\./,
  );
});

test('perf no longer reports the moved rules and still accepts them in --ignore', (context) => {
  const root = project(context, { 'query.ts': dynamicQuery });
  const run = spawnSync(
    process.execPath,
    [bin, 'perf', '--json', '--ignore', 'prisma-scope-unverified', '--ignore', 'sql-select-star-in-query'],
    {
      cwd: root,
      encoding: 'utf8',
    },
  );
  assert.equal(run.status, 0, run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).findings, []);
});

test('--help lists the flags', () => {
  const run = sec(os.tmpdir(), '--help');
  assert.equal(run.code, 0);
  assert.match(run.stdout, /^Usage:\n {2}loadwise sec /);
});

test('bcrypt cost uses the default, global configuration, and file override', (context) => {
  const source = [
    "import { genSalt } from 'bcrypt';",
    'void genSalt(9);',
    'void genSalt(10);',
    'void genSalt(12);',
    'void genSalt(13);',
  ].join('\n');
  const root = project(context, {
    'default.ts': source,
    'loadwise.config.json': reviewFirstOptInConfig,
    'settings/ordinary.ts': source,
    'settings/strict.ts': source,
    'settings/checker.json': JSON.stringify({
      rules: { 'bcrypt-low-cost': { level: 'error', options: { minCost: 11 } } },
      overrides: [{ files: ['strict.ts'], rules: { 'bcrypt-low-cost': { level: 'error', options: { minCost: 13 } } } }],
    }),
  });
  const defaults = sec(root, 'default.ts', '--json');
  assert.equal(defaults.code, 1, defaults.stderr);
  assert.deepEqual(
    JSON.parse(defaults.stdout).findings.map(({ line }: { line: number }) => line),
    [2],
  );
  const scoped = sec(
    root,
    'settings/ordinary.ts',
    'settings/strict.ts',
    '--loadwise-config',
    'settings/checker.json',
    '--json',
  );
  assert.equal(scoped.code, 1, scoped.stderr);
  const findings: {
    ruleId: string;
    file: string;
    line: number;
    fixable: boolean;
    example: { code: string; note: string };
  }[] = JSON.parse(scoped.stdout).findings;
  assert.deepEqual(
    findings.map(({ file, line, fixable, ruleId }) => [path.basename(file), line, fixable, ruleId]),
    [
      ['ordinary.ts', 2, true, 'bcrypt-low-cost'],
      ['ordinary.ts', 3, true, 'bcrypt-low-cost'],
      ['strict.ts', 2, false, 'bcrypt-low-cost'],
      ['strict.ts', 3, false, 'bcrypt-low-cost'],
      ['strict.ts', 4, false, 'bcrypt-low-cost'],
    ],
  );
  for (const { example } of findings.filter(({ file }) => path.basename(file) === 'strict.ts')) {
    assert.equal(example.code, 'const hash = await bcrypt.hash(password, authPolicy.bcryptCost);');
    assert.match(example.note, /Set authPolicy\.bcryptCost to a value that meets your configured minimum/);
  }
});

test('bcrypt file overrides match when the config directory and source use different spellings', (context) => {
  const source = "import { genSalt } from 'bcrypt';\nvoid genSalt(12);";
  const root = project(context, {
    'actual/ordinary.ts': source,
    'actual/strict.ts': source,
    'actual/checker.json': JSON.stringify({
      rules: { 'bcrypt-low-cost': { level: 'error', options: { minCost: 11 } } },
      overrides: [{ files: ['strict.ts'], rules: { 'bcrypt-low-cost': { level: 'error', options: { minCost: 13 } } } }],
    }),
  });
  try {
    fs.symlinkSync(path.join(root, 'actual'), path.join(root, 'alias'), 'junction');
  } catch (error) {
    if (error instanceof Error && 'code' in error && error.code === 'EPERM')
      return context.skip('symlink creation is not permitted');
    throw error;
  }
  const run = sec(root, 'actual/ordinary.ts', 'actual/strict.ts', '--loadwise-config', 'alias/checker.json', '--json');
  assert.equal(run.code, 1, run.stderr || run.stdout);
  assert.deepEqual(
    JSON.parse(run.stdout).findings.map(({ file, ruleId, line }: { file: string; ruleId: string; line: number }) => [
      path.basename(file),
      ruleId,
      line,
    ]),
    [['strict.ts', 'bcrypt-low-cost', 2]],
  );
});

test('configuration rejects impossible bcrypt floors', (context) => {
  const root = project(context, {
    'loadwise.config.json': JSON.stringify({
      rules: {
        'bcrypt-low-cost': { level: 'error', options: { minCost: 32 } },
      },
    }),
    'app.ts': 'export const status = 200;',
  });
  const run = sec(root, 'app.ts', '--json');
  assert.equal(run.code, 2, run.stderr);
  assert.match(run.stderr, /"minCost" for rule "bcrypt-low-cost" in rules must be <= 31/);
});

test('the early empty reports name the requested engine so parity can compare them', (context) => {
  const configless = tempProject(context, { Dockerfile: 'FROM node:22\nUSER node\n' }, { isolate: false });
  for (const engine of ['js', 'native']) {
    assert.equal(JSON.parse(sec(configless, '--json', '--engine', engine).stdout).engine, engine);
  }
  const root = project(context, { 'a.ts': 'export const a = 1;\n' });
  const identity = ['-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.com'];
  for (const args of [
    ['init', '-q'],
    ['add', '-f', '.'],
    [...identity, 'commit', '-qm', 'base'],
  ]) {
    spawnSync('git', ['-C', root, ...args]);
  }
  for (const engine of ['js', 'native']) {
    const changed = sec(root, '--changed-since', 'HEAD', '--json', '--engine', engine);
    assert.deepEqual(JSON.parse(changed.stdout), { scannedFiles: 0, findings: [], engine });
  }
});
test('private queries remain contextual while unknown helpers need authentication by default', (context) => {
  const root = project(context, {
    'actions.ts': [
      "'use server';",
      'export async function getPrivateData() { return db.user.findMany(); }',
      'export async function listUsers() { return service.process(); }',
    ].join('\n'),
    'loadwise.config.json': reviewFirstOptInConfig,
  });
  const actionLines = (...args: string[]) =>
    JSON.parse(sec(root, '--json', ...args).stdout)
      .findings.filter(({ ruleId }: { ruleId: string }) => ruleId === 'server-action-missing-auth')
      .map(({ line }: { line: number }) => line);
  assert.deepEqual(actionLines(), [3]);
  assert.deepEqual(actionLines('--include-contextual').sort(), [2, 3]);
});
