import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import test from 'node:test';
import { promisify } from 'node:util';
import type { TestContext } from 'node:test';
import { tempDirectory } from './temp-project.js';
import { reviewFirstOptInConfig } from './show-review-first.js';
import { goCheck } from '../../bin/go-check.js';

interface CheckOutcome {
  code: number;
  stdout: string;
  stderr: string;
}

function isCheckFailure(error: unknown): error is Error & CheckOutcome {
  return error instanceof Error && 'code' in error && typeof error.code === 'number';
}

const run = promisify(execFile);
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const packageName = 'loadwise-check-online-fixture';
const advisoryId = 'LOADWISE-TEST-OSV';
const ruleId = 'dependency-known-vulnerability';

async function project(context: TestContext, { typed = true, remoteFailure = false } = {}) {
  const root = tempDirectory(context, 'loadwise-check-online-');
  const dependencies = { [packageName]: '1.0.0' };
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ dependencies }, null, 2));
  fs.writeFileSync(
    path.join(root, 'package-lock.json'),
    JSON.stringify({
      lockfileVersion: 3,
      packages: { '': { dependencies }, [`node_modules/${packageName}`]: { version: '1.0.0' } },
    }),
  );
  // Dependency advisories are hidden by default until evidence admits the rule.
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  if (typed) {
    fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ include: ['*.ts'] }));
    fs.writeFileSync(path.join(root, 'index.ts'), 'export const number = 4;\n');
  }

  const server = http.createServer((request, response) => {
    if (remoteFailure) {
      response.writeHead(503).end();
      return;
    }
    response.setHeader('content-type', 'application/json');
    if (request.url === '/v1/querybatch') {
      response.end(JSON.stringify({ results: [{ vulns: [{ id: advisoryId }] }] }));
      return;
    }
    if (request.url === `/v1/vulns/${advisoryId}`) {
      response.end(JSON.stringify({ id: advisoryId, database_specific: { severity: 'HIGH' } }));
      return;
    }
    response.writeHead(404).end();
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  context.after(() => new Promise<void>((resolve) => server.close(() => resolve())));
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const env = { ...process.env, LOADWISE_OSV_URL: `http://127.0.0.1:${address.port}` };

  async function check(...args: string[]): Promise<CheckOutcome> {
    try {
      return { code: 0, ...(await run(process.execPath, [cli, 'check', '--online', ...args], { cwd: root, env })) };
    } catch (error) {
      if (!isCheckFailure(error)) throw error;
      return error;
    }
  }

  return { root, check, env };
}

test('check --online merges the dependency and source results in one security report', async (context) => {
  const { root, check } = await project(context);
  const structured = await check('--only', 'perf,sec', '--json');
  assert.equal(structured.code, 1, structured.stderr);
  const { performance, security } = JSON.parse(structured.stdout);
  assert.equal(performance.scannedFiles, 1);
  assert.equal(security.scannedFiles, 2);
  assert.equal(security.scannedPackages, 1);
  assert.equal(security.findings.length, 1);
  const [finding] = security.findings;
  assert.equal(finding.ruleId, ruleId);
  assert.equal(fs.realpathSync(path.resolve(root, finding.file)), fs.realpathSync(path.join(root, 'package.json')));
  assert.equal(finding.impactLevel, 'high');

  const text = await check('--only', 'perf,sec');
  assert.equal(text.code, 1, text.stderr);
  const [, securitySection] = text.stdout.split('== Security ==\n');
  assert.deepEqual(securitySection.match(/.*files checked.*/g), ['Security: 2 files checked, 1 finding.']);
  assert.doesNotMatch(text.stderr, /skipped them/);

  const sarif = await check('--only', 'sec', '--format', 'sarif');
  assert.equal(sarif.code, 1, sarif.stderr);
  const [securityRun] = JSON.parse(sarif.stdout).runs;
  const [result] = securityRun.results;
  assert.equal(result.ruleId, ruleId);
  assert.equal(result.locations[0].physicalLocation.artifactLocation.uri, 'package.json');
});

test('check --online applies security rule settings and the impact threshold to dependencies', async (context) => {
  const { root, check } = await project(context);
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ rules: { [ruleId]: 'warn' } }));
  const warning = await check('--only', 'sec', '--json');
  assert.equal(warning.code, 0, warning.stderr);
  assert.equal(JSON.parse(warning.stdout).security.findings[0].level, 'warn');

  for (const flags of [
    ['--min-impact', 'critical'],
    ['--ignore', ruleId],
  ]) {
    const filtered = await check('--only', 'perf,sec', '--json', ...flags);
    assert.equal(filtered.code, 0, filtered.stderr);
    assert.deepEqual(JSON.parse(filtered.stdout).security.findings, []);
  }
});

