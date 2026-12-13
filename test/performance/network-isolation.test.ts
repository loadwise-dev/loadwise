// Invariant I1: only the db command may open a connection or read the database URL variable.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { once } from 'node:events';
import { spawn, spawnSync } from 'node:child_process';
import { packageRoot } from '../../lib/shared/package-root.js';
import { startLspClient, until } from '../editor/lsp-client.js';
import { removeEditorSignalFolder } from '../shared/editor-signal-cleanup.js';
import { eventDeadlineMilliseconds } from '../shared/event-deadline.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';

const root = packageRoot;
const bin = path.join(root, 'dist/bin/loadwise.js');
const guard = pathToFileURL(path.join(import.meta.dirname, 'network-guard.js')).href;
const sentinel = 'postgres://sentinel-user:sentinel-pass@sentinel-host.invalid:5432/sentinel';
const guardLogVariable = 'LOADWISE_NETWORK_GUARD_LOG';
// NODE_OPTIONS reaches every Node descendant, so checker processes started by check, watch or the language server
// are guarded too, not only the command the test starts.
const guardedNodeOptions = [process.env.NODE_OPTIONS, `--import=${guard}`].filter(Boolean).join(' ');
const commandTimeoutMs = eventDeadlineMilliseconds();

// One finding for each checker: a query per loop item, an image without alt text.
const projectFiles = {
  'tsconfig.json': JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true, types: [] },
    include: ['*.ts'],
  }),
  'orders.ts': [
    'export async function loadOrders(ids: string[], db: { query(sql: string): Promise<unknown> }) {',
    '  for (const id of ids) await db.query(`select * from orders where id = ${id}`);',
    '}',
    '',
  ].join('\n'),
  'index.html': '<html><body><img src="logo.png"></body></html>\n',
};

interface GuardedRun {
  environment: NodeJS.ProcessEnv;
  /** Every violation the guard saw in any process, including ones whose stderr a parent swallowed. */
  violations(): string;
}

function guardedRun(context: TestContext): GuardedRun {
  const log = path.join(tempDirectory(context, 'loadwise-network-guard-'), 'violations.log');
  return {
    environment: {
      ...process.env,
      DATABASE_URL: sentinel,
      LOADWISE_EDITOR_SCAN: '1',
      NODE_OPTIONS: guardedNodeOptions,
      [guardLogVariable]: log,
    },
    violations: () => (fs.existsSync(log) ? fs.readFileSync(log, 'utf8') : ''),
  };
}

function runGuarded(context: TestContext, args: readonly string[], cwd = root) {
  const run = guardedRun(context);
  const result = spawnSync(process.execPath, args, {
    cwd,
    env: run.environment,
    encoding: 'utf8',
    timeout: commandTimeoutMs,
    windowsHide: true,
  });
  return { ...result, violations: run.violations() };
}

function assertIsolated(result: { stdout: string; stderr: string; violations: string }, label: string) {
  const output = result.stdout + result.stderr + result.violations;
  assert.doesNotMatch(output, /I1-VIOLATION/, label);
  assert.doesNotMatch(output, /sentinel-(user|pass|host)/, label);
}

test('the guard itself detects connects and package reads of the URL variable', (context) => {
  const connect = runGuarded(context, ['-e', "try { require('node:net').connect(9, '127.0.0.1'); } catch {}"]);
  assert.match(connect.stderr, /I1-VIOLATION net connect/);
  const read = runGuarded(context, [path.join(import.meta.dirname, 'env-probe.js')]);
  assert.match(read.stderr, /I1-VIOLATION env read of DATABASE_URL/);
});

test('the guard reaches grandchildren through NODE_OPTIONS and logs what their parent hides', (context) => {
  const probe = JSON.stringify(path.join(import.meta.dirname, 'env-probe.js'));
  const silentParent = `require('node:child_process').spawnSync(process.execPath, [${probe}], { stdio: 'pipe' });`;
  const result = runGuarded(context, ['-e', silentParent]);
  assert.doesNotMatch(result.stderr, /I1-VIOLATION/);
  assert.match(result.violations, /I1-VIOLATION env read of DATABASE_URL/);
});