test('check --online keeps ancestor npm advisories when a nested Deno lockfile exists', async (context) => {
  const { root, check } = await project(context);
  const child = path.join(root, 'packages', 'child');
  fs.mkdirSync(child, { recursive: true });
  fs.writeFileSync(path.join(child, 'tsconfig.json'), JSON.stringify({ include: ['*.ts'] }));
  fs.writeFileSync(path.join(child, 'loadwise.config.json'), reviewFirstOptInConfig);
  fs.writeFileSync(path.join(child, 'index.ts'), 'export const value = 1;\n');
  fs.writeFileSync(
    path.join(child, 'deno.lock'),
    JSON.stringify({ version: '5', npm: { [`${packageName}@2.0.0`]: { integrity: 'example' } } }),
  );
  const result = await check(child, '--only', 'perf,sec', '--json');
  assert.equal(result.code, 1, result.stderr);
  const { performance, security, _coverage } = JSON.parse(result.stdout);
  assert.equal(performance.scannedFiles, 1);
  assert.equal(security.findings[0].ruleId, ruleId);
  assert.equal(security.findings[0].package.version, '1.0.0');
  assert.equal(path.basename(security.dependencyCoverage.lockfile), 'package-lock.json');
  assert.equal(_coverage?.security, undefined);
});

test('check --online can report lockfile findings without a TypeScript configuration', async (context) => {
  const { check } = await project(context, { typed: false });
  const result = await check('--only', 'perf,sec', '--json');
  assert.equal(result.code, 1, result.stderr);
  const { performance, security } = JSON.parse(result.stdout);
  assert.equal(performance, null);
  assert.equal(security.findings[0].ruleId, ruleId);
});

test('check --online includes dependency findings when no source lines are staged', async (context) => {
  const { root, check } = await project(context);
  await run('git', ['init', '--quiet'], { cwd: root });
  const result = await check('--only', 'perf,sec', '--json', '--staged');
  assert.equal(result.code, 1, result.stderr);
  const { performance, security } = JSON.parse(result.stdout);
  assert.equal(performance.scannedFiles, 0);
  assert.equal(security.scannedFiles, 1);
  assert.equal(security.findings[0].ruleId, ruleId);
});

test('online dependency checks accept --uncommitted without a source configuration', async (context) => {
  const { root, check } = await project(context, { typed: false });
  const git = (...args: string[]) => run('git', args, { cwd: root });
  await git('init', '--quiet');
  await git('add', 'package.json', 'package-lock.json');
  await git(
    '-c',
    'user.name=fixture',
    '-c',
    'user.email=fixture@example.test',
    '-c',
    'commit.gpgSign=false',
    'commit',
    '-qm',
    'fixture',
  );
  const result = await check('--only', 'sec', '--json', '--uncommitted');
  assert.equal(result.code, 1, result.stderr);
  assert.equal(JSON.parse(result.stdout).security.findings[0].ruleId, ruleId);
});

test('check --online writes and applies a baseline covering dependency findings', async (context) => {
  const { check } = await project(context);
  const written = await check('--only', 'perf,sec', '--write-baseline');
  assert.equal(written.code, 0, written.stderr);
  const filtered = await check('--only', 'perf,sec', '--baseline', '--json');
  assert.equal(filtered.code, 0, filtered.stderr);
  const { security } = JSON.parse(filtered.stdout);
  assert.equal(security.baselineHidden, 1);
  assert.deepEqual(security.findings, []);
});

test('an incomplete advisory refresh preserves the populated security baseline section', async (context) => {
  const { root, check } = await project(context);
  const baseline = path.join(root, 'loadwise-baseline.json');
  assert.equal((await check('--only', 'perf,sec', '--write-baseline')).code, 0);
  const original = JSON.parse(fs.readFileSync(baseline, 'utf8')).pillars.security;
  assert.equal(original.findings.length, 1);
  fs.renameSync(path.join(root, 'package-lock.json'), path.join(root, 'prior-lock.json'));
  fs.writeFileSync(path.join(root, 'deno.lock'), '{"version":"5","jsr":{"@example/local@1.0.0":{}}}');
  const refresh = await check('--only', 'perf,sec', '--write-baseline');
  assert.equal(refresh.code, 2, refresh.stderr);
  assert.match(refresh.stderr, /Cannot write the security baseline/);
  assert.deepEqual(JSON.parse(fs.readFileSync(baseline, 'utf8')).pillars.security, original);
});

test('check --online keeps the performance result when OSV fails', async (context) => {
  const { check } = await project(context, { remoteFailure: true });
  const result = await check('--only', 'perf,sec', '--json');
  assert.equal(result.code, 2, result.stderr);
  assert.match(result.stderr, /HTTP 503/);
  const { performance, security } = JSON.parse(result.stdout);
  assert.equal(performance.scannedFiles, 1);
  assert.equal(security, null);
});

const binDirectory = path.dirname(cli);
const helper = path.resolve(import.meta.dirname, '../../lib/security/deps/report-helper.js');
const unbuiltEngine = !goCheck(['check'], {}, binDirectory, process.cwd()) && 'no Go engine binary';

// The CLI would hide a check the engine hands back to Node, so the engine is run directly.
for (const { name, remoteFailure, typed, code } of [
  { name: 'beside its source scan', remoteFailure: false, typed: true, code: 1 },
  { name: 'without a source configuration', remoteFailure: false, typed: false, code: 1 },
  { name: 'when the database cannot answer', remoteFailure: true, typed: true, code: 2 },
]) {
  test(`the Go engine answers check --online ${name}`, { skip: unbuiltEngine }, async (context) => {
    const { root, env } = await project(context, { remoteFailure, typed });
    const environment: NodeJS.ProcessEnv = { ...env, LOADWISE_ENGINE: 'go' };
    const started = goCheck(['check', '--online', '--only', 'perf,sec', '--json'], environment, binDirectory, root);
    assert.ok(started);
    // The launcher passes its own Node options on; those of this test process hold paths relative to the checkout.
    const engineEnvironment = {
      ...environment,
      ...started.env,
      LOADWISE_DEPENDENCY_HELPER: JSON.stringify([process.execPath, helper]),
    };
    const outcome = await run(started.binary, started.args, { cwd: root, env: engineEnvironment }).then(
      (output) => ({ code: 0, ...output }),
      (error: unknown) => {
        if (!isCheckFailure(error)) throw error;
        return error;
      },
    );
    assert.equal(outcome.code, code, outcome.stderr);
    if (remoteFailure) assert.match(outcome.stderr, /answered HTTP 503/);
    else assert.equal(JSON.parse(outcome.stdout).security.findings[0].ruleId, ruleId);
  });
}

test('the dependency helper reads a bun.lock without loading typescript', async (context) => {
  const root = tempDirectory(context, 'loadwise-deps-helper-');
  fs.writeFileSync(path.join(root, 'bun.lock'), '{ // comment\n "lockfileVersion": 1, "packages": {}, }\n');
  const forbidTypescript = `import { registerHooks } from 'node:module';
registerHooks({ resolve(specifier, context, next) {
  if (specifier === 'typescript') throw new Error('typescript was loaded');
  return next(specifier, context);
} });`;
  const preload = `data:text/javascript,${encodeURIComponent(forbidTypescript)}`;
  const { stdout } = await run(process.execPath, ['--import', preload, helper, root]);
  assert.equal(JSON.parse(stdout).report.scannedPackages, 0);
});