for (const args of [
  ['examples/slow.ts'],
  ['-p', 'examples/tsconfig.json', '--json'],
  ['plan', 'examples/postgres-plan.json'],
  ['traces', 'examples/repeated-db.otlp.json'],
  ['polyglot', 'examples/labels.py'],
  ['migrations', 'examples'],
]) {
  test('no connection or URL read: perf ' + args.join(' '), (context) => {
    const result = runGuarded(context, [bin, 'perf', ...args]);
    assert.notEqual(result.status, null, 'command timed out');
    assertIsolated(result, args.join(' '));
  });
}

for (const args of [
  ['check', '.', '--json'],
  ['sec', '-p', 'tsconfig.json', '--json'],
  ['rel', '-p', 'tsconfig.json', '--json'],
  ['maint', '.', '--json'],
  ['a11y', '-p', '.', '--json'],
  ['fix', '--patch', '.'],
  ['completion', 'bash'],
]) {
  test('no connection or URL read: ' + args.join(' '), (context) => {
    const project = tempProject(context, projectFiles);
    const result = runGuarded(context, [bin, ...args], project);
    assert.notEqual(result.status, null, 'command timed out');
    assert.notEqual(result.status, 2, result.stderr);
    assertIsolated(result, args.join(' '));
  });
}

test('no connection or URL read: perf --watch', async (context) => {
  const run = guardedRun(context);
  const child = spawn(process.execPath, [bin, 'perf', '--watch', '-p', 'examples/tsconfig.json'], {
    cwd: root,
    env: run.environment,
    windowsHide: true,
  });
  let stdout = '';
  let stderr = '';
  child.stderr.on('data', (chunk) => (stderr += chunk));
  child.stdout.on('data', (chunk) => (stdout += chunk));
  const exited = once(child, 'exit');
  try {
    await until(() => /file\(s\) checked/.test(stdout), 'the first watch result: ' + stderr, commandTimeoutMs);
  } finally {
    child.kill();
    await exited;
  }
  assertIsolated({ stdout, stderr, violations: run.violations() }, 'perf --watch');
});

test('no connection or URL read: check --watch', async (context) => {
  const project = tempProject(context, projectFiles);
  const run = guardedRun(context);
  // Disconnecting the IPC channel stops the watch with its checker processes, which a kill would orphan on Windows.
  const child = spawn(process.execPath, [bin, 'check', '--watch', '--json'], {
    cwd: project,
    env: run.environment,
    stdio: ['ignore', 'pipe', 'pipe', 'ipc'],
    windowsHide: true,
  });
  let stdout = '';
  let stderr = '';
  child.stderr?.on('data', (chunk) => (stderr += chunk));
  child.stdout?.on('data', (chunk) => (stdout += chunk));
  const exited = once(child, 'exit');
  try {
    await until(() => stdout.includes('\n'), 'the first watch report: ' + stderr, commandTimeoutMs);
  } finally {
    if (child.connected) child.disconnect();
    await exited;
  }
  assertIsolated({ stdout, stderr, violations: run.violations() }, 'check --watch');
  // A failed checker child also prints one line, `{"watchError": ...}`, so require a report with a checker's finding.
  const report = JSON.parse(stdout.split('\n')[0]);
  assert.ok(!('watchError' in report), stdout + stderr);
  const accessibilityRules = (report.accessibility?.findings ?? []).map(
    (finding: { ruleId: string }) => finding.ruleId,
  );
  assert.ok(accessibilityRules.includes('a11y-img-missing-alt'), stdout);
});

/** Starts the language server with the guarded variables; the client inherits this process's environment. */
function startGuardedLanguageServer(project: string, run: GuardedRun) {
  const guarded = ['DATABASE_URL', 'NODE_OPTIONS', guardLogVariable];
  const saved: [string, string | undefined][] = guarded.map((name) => [name, process.env[name]]);
  for (const name of guarded) process.env[name] = run.environment[name];
  try {
    return startLspClient(project, bin);
  } finally {
    for (const [name, value] of saved) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
  }
}

test('no connection or URL read: lsp initialize and one scan', async (context) => {
  const project = tempProject(context, projectFiles);
  removeEditorSignalFolder(context, project);
  const run = guardedRun(context);
  const client = startGuardedLanguageServer(project, run);
  try {
    const uri = pathToFileURL(project).href;
    await client.request('initialize', {
      processId: process.pid,
      rootUri: uri,
      workspaceFolders: [{ uri, name: path.basename(project) }],
      capabilities: {},
      initializationOptions: { loadwise: { cli: bin } },
    });
    client.notify('initialized', {});
    await until(
      () => [...client.diagnostics.values()].some((diagnostics) => diagnostics.length > 0),
      'the first scan to publish diagnostics: ' + client.stderr(),
      commandTimeoutMs,
    );
    await client.request('shutdown');
    client.notify('exit');
    await client.exited;
  } finally {
    if (client.child.exitCode === null) {
      client.child.kill();
      await client.exited;
    }
  }
  assertIsolated({ stdout: '', stderr: client.stderr(), violations: run.violations() }, 'lsp');
});

// Copying the whole environment reads every variable, the URL included. A child process gets the parent's
// environment from childEnvironment (lib/shared/system/child-environment.ts), which leaves the URL out, or inherits
// it by passing no env at all, in which case Node copies it outside package code.
const wholeEnvironmentCopies = [
  /\.\.\.\s*process\.env\b(?!\s*(?:\.|\[|\?\.))/,
  /\bObject\.(?:assign|entries|values)\([^)]*\bprocess\.env\s*[,)]/,
];
// Folders and files that may copy it, each with the reason. Listing the names with Object.keys reads no value, so
// childEnvironment and the scan cache key need no entry.
const allowedEnvironmentCopies = new Map([
  ['lib/performance/db/', 'The db command is the one command that reads the connection string.'],
]);

function libSources(directory: string): string[] {
  return fs.readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const entryPath = path.join(directory, entry.name);
    if (entry.isDirectory()) return libSources(entryPath);
    return entry.name.endsWith('.ts') && !entry.name.endsWith('.d.ts') ? [entryPath] : [];
  });
}

function wholeEnvironmentCopySites(source: string): number[] {
  return source
    .split('\n')
    .flatMap((line, index) => (wholeEnvironmentCopies.some((pattern) => pattern.test(line)) ? [index + 1] : []));
}

test('the environment copy detector finds whole copies and skips single reads', () => {
  const copies = [
    'const env = { ...process.env, EXTRA: "1" };',
    'spawn(cli, args, { env: { ... process.env } });',
    'Object.assign(environment, process.env);',
    'for (const [name, value] of Object.entries(process.env)) use(name, value);',
    'const values = Object.values(process.env);',
  ];
  for (const copy of copies) assert.deepEqual(wholeEnvironmentCopySites(copy), [1], copy);
  const reads = [
    'const { HOME } = process.env;',
    'const flag = process.env.LOADWISE_NO_CACHE;',
    'const value = { ...process.env.EXTRA_OPTIONS };',
    'spawn(cli, args, { env: childEnvironment({ EXTRA: "1" }) });',
    'isAgentSession(process.env);',
  ];
  for (const read of reads) assert.deepEqual(wholeEnvironmentCopySites(read), [], read);
});

test('package code outside the db command never copies the whole environment', () => {
  const libRoot = path.join(root, 'lib');
  const sites = libSources(libRoot).flatMap((file) => {
    const relative = path.relative(root, file).replaceAll('\\', '/');
    if ([...allowedEnvironmentCopies.keys()].some((allowed) => relative.startsWith(allowed))) return [];
    return wholeEnvironmentCopySites(fs.readFileSync(file, 'utf8')).map((line) => `${relative}:${line}`);
  });
  assert.deepEqual(sites, [], 'Use childEnvironment from lib/shared/system/child-environment.ts instead.');
});
