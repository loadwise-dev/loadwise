import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import type { TestContext } from 'node:test';
import { isRecord } from '../../lib/shared/system/is-record.js';
import { editorSnapshotFileLimit, projectMembership, sourceHash } from './source-snapshot.js';

const snapshotByteLimit = 8 * 1024 * 1024;
import { startLspClient, until } from './lsp-client.js';
import type { LspClient } from './lsp-client.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { removeEditorSignalFolder, requestEditorRefresh } from '../shared/editor-signal-cleanup.js';
import { eventDeadlineMilliseconds } from '../shared/event-deadline.js';

interface Workspace {
  /** The temporary folder holding the workspace and the fake checker. */
  base: string;
  root: string;
  uri: string;
  /** The folder the fake checker reads its reports from. */
  reports: string;
  cli: string;
}

const ordersText = 'one();\ntwo();\nthree();\n';
// The one run that reports every checker of a folder without a `project` setting.
const folderCheck = /^check \. --only perf,rel,maint,sec,a11y --json$/m;

// Stands in for bin/loadwise.js: it prints the report saved for the checker. A performance scan of a project
// reads watch.json when the test saved no perf.json.
const fakeCli = `const fs = require('node:fs');
const path = require('node:path');
const [checker, ...rest] = process.argv.slice(2);
const reports = path.join(__dirname, path.basename(process.cwd()));
const read = (name) => { try { return JSON.parse(fs.readFileSync(path.join(reports, name), 'utf8')); } catch { return []; } };
fs.appendFileSync(path.join(reports, 'runs.log'), [checker, ...rest].join(' ') + '\\n');
const reportName = (command) =>
  command === 'perf' && !fs.existsSync(path.join(reports, 'perf.json')) ? 'watch' : command;
const report = (name) => ({ findings: read(name + '.json') });
if (checker === 'check') {
  const keys = { perf: 'performance', rel: 'reliability', maint: 'maintainability', sec: 'security', a11y: 'accessibility' };
  const chosen = rest[rest.indexOf('--only') + 1].split(',');
  process.stdout.write(JSON.stringify(Object.fromEntries(chosen.map((name) => [keys[name], report(reportName(name))]))));
} else {
  const name = rest[0] === 'polyglot' ? checker + '-polyglot' : rest[0] === '-p' ? reportName(checker) : checker;
  process.stdout.write(JSON.stringify(report(name)));
}
`;

// This built-ins-only fixture is outside the coverage report. Disable profiling before any
// override so a rescan cannot interrupt a V8 profile write, even on an early exit.
function fakeCliSource(override = ''): string {
  return `require('node:v8').stopCoverage();\n${override}${fakeCli}`;
}

const capabilities = {
  workspace: {
    workspaceFolders: true,
    configuration: true,
    didChangeConfiguration: { dynamicRegistration: true },
    didChangeWatchedFiles: { dynamicRegistration: true },
    workspaceEdit: { documentChanges: true, resourceOperations: ['create'] },
    codeLens: { refreshSupport: true },
  },
  window: { workDoneProgress: true },
};

function removeDirectory(directory: string): void {
  // Windows keeps a folder locked until a killed child exits; a leftover temporary folder is harmless.
  try {
    fs.rmSync(directory, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
  } catch (error) {
    if (!(error instanceof Error && 'code' in error && (error.code === 'EBUSY' || error.code === 'EPERM'))) throw error;
  }
}

// Each server folder creates an editor refresh folder in the OS temp folder; the cleanup removes them.
const workspaceRoots = new Map<string, string[]>();

function createWorkspace(base: string, name: string, files: Record<string, string>): Workspace {
  const root = path.join(base, name);
  workspaceRoots.set(base, [...(workspaceRoots.get(base) ?? []), root]);
  const reports = path.join(base, 'cli', name);
  fs.mkdirSync(reports, { recursive: true });
  for (const [file, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
    fs.writeFileSync(path.join(root, file), text);
  }
  const cli = path.join(base, 'cli', 'loadwise.cjs');
  fs.writeFileSync(cli, fakeCliSource());
  return { base, root, uri: pathToFileURL(root).href, reports, cli };
}

// Bounds a wait in the cleanup, so a stuck server cannot hold the test run.
function within<Value>(promise: Promise<Value>, timeoutMs: number): Promise<Value | undefined> {
  let timer: NodeJS.Timeout | undefined;
  const deadline = new Promise<undefined>((resolve) => {
    timer = setTimeout(() => resolve(undefined), timeoutMs);
  });
  return Promise.race([promise, deadline]).finally(() => clearTimeout(timer));
}

const shutdownTimeoutMs = 5_000;

function temporaryBase(): string {
  return fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-lsp-'));
}

function writeReport(workspace: Workspace, name: string, findings: unknown[]): void {
  fs.writeFileSync(path.join(workspace.reports, name), JSON.stringify(findings));
}

function fileUri(workspace: Workspace, file: string): string {
  return pathToFileURL(path.join(workspace.root, file)).href;
}

async function startServer(
  context: TestContext,
  workspace: Workspace,
  {
    initializationOptions,
    clientCapabilities = capabilities,
    legacyRoot = false,
    nodeArgs,
    configuration = () => [null],
    registerCapability,
  }: {
    initializationOptions?: unknown;
    clientCapabilities?: object;
    legacyRoot?: boolean;
    nodeArgs?: readonly string[];
    configuration?: (params: unknown) => unknown;
    registerCapability?: () => unknown;
  } = {},
): Promise<LspClient> {
  const client = startLspClient(workspace.root, undefined, nodeArgs);
  client.onRequest('workspace/configuration', configuration);
  if (registerCapability) client.onRequest('client/registerCapability', registerCapability);
  client.onRequest('workspace/applyEdit', () => ({ applied: true }));
  context.after(async () => {
    // The server must exit before its folder is removed, because Windows refuses to delete a folder in use.
    if (client.child.exitCode === null) {
      await within(
        client.request('shutdown').catch(() => {}),
        shutdownTimeoutMs,
      );
      client.notify('exit');
      if ((await within(client.exited, shutdownTimeoutMs)) === undefined && client.child.exitCode === null) {
        client.child.kill();
        await client.exited;
      }
    }
    const removeNow = { after: (cleanup: () => void) => cleanup() };
    for (const root of workspaceRoots.get(workspace.base) ?? []) {
      if (fs.existsSync(root)) removeEditorSignalFolder(removeNow, root);
    }
    removeDirectory(workspace.base);
  });
  await client.request('initialize', {
    processId: process.pid,
    ...(legacyRoot
      ? { rootPath: workspace.root }
      : { rootUri: workspace.uri, workspaceFolders: [{ uri: workspace.uri, name: path.basename(workspace.root) }] }),
    capabilities: clientCapabilities,
    initializationOptions: initializationOptions ?? { loadwise: { cli: workspace.cli } },
  });
  client.notify('initialized', {});
  return client;
}

function record(value: unknown): Record<string, unknown> {
  assert.ok(isRecord(value), 'expected an object, got ' + JSON.stringify(value));
  return value;
}

function list(value: unknown): unknown[] {
  assert.ok(Array.isArray(value), 'expected an array, got ' + JSON.stringify(value));
  return value;
}

// Tolerates diagnostics that have not been published yet, so it is safe inside polling predicates.
function firstSeverity(diagnostics: readonly unknown[] | undefined): unknown {
  const [first] = diagnostics ?? [];
  return first === undefined ? undefined : record(first).severity;
}

function codes(diagnostics: readonly unknown[] | undefined): unknown[] {
  return (diagnostics ?? []).map((diagnostic) => record(diagnostic).code);
}

// Bounds one full scan, so a server that never finishes still fails the test. A scan starts one
// checker process after another, which can outlast the usual polling window on a loaded runner even
// with the fake CLI.
const rescanTimeoutMs = 120_000;

test('lsp help succeeds without opening a protocol session and invalid transports still fail', () => {
  for (const option of ['--help', '-h', '--unknown']) {
    const result = spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'lsp', option], {
      encoding: 'utf8',
      timeout: 30_000,
    });
    const invalid = option === '--unknown';
    assert.equal(result.status, invalid ? 2 : 0, result.stderr);
    assert.match(invalid ? result.stderr : result.stdout, /^Usage: loadwise lsp/);
  }
});

test('the editor publishes project rule diagnostics and refreshes after a pack edit', async (context) => {
  const packFile = 'team.loadwise-rules.json';
  const ruleId = 'project-example--no-legacy';
  const pack = (moduleName: string) =>
    JSON.stringify({
      version: 1,
      namespace: 'example',
      rules: [
        { id: 'no-legacy', kind: 'forbid-static-import', module: moduleName, message: 'Use the current library.' },
      ],
    });
  const workspace = createWorkspace(temporaryBase(), 'project-pack', {
    'package.json': '{}',
    'main.ts': "import 'legacy';\nexport {};",
    'loadwise.config.json': JSON.stringify({ checkers: ['maint'], rulePacks: [packFile], rules: { [ruleId]: 'warn' } }),
    [packFile]: pack('legacy'),
  });
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { cli: packagePath('dist/bin/loadwise.js'), useProjectCheckers: true } },
  });
  const file = fileUri(workspace, 'main.ts');
  await until(() => codes(client.diagnostics.get(file)).includes(ruleId), 'a project rule diagnostic', rescanTimeoutMs);
  fs.writeFileSync(path.join(workspace.root, packFile), pack('other'));
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, packFile), type: 2 }] });
  await until(
    () => client.diagnostics.get(file)?.length === 0,
    'the old project rule diagnostic to clear',
    rescanTimeoutMs,
  );
});

test('a parent policy edit rescans a nested workspace with its default checkers', async (context) => {
  const base = temporaryBase();
  const workspace = createWorkspace(base, 'web', {
    'package.json': '{}',
    'main.ts': "import 'legacy';\nexport {};",
    'loadwise.config.json': JSON.stringify({ extends: '../shared-policy.json' }),
  });
  const ruleId = 'project-example--no-legacy';
  const parent = path.join(base, 'shared-policy.json');
  const policy = (level: string) =>
    JSON.stringify({ checkers: ['sec'], rulePacks: ['team.loadwise-rules.json'], rules: { [ruleId]: level } });
  fs.mkdirSync(path.join(base, '.git'));
  fs.writeFileSync(parent, policy('warn'));
  fs.writeFileSync(
    path.join(base, 'team.loadwise-rules.json'),
    JSON.stringify({
      version: 1,
      namespace: 'example',
      rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the current library.' }],
    }),
  );
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { cli: packagePath('dist/bin/loadwise.js') } },
    clientCapabilities: {
      ...capabilities,
      workspace: {
        ...capabilities.workspace,
        didChangeWatchedFiles: { dynamicRegistration: true, relativePatternSupport: true },
      },
    },
  });
  const file = fileUri(workspace, 'main.ts');
  // Every scan runs the default checkers through the real CLI, which can outlast the usual polling
  // window on Windows runners. So each step waits for maint to report and its scan to end, by which
  // point the diagnostics it produced have arrived, then asserts on them.
  const progress = (kind: string) =>
    client.notifications.filter(
      ({ method, params }) => method === '$/progress' && JSON.stringify(params).includes(`"kind":"${kind}"`),
    ).length;
  const scanIdle = () => progress('begin') === progress('end');
  const rescannedAfter = (start: number) =>
    client.notifications.some(
      ({ method, params }, index) =>
        index >= start && method === 'window/logMessage' && /\/ loadwise maint — /.test(JSON.stringify(params)),
    ) && scanIdle();
  await until(() => rescannedAfter(0), 'the first maint scan', rescanTimeoutMs);
  assert.ok(codes(client.diagnostics.get(file)).includes(ruleId), 'a diagnostic from default maint');
  await until(
    () =>
      client.serverRequests.some(
        ({ method, params }) =>
          method === 'client/registerCapability' &&
          JSON.stringify(params).includes(
            JSON.stringify({ baseUri: pathToFileURL(base).href, pattern: path.basename(parent) }),
          ),
      ),
    'the exact parent policy watcher',
  );
  // A scan can still start between the idle check and the edit, for example the catch-up scan after
  // the parent watcher is acknowledged, and its maint run may have read the old policy. So each step
  // waits for a rescan that shows the new policy rather than asserting on the first one after the edit.
  const editParent = async (level: string, showsPolicy: () => boolean, what: string) => {
    await until(scanIdle, 'the running scan to finish', rescanTimeoutMs);
    const editedAt = client.notifications.length;
    fs.writeFileSync(parent, policy(level));
    client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: pathToFileURL(parent).href, type: 2 }] });
    await until(() => rescannedAfter(editedAt) && showsPolicy(), what, rescanTimeoutMs);
  };
  await editParent(
    'off',
    () => client.diagnostics.get(file)?.length === 0,
    'the diagnostic to clear after editing the parent',
  );
  await editParent(
    'warn',
    () => codes(client.diagnostics.get(file)).includes(ruleId),
    'the default maint diagnostic to return',
  );
});

function startLine(value: unknown): unknown {
  return record(record(record(value).range).start).line;
}

function titles(actions: unknown): unknown[] {
  return list(actions).map((action) => record(action).title);
}

function commandArgument(action: unknown): unknown {
  return list(record(record(action).command).arguments)[0];
}

async function codeActions(client: LspClient, uri: string, line: number, only?: string[]): Promise<unknown[]> {
  const position = { line, character: 0 };
  const actions = await client.request('textDocument/codeAction', {
    textDocument: { uri },
    range: { start: position, end: position },
    context: { diagnostics: [], ...(only ? { only } : {}) },
  });
  return list(actions);
}

// A checker that reports later republishes every finding, which moves or withholds them in an edited buffer.
async function scanFinished(client: LspClient): Promise<void> {
  await until(
    () =>
      client.notifications.some(
        ({ method, params }) => method === '$/progress' && /"end"/.test(JSON.stringify(params)),
      ),
    'the end of the scan progress',
  );
}

const fixed = (line: number, before: string, after: string) => ({
  file: 'orders.ts',
  line,
  column: 1,
  ruleId: 'array-repeated-membership',
  message: 'Each call is slow. Use `a.b(). Then` instead, e.g. a batch.',
  fix: { changes: [{ file: 'orders.ts', line, before, after }] },
});

const migration = {
  file: 'migrations/001_orders.sql',
  line: 1,
  before: '',
  after: 'CREATE INDEX orders_id;\n',
  create: true,
};

function seedOrders(workspace: Workspace): void {
  writeReport(workspace, 'watch.json', [
    { ...fixed(1, 'one();', 'ONE();'), related: [{ file: 'orders.ts', line: 3, column: 1 }] },
    {
      file: 'orders.ts',
      line: 2,
      column: 1,
      ruleId: 'pg-transaction-on-pool',
      message: 'Declared contract.',
      fix: { changes: [migration] },
    },
    fixed(3, 'three();', 'THREE();'),
  ]);
  writeReport(workspace, 'sec.json', [
    { file: 'orders.ts', line: 2, column: 1, ruleId: 'pg-dynamic-query-text', message: 'Dynamic SQL text.' },
  ]);
}

test('a client supplying only rootPath receives diagnostics without workspace capabilities', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  seedOrders(workspace);
  const client = await startServer(context, workspace, { legacyRoot: true, clientCapabilities: {} });
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 4, 'legacy diagnostics');
  assert.deepEqual(codes(client.diagnostics.get(uri)).toSorted(), [
    'array-repeated-membership',
    'array-repeated-membership',
    'pg-dynamic-query-text',
    'pg-transaction-on-pool',
  ]);
});

test('opt-in scan policy uses each editor folder configuration and clears disabled checker diagnostics', async (context) => {
  const base = temporaryBase();
  const files = { 'orders.ts': ordersText, 'tsconfig.json': '{}' };
  const policy = 'loadwise.config.json';
  const performance = createWorkspace(base, 'performance', { ...files, [policy]: '{"checkers":["perf"]}' });
  const security = createWorkspace(base, 'security', { ...files, [policy]: '{"checkers":["sec"]}' });
  for (const folder of [performance, security]) {
    seedOrders(folder);
    writeReport(folder, 'perf.json', [fixed(1, 'one();', 'ONE();')]);
  }
  const client = await startServer(context, performance, {
    initializationOptions: { loadwise: { cli: performance.cli, useProjectCheckers: true } },
  });
  const diagnostics = (folder: Workspace) => codes(client.diagnostics.get(fileUri(folder, 'orders.ts')));
  await until(() => diagnostics(performance).length > 0, 'first editor scan');
  client.notify('workspace/didChangeWorkspaceFolders', {
    event: { added: [{ uri: security.uri, name: 'security' }], removed: [] },
  });
  await until(() => diagnostics(security).includes('pg-dynamic-query-text'), 'second editor scan');
  assert.deepEqual(diagnostics(performance), ['array-repeated-membership']);
  assert.deepEqual(diagnostics(security), ['pg-dynamic-query-text']);
  assert.doesNotMatch(runLog(performance), /(?:--watch|^sec |^rel |^a11y |^maint )/m);
  assert.doesNotMatch(runLog(security), /^(?:perf|rel|a11y|maint) /m);

  fs.writeFileSync(path.join(performance.root, policy), '{"checkers":["sec"]}');
  client.notify('workspace/didChangeWatchedFiles', {
    changes: [{ uri: fileUri(performance, policy), type: 2 }],
  });
  await until(() => diagnostics(performance).join() === 'pg-dynamic-query-text', 'updated editor scan');
  assert.deepEqual(diagnostics(security), ['pg-dynamic-query-text']);
});

test('an invalid opted-in project policy retains diagnostics until the policy recovers', async (context) => {
  const policy = 'loadwise.config.json';
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    [policy]: '{"checkers":["perf","rel","a11y"]}',
  });
  seedOrders(workspace);
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { cli: workspace.cli, useProjectCheckers: true } },
  });
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 3, 'initial diagnostics');

  fs.writeFileSync(path.join(workspace.root, policy), '{');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, languageId: 'typescript', version: 1, text: ordersText },
  });
  client.notify('textDocument/didSave', { textDocument: { uri } });
  await until(
    () => client.logs().some((line) => line.includes(policy) && line.includes('Invalid JSON')),
    'the invalid policy warning',
  );
  assert.equal(client.diagnostics.get(uri)?.length, 3);
  await until(() => client.diagnostics.get(fileUri(workspace, policy))?.length === 1, 'the policy diagnostic');

  fs.writeFileSync(path.join(workspace.root, policy), '{"checkers":["sec"]}');
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, policy), type: 2 }] });
  await until(() => codes(client.diagnostics.get(uri)).join() === 'pg-dynamic-query-text', 'the recovered policy');
});

test('an oversized opted-in policy is reported and clears its folder diagnostics', async (context) => {
  const policy = 'loadwise.config.json';
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    [policy]: '{"checkers":["sec"]}',
  });
  seedOrders(workspace);
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { cli: workspace.cli, useProjectCheckers: true } },
  });
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => codes(client.diagnostics.get(uri)).join() === 'pg-dynamic-query-text', 'the initial policy');
  fs.appendFileSync(path.join(workspace.root, policy), ' '.repeat(256 * 1024));
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, policy), type: 2 }] });
  await until(() => client.diagnostics.get(uri)?.length === 0, 'oversized policy diagnostics to clear');
  await until(
    () => client.logs().some((line) => line.includes(policy) && line.includes('256 KiB')),
    'the size warning',
  );
});

test('diagnostics carry the checker, rule link, severity and related locations, with progress and logs', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
  });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  const diagnostics = await until(
    () => client.diagnostics.get(uri)?.length === 4 && client.diagnostics.get(uri),
    'diagnostics',
  );
  // The checkers finish in any order, so each diagnostic is picked by its rule and line.
  const pick = (code: string, line: number) => {
    const found = diagnostics
      .map(record)
      .find((diagnostic) => diagnostic.code === code && startLine(diagnostic) === line);
    assert.ok(found, 'expected ' + code + ' on line ' + line);
    return found;
  };
  const [first, contract, third, security] = [
    pick('array-repeated-membership', 0),
    pick('pg-transaction-on-pool', 1),
    pick('array-repeated-membership', 2),
    pick('pg-dynamic-query-text', 1),
  ];
  assert.equal(first.source, 'loadwise perf');
  assert.equal(first.code, 'array-repeated-membership');
  assert.equal(first.severity, 2);
  assert.match(
    String(record(first.codeDescription).href),
    /^https:\/\/loadwise\.mintlify\.app\/rules\/performance\/array-repeated-membership$/,
  );
  assert.deepEqual(record(first.range).start, { line: 0, character: 0 });
  assert.equal(first.message, 'Each call is slow.', 'Problems shows only the finding summary');
  const [related] = list(first.relatedInformation).map(record);
  assert.equal(related.message, 'Matching implementation');
  assert.equal(startLine(related.location), 2);
  assert.equal(contract.severity, 1, 'a declared contract is an error by default');
  assert.match(
    String(record(contract.codeDescription).href),
    /^https:\/\/loadwise\.mintlify\.app\/rules\/reliability\/pg-transaction-on-pool$/,
  );
  assert.equal(third.code, 'array-repeated-membership');
  assert.equal(security.source, 'loadwise sec');
  assert.equal(security.code, 'pg-dynamic-query-text');
  assert.equal(
    String(record(security.codeDescription).href),
    'https://loadwise.mintlify.app/rules/security/pg-dynamic-query-text',
  );

  const registration = client.serverRequests.find(({ method }) => method === 'client/registerCapability');
  assert.match(JSON.stringify(registration?.params), /dismissed\.json/);
  assert.match(JSON.stringify(registration?.params), /tsconfig\*\.json/);
  await until(
    () =>
      client.notifications.some(
        ({ method, params }) => method === '$/progress' && /"end"/.test(JSON.stringify(params)),
      ),
    'the end of the scan progress',
  );
  assert.ok(client.notifications.some(({ params }) => /"begin"/.test(JSON.stringify(params))));
  assert.ok(client.logs().some((line) => /loadwise sec — 1 finding\(s\)/.test(line)));
});

for (const relativePatternSupport of [false, true]) {
  test(`custom project files track setting changes and folder removal (relative patterns: ${relativePatternSupport})`, async (context) => {
    const workspace = createWorkspace(temporaryBase(), 'shop', {
      'config/compiler.json': '{}',
      'config/compiler[2].json': '{}',
      'orders.ts': ordersText,
    });
    const client = await startServer(context, workspace, {
      initializationOptions: { cli: workspace.cli, project: 'config/compiler.json' },
      clientCapabilities: {
        workspace: {
          ...capabilities.workspace,
          didChangeWatchedFiles: { dynamicRegistration: true, relativePatternSupport },
        },
      },
    });
    function subscription(pattern: string) {
      const globPattern = relativePatternSupport ? { baseUri: workspace.uri, pattern } : '**/' + pattern;
      return client.serverRequests
        .filter(({ method }) => method === 'client/registerCapability')
        .flatMap(({ params }) => list(record(params).registrations).map(record))
        .findLast(
          (entry) => JSON.stringify(record(entry.registerOptions).watchers) === JSON.stringify([{ globPattern }]),
        );
    }
    const unregistered = (id: unknown) =>
      client.serverRequests.some(
        ({ method, params }) => method === 'client/unregisterCapability' && JSON.stringify(params).includes(String(id)),
      );
    const original = await until(() => subscription('config/compiler.json'), 'custom configuration registration');
    client.notify('workspace/didChangeConfiguration', {
      settings: { loadwise: { cli: workspace.cli, project: 'config/compiler[2].json' } },
    });
    const replacement = await until(() => subscription('config/compiler[[]2[]].json'), 'replacement registration');
    await until(() => unregistered(original.id), 'old config unregistered');
    client.notify('workspace/didChangeWorkspaceFolders', {
      event: { added: [], removed: [{ uri: workspace.uri, name: 'shop' }] },
    });
    await until(() => unregistered(replacement.id), 'removed folder unregistered');

    const acknowledgement = Promise.withResolvers<null>();
    if (relativePatternSupport) client.onRequest('client/registerCapability', () => acknowledgement.promise);
    client.notify('workspace/didChangeWorkspaceFolders', {
      event: { added: [{ uri: workspace.uri, name: 'shop' }], removed: [] },
    });
    const renewed = await until(() => {
      const entry = subscription('config/compiler[[]2[]].json');
      return entry?.id !== replacement.id ? entry : undefined;
    }, 're-added folder registration');
    await client.request('shutdown');
    acknowledgement.resolve(null);
    await until(() => unregistered(renewed.id), 'shutdown unregistered custom watch');
    client.notify('exit');
    await client.exited;
  });
}

test('acknowledging a replacement project watch recovers edits made before it was active', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'config/compiler.json': '{}',
    'orders.ts': ordersText,
  });
  writeReport(workspace, 'maint.json', [finding('orders.ts', 'deep-nesting')]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => codes(client.diagnostics.get(uri)).includes('deep-nesting'), 'the initial report');
  const acknowledgement = Promise.withResolvers<null>();
  let requested = false;
  client.onRequest('client/registerCapability', (params) => {
    if (!JSON.stringify(params).includes('config/compiler.json')) return null;
    requested = true;
    return acknowledgement.promise;
  });
  writeReport(workspace, 'maint.json', [finding('orders.ts', 'deep-control-flow')]);
  client.notify('workspace/didChangeConfiguration', {
    settings: { loadwise: { cli: workspace.cli, project: 'config/compiler.json' } },
  });
  await until(() => requested, 'replacement project watch registration');
  await until(
    () => codes(client.diagnostics.get(uri)).includes('deep-control-flow'),
    'the first report for the new setting',
  );
  fs.writeFileSync(path.join(workspace.root, 'config/compiler.json'), '{ "compilerOptions": { "strict": true } }');
  writeReport(workspace, 'maint.json', [finding('orders.ts', 'long-parameter-list')]);
  acknowledgement.resolve(null);
  await until(
    () => codes(client.diagnostics.get(uri)).includes('long-parameter-list'),
    'the report after watch acknowledgement',
  );
});

test('hover, code actions, fix-all, code lenses and the apply command edit only the original lines', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    // The migration folder exists, so the editor can create the new file in it directly.
    'migrations/000_init.sql': '',
  });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 4, 'diagnostics');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, languageId: 'typescript', version: 1, text: ordersText },
  });

  const hover = record(
    await client.request('textDocument/hover', { textDocument: { uri }, position: { line: 0, character: 1 } }),
  );
  const markdown = String(record(hover.contents).value);
  const order = [
    '**Why this was flagged**',
    'Each call is slow\\.',
    '**What to change**',
    '```typescript\none();\n```',
    '**Suggested replacement**',
    '```typescript\nONE();\n```',
  ];
  const positions = order.map((part) => markdown.indexOf(part));
  assert.ok(
    positions.every((position) => position !== -1),
    markdown,
  );
  assert.deepEqual(
    [...positions].sort((left, right) => left - right),
    positions,
    'explanation, current code, then replacement',
  );
  assert.ok(markdown.includes('instead, e\\.g\\. a batch\\.'), markdown);

  const lineActions = await codeActions(client, uri, 0);
  assert.deepEqual(titles(lineActions), [
    'Apply fix: array-repeated-membership',
    'Dismiss this finding (array-repeated-membership)',
    'Dismiss array-repeated-membership in this file',
    'Apply all Loadwise fixes in this file',
  ]);
  const apply = record(lineActions[0]);
  assert.equal(apply.isPreferred, true);
  assert.deepEqual(record(apply.edit).documentChanges, [
    {
      textDocument: { uri, version: 1 },
      edits: [{ range: { start: { line: 0, character: 0 }, end: { line: 0, character: 6 } }, newText: 'ONE();' }],
    },
  ]);

  const createAction = (await codeActions(client, uri, 1)).find(
    (action) => record(action).title === 'Apply fix: pg-transaction-on-pool',
  );
  const [create, insert] = list(record(record(createAction).edit).documentChanges).map(record);
  const migrationUri = fileUri(workspace, 'migrations/001_orders.sql');
  assert.deepEqual(create, { kind: 'create', uri: migrationUri, options: { overwrite: false, ignoreIfExists: false } });
  assert.equal(record(insert.textDocument).uri, migrationUri);

  assert.deepEqual(
    await codeActions(client, uri, 0, ['source.fixAll']),
    [],
    'a generic fix-all on save, often set up for a linter, applies no Loadwise rewrite',
  );
  const [fixAll] = await codeActions(client, uri, 0, ['source.fixAll.loadwise']);
  const fixAllChanges = list(record(record(fixAll).edit).documentChanges).map(record);
  assert.equal(record(fixAll).kind, 'source.fixAll.loadwise');
  assert.equal(fixAllChanges[0].kind, 'create', 'new files first, so a failed create leaves existing files alone');
  assert.deepEqual(
    list(fixAllChanges[2].edits).map((edit) => record(edit).newText),
    ['ONE();', 'THREE();'],
    'one edit for the whole file, so one undo reverts it',
  );

  const lenses = list(await client.request('textDocument/codeLens', { textDocument: { uri } }));
  assert.deepEqual(
    lenses.map((lens) => [startLine(lens), record(record(lens).command).title]),
    [
      [0, 'Apply all 3 Loadwise fixes in this file'],
      [0, 'Apply fix: array-repeated-membership'],
      [0, 'Dismiss'],
      [1, 'Apply fix: pg-transaction-on-pool'],
      [2, 'Apply fix: array-repeated-membership'],
      [2, 'Dismiss'],
    ],
  );
  await client.request('workspace/executeCommand', {
    command: 'loadwise.applyFix',
    arguments: [commandArgument(lenses[1])],
  });
  const applied = client.serverRequests.filter(({ method }) => method === 'workspace/applyEdit');
  assert.equal(applied.length, 1);
  assert.match(JSON.stringify(applied[0].params), /"newText":"ONE\(\);"/);

  // The open buffer, not the saved file, decides whether the original lines are still there.
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 2 },
    contentChanges: [
      { range: { start: { line: 0, character: 0 }, end: { line: 0, character: 6 } }, text: 'changed();' },
    ],
  });
  const [stale] = await codeActions(client, uri, 0);
  assert.match(String(record(record(stale).disabled).reason), /changed since the last scan/);
});

test('code lenses and code actions follow findings that unsaved lines moved', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    'migrations/000_init.sql': '',
  });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 4, 'diagnostics');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, languageId: 'typescript', version: 1, text: ordersText },
  });
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 2 },
    contentChanges: [
      { range: { start: { line: 0, character: 0 }, end: { line: 0, character: 0 } }, text: '// a\n// b\n' },
    ],
  });
  const lenses = list(await client.request('textDocument/codeLens', { textDocument: { uri } }));
  assert.deepEqual(
    lenses.map((lens) => [startLine(lens), record(record(lens).command).title]),
    [
      [0, 'Apply all 3 Loadwise fixes in this file'],
      [2, 'Apply fix: array-repeated-membership'],
      [2, 'Dismiss'],
      [3, 'Apply fix: pg-transaction-on-pool'],
      [4, 'Apply fix: array-repeated-membership'],
      [4, 'Dismiss'],
    ],
  );
  assert.deepEqual(titles(await codeActions(client, uri, 0)), []);
  const moved = (await codeActions(client, uri, 2)).find(
    (action) => record(action).title === 'Apply fix: array-repeated-membership',
  );
  assert.ok(moved);
  assert.equal(record(moved).disabled, undefined);
  assert.deepEqual(record(record(moved).edit).documentChanges, [
    {
      textDocument: { uri, version: 2 },
      edits: [{ range: { start: { line: 2, character: 0 }, end: { line: 2, character: 6 } }, newText: 'ONE();' }],
    },
  ]);
});

test('hover shows rule explanation and docs link when finding has no fix, suggestion, or example', async (context) => {
  const goCode =
    'package main\nfunc join(items []string) string {\n  s := ""\n  for _, x := range items { s += x }\n  return s\n}\n';
  const workspace = createWorkspace(temporaryBase(), 'goapp', {
    'tsconfig.json': '{}',
    'main.go': goCode,
  });
  writeReport(workspace, 'watch.json', [
    {
      ruleId: 'go-string-concat-in-loop',
      file: 'main.go',
      line: 4,
      column: 29,
      message: 'Concatenating strings in a loop allocates repeatedly; use strings.Builder.',
    },
  ]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'main.go');
  await until(() => (client.diagnostics.get(uri)?.length ?? 0) === 1, 'go diagnostic');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, languageId: 'go', version: 1, text: goCode },
  });

  const hover = record(
    await client.request('textDocument/hover', { textDocument: { uri }, position: { line: 3, character: 28 } }),
  );
  const markdown = String(record(hover.contents).value);
  assert.match(markdown, /Concatenating strings in a loop allocates repeatedly/);
  assert.match(markdown, /\*\*Illustrative replacement\*\*/);
  assert.match(markdown, /var result strings\.Builder/);
  const diagnostic = record(client.diagnostics.get(uri)?.[0]);
  assert.equal(
    record(diagnostic.codeDescription).href,
    'https://loadwise.mintlify.app/rules/performance/go-string-concat-in-loop',
  );
});

test('a config syntax error keeps findings and reports the exact location again after recovery', async (context) => {
  const config = 'loadwise.config.json';
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'orders.ts': ordersText, [config]: '{}' });
  writeReport(workspace, 'perf.json', [fixed(1, 'one();', 'ONE();')]);
  fs.writeFileSync(
    workspace.cli,
    `
    const configPath=require('node:path').resolve('loadwise.config.json');
    if(require('node:fs').readFileSync(configPath,'utf8').includes(',}')){
      console.error('Invalid JSON in '+configPath+':2:3: Invalid JSON syntax');
      process.exit(2);
    }
    ` + fakeCliSource(),
  );
  const client = await startServer(context, workspace);
  const source = fileUri(workspace, 'orders.ts');
  const uri = fileUri(workspace, config);
  const edit = (text: string) => {
    fs.writeFileSync(path.join(workspace.root, config), text);
    client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri, type: 2 }] });
  };
  await until(() => client.diagnostics.get(source)?.length === 1, 'the initial diagnostic');
  for (const count of [1, 2]) {
    edit('{\n  ,}');
    const warnings = () => client.serverRequests.filter(({ method }) => method === 'window/showMessageRequest');
    await until(() => warnings().length === count, 'the config warning');
    assert.match(String(record(warnings().at(-1)?.params).message), /loadwise\.config\.json:2:3/);
    assert.equal(client.diagnostics.get(source)?.length, 1);
    await until(() => client.diagnostics.get(uri)?.length === 1, 'the config diagnostic');
    const diagnostic = record(client.diagnostics.get(uri)?.[0]);
    assert.deepEqual(record(diagnostic.range).start, { line: 1, character: 2 });
    edit('{}');
    await until(() => client.diagnostics.get(uri)?.length === 0, 'the corrected config');
  }
});

test('a corrected config clears its diagnostic even when the scan stays incomplete', async (context) => {
  const config = 'loadwise.config.json';
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'orders.ts': ordersText, [config]: '{}' });
  writeReport(workspace, 'perf.json', [fixed(1, 'one();', 'ONE();')]);
  fs.writeFileSync(
    workspace.cli,
    `
    const configPath=require('node:path').resolve('loadwise.config.json');
    if(require('node:fs').readFileSync(configPath,'utf8').includes(',}')){
      console.error('Invalid JSON in '+configPath+':2:3: Invalid JSON syntax');
      process.exit(2);
    }
    console.error('Skipped a file that does not parse.');
    process.on('exit', () => { process.exitCode = 2; });
    ` + fakeCliSource(),
  );
  const client = await startServer(context, workspace);
  const source = fileUri(workspace, 'orders.ts');
  const uri = fileUri(workspace, config);
  const edit = (text: string) => {
    fs.writeFileSync(path.join(workspace.root, config), text);
    client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri, type: 2 }] });
  };
  await until(() => client.diagnostics.get(source)?.length === 1, 'the initial diagnostic');
  edit('{\n  ,}');
  await until(() => client.diagnostics.get(uri)?.length === 1, 'the config diagnostic');
  edit('{}');
  await until(() => client.diagnostics.get(uri)?.length === 0, 'the corrected config');
  assert.equal(client.diagnostics.get(source)?.length, 1);
});

test('deleting a folder clears diagnostics for its children with one delete notification', async (context) => {
  const file = 'extra/orders.ts';
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    [file]: ordersText,
    'index.ts': 'export {}',
    'clean/input.ts': 'export {}',
  });
  writeReport(workspace, 'perf.json', [{ ...fixed(1, 'one();', 'ONE();'), file }]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, file);
  await until(() => client.diagnostics.get(uri)?.length === 1, 'the nested finding');
  writeReport(workspace, 'perf.json', []);
  fs.renameSync(path.join(workspace.root, 'extra'), path.join(workspace.base, 'removed'));
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, 'extra'), type: 3 }] });
  await until(() => client.diagnostics.get(uri)?.length === 0, 'empty diagnostics for the removed folder');
  // A folder can affect a finding elsewhere even if it had no diagnostics of its own.
  writeReport(workspace, 'perf.json', [{ ...fixed(1, 'export {}', 'export {};'), file: 'index.ts' }]);
  fs.renameSync(path.join(workspace.root, 'clean'), path.join(workspace.base, 'also-removed'));
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, 'clean'), type: 3 }] });
  await until(
    () => client.diagnostics.get(fileUri(workspace, 'index.ts'))?.length === 1,
    'the scan after a probed folder disappeared',
  );
  const registrations = client.serverRequests.filter(({ method }) => method === 'client/registerCapability');
  assert.match(JSON.stringify(registrations), /"globPattern":"\*\*\/\*","kind":5/);
});

test('a directory-only move between workspace roots discovers new source inputs', async (context) => {
  const base = temporaryBase();
  const file = 'src/orders.ts';
  const shop = createWorkspace(base, 'shop', { [file]: ordersText });
  const billing = createWorkspace(base, 'billing', { 'notice.html': '<p>Billing</p>' });
  const finding = { file, line: 1, column: 1, ruleId: 'deep-nesting', message: 'Nested.' };
  writeReport(shop, 'maint.json', [finding]);
  writeReport(billing, 'a11y.json', [{ ...finding, file: 'notice.html', ruleId: 'a11y-html-missing-lang' }]);
  const client = await startServer(context, shop);
  client.notify('workspace/didChangeWorkspaceFolders', {
    event: { added: [{ uri: billing.uri, name: 'billing' }], removed: [] },
  });
  const source = fileUri(shop, file);
  const destination = fileUri(billing, file);
  await until(() => client.diagnostics.get(source)?.length === 1, 'the original finding');
  await until(() => client.diagnostics.get(fileUri(billing, 'notice.html'))?.length === 1, 'the markup-only root');

  fs.renameSync(path.join(shop.root, 'src'), path.join(billing.root, 'src'));
  writeReport(shop, 'maint.json', []);
  writeReport(billing, 'maint.json', [finding]);
  client.notify('workspace/didChangeWatchedFiles', {
    changes: [
      { uri: fileUri(shop, 'src'), type: 3 },
      { uri: fileUri(billing, 'src'), type: 1 },
    ],
  });
  await until(() => client.diagnostics.get(source)?.length === 0, 'the old finding to clear');
  await until(() => codes(client.diagnostics.get(destination)).includes('deep-nesting'), 'the finding in its new root');
});

test('the CLI honors a dismissal saved by the language server and shows its reason on request', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'loadwise.config.json': '{"checkers":["a11y"]}',
    'index.html': '<img src="card.png">',
  });
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { useProjectCheckers: true } },
  });
  const uri = fileUri(workspace, 'index.html');
  const check = (...args: string[]) =>
    spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), 'check', '.', '--only', 'a11y', '--json', ...args],
      { cwd: workspace.root, encoding: 'utf8', timeout: eventDeadlineMilliseconds() },
    );
  await until(() => codes(client.diagnostics.get(uri)).includes('a11y-img-missing-alt'), 'the original finding');
  const action = (await codeActions(client, uri, 0)).find((item) =>
    String(record(item).title).startsWith('Dismiss this finding'),
  );
  await client.request('workspace/executeCommand', {
    command: 'loadwise.dismiss',
    arguments: [commandArgument(action)],
  });
  await until(() => client.diagnostics.get(uri)?.length === 0, 'the dismissed diagnostic to disappear');
  const normal = check();
  assert.equal(normal.status, 0, normal.stderr);
  assert.deepEqual(JSON.parse(normal.stdout).accessibility.findings, []);
  const all = check('--all-findings');
  assert.equal(all.status, 0, all.stderr);
  assert.equal(
    JSON.parse(all.stdout).accessibility.findings[0].contextualReason,
    'Dismissed in .loadwise/dismissed.json',
  );
  await client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
  await client.request('workspace/executeCommand', { command: 'loadwise.restoreDismissed', arguments: [] });
  await until(() => codes(client.diagnostics.get(uri)).includes('a11y-img-missing-alt'), 'the restored diagnostic');
});

test('protected findings have no dismissal actions and reject direct dismissal commands', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'orders.ts': ordersText });
  const ruleId = 'query-mutates-state';
  const file = 'orders.ts';
  writeReport(workspace, 'perf.json', [{ ...fixed(1, 'one();', 'ONE();'), ruleId }]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, file);
  await until(() => codes(client.diagnostics.get(uri)).includes(ruleId), 'the protected finding');
  assert.doesNotMatch(titles(await codeActions(client, uri, 0)).join(), /Dismiss/);
  const lenses = list(await client.request('textDocument/codeLens', { textDocument: { uri } }));
  assert.doesNotMatch(JSON.stringify(lenses), /loadwise\.dismiss/);
  await client.request('workspace/executeCommand', {
    command: 'loadwise.dismiss',
    arguments: [{ file: path.join(workspace.root, file), ruleId }],
  });
  assert.equal(fs.existsSync(path.join(workspace.root, '.loadwise', 'dismissed.json')), false);
});

test('dismissing persists to .loadwise/dismissed.json, hides the diagnostic, and restoring shows it again', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
  });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 4, 'diagnostics');
  const [, dismissThis, dismissFile] = await codeActions(client, uri, 0);
  await client.request('workspace/executeCommand', {
    command: 'loadwise.dismiss',
    arguments: [commandArgument(dismissThis)],
  });
  const stored = path.join(workspace.root, '.loadwise', 'dismissed.json');
  assert.deepEqual(JSON.parse(fs.readFileSync(stored, 'utf8')), [
    { file: 'orders.ts', ruleId: 'array-repeated-membership', lineText: 'one();\nloadwise-occurrence:1/1' },
  ]);
  await until(() => client.diagnostics.get(uri)?.length === 3, 'the dismissed diagnostic to disappear');
  assert.equal(fs.readFileSync(path.join(workspace.root, 'orders.ts'), 'utf8'), ordersText, 'never written into code');

  await client.request('workspace/executeCommand', {
    command: 'loadwise.dismiss',
    arguments: [commandArgument(dismissFile)],
  });
  await until(
    () =>
      codes(client.diagnostics.get(uri)).map(String).toSorted().join() ===
      'pg-dynamic-query-text,pg-transaction-on-pool',
    'the rule to disappear from the file',
  );

  client.onRequest('window/showMessageRequest', (params) => list(record(params).actions)[0]);
  await client.request('workspace/executeCommand', { command: 'loadwise.showDismissed', arguments: [] });
  const shown = record(client.serverRequests.findLast(({ method }) => method === 'window/showMessageRequest')?.params);
  assert.match(String(shown.message), /1\. array-repeated-membership — orders\.ts — one\(\);/);
  assert.match(String(shown.message), /2\. array-repeated-membership — orders\.ts — Whole file/);
  assert.deepEqual(titles(shown.actions), ['Restore all (2)', 'Restore 1', 'Restore 2']);
  await until(() => client.diagnostics.get(uri)?.length === 4, 'restored diagnostics');
  assert.deepEqual(JSON.parse(fs.readFileSync(stored, 'utf8')), []);

  // A dismissal written by another editor or a checkout applies without a rescan.
  fs.writeFileSync(stored, JSON.stringify([{ file: 'orders.ts', ruleId: 'pg-dynamic-query-text' }]));
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: pathToFileURL(stored).href, type: 2 }] });
  await until(() => client.diagnostics.get(uri)?.length === 3, 'the externally dismissed finding to disappear');
  await client.request('workspace/executeCommand', { command: 'loadwise.restoreDismissed', arguments: [] });
  await until(() => client.diagnostics.get(uri)?.length === 4, 'restore all');
});

// Six real-CLI folder scans run one after another here, and under the stress workflow's load a
// passing run took 116 s, so the whole test gets the sum of its four 60 s steps.
test(
  'explicit rescan reloads external dismissals and rule settings in clients without file watchers',
  { timeout: 240_000 },
  async (context) => {
    const base = temporaryBase();
    const source = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
    const rule = 'array-repeated-membership';
    // The rule is hidden by default; "warn" shows it, and "off" in the second folder hides it again.
    const shown = JSON.stringify({ rules: { [rule]: 'warn' } });
    const folders = ['first', 'second'].map((name) =>
      createWorkspace(base, name, {
        'tsconfig.json': JSON.stringify({ files: ['slow.ts'] }),
        'slow.ts': source,
        'loadwise.config.json': shown,
      }),
    );
    const client = await startServer(context, folders[0], {
      initializationOptions: {},
      clientCapabilities: { workspace: { workspaceFolders: true } },
    });
    const visible = (index: number) => codes(client.diagnostics.get(fileUri(folders[index], 'slow.ts'))).includes(rule);
    await until(() => visible(0), 'first findings', 60_000);
    client.notify('workspace/didChangeWorkspaceFolders', {
      event: { added: [{ name: 'second', uri: folders[1].uri }], removed: [] },
    });
    await until(() => visible(1), 'second findings', 60_000);
    const dismissal = path.join(folders[0].root, '.loadwise/dismissed.json');
    fs.mkdirSync(path.dirname(dismissal), { recursive: true });
    fs.writeFileSync(dismissal, JSON.stringify([{ file: 'slow.ts', ruleId: rule }]));
    const config = path.join(folders[1].root, 'loadwise.config.json');
    fs.writeFileSync(config, JSON.stringify({ rules: { [rule]: 'off' } }));
    const scan = () => client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
    await scan();
    await until(() => !visible(0) && !visible(1), 'external additions reflected', 60_000);
    fs.unlinkSync(dismissal);
    fs.writeFileSync(config, shown);
    await scan();
    await until(() => visible(0) && visible(1), 'external removals reflected', 60_000);
  },
);

test('showDismissed pages beyond ten entries so any individual dismissal can be restored', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
  });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => (client.diagnostics.get(uri)?.length ?? 0) === 4, 'initial diagnostics');

  const stored = path.join(workspace.root, '.loadwise', 'dismissed.json');
  fs.mkdirSync(path.dirname(stored), { recursive: true });
  const eleven = Array.from({ length: 11 }, (_, i) => ({
    file: 'orders.ts',
    ruleId: `rule-${i + 1}`,
    lineText: `line-${i + 1}`,
  }));
  fs.writeFileSync(stored, JSON.stringify(eleven));
  // The command must see this update even if watcher reads are still pending.
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: pathToFileURL(stored).href, type: 2 }] });

  let page = 0;
  const seenActions: unknown[][] = [];
  const seenMessages: string[] = [];
  client.onRequest('window/showMessageRequest', (params) => {
    const actions = list(record(params).actions);
    seenActions.push(titles(actions));
    seenMessages.push(String(record(params).message));
    page += 1;
    if (page === 1) return actions.find((a) => record(a).title === 'Next');
    return actions.find((a) => record(a).title === 'Restore 11');
  });
  await client.request('workspace/executeCommand', { command: 'loadwise.showDismissed', arguments: [] });
  assert.deepEqual(seenActions[0], [
    'Restore all (11)',
    'Restore 1',
    'Restore 2',
    'Restore 3',
    'Restore 4',
    'Restore 5',
    'Restore 6',
    'Restore 7',
    'Restore 8',
    'Restore 9',
    'Restore 10',
    'Next',
  ]);
  assert.deepEqual(seenActions[1], ['Restore all (11)', 'Restore 11', 'Previous']);
  assert.match(seenMessages[0], /10\. rule-10 — orders\.ts — line-10$/);
  assert.doesNotMatch(seenMessages[0], /rule-11/);
  assert.equal(seenMessages[1], 'Dismissed Loadwise findings:\n11. rule-11 — orders.ts — line-11');
  const remaining: Array<{ ruleId: string }> = JSON.parse(fs.readFileSync(stored, 'utf8'));
  assert.equal(remaining.length, 10);
  assert.deepEqual(
    remaining.map((entry) => entry.ruleId),
    eleven.slice(0, 10).map((entry) => entry.ruleId),
  );
});

test('the first failed scan of a folder notifies once with a way to the output', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  const missing = path.join(workspace.base, 'moved', 'loadwise.js');
  const client = await startServer(context, workspace, {
    initializationOptions: { showOutput: true, loadwise: { cli: missing } },
  });
  client.onRequest('window/showMessageRequest', (params) => list(record(params).actions)[0]);
  const notices = () =>
    client.serverRequests.filter(
      ({ method, params }) =>
        method === 'window/showMessageRequest' && /could not finish scanning/.test(String(record(params).message)),
    );
  await until(() => notices().length === 1, 'the scan failure notice');
  const [notice] = notices();
  assert.equal(
    record(notice.params).message,
    'Loadwise could not finish scanning shop. The Loadwise output shows why.',
  );
  assert.deepEqual(titles(record(notice.params).actions), ['Show Output']);
  await until(
    () => client.notifications.some(({ method }) => method === 'loadwise/showOutput'),
    'the show output request',
  );
  assert.ok(client.logs().some((line) => /loadwise\.cli setting names a file that does not exist/.test(line)));

  await client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
  assert.equal(notices().length, 1, 'later failures in the same session stay in the log');
});

test('the severity and codeLens settings apply from initialization options and configuration changes', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
  });
  seedOrders(workspace);
  const client = await startServer(context, workspace, {
    initializationOptions: { cli: workspace.cli, severity: 'information', codeLens: false },
    clientCapabilities: { ...capabilities, workspace: { ...capabilities.workspace, configuration: false } },
  });
  const uri = fileUri(workspace, 'orders.ts');
  const severities = () => (client.diagnostics.get(uri) ?? []).map((diagnostic) => record(diagnostic).severity);
  await until(() => severities().length === 4, 'diagnostics');
  assert.deepEqual(severities(), [3, 3, 3, 3]);
  assert.deepEqual(await client.request('textDocument/codeLens', { textDocument: { uri } }), []);
  client.notify('workspace/didChangeConfiguration', {
    settings: { loadwise: { cli: workspace.cli, severity: 'hint', codeLens: true } },
  });
  await until(() => severities().join() === '4,4,4,4', 'hint severity');
  // Three fixes, one bulk action and two dismissals. The pool contract cannot be dismissed.
  assert.equal(list(await client.request('textDocument/codeLens', { textDocument: { uri } })).length, 6);
});

test('saves and watched-file changes rescan, workspace folders come and go, and shutdown stops every checker', async (context) => {
  const base = temporaryBase();
  const shop = createWorkspace(base, 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  const billing = createWorkspace(base, 'billing', { 'invoice.ts': 'total();\n' });
  writeReport(shop, 'watch.json', []);
  const maintFinding = (file: string, ruleId: string) => ({ file, line: 1, column: 1, ruleId, message: 'Nested.' });
  writeReport(shop, 'maint.json', [maintFinding('orders.ts', 'deep-nesting')]);
  writeReport(billing, 'maint.json', [maintFinding('invoice.ts', 'duplicate-implementation')]);
  const client = await startServer(context, shop);
  const ordersUri = fileUri(shop, 'orders.ts');
  await until(() => codes(client.diagnostics.get(ordersUri)).join() === 'deep-nesting', 'maintainability diagnostics');

  writeReport(shop, 'maint.json', [maintFinding('orders.ts', 'deep-control-flow')]);
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: ordersUri, type: 2 }] });
  await until(
    () => codes(client.diagnostics.get(ordersUri)).join() === 'deep-control-flow',
    'a rescan after a file change',
  );
  writeReport(shop, 'maint.json', []);
  const runs = () => fs.readFileSync(path.join(shop.reports, 'runs.log'), 'utf8');
  const runsBeforeSave = runs().length;
  client.notify('textDocument/didOpen', {
    textDocument: { uri: ordersUri, languageId: 'typescript', version: 1, text: ordersText },
  });
  client.notify('textDocument/didSave', { textDocument: { uri: ordersUri } });
  await until(() => client.diagnostics.get(ordersUri)?.length === 0, 'a rescan after a save');
  assert.match(runs().slice(runsBeforeSave), folderCheck);

  const invoiceUri = fileUri(billing, 'invoice.ts');
  client.notify('workspace/didChangeWorkspaceFolders', {
    event: { added: [{ uri: billing.uri, name: 'billing' }], removed: [] },
  });
  await until(
    () => codes(client.diagnostics.get(invoiceUri)).join() === 'duplicate-implementation',
    'the added folder',
  );
  client.notify('workspace/didChangeWorkspaceFolders', {
    event: { added: [], removed: [{ uri: billing.uri, name: 'billing' }] },
  });
  await until(() => client.diagnostics.get(invoiceUri)?.length === 0, 'the removed folder to clear');

  // A checker that never finishes, so shutdown finds it running.
  const pidFile = path.join(shop.reports, 'checker.pid');
  const hang = `process.once('SIGTERM', () => setTimeout(() => process.exit(0), 150));
require('node:fs').writeFileSync(${JSON.stringify(pidFile)}, String(process.pid));
setInterval(() => {}, 1 << 30);
return;
`;
  fs.writeFileSync(shop.cli, fakeCliSource(hang));
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: ordersUri, type: 2 }] });
  const checker = await until(
    () => fs.existsSync(pidFile) && Number(fs.readFileSync(pidFile, 'utf8')),
    'a running checker',
  );
  assert.ok(isRunning(checker));
  await client.request('shutdown');
  assert.equal(isRunning(checker), false, 'shutdown must wait for the checker to exit');
  client.notify('exit');
  await client.exited;
  await until(() => !isRunning(checker), 'the checker to stop');
});

function isRunning(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

test(
  'with the bundled checkers, the editor reports a real finding and follows the project config',
  { timeout: 120_000 },
  async (context) => {
    const example = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
    const workspace = createWorkspace(temporaryBase(), 'shop', {
      'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true }, include: ['slow.ts'] }),
      'slow.ts': example,
      'other.ts': 'export const other = 1;\n',
      // The rule is hidden by default.
      'loadwise.config.json': JSON.stringify({ rules: { 'array-repeated-membership': 'warn' } }),
    });
    // Folder scans include unlisted helpers. Select the project to exercise its file list.
    const client = await startServer(context, workspace, {
      initializationOptions: { loadwise: { project: 'tsconfig.json' } },
    });
    const uri = fileUri(workspace, 'slow.ts');
    const found = await until(
      () =>
        (client.diagnostics.get(uri) ?? [])
          .map(record)
          .find((diagnostic) => diagnostic.code === 'array-repeated-membership'),
      'a real performance finding',
      100_000,
    );
    assert.equal(found.source, 'loadwise perf');
    assert.equal(startLine(found), 5);
    const config = path.join(workspace.root, 'tsconfig.json');
    const changeConfig = (files: string[]) => {
      fs.writeFileSync(config, JSON.stringify({ files }));
      client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: pathToFileURL(config).href, type: 2 }] });
    };
    changeConfig(['other.ts']);
    await until(
      () => !codes(client.diagnostics.get(uri)).includes('array-repeated-membership'),
      'stale diagnostics to clear',
    );
    changeConfig(['slow.ts']);
    await until(
      () => codes(client.diagnostics.get(uri)).includes('array-repeated-membership'),
      'the recovered finding',
      60_000,
    );
  },
);

function runLog(workspace: Workspace): string {
  try {
    return fs.readFileSync(path.join(workspace.reports, 'runs.log'), 'utf8');
  } catch {
    return '';
  }
}

const finding = (file: string, ruleId: string, line = 1) => ({ file, line, column: 1, ruleId, message: 'Found.' });

test('a live editor policy change keeps Vue findings with their selected checker', async (context) => {
  const policy = 'loadwise.config.json';
  // vue-v-for-missing-key is hidden by default, so each policy shows it.
  const shown = { 'vue-v-for-missing-key': 'warn' };
  const workspace = createWorkspace(temporaryBase(), 'views', {
    [policy]: JSON.stringify({ checkers: ['perf'], rules: shown }),
    'View.vue': '<template><span v-for="item in items" /><img src="icon.png" /></template>',
  });
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { cli: packagePath('dist/bin/loadwise.js'), useProjectCheckers: true } },
  });
  const uri = fileUri(workspace, 'View.vue');
  const current = () => codes(client.diagnostics.get(uri)).sort().join(',');
  const finishes = () =>
    client.notifications.filter(({ method, params }) => method === '$/progress' && /"end"/.test(JSON.stringify(params)))
      .length;
  await until(() => finishes() > 0, 'the perf-only scan', rescanTimeoutMs);
  assert.equal(current(), 'vue-v-for-missing-key', client.logs().join('\n'));
  for (const [checkers, expected] of [
    [['a11y'], 'a11y-img-missing-alt'],
    [['perf', 'a11y'], 'a11y-img-missing-alt,vue-v-for-missing-key'],
    [['maint'], ''],
    [['perf'], 'vue-v-for-missing-key'],
  ] as const) {
    fs.writeFileSync(path.join(workspace.root, policy), JSON.stringify({ checkers, rules: shown }));
    client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, policy), type: 2 }] });
    // maint has nothing to check in this folder and can finish before the client accepts a progress token, so no
    // progress ends then.
    await until(() => current() === expected, checkers.join(',') + ' rescan', rescanTimeoutMs);
  }
});

test('an older project CLI returning mixed template results still respects the editor policy', async (context) => {
  const policy = 'loadwise.config.json';
  const workspace = createWorkspace(temporaryBase(), 'views', {
    [policy]: '{"checkers":["perf","a11y"]}',
    'View.vue': '<template><img v-for="item in items" src="icon.png" /></template>',
  });
  const uri = fileUri(workspace, 'View.vue');
  writeReport(workspace, 'a11y.json', [
    finding('View.vue', 'a11y-img-missing-alt'),
    finding('View.vue', 'vue-v-for-missing-key'),
    finding('View.vue', 'vue-new-performance-rule'),
    finding('View.vue', 'a11y-new-accessibility-rule'),
    { ...finding('View.vue', 'custom-label'), pillar: 'accessibility' },
  ]);
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { cli: workspace.cli, useProjectCheckers: true } },
  });
  await until(() => client.diagnostics.get(uri)?.length === 5, 'both template checks', rescanTimeoutMs);
  assert.ok(client.logs().some((line) => line.includes('loadwise perf-markup') && line.includes('2 finding')));
  fs.writeFileSync(path.join(workspace.root, policy), '{"checkers":["a11y"]}');
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, policy), type: 2 }] });
  await until(() => [...runLog(workspace).matchAll(/^check /gm)].length === 2, 'second template scan', rescanTimeoutMs);
  await until(
    () =>
      client.notifications.filter(
        ({ method, params }) => method === '$/progress' && /"end"/.test(JSON.stringify(params)),
      ).length >= 2,
    'policy to take effect',
    rescanTimeoutMs,
  );
  assert.deepEqual(codes(client.diagnostics.get(uri)).sort(), [
    'a11y-img-missing-alt',
    'a11y-new-accessibility-rule',
    'custom-label',
  ]);
});

for (const configured of [false, true]) {
  test(
    'the editor refreshes templates and Kubernetes files ' + (configured ? 'with' : 'without') + ' a tsconfig',
    async (context) => {
      const files: Record<string, string> = {
        'page.astro': '<img src="photo.png">',
        'view.html.jinja': '<img src="photo.png">',
        'pod.yaml': 'apiVersion: v1\nkind: Pod\nspec: {}\n',
      };
      if (configured) {
        files['tsconfig.json'] = '{}';
        files['main.ts'] = ordersText;
      }
      const workspace = createWorkspace(temporaryBase(), 'ui', files);
      const rule = 'a11y-img-missing-alt';
      const securityRule = 'kubernetes-privileged-container';
      writeReport(workspace, 'a11y.json', [finding('page.astro', rule), finding('view.html.jinja', rule)]);
      writeReport(workspace, 'sec.json', [finding('pod.yaml', securityRule)]);
      const client = await startServer(context, workspace);
      const has = (file: string, code = rule) => codes(client.diagnostics.get(fileUri(workspace, file))).includes(code);
      const changed = (file: string, type: number) =>
        client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, file), type }] });
      await until(
        () => has('page.astro') && has('view.html.jinja') && has('pod.yaml', securityRule),
        'initial template and YAML input',
        rescanTimeoutMs,
      );
      const uri = fileUri(workspace, 'page.astro');
      client.notify('textDocument/didOpen', {
        textDocument: { uri, languageId: 'astro', version: 1, text: files['page.astro'] },
      });
      writeReport(workspace, 'a11y.json', [finding('view.html.jinja', rule)]);
      client.notify('textDocument/didSave', { textDocument: { uri } });
      await until(() => !has('page.astro'), 'Astro save', rescanTimeoutMs);
      fs.renameSync(path.join(workspace.root, 'view.html.jinja'), path.join(workspace.root, 'next.htm.j2'));
      writeReport(workspace, 'a11y.json', [finding('next.htm.j2', rule)]);
      changed('view.html.jinja', 3);
      changed('next.htm.j2', 1);
      await until(() => !has('view.html.jinja') && has('next.htm.j2'), 'Jinja rename', rescanTimeoutMs);
      fs.unlinkSync(path.join(workspace.root, 'pod.yaml'));
      writeReport(workspace, 'sec.json', []);
      changed('pod.yaml', 3);
      await until(() => !has('pod.yaml', securityRule), 'YAML deletion', rescanTimeoutMs);
      fs.writeFileSync(path.join(workspace.root, 'workload.yml'), files['pod.yaml']);
      writeReport(workspace, 'sec.json', [finding('workload.yml', securityRule)]);
      changed('workload.yml', 1);
      await until(() => has('workload.yml', securityRule), 'YAML creation', rescanTimeoutMs);
    },
  );
}

test('editing ordinary YAML rescans the folder', async (context) => {
  const file = 'service.yaml';
  const workspace = createWorkspace(temporaryBase(), 'cluster', { [file]: 'version: 1\n' });
  const uri = fileUri(workspace, file);
  const client = await startServer(context, workspace);
  const rule = 'kubernetes-privileged-container';
  // Without a source file there is nothing for maintainability to check.
  await until(
    () => /^check \. --only perf,rel,sec,a11y --json$/m.test(runLog(workspace)),
    'the initial scan',
    rescanTimeoutMs,
  );
  const edit = (text: string, findings: unknown[]) => {
    writeReport(workspace, 'sec.json', findings);
    fs.writeFileSync(path.join(workspace.root, file), text);
    client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri, type: 2 }] });
  };
  edit('apiVersion: v1\nkind: Pod\nspec: {}\n', [finding(file, rule)]);
  await until(() => codes(client.diagnostics.get(uri)).includes(rule), 'YAML becomes a workload', rescanTimeoutMs);
  edit('version: 1\n', []);
  await until(() => client.diagnostics.get(uri)?.length === 0, 'workload removed', rescanTimeoutMs);
});

// Reusing polyglot reports needs the selection probe to finish, so tests that prove reuse lengthen
// its deadline instead of depending on runner I/O latency. The stalled-probe test keeps the
// production deadline and covers the fallback behavior.
function polyglotFixtureArgs(workspace: Workspace): string[] {
  const probeDeadline = path.join(workspace.base, 'polyglot-probe-deadline.cjs');
  fs.writeFileSync(
    probeDeadline,
    `// The server is already profiled. Its fake children must start without coverage:
// stopCoverage() otherwise adds a V8 warning to their intentionally empty stderr.
delete process.env.NODE_V8_COVERAGE;
const timeout = AbortSignal.timeout;
const productionProbeMs = 600;
const fixtureProbeMs = 5_000;
AbortSignal.timeout = (delay) => timeout(delay === productionProbeMs ? fixtureProbeMs : delay);`,
  );
  return ['--require', probeDeadline];
}

test('a directory named like a source file refreshes cached input kinds after a single create', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'directory-create', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
  });
  writeReport(workspace, 'watch.json', [finding('orders.ts', 'array-repeated-find')]);
  const client = await startServer(context, workspace, { nodeArgs: polyglotFixtureArgs(workspace) });
  const ordersUri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(ordersUri)?.length === 1, 'the initial TypeScript scan');

  const file = 'next.js/sample.py';
  const rule = 'python-copy-growing-list';
  fs.mkdirSync(path.join(workspace.root, 'next.js'));
  fs.writeFileSync(path.join(workspace.root, file), 'print("ready")\n');
  writeReport(workspace, 'perf-polyglot.json', [finding(file, rule)]);
  client.notify('workspace/didChangeWatchedFiles', {
    changes: [{ uri: fileUri(workspace, 'next.js'), type: 1 }],
  });
  await until(
    () => codes(client.diagnostics.get(fileUri(workspace, file))).includes(rule),
    'the Python finding inside the new directory',
    rescanTimeoutMs,
  );
});

test('edits known to affect only existing JS or TS files keep completed polyglot findings', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'mixed', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    'clean.ts': 'export {};',
    'queue.py': 'print("ready")\n',
  });
  const ordersUri = fileUri(workspace, 'orders.ts');
  const pythonUri = fileUri(workspace, 'queue.py');
  const pythonRule = 'python-copy-growing-list';
  writeReport(workspace, 'perf-polyglot.json', [finding('queue.py', pythonRule)]);
  writeReport(workspace, 'watch.json', [finding('orders.ts', 'array-repeated-find')]);
  const client = await startServer(context, workspace, { nodeArgs: polyglotFixtureArgs(workspace) });
  const finishes = () =>
    client.notifications.filter(({ method, params }) => method === '$/progress' && /"end"/.test(JSON.stringify(params)))
      .length;
  const polyglotStarts = () => [...runLog(workspace).matchAll(/^(perf|rel|sec) polyglot /gm)].length;
  await until(() => finishes() > 0 && polyglotStarts() === 3, 'the initial mixed scan to complete', rescanTimeoutMs);
  assert.deepEqual(codes(client.diagnostics.get(pythonUri)), [pythonRule]);

  const clean = fileUri(workspace, 'clean.ts');
  const beforeFirstSave = finishes();
  client.notify('textDocument/didOpen', {
    textDocument: { uri: clean, languageId: 'typescript', version: 1, text: 'export {};' },
  });
  client.notify('textDocument/didSave', { textDocument: { uri: clean } });
  await until(() => finishes() > beforeFirstSave, 'first save without findings', rescanTimeoutMs);
  assert.equal(polyglotStarts(), 3);
  const beforeSourceEdit = finishes();
  fs.appendFileSync(path.join(workspace.root, 'orders.ts'), '\n// TypeScript edit\n');
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: ordersUri, type: 2 }] });
  await until(() => finishes() > beforeSourceEdit, 'the TypeScript-only rescan to complete', rescanTimeoutMs);
  assert.equal(polyglotStarts(), 3);
  assert.deepEqual(codes(client.diagnostics.get(pythonUri)), [pythonRule]);

  const beforeSave = finishes();
  const editedText = fs.readFileSync(path.join(workspace.root, 'orders.ts'), 'utf8');
  client.notify('textDocument/didOpen', {
    textDocument: { uri: ordersUri, languageId: 'typescript', version: 1, text: editedText },
  });
  await client.request('textDocument/codeLens', { textDocument: { uri: ordersUri } });
  const savedText = editedText + '\n// TypeScript save\n';
  fs.writeFileSync(path.join(workspace.root, 'orders.ts'), savedText);
  client.notify('textDocument/didChange', {
    textDocument: { uri: ordersUri, version: 2 },
    contentChanges: [{ text: savedText }],
  });
  client.notify('textDocument/didSave', { textDocument: { uri: ordersUri } });
  await until(() => finishes() > beforeSave, 'the TypeScript-only save to complete', rescanTimeoutMs);
  assert.equal(polyglotStarts(), 3);
  assert.deepEqual(codes(client.diagnostics.get(pythonUri)), [pythonRule]);

  const beforePython = finishes();
  writeReport(workspace, 'perf-polyglot.json', []);
  fs.appendFileSync(path.join(workspace.root, 'queue.py'), '\n# Python edit\n');
  client.notify('workspace/didChangeWatchedFiles', {
    changes: [
      { uri: ordersUri, type: 2 },
      { uri: pythonUri, type: 2 },
    ],
  });
  await until(
    () => finishes() > beforePython && polyglotStarts() === 6 && client.diagnostics.get(pythonUri)?.length === 0,
    'the Python refresh and its selection baseline',
    rescanTimeoutMs,
  );

  const afterPython = finishes();
  fs.appendFileSync(path.join(workspace.root, 'orders.ts'), '\n// TypeScript edit after Python\n');
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: ordersUri, type: 2 }] });
  await until(() => finishes() > afterPython, 'the TypeScript-only rescan after Python', rescanTimeoutMs);
  assert.equal(polyglotStarts(), 6);
});

test('incomplete standalone polyglot scans retry after TypeScript-only edits', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'partial-polyglot', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    'queue.py': 'print("ready")\n',
  });
  const partial = path.join(workspace.reports, 'partial-perf-polyglot');
  fs.writeFileSync(partial, '');
  fs.appendFileSync(
    workspace.cli,
    "\nif (checker === 'perf' && rest[0] === 'polyglot' && fs.existsSync(path.join(reports, 'partial-perf-polyglot'))) process.exitCode = 2;\n",
  );
  const pythonUri = fileUri(workspace, 'queue.py');
  const pythonRule = 'python-copy-growing-list';
  writeReport(workspace, 'perf-polyglot.json', [finding('queue.py', pythonRule)]);
  const client = await startServer(context, workspace, { nodeArgs: polyglotFixtureArgs(workspace) });
  const finishes = () =>
    client.notifications.filter(({ method, params }) => method === '$/progress' && /"end"/.test(JSON.stringify(params)))
      .length;
  const polyglotRuns = () => [...runLog(workspace).matchAll(/^(perf|rel|sec) polyglot /gm)].map((match) => match[1]);
  await until(
    () => finishes() > 0 && polyglotRuns().length === 3,
    'the initial partial polyglot scan',
    rescanTimeoutMs,
  );
  assert.deepEqual(codes(client.diagnostics.get(pythonUri)), [pythonRule]);

  const notices = client.serverRequests.filter(
    ({ method, params }) =>
      method === 'window/showMessageRequest' && /could not finish scanning/.test(String(record(params).message)),
  );
  assert.equal(notices.length, 1, 'partial coverage warns even when the checker returned usable findings');
  assert.ok(client.logs().some((line) => line.includes('The checker reported incomplete coverage.')));

  fs.unlinkSync(partial);
  writeReport(workspace, 'perf-polyglot.json', []);
  const beforeEdit = finishes();
  fs.appendFileSync(path.join(workspace.root, 'orders.ts'), '\n// TypeScript edit\n');
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, 'orders.ts'), type: 2 }] });
  await until(() => finishes() > beforeEdit, 'the scan retry', rescanTimeoutMs);
  assert.deepEqual(polyglotRuns().slice(3), ['perf']);
  assert.equal(client.diagnostics.get(pythonUri)?.length, 0);
});

test('a TS-only edit refreshes polyglot findings after an unobserved ignore change', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'polyglot-ignore', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    'jobs/queue.py': 'print("ready")\n',
    'jobs/.gitignore': 'other.py\n',
  });
  const pythonUri = fileUri(workspace, 'jobs/queue.py');
  const pythonRule = 'python-copy-growing-list';
  writeReport(workspace, 'perf-polyglot.json', [finding('jobs/queue.py', pythonRule)]);
  const client = await startServer(context, workspace);
  const finishes = () =>
    client.notifications.filter(({ method, params }) => method === '$/progress' && /"end"/.test(JSON.stringify(params)))
      .length;
  const polyglotStarts = () => [...runLog(workspace).matchAll(/^(perf|rel|sec) polyglot /gm)].length;
  await until(() => finishes() > 0 && polyglotStarts() === 3, 'the initial polyglot scan', rescanTimeoutMs);
  assert.deepEqual(codes(client.diagnostics.get(pythonUri)), [pythonRule]);

  const beforeEdit = finishes();
  const ignore = path.join(workspace.root, 'jobs', '.gitignore');
  const { atime, mtime } = fs.statSync(ignore);
  fs.writeFileSync(ignore, 'queue.py\n');
  fs.utimesSync(ignore, atime, mtime);
  writeReport(workspace, 'perf-polyglot.json', []);
  fs.appendFileSync(path.join(workspace.root, 'orders.ts'), '\n// TypeScript edit\n');
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, 'orders.ts'), type: 2 }] });
  await until(() => finishes() > beforeEdit, 'the TS-only rescan', rescanTimeoutMs);
  assert.equal(polyglotStarts(), 6);
  assert.equal(client.diagnostics.get(pythonUri)?.length, 0);

  const beforeWatcher = finishes();
  writeReport(workspace, 'perf-polyglot.json', [finding('jobs/queue.py', pythonRule)]);
  fs.writeFileSync(ignore, 'other.py\n');
  client.notify('workspace/didChangeWatchedFiles', {
    changes: [{ uri: fileUri(workspace, 'jobs/.gitignore'), type: 2 }],
  });
  await until(() => finishes() > beforeWatcher, 'the watched ignore refresh', rescanTimeoutMs);
  assert.equal(polyglotStarts(), 9);
  assert.deepEqual(codes(client.diagnostics.get(pythonUri)), [pythonRule]);

  const beforeRevertedPolicy = finishes();
  fs.writeFileSync(ignore, 'queue.py\n');
  writeReport(workspace, 'perf-polyglot.json', []);
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, 'orders.ts'), type: 2 }] });
  await until(
    () => finishes() > beforeRevertedPolicy,
    'the scan after the ignore configuration reverted',
    rescanTimeoutMs,
  );
  assert.equal(polyglotStarts(), 12);
  assert.equal(client.diagnostics.get(pythonUri)?.length, 0);
});

test('polyglot reports are not reused after a policy changes and reverts inside a scan', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'polyglot-in-flight-policy', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    'queue.py': 'print("ready")\n',
    '.ignore': 'other.py\n',
  });
  fs.appendFileSync(
    workspace.cli,
    `\nif (checker === 'perf' && rest[0] === 'polyglot' && !fs.existsSync(path.join(reports, 'reverted'))) {
  const ignore = path.join(process.cwd(), '.ignore');
  const original = fs.readFileSync(ignore);
  fs.writeFileSync(ignore, 'queue.py\\n');
  fs.writeFileSync(ignore, original);
  fs.writeFileSync(path.join(reports, 'reverted'), '');
}\n`,
  );
  const client = await startServer(context, workspace);
  const finishes = () =>
    client.notifications.filter(({ method, params }) => method === '$/progress' && /"end"/.test(JSON.stringify(params)))
      .length;
  const polyglotStarts = () => [...runLog(workspace).matchAll(/^(perf|rel|sec) polyglot /gm)].length;
  await until(() => finishes() > 0 && polyglotStarts() === 3, 'the first polyglot scan', rescanTimeoutMs);
  const beforeEdit = finishes();
  fs.appendFileSync(path.join(workspace.root, 'orders.ts'), '\n// TypeScript edit\n');
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, 'orders.ts'), type: 2 }] });
  await until(() => finishes() > beforeEdit, 'the TypeScript rescan after the policy reverted', rescanTimeoutMs);
  assert.equal(polyglotStarts(), 6);
});

test('a terminal scan refresh picks up a template the editor never reported', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  writeReport(workspace, 'watch.json', [finding('orders.ts', 'array-repeated-membership')]);
  const client = await startServer(context, workspace);
  const ordersUri = fileUri(workspace, 'orders.ts');
  await until(() => codes(client.diagnostics.get(ordersUri)).join() === 'array-repeated-membership', 'the watcher');

  // Clients without watched-file registration send no creation notice, so only the refresh reveals it.
  fs.writeFileSync(path.join(workspace.root, 'index.html'), '<img src="a.png">\n');
  writeReport(workspace, 'a11y.json', [finding('index.html', 'img-alt')]);
  requestEditorRefresh(workspace.root);
  await until(
    () => codes(client.diagnostics.get(fileUri(workspace, 'index.html'))).join() === 'img-alt',
    'the template',
  );
});

test('saving index.html after ordinary HTML discovers performance markup without a creation event', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'views', { 'page.html': '<img src="photo.png">' });
  const client = await startServer(context, workspace);
  await scanFinished(client);
  const save = (file: string, rule: string) => {
    const uri = fileUri(workspace, file);
    const text = fs.readFileSync(path.join(workspace.root, file), 'utf8');
    writeReport(workspace, 'a11y.json', [finding(file, rule)]);
    client.notify('textDocument/didOpen', { textDocument: { uri, version: 1, languageId: 'html', text } });
    client.notify('textDocument/didSave', { textDocument: { uri } });
    return until(() => codes(client.diagnostics.get(uri)).includes(rule), rule + ' on save');
  };
  await save('page.html', 'a11y-img-missing-alt');
  fs.writeFileSync(path.join(workspace.root, 'index.html'), '<head><script src="main.js"></script></head>');
  await save('index.html', 'frontend-render-blocking-script');
});

test('saving the first Python file discovers its checker without a filesystem watch event', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'orders.ts': ordersText });
  writeReport(workspace, 'maint.json', [finding('orders.ts', 'deep-nesting')]);
  const client = await startServer(context, workspace, { clientCapabilities: {} });
  await until(() => client.diagnostics.get(fileUri(workspace, 'orders.ts'))?.length === 1, 'cached TypeScript inputs');
  assert.doesNotMatch(runLog(workspace), /polyglot/);
  const uri = fileUri(workspace, 'orders.py');
  const source = 'print(42)\n';
  fs.writeFileSync(path.join(workspace.root, 'orders.py'), source);
  writeReport(workspace, 'perf-polyglot.json', [finding('orders.py', 'python-fixed-regex-in-loop')]);
  client.notify('textDocument/didOpen', { textDocument: { uri, version: 1, languageId: 'python', text: source } });
  client.notify('textDocument/didSave', { textDocument: { uri } });
  await until(() => codes(client.diagnostics.get(uri)).includes('python-fixed-regex-in-loop'), 'Python report on save');
  writeReport(workspace, 'perf-polyglot.json', []);
  client.notify('textDocument/didSave', { textDocument: { uri } });
  await until(() => client.diagnostics.get(uri)?.length === 0, 'subsequent save');
});

test('a folder without a config is scanned the way loadwise check scans it', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'package.json': '{"name":"shop"}',
    'orders.js': ordersText,
  });
  writeReport(workspace, 'perf.json', [finding('orders.js', 'array-repeated-membership')]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.js');
  await until(() => codes(client.diagnostics.get(uri)).join() === 'array-repeated-membership', 'plain JavaScript');
  assert.match(runLog(workspace), folderCheck);
});

test('a conventional app gets source diagnostics from a configless editor root', async (context) => {
  const file = 'apps/shop/orders.ts';
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'apps/shop/tsconfig.json': '{}', [file]: ordersText });
  writeReport(workspace, 'rel.json', [finding(file, 'swallowed-error')]);
  const client = await startServer(context, workspace);
  await until(
    () => codes(client.diagnostics.get(fileUri(workspace, file))).includes('swallowed-error'),
    'app diagnostics',
  );
  assert.match(runLog(workspace), folderCheck);
});

test('a tsconfig.json beside a jsconfig.json is scanned as the folder, like loadwise check', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'jsconfig.json': '{}',
    'orders.ts': ordersText,
  });
  const client = await startServer(context, workspace);
  await until(() => folderCheck.test(runLog(workspace)), 'the folder check');
  assert.ok(client.child.exitCode === null);
});

test('inline recommendations show exact and manual guidance at the end of each visible line', async (context) => {
  const text = ordersText.replace('three();', 'three(' + 'argument, '.repeat(12) + 'last);  ') + 'four();\n';
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': text });
  const longAdvice =
    'Review the lookup keys before changing the call. '.repeat(12) + 'Confirm the lookup contract afterwards.';
  const advisory = { file: 'orders.ts', line: 2, column: 1, message: 'The call needs review.' };
  const replacement = 'four("a long replacement that should remain  visible in the editor");';
  const review = fixed(4, 'four();', replacement);
  writeReport(workspace, 'watch.json', [
    fixed(1, 'one();', '// Loadwise example: generated comment.\nONE();'),
    { ...advisory, ruleId: 'manual-lookup', suggestion: longAdvice },
    { ...advisory, ruleId: 'manual-secondary', suggestion: 'Use the primary connection.' },
    { ...advisory, line: 3, ruleId: 'manual-long-line', suggestion: 'Group the arguments.' },
    { ...review, fix: { ...review.fix, requiresReview: true } },
  ]);
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { cli: workspace.cli, tabAutofix: true } },
    clientCapabilities: {
      ...capabilities,
      workspace: { ...capabilities.workspace, inlayHint: { refreshSupport: true } },
    },
  });
  let refreshes = 0;
  client.onRequest('workspace/inlayHint/refresh', () => {
    refreshes++;
    return null;
  });
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 5, 'recommendation diagnostics');
  await until(() => refreshes > 0, 'initial inlay hint refresh');
  const hints = (start: number, end: number) =>
    client.request('textDocument/inlayHint', {
      textDocument: { uri },
      range: { start: { line: start, character: 0 }, end: { line: end, character: 0 } },
    });
  const [first, second] = list(await hints(0, 2)).map(record);
  assert.deepEqual(first.position, { line: 0, character: 6 });
  assert.equal(first.label, 'Tab to fix · ONE();');
  assert.equal(first.textEdits, undefined);
  assert.deepEqual(second.position, { line: 1, character: 6 });
  const numberedAdvice = longAdvice
    .split(/(?<=\.) /)
    .map((sentence, index) => (index === 0 ? sentence : String.fromCodePoint(0x2460 + index - 1) + ' ' + sentence))
    .join('  ');
  assert.equal(second.label, 'Manual fix · ' + numberedAdvice + ' +1');
  const details = String(record(second.tooltip).value);
  assert.match(details, /Confirm the lookup contract afterwards/);
  assert.match(details, /Use the primary connection/);
  assert.deepEqual(
    list(await hints(1, 2))
      .map(record)
      .map(({ position }) => position),
    [second.position],
  );

  const [longLine] = list(await hints(2, 3)).map(record);
  assert.deepEqual(longLine.position, { line: 2, character: text.split('\n')[2].length });
  assert.equal(longLine.label, 'Manual fix · Group the arguments.');

  const [reviewLine] = list(await hints(3, 4)).map(record);
  assert.equal(reviewLine.label, 'Tab to fix · ' + replacement);
  for (const params of [{}, { textDocument: null }, { textDocument: { uri: 42 } }]) {
    assert.deepEqual(await client.request('loadwise/recommendations', params), []);
  }
  const rows = list(await client.request('loadwise/recommendations', { textDocument: { uri } })).map(record);
  const [firstSentence, ...laterSentences] = longAdvice.split(/(?<=\.) /);
  assert.deepEqual(
    rows.map(({ line }) => line),
    [0, 1, 2, 3],
  );
  assert.deepEqual(
    { status: rows[0].status, replacement: rows[0].replacement, reason: rows[0].reason, steps: rows[0].steps },
    { status: 'Tab to fix', replacement: 'ONE();', reason: '', steps: [] },
  );
  assert.equal(rows[1].status, 'Manual fix');
  assert.equal(rows[1].reason, firstSentence);
  assert.deepEqual(rows[1].steps, laterSentences);
  assert.equal(rows[1].replacement, '');
  assert.equal(rows[1].otherFindings, 1);
  assert.equal(rows[0].otherFindings, 0);
  assert.equal(rows[3].replacement, replacement);
  const beforeTabToggle = refreshes;
  client.notify('workspace/didChangeConfiguration', { settings: { loadwise: { tabAutofix: false } } });
  await until(() => refreshes > beforeTabToggle, 'disabled direct Tab refresh');
  const [quickFix] = list(await hints(0, 1)).map(record);
  assert.equal(quickFix.label, 'Quick Fix · ONE();');

  const beforeToggle = refreshes;
  client.notify('workspace/didChangeConfiguration', { settings: { loadwise: { inlineRecommendations: false } } });
  await until(() => refreshes > beforeToggle, 'disabled inlay hint refresh');
  assert.deepEqual(await hints(0, 2), []);
  assert.deepEqual(await client.request('loadwise/recommendations', { textDocument: { uri } }), []);
  assert.equal(client.diagnostics.get(uri)?.length, 5);
});

test('an exact unsaved fix clears its diagnostics and inline hint, and undo restores them', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  writeReport(workspace, 'watch.json', [fixed(1, 'one();', 'ONE();'), fixed(2, 'two();', 'TWO();')]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, version: 1, languageId: 'typescript', text: ordersText },
  });
  await until(() => client.diagnostics.get(uri)?.length === 2, 'both initial findings');
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 2 },
    contentChanges: [{ range: { start: { line: 0, character: 0 }, end: { line: 0, character: 3 } }, text: 'ONE' }],
  });
  await until(() => client.diagnostics.get(uri)?.length === 1, 'only the fixed finding clears');
  const hints = list(
    await client.request('textDocument/inlayHint', {
      textDocument: { uri },
      range: { start: { line: 0, character: 0 }, end: { line: 3, character: 0 } },
    }),
  ).map(record);
  assert.deepEqual(
    hints.map(({ position }) => record(position).line),
    [1],
  );
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 3 },
    contentChanges: [{ text: ordersText }],
  });
  await until(() => client.diagnostics.get(uri)?.length === 2, 'undo restores both findings');
  assert.equal(fs.readFileSync(path.join(workspace.root, 'orders.ts'), 'utf8'), ordersText);
});

test('a lone CR ends a line for quick fixes and for clearing an applied fix', async (context) => {
  // A raw CR in a comment: for the editor and the checker `two();` is the fourth line.
  const text = '// a\r// b\none();\ntwo();\nthree();\n';
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': text });
  const byNewlinesOnly = { ...fixed(3, 'two();', 'TWO();'), message: 'Counted without the CR.' };
  for (const fix of [fixed(4, 'two();', 'TWO();'), fixed(4, 'two();\nthree();', 'TWO();\nthree();')]) {
    writeReport(workspace, 'watch.json', [fix, byNewlinesOnly]);
    const client = await startServer(context, workspace);
    const uri = fileUri(workspace, 'orders.ts');
    client.notify('textDocument/didOpen', { textDocument: { uri, version: 1, languageId: 'typescript', text } });
    await until(() => client.diagnostics.get(uri)?.length === 2, 'both findings');
    const edits = async (line: number) =>
      (await codeActions(client, uri, line)).map(record).flatMap(({ edit }) => (edit ? [record(edit)] : []));
    // The finding counted by newlines alone points at `one();`, which its fix must not replace.
    assert.deepEqual(await edits(2), []);
    const [edit] = await edits(3);
    const [change] = list(edit.documentChanges).map(record);
    assert.equal(record(record(record(list(change.edits)[0]).range).start).line, 3);
    client.notify('textDocument/didChange', {
      textDocument: { uri, version: 2 },
      contentChanges: [{ text: text.replace('two();', 'TWO();') }],
    });
    await until(() => client.diagnostics.get(uri)?.length === 1, 'the applied fix clears');
  }
});

test('an open file the editor reloaded from disk offers its inline fix again', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  writeReport(workspace, 'watch.json', [fixed(2, 'two();', 'TWO();')]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, version: 1, languageId: 'typescript', text: ordersText },
  });
  await until(() => client.diagnostics.get(uri)?.length === 1, 'the finding');
  const offered = async () =>
    list(
      await client.request('textDocument/completion', { textDocument: { uri }, position: { line: 1, character: 6 } }),
    ).length;
  assert.equal(await offered(), 1);
  // A branch switch: the file changes on disk and the editor reloads the clean buffer without saving.
  const reloaded = ordersText + 'four();\n';
  fs.writeFileSync(path.join(workspace.root, 'orders.ts'), reloaded);
  client.notify('textDocument/didChange', { textDocument: { uri, version: 2 }, contentChanges: [{ text: reloaded }] });
  assert.equal(await offered(), 0);
  // A different message shows that the rescan after the change has published.
  writeReport(workspace, 'watch.json', [{ ...fixed(2, 'two();', 'TWO();'), message: 'Rescanned.' }]);
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri, type: 2 }] });
  await until(() => JSON.stringify(client.diagnostics.get(uri)).includes('Rescanned.'), 'the rescan');
  assert.equal(await offered(), 1);
});

test('a rescan after the project CLI was removed uses the bundled checkers', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  writeReport(workspace, 'watch.json', [fixed(2, 'two();', 'TWO();')]);
  const projectCli = () => [{ cli: workspace.cli, cliFromProject: true }];
  const client = await startServer(context, workspace, { initializationOptions: {}, configuration: projectCli });
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 1, 'the project CLI finding');
  fs.rmSync(workspace.cli);
  client.notify('workspace/didChangeConfiguration', { settings: null });
  await client.request('workspace/executeCommand', { command: 'loadwise.scan' });
  await until(() => client.diagnostics.get(uri)?.length === 0, 'the bundled checkers');
  assert.match(client.logs().join('\n'), /no longer exists\. Using the bundled checkers/);
  assert.doesNotMatch(client.logs().join('\n'), /loadwise\.cli setting names a file/);
});

test('Tab completion offers one exact saved edit and leaves ambiguous, stale and review fixes to Quick Fix', async (context) => {
  const text = 'return fetchItem();\nreturn fetchOther();\nreturn stale();\nreturn choose();\nmanual();\n';
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': text });
  const review = fixed(2, 'return fetchOther();', 'return await fetchOther();');
  writeReport(workspace, 'watch.json', [
    fixed(1, 'return fetchItem();', 'return await fetchItem();'),
    { ...review, fix: { ...review.fix, requiresReview: true } },
    fixed(3, 'return old();', 'return await old();'),
    fixed(4, 'return choose();', 'return await choose();'),
    { ...fixed(4, 'return choose();', 'return await chooseAgain();'), column: 8 },
    { file: 'orders.ts', line: 5, column: 1, ruleId: 'manual-only', message: 'Review this manually.' },
  ]);
  const client = await startServer(context, workspace, {
    clientCapabilities: { ...capabilities, textDocument: { inlineCompletion: {} } },
  });
  const uri = fileUri(workspace, 'orders.ts');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, version: 1, languageId: 'typescript', text },
  });
  await until(() => client.diagnostics.get(uri)?.length === 6, 'Tab fix diagnostics');
  const complete = (line: number, character: number, selected = false) =>
    client.request('textDocument/inlineCompletion', {
      textDocument: { uri },
      position: { line, character },
      context: {
        triggerKind: 1,
        ...(selected && {
          selectedCompletionInfo: {
            range: { start: { line, character: 0 }, end: { line, character } },
            text: 'other completion',
          },
        }),
      },
    });
  const [eligible] = list(await complete(0, 7)).map(record);
  assert.deepEqual(eligible, {
    insertText: 'return await fetchItem();',
    filterText: 'return fetchItem();',
    range: { start: { line: 0, character: 0 }, end: { line: 0, character: 19 } },
  });
  for (const line of [1, 2, 3, 4]) assert.deepEqual(await complete(line, 7), []);
  assert.deepEqual(await complete(0, 7, true), []);

  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 2 },
    contentChanges: [{ text: text.replace('fetchItem', 'fetchEdited') }],
  });
  assert.deepEqual(await complete(0, 7), [], 'do not propose a stale or unsaved edit');
});

test('clients without inline completion offer the same exact fix in the suggestion list', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  writeReport(workspace, 'watch.json', [fixed(1, 'one();', 'await one();')]);
  const client = await startServer(context, workspace, {
    clientCapabilities: { ...capabilities, textDocument: { completion: {} } },
  });
  const uri = fileUri(workspace, 'orders.ts');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, version: 1, languageId: 'typescript', text: ordersText },
  });
  await until(() => client.diagnostics.get(uri)?.length === 1, 'suggestion list diagnostics');
  const items = list(
    await client.request('textDocument/completion', {
      textDocument: { uri },
      position: { line: 0, character: 6 },
      context: { triggerKind: 1 },
    }),
  ).map(record);
  assert.equal(items.length, 1);
  assert.equal(items[0].label, 'Apply Loadwise fix');
  assert.deepEqual(items[0].textEdit, {
    newText: 'await one();',
    range: { start: { line: 0, character: 0 }, end: { line: 0, character: 6 } },
  });
});

test('findings sharing the same compact diagnostic keep their distinct full messages', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  const sameSite = { file: 'orders.ts', line: 1, column: 1, ruleId: 'pg-transaction-on-pool' };
  writeReport(workspace, 'watch.json', [
    { ...sameSite, message: 'A contract failed. Use the primary connection.' },
    { ...sameSite, message: 'A contract failed. Check for a conflicting transaction.' },
  ]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => (client.diagnostics.get(uri)?.length ?? 0) > 0, 'contract diagnostics');
  const diagnostics = client.diagnostics.get(uri)?.map(record);
  assert.deepEqual(
    diagnostics?.map(({ message }) => message),
    ['A contract failed.', 'A contract failed.'],
  );
  assert.notEqual(diagnostics?.[0].data, diagnostics?.[1].data);
  const hover = record(
    await client.request('textDocument/hover', { textDocument: { uri }, position: { line: 0, character: 1 } }),
  );
  const markdown = String(record(hover.contents).value);
  assert.match(markdown, /Use the primary connection/);
  assert.match(markdown, /Check for a conflicting transaction/);
  const [first] = diagnostics ?? [];
  assert.ok(first);
  const actions = await client.request('textDocument/codeAction', {
    textDocument: { uri },
    range: first.range,
    context: { diagnostics: [{ ...first, data: undefined }], only: ['quickfix'] },
  });
  assert.deepEqual(actions, [], 'two findings at the same range still need an echoed identity');
});

test('nested workspace folders show one diagnostic per finding and both rescan on a change', async (context) => {
  const base = temporaryBase();
  const shop = createWorkspace(base, 'shop', { 'pkg/orders.ts': ordersText });
  const nestedRoot = path.join(shop.root, 'pkg');
  // The fake checker reads the reports of the folder with the same base name.
  const nested: Workspace = {
    ...shop,
    root: nestedRoot,
    uri: pathToFileURL(nestedRoot).href,
    reports: path.join(base, 'cli', 'pkg'),
  };
  fs.mkdirSync(nested.reports, { recursive: true });
  writeReport(shop, 'maint.json', [finding('pkg/orders.ts', 'deep-nesting')]);
  writeReport(nested, 'maint.json', [finding('orders.ts', 'deep-nesting')]);
  const client = await startServer(context, shop);
  // Folder changes are handled once the server has registered for them, after its first folders.
  await until(() => /maint/.test(runLog(shop)), 'the parent folder to scan');
  client.notify('workspace/didChangeWorkspaceFolders', {
    event: { added: [{ uri: nested.uri, name: 'pkg' }], removed: [] },
  });
  const uri = fileUri(nested, 'orders.ts');
  await until(() => /maint/.test(runLog(nested)), 'the nested folder to scan');
  await until(() => client.diagnostics.get(uri)?.length === 1, 'one diagnostic');
  assert.equal(
    (await codeActions(client, uri, 0)).filter((action) => String(record(action).title).startsWith('Dismiss this'))
      .length,
    1,
  );

  const parentRuns = runLog(shop).length;
  const nestedRuns = runLog(nested).length;
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri, type: 2 }] });
  await until(
    () => runLog(shop).length > parentRuns && runLog(nested).length > nestedRuns,
    'the parent and the nested folder to rescan',
  );
});

// A parent folder `shop` that reports `pkg/orders.ts`, and the nested folder `pkg`, not yet added.
async function startNestedFolders(context: TestContext, nestedFiles: Record<string, string> = {}) {
  const base = temporaryBase();
  const shop = createWorkspace(base, 'shop', {
    'pkg/orders.ts': ordersText,
    'other.ts': 'other();\n',
    ...Object.fromEntries(Object.entries(nestedFiles).map(([file, text]) => ['pkg/' + file, text])),
  });
  const nestedRoot = path.join(shop.root, 'pkg');
  const nested = { uri: pathToFileURL(nestedRoot).href, name: 'pkg' };
  fs.mkdirSync(path.join(base, 'cli', 'pkg'), { recursive: true });
  writeReport(shop, 'maint.json', [finding('pkg/orders.ts', 'deep-nesting'), finding('other.ts', 'deep-nesting')]);
  const client = await startServer(context, shop);
  const uri = pathToFileURL(path.join(nestedRoot, 'orders.ts')).href;
  await until(() => client.diagnostics.get(uri)?.length === 1, 'the parent folder to report the nested file');
  return { client, nested, shop, uri, otherUri: fileUri(shop, 'other.ts') };
}

test('an editor snapshot may use a shared workspace ancestor but not an unrelated open folder', async (context) => {
  const { client, nested, shop } = await startNestedFolders(context);
  const unrelated = createWorkspace(shop.base, 'unrelated', { 'other.ts': 'other();\n' });
  const configured = new Set<unknown>();
  client.onRequest('workspace/configuration', (params) => {
    const [item] = list(record(params).items).map(record);
    configured.add(item.scopeUri);
    return [null];
  });
  client.notify('workspace/didChangeWorkspaceFolders', {
    event: { added: [nested, { uri: unrelated.uri, name: 'unrelated' }], removed: [] },
  });
  await until(() => configured.has(nested.uri) && configured.has(unrelated.uri), 'both added workspace folders');
  const filename = path.join(shop.root, 'pkg', 'orders.ts');
  const hash = sourceHash([ordersText, 'other();\n']);
  const apply = (root: string) =>
    client.request('workspace/executeCommand', {
      command: 'loadwise.applyFix',
      arguments: [
        {
          changes: [{ file: 'pkg/orders.ts', filename, line: 1, before: 'one();', after: 'ONE();' }],
          sourceSnapshot: { files: [filename, path.join(root, 'other.ts')], hash },
        },
      ],
    });
  const edits = () => client.serverRequests.filter(({ method }) => method === 'workspace/applyEdit').length;
  await apply(shop.root);
  assert.equal(edits(), 1);
  await apply(unrelated.root);
  assert.equal(edits(), 1);
  const warning = client.serverRequests.findLast(({ method }) => method === 'window/showMessageRequest');
  assert.match(String(record(warning?.params).message), /could not read this fix/);
});

test('a nested folder with loadwise disabled hides what the parent reports for its files', async (context) => {
  const { client, nested, uri, otherUri } = await startNestedFolders(context);
  client.onRequest('workspace/configuration', (params) => {
    const [item] = list(record(params).items).map(record);
    return [item.scopeUri === nested.uri ? { enabled: false } : null];
  });
  client.notify('workspace/didChangeWorkspaceFolders', { event: { added: [nested], removed: [] } });
  await until(() => client.diagnostics.get(uri)?.length === 0, 'the disabled folder to hide the finding');
  assert.equal(client.diagnostics.get(otherUri)?.length, 1, 'the parent keeps its own files');
});

test('a nested dismissal applies and can be restored with only the enclosing folder open', async (context) => {
  const { client, nested, shop, uri, otherUri } = await startNestedFolders(context);
  const file = path.join(shop.root, 'pkg', '.loadwise', 'dismissed.json');
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, JSON.stringify([{ file: 'orders.ts', ruleId: 'deep-nesting' }]));
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: pathToFileURL(file).href, type: 1 }] });
  await until(() => client.diagnostics.get(uri)?.length === 0, 'a nested dismissal without a separate workspace');
  assert.equal(client.diagnostics.get(otherUri)?.length, 1);
  client.notify('workspace/didChangeWorkspaceFolders', { event: { added: [nested], removed: [] } });
  await client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
  assert.equal(client.diagnostics.get(uri)?.length, 0);
  client.notify('workspace/didChangeWorkspaceFolders', { event: { added: [], removed: [nested] } });
  await client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
  assert.equal(client.diagnostics.get(uri)?.length, 0);
  await client.request('workspace/executeCommand', {
    command: 'loadwise.restoreDismissed',
    arguments: [{ file: path.join(shop.root, 'pkg', 'orders.ts'), ruleId: 'deep-nesting' }],
  });
  assert.equal(fs.existsSync(path.join(shop.root, '.loadwise', 'dismissed.json')), false);
  await until(() => client.diagnostics.get(uri)?.length === 1, 'the restored nested finding');
  assert.deepEqual(JSON.parse(fs.readFileSync(file, 'utf8')), []);
});

test('an enclosing dismissal still applies with the nested folder open', async (context) => {
  const { client, nested, shop, uri } = await startNestedFolders(context);
  client.notify('workspace/didChangeWorkspaceFolders', { event: { added: [nested], removed: [] } });
  await client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
  const file = path.join(shop.root, '.loadwise', 'dismissed.json');
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, JSON.stringify([{ file: 'pkg/orders.ts', ruleId: 'deep-nesting' }]));
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: pathToFileURL(file).href, type: 1 }] });
  await until(() => client.diagnostics.get(uri)?.length === 0, 'the enclosing folder dismissal');
  const inner = path.join(shop.root, 'pkg', '.loadwise', 'dismissed.json');
  fs.mkdirSync(path.dirname(inner), { recursive: true });
  fs.writeFileSync(inner, JSON.stringify([{ file: 'orders.ts', ruleId: 'deep-nesting' }]));
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: pathToFileURL(inner).href, type: 1 }] });
  await client.request('workspace/executeCommand', { command: 'loadwise.restoreDismissed', arguments: [] });
  await until(() => client.diagnostics.get(uri)?.length === 1, 'the restored parent finding');
  for (const stored of [file, inner]) assert.deepEqual(JSON.parse(fs.readFileSync(stored, 'utf8')), []);
});

test('nested folder severity overrides parent-reported findings for its files and reverts on removal', async (context) => {
  const { client, nested, uri, otherUri } = await startNestedFolders(context);
  await until(() => firstSeverity(client.diagnostics.get(uri)) === 2, 'initial parent warning on nested file');
  await until(() => firstSeverity(client.diagnostics.get(otherUri)) === 2, 'initial warning on the parent-owned file');
  let childSeverity = 'hint';
  client.onRequest('workspace/configuration', (params) => {
    const [item] = list(record(params).items).map(record);
    return [item.scopeUri === nested.uri ? { severity: childSeverity } : null];
  });
  client.notify('workspace/didChangeWorkspaceFolders', { event: { added: [nested], removed: [] } });
  await until(() => firstSeverity(client.diagnostics.get(uri)) === 4, 'nested hint severity on child file');
  assert.equal(firstSeverity(client.diagnostics.get(otherUri)), 2);
  childSeverity = 'error';
  client.notify('workspace/didChangeConfiguration', { settings: null });
  await until(() => firstSeverity(client.diagnostics.get(uri)) === 1, 'live child severity change to error');
  assert.equal(client.diagnostics.get(uri)?.length, 1);
  assert.equal(firstSeverity(client.diagnostics.get(otherUri)), 2);
  client.notify('workspace/didChangeWorkspaceFolders', { event: { added: [], removed: [nested] } });
  await until(
    () => client.diagnostics.get(uri)?.length === 1 && firstSeverity(client.diagnostics.get(uri)) === 2,
    'parent warning severity restored without duplicate diagnostics',
  );
});

test('editor actions show the ownership note before applying an email autocomplete fix', async (context) => {
  const file = 'profile.html';
  const before = '<input type="email" id="email" name="email" aria-label="Email">';
  const workspace = createWorkspace(temporaryBase(), 'profile', { 'tsconfig.json': '{}', [file]: before });
  const ruleId = 'a11y-input-missing-autocomplete';
  const note = 'Confirm this field collects the current user’s own email address.';
  writeReport(workspace, 'a11y.json', [
    {
      file,
      line: 1,
      column: 1,
      ruleId,
      message: 'Missing autocomplete.',
      fix: {
        requiresReview: true,
        requiresExplicitSelection: true,
        note,
        changes: [{ file, line: 1, before, after: before.replace('>', ' autocomplete="email">') }],
      },
    },
  ]);
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { cli: workspace.cli, tabAutofix: true } },
  });
  const uri = fileUri(workspace, file);
  await until(() => codes(client.diagnostics.get(uri)).includes(ruleId), 'email diagnostic');
  const [hint] = list(
    await client.request('textDocument/inlayHint', {
      textDocument: { uri },
      range: { start: { line: 0, character: 0 }, end: { line: 1, character: 0 } },
    }),
  ).map(record);
  assert.match(String(hint.label), /^Tab to review · /);
  const [review] = (await codeActions(client, uri, 0)).map(record);
  assert.equal(review.title, 'Review fix: ' + ruleId);
  assert.equal(review.isPreferred, false);
  assert.equal(review.edit, undefined);
  const [lens] = list(await client.request('textDocument/codeLens', { textDocument: { uri } }));
  assert.equal(record(record(lens).command).title, review.title);
  assert.deepEqual(await codeActions(client, uri, 0, ['source.fixAll.loadwise']), []);

  const execute = (action: unknown) => client.request('workspace/executeCommand', record(record(action).command));
  await execute(review);
  const requests = (name: string) => client.serverRequests.filter(({ method }) => method === name);
  assert.equal(record(requests('window/showMessageRequest').at(-1)?.params).message, note);
  assert.equal(requests('workspace/applyEdit').length, 0);

  client.onRequest('window/showMessageRequest', () => ({ title: 'Apply fix' }));
  await execute(lens);
  const edits = requests('workspace/applyEdit');
  assert.equal(edits.length, 1);
  assert.match(JSON.stringify(edits[0].params), /autocomplete/);
});

test('a refused multi-file edit without a failure index warns that earlier changes may remain', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    'migrations/000_init.sql': '',
  });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 4, 'diagnostics');
  client.onRequest('workspace/applyEdit', () => ({ applied: false }));
  const lenses = list(await client.request('textDocument/codeLens', { textDocument: { uri } }));
  const createLens = lenses.find((lens) => record(record(lens).command).title === 'Apply fix: pg-transaction-on-pool');
  await client.request('workspace/executeCommand', {
    command: 'loadwise.applyFix',
    arguments: [commandArgument(createLens)],
  });
  // Warnings go out as message requests.
  const warning = await until(
    () => client.serverRequests.findLast(({ method }) => method === 'window/showMessageRequest'),
    'the warning',
  );
  assert.match(String(record(warning?.params).message), /may have kept changes/);
});

test('manual scans reach a ready folder while an earlier folder still awaits settings', async (context) => {
  const base = temporaryBase();
  const files = { 'tsconfig.json': '{}', 'orders.ts': ordersText };
  const pending = createWorkspace(base, 'pending', files);
  const ready = createWorkspace(base, 'ready', files);
  seedOrders(ready);
  const settings = Promise.withResolvers<unknown>();
  const client = await startServer(context, pending, {
    configuration: (params) => {
      const [item] = list(record(params).items).map(record);
      return item.scopeUri === pending.uri ? settings.promise : [null];
    },
  });
  const uri = fileUri(ready, 'orders.ts');
  let scan: Promise<unknown> | undefined;
  try {
    client.notify('workspace/didChangeWorkspaceFolders', {
      event: { added: [{ uri: ready.uri, name: 'ready' }], removed: [] },
    });
    await until(() => client.diagnostics.get(uri)?.length === 4, 'the ready folder to scan');
    writeReport(ready, 'sec.json', []);
    scan = client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
    await until(() => client.diagnostics.get(uri)?.length === 3, 'manual rescan of the ready folder', 3_000);
    assert.equal(runLog(pending), '');
  } finally {
    settings.resolve([{ enabled: false }]);
    await scan;
  }
});

test('palette commands reach initial folders before watcher registration returns', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    '.loadwise/dismissed.json': JSON.stringify([{ file: 'orders.ts', ruleId: 'pg-dynamic-query-text' }]),
  });
  seedOrders(workspace);
  const registration = Promise.withResolvers<unknown>();
  const client = await startServer(context, workspace, { registerCapability: () => registration.promise });
  try {
    await until(
      () => client.serverRequests.some(({ method }) => method === 'client/registerCapability'),
      'watcher registration',
    );
    await client.request('workspace/executeCommand', { command: 'loadwise.showDismissed', arguments: [] });
    assert.ok(
      client.serverRequests.some(
        ({ method, params }) =>
          method === 'window/showMessageRequest' && JSON.stringify(params).includes('pg-dynamic-query-text'),
      ),
    );
    await client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
    // The scan returns once its checkers have finished.
    await until(() => folderCheck.test(runLog(workspace)), 'the source scan', 5_000);
  } finally {
    registration.resolve(null);
  }
});

test('manual scans wait for initial folder settings', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  const settings = Promise.withResolvers<unknown>();
  const client = await startServer(context, workspace, { configuration: () => settings.promise });
  try {
    await until(
      () => client.serverRequests.some(({ method }) => method === 'workspace/configuration'),
      'folder settings',
    );
    const scan = client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
    const finished = await within(
      scan.then(() => true),
      500,
    );
    settings.resolve([{ enabled: false }]);
    await scan;
    assert.equal(finished, undefined);
    assert.equal(fs.existsSync(path.join(workspace.reports, 'runs.log')), false);
  } finally {
    settings.resolve([null]);
  }
});

for (const obsoleteWhen of ['superseded', 'removed'] as const) {
  test(`manual scans stop waiting when pending folder settings are ${obsoleteWhen}`, async (context) => {
    const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
    const initialSettings = Promise.withResolvers<unknown>();
    const latestSettings = [{ enabled: false }];
    let settingsRequests = 0;
    const client = await startServer(context, workspace, {
      configuration: () => (++settingsRequests === 1 ? initialSettings.promise : latestSettings),
    });
    await until(() => settingsRequests === 1, 'initial folder settings');
    const scan = client.request('workspace/executeCommand', { command: 'loadwise.scan', arguments: [] });
    try {
      await client.request('textDocument/codeLens', { textDocument: { uri: fileUri(workspace, 'orders.ts') } });
      if (obsoleteWhen === 'superseded') {
        client.notify('workspace/didChangeConfiguration', { settings: null });
        await until(() => settingsRequests === 2, 'replacement folder settings');
      } else {
        client.notify('workspace/didChangeWorkspaceFolders', {
          event: { added: [], removed: [{ uri: workspace.uri, name: 'shop' }] },
        });
      }
      const finished = await within(
        scan.then(() => true),
        2_000,
      );
      assert.equal(finished, true, 'the scan finished while the obsolete settings response was still pending');
      assert.equal(runLog(workspace), '');
    } finally {
      initialSettings.resolve(latestSettings);
      await scan.catch(() => {});
    }
  });
}

test('a dismissal menu cannot restore entries in a removed folder', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  seedOrders(workspace);
  const stored = path.join(workspace.root, '.loadwise', 'dismissed.json');
  const dismissal = JSON.stringify([{ file: 'orders.ts', ruleId: 'pg-dynamic-query-text' }]);
  fs.mkdirSync(path.dirname(stored), { recursive: true });
  fs.writeFileSync(stored, dismissal);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 3, 'initial dismissal');
  client.onRequest('window/showMessageRequest', async (params) => {
    const actions = list(record(params).actions);
    client.notify('workspace/didChangeWorkspaceFolders', {
      event: { added: [], removed: [{ uri: workspace.uri, name: 'shop' }] },
    });
    await until(() => client.diagnostics.get(uri)?.length === 0, 'diagnostics cleared on removal');
    return actions[0];
  });
  await client.request('workspace/executeCommand', { command: 'loadwise.showDismissed', arguments: [] });
  assert.equal(fs.readFileSync(stored, 'utf8'), dismissal);
});

test('a late answer to an older settings request does not overwrite newer settings', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  const severities = () => (client.diagnostics.get(uri) ?? []).map((item) => record(item).severity);
  await until(() => severities().length === 4, 'initial diagnostics');

  const olderSettings = Promise.withResolvers<unknown>();
  let requests = 0;
  client.onRequest('workspace/configuration', () =>
    ++requests === 1 ? olderSettings.promise : [{ severity: 'hint', cli: workspace.cli }],
  );
  const refreshes = () => client.serverRequests.filter(({ method }) => method === 'workspace/codeLens/refresh').length;
  try {
    client.notify('workspace/didChangeConfiguration', { settings: null });
    await until(() => requests === 1, 'older settings request');
    const beforeNewer = refreshes();
    client.notify('workspace/didChangeConfiguration', { settings: null });
    await until(
      () => requests === 2 && severities().join() === '4,4,4,4' && refreshes() > beforeNewer,
      'newer hint settings',
    );

    const before = refreshes();
    olderSettings.resolve([{ severity: 'error', cli: workspace.cli }]);
    // Let the pending client response reach the server before the follow-up request.
    await new Promise<void>((resolve) => setImmediate(resolve));
    await client.request('textDocument/hover', { textDocument: { uri }, position: { line: 0, character: 0 } });
    assert.equal(refreshes(), before);
    assert.deepEqual(severities(), [4, 4, 4, 4]);
  } finally {
    olderSettings.resolve([null]);
  }
});

test('a severity change republishes without rescanning; a project change rescans', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  seedOrders(workspace);
  const client = await startServer(context, workspace, {
    initializationOptions: { cli: workspace.cli },
    clientCapabilities: { ...capabilities, workspace: { ...capabilities.workspace, configuration: false } },
  });
  const uri = fileUri(workspace, 'orders.ts');
  const sourceScans = () => runLog(workspace).match(/^(check|perf -p) /gm)?.length ?? 0;
  await until(() => client.diagnostics.get(uri)?.length === 4 && sourceScans() === 1, 'the first scan');
  client.notify('workspace/didChangeConfiguration', {
    settings: { loadwise: { cli: workspace.cli, severity: 'hint' } },
  });
  const severities = () => (client.diagnostics.get(uri) ?? []).map((item) => record(item).severity);
  await until(() => severities().join() === '4,4,4,4', 'hint severity');
  // Longer than the scan debounce, so a rescan would have started.
  await new Promise((resolve) => setTimeout(resolve, 1500));
  assert.equal(sourceScans(), 1);
  client.notify('workspace/didChangeConfiguration', {
    settings: { loadwise: { cli: workspace.cli, severity: 'hint', project: 'tsconfig.json' } },
  });
  await until(() => sourceScans() === 2, 'a rescan for the new project setting');
});

test('opening and closing an unrelated tab publishes nothing for the 100 files with findings', async (context) => {
  const names = Array.from({ length: 100 }, (_, index) => 'tracked-' + index + '.ts');
  const files = Object.fromEntries(names.map((name) => [name, ordersText]));
  const workspace = createWorkspace(temporaryBase(), 'shop', { ...files, 'tsconfig.json': '{}', 'extra.ts': '' });
  writeReport(
    workspace,
    'watch.json',
    names.map((file) => ({ ...fixed(1, 'one();', 'ONE();'), file })),
  );
  const client = await startServer(context, workspace);
  await until(
    () =>
      client.logs().some((line) => line.includes('loadwise sec')) &&
      names.every((file) => client.diagnostics.get(fileUri(workspace, file))?.length === 1),
    'initial scans',
  );
  const before = client.notifications.length;
  const uri = fileUri(workspace, 'extra.ts');
  client.notify('textDocument/didOpen', { textDocument: { uri, languageId: 'typescript', version: 1, text: '' } });
  client.notify('textDocument/didClose', { textDocument: { uri } });
  await client.request('textDocument/hover', { textDocument: { uri }, position: { line: 0, character: 0 } });
  assert.equal(
    client.notifications.slice(before).filter((item) => item.method === 'textDocument/publishDiagnostics').length,
    0,
  );
});

test('an all-folder severity change sends one lens refresh for the final combined view', async (context) => {
  const base = temporaryBase();
  const folders = ['first', 'second', 'third'].map((name) =>
    createWorkspace(base, name, { 'orders.ts': ordersText, 'tsconfig.json': '{}' }),
  );
  folders.forEach(seedOrders);
  const client = await startServer(context, folders[0], {
    initializationOptions: { cli: folders[0].cli },
    clientCapabilities: { ...capabilities, workspace: { ...capabilities.workspace, configuration: false } },
  });
  await until(() => client.diagnostics.get(fileUri(folders[0], 'orders.ts'))?.length === 4, 'first scan');
  client.notify('workspace/didChangeWorkspaceFolders', {
    event: {
      added: folders.slice(1).map((folder) => ({ uri: folder.uri, name: path.basename(folder.root) })),
      removed: [],
    },
  });
  await until(
    () => folders.every((folder) => client.diagnostics.get(fileUri(folder, 'orders.ts'))?.length === 4),
    'all scans',
  );
  // The last diagnostics arrive before the other checkers finish, and the refresh held back for the
  // running scan goes out when it ends. Count refreshes only once that final one has been sent.
  const progressCount = (kind: string) =>
    client.notifications.filter(
      ({ method, params }) => method === '$/progress' && JSON.stringify(params).includes(`"kind":"${kind}"`),
    ).length;
  await until(() => progressCount('begin') > 0 && progressCount('begin') === progressCount('end'), 'every scan to end');
  const refreshes = () => client.serverRequests.filter((item) => item.method === 'workspace/codeLens/refresh').length;
  const before = refreshes();
  client.notify('workspace/didChangeConfiguration', {
    settings: { loadwise: { cli: folders[0].cli, severity: 'hint' } },
  });
  await until(
    () =>
      folders.every((folder) =>
        client.diagnostics.get(fileUri(folder, 'orders.ts'))?.every((item) => record(item).severity === 4),
      ) && refreshes() > before,
    'combined hint severities',
  );
  assert.equal(refreshes() - before, 1);
  const beforeRemoval = refreshes();
  client.notify('workspace/didChangeWorkspaceFolders', {
    event: { added: [], removed: [{ uri: folders[2].uri, name: 'third' }] },
  });
  await until(
    () => client.diagnostics.get(fileUri(folders[2], 'orders.ts'))?.length === 0 && refreshes() > beforeRemoval,
    'removed diagnostics cleared',
  );
  assert.equal(refreshes() - beforeRemoval, 1);
});

test('an opened text file shows a finding that is reported for it later', async (context) => {
  const textFile = 'tracked notes.txt';
  const contents = 'An arbitrary tracked file.\n';
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    [textFile]: contents,
  });
  const external = path.join(workspace.base, 'external.txt');
  fs.writeFileSync(external, contents);
  const client = await startServer(context, workspace);
  await until(
    () => client.logs().some((line) => line.includes('loadwise sec — 0 finding')),
    'the initial security scan',
  );
  for (const uri of [fileUri(workspace, textFile), pathToFileURL(external).href]) {
    client.notify('textDocument/didOpen', {
      textDocument: { uri, languageId: 'plaintext', version: 1, text: contents },
    });
    assert.equal(
      await client.request('textDocument/hover', { textDocument: { uri }, position: { line: 0, character: 0 } }),
      null,
    );
  }

  writeReport(workspace, 'sec.json', [
    { file: textFile, line: 1, column: 1, ruleId: 'committed-secret', message: 'Review this value.' },
  ]);
  client.notify('workspace/didChangeWatchedFiles', {
    changes: [{ uri: fileUri(workspace, 'tsconfig.json'), type: 2 }],
  });
  await until(
    () => codes(client.diagnostics.get(fileUri(workspace, textFile))).includes('committed-secret'),
    'the later finding',
  );
});

test('quick actions follow the selected diagnostic after its client range shifts', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 4, 'initial diagnostics');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, languageId: 'typescript', version: 1, text: ordersText },
  });
  const original = record(
    client.diagnostics.get(uri)?.find((item) => record(item).code === 'array-repeated-membership'),
  );
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 2 },
    contentChanges: [{ text: '// header\n'.repeat(4) + ordersText }],
  });
  const shiftedRange = { start: { line: 4, character: 0 }, end: { line: 4, character: 3 } };
  const selected = { ...original, range: shiftedRange };
  const request = async (range: unknown, diagnostic: unknown) =>
    list(
      await client.request('textDocument/codeAction', {
        textDocument: { uri },
        range,
        context: { diagnostics: [diagnostic], only: ['quickfix'] },
      }),
    );
  const actions = await request(shiftedRange, selected);
  assert.ok(record(actions.find((item) => String(record(item).title).startsWith('Apply fix:'))).edit);
  const dismiss = actions.find((item) => String(record(item).title).startsWith('Dismiss this'));
  assert.equal(record(commandArgument(dismiss)).lineText, 'one();');
  assert.deepEqual(await request(original.range, selected), []);
  assert.deepEqual(await request(shiftedRange, { ...selected, data: 'obsolete' }), []);
  assert.deepEqual(await request(shiftedRange, { ...selected, data: undefined }), []);
  const differentColumns = { start: { line: 0, character: 1 }, end: { line: 0, character: 2 } };
  assert.deepEqual(await request(differentColumns, { ...original, data: undefined, range: differentColumns }), []);
  const atPublishedLine = await request(original.range, { ...original, data: undefined });
  assert.ok(atPublishedLine.some((item) => String(record(item).title).startsWith('Dismiss this')));
});

test('a tracked fix never edits an identical line left at its former position', async (context) => {
  const repeatedText = 'one();\ntwo();\none();\n';
  const workspace = createWorkspace(temporaryBase(), 'duplicate', { 'tsconfig.json': '{}', 'orders.ts': repeatedText });
  writeReport(workspace, 'watch.json', [fixed(1, 'one();', 'ONE();'), fixed(3, 'one();', 'ONE();')]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 2, 'the initial finding');
  await scanFinished(client);
  const original = record(client.diagnostics.get(uri)?.[0]);
  client.notify('textDocument/didOpen', {
    textDocument: { uri, languageId: 'typescript', version: 1, text: repeatedText },
  });
  const savedActions = list(
    await client.request('textDocument/codeAction', {
      textDocument: { uri },
      range: original.range,
      context: { only: ['quickfix'], diagnostics: [{ ...original, data: undefined }] },
    }),
  );
  assert.ok(savedActions.some((action) => String(record(action).title).startsWith('Apply fix:')));
  const oldLenses = list(await client.request('textDocument/codeLens', { textDocument: { uri } }));
  const lastFix = oldLenses.find(
    (lens) => startLine(lens) === 2 && record(record(lens).command).command === 'loadwise.applyFix',
  );
  assert.ok(lastFix);
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 2 },
    contentChanges: [{ text: 'one();\n' + repeatedText }],
  });
  const range = { start: { line: 1, character: 0 }, end: { line: 1, character: 3 } };
  const actions = list(
    await client.request('textDocument/codeAction', {
      textDocument: { uri },
      range,
      context: { only: ['quickfix'], diagnostics: [{ ...original, range }] },
    }),
  );
  const fix = record(actions.find((item) => String(record(item).title).startsWith('Apply fix:')));
  assert.match(String(record(fix.disabled).reason), /Save and rescan/);
  assert.equal(fix.edit, undefined);
  assert.equal(fix.command, undefined);
  // This time the first tracked range lands exactly on the second finding's published range.
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 3 },
    contentChanges: [{ text: '// header\n// details\n' + repeatedText }],
  });
  const collisionRange = record(client.diagnostics.get(uri)?.[1]).range;
  const collision = () =>
    client.request('textDocument/codeAction', {
      textDocument: { uri },
      range: collisionRange,
      context: { only: ['quickfix'], diagnostics: [{ ...original, data: undefined, range: collisionRange }] },
    });
  assert.deepEqual(await collision(), []);
  // Saving makes the buffer clean before the next scan. An old range cannot disambiguate results.
  client.notify('textDocument/didSave', { textDocument: { uri } });
  assert.deepEqual(await collision(), []);
  const noIdentity = { ...original, data: undefined, range };
  const ambiguous = await client.request('textDocument/codeAction', {
    textDocument: { uri },
    range,
    context: { only: ['quickfix'], diagnostics: [noIdentity] },
  });
  assert.deepEqual(ambiguous, []);
  // The old Code Lens for the last call now points at the first call, with identical text.
  await client.request('workspace/executeCommand', {
    command: 'loadwise.applyFix',
    arguments: [commandArgument(lastFix)],
  });
  assert.equal(
    client.serverRequests.some(({ method }) => method === 'workspace/applyEdit'),
    false,
  );
});

test('an old Code Lens checks secondary targets even if their edited lines still match', async (context) => {
  const saved = 'function orders() {\n  load();\n}';
  const workspace = createWorkspace(temporaryBase(), 'multi', {
    'tsconfig.json': '{}',
    'orders.ts': saved,
    'helpers.ts': saved,
  });
  const finding = fixed(2, '  load();', '  batch();');
  finding.fix.changes.push({ ...finding.fix.changes[0], file: 'helpers.ts' });
  writeReport(workspace, 'watch.json', [finding]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 1, 'the two-file fix');
  const [lens] = list(await client.request('textDocument/codeLens', { textDocument: { uri } }));
  const apply = () => client.request('workspace/executeCommand', record(record(lens).command));
  const edits = () => client.serverRequests.filter(({ method }) => method === 'workspace/applyEdit');
  const secondary = path.join(workspace.root, 'helpers.ts');
  fs.writeFileSync(secondary, saved.replace('orders', 'invoices'));
  await apply();
  assert.equal(edits().length, 0);
  fs.writeFileSync(secondary, saved);
  await apply();
  assert.equal(edits().length, 1);
  assert.equal(list(record(record(edits()[0].params).edit).documentChanges).length, 2);
});

test('only the newest open URI receives fixes until it closes', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  writeReport(workspace, 'watch.json', [fixed(1, 'one();', 'ONE();')]);
  const client = await startServer(context, workspace, {
    clientCapabilities: { ...capabilities, textDocument: { inlineCompletion: {} } },
  });
  const canonical = fileUri(workspace, 'orders.ts');
  const escaped = canonical.replace('orders.ts', '%6Frders.ts');
  const open = (uri: string, version: number) =>
    client.notify('textDocument/didOpen', {
      textDocument: { uri, languageId: 'typescript', version, text: ordersText },
    });
  const completion = (uri: string) =>
    client.request('textDocument/inlineCompletion', {
      textDocument: { uri },
      position: { line: 0, character: 1 },
      context: { triggerKind: 1 },
    });
  const checkActive = async (uri: string, version: number) => {
    await until(() => client.diagnostics.get(uri)?.length === 1, 'the active URI diagnostic');
    const [action] = await codeActions(client, uri, 0);
    const [change] = list(record(record(action).edit).documentChanges);
    assert.deepEqual(record(change).textDocument, { uri, version });
    assert.equal(list(await completion(uri)).length, 1);
  };
  open(escaped, 1);
  await checkActive(escaped, 1);
  open(canonical, 2);
  await checkActive(canonical, 2);
  assert.deepEqual(await completion(escaped), []);
  assert.deepEqual(await codeActions(client, escaped, 0), []);
  client.notify('textDocument/didClose', { textDocument: { uri: canonical } });
  await checkActive(escaped, 1);
});

test('closing either spelling of a Windows editor buffer keeps the other URI authoritative', async (context) => {
  if (process.platform !== 'win32') return context.skip('Windows path identity');
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  if (!fs.existsSync(path.join(workspace.root, 'Orders.ts'))) return context.skip('case-sensitive workspace');
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const original = fileUri(workspace, 'orders.ts');
  const alias = fileUri(workspace, 'Orders.ts');
  const open = (uri: string, text: string, version: number) =>
    client.notify('textDocument/didOpen', {
      textDocument: { uri, languageId: 'typescript', version, text },
    });
  const close = (uri: string) => client.notify('textDocument/didClose', { textDocument: { uri } });
  const editTarget = async (uri: string) => {
    const [action] = await codeActions(client, uri, 0);
    const [change] = list(record(record(action).edit).documentChanges);
    return record(change).textDocument;
  };
  for (const [closed, kept] of [
    [original, alias],
    [alias, original],
  ]) {
    open(original, ordersText, 1);
    open(alias, ordersText + 'extra();\n', 4);
    await until(() => client.diagnostics.get(alias)?.length === 4, 'diagnostics on the newest URI');
    close(closed);
    await until(() => client.diagnostics.get(kept)?.length === 4, 'diagnostics on the remaining URI');
    assert.deepEqual(await editTarget(kept), { uri: kept, version: kept === alias ? 4 : 1 });
    client.notify('textDocument/didChange', {
      textDocument: { uri: kept, version: 5 },
      contentChanges: [{ text: ordersText + 'updated();\n' }],
    });
    assert.deepEqual(await editTarget(kept), { uri: kept, version: 5 });
    close(kept);
    await until(
      () => client.diagnostics.get(original)?.length === 4,
      'diagnostics at the canonical URI after final close',
    );
    assert.deepEqual(await editTarget(original), { uri: original, version: null });
  }
});

test('a dismissal from a buffer opened with unsaved edits records the saved line', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 4, 'diagnostics');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, languageId: 'typescript', version: 7, text: 'edited();\ntwo();\nthree();\n' },
  });
  // The server handles messages in order, so the code actions see the opened buffer.
  const dismissThis = (await codeActions(client, uri, 0)).find((action) =>
    String(record(action).title).startsWith('Dismiss this'),
  );
  assert.equal(record(commandArgument(dismissThis)).lineText, 'one();');
});

test('editor refreshes keep dirty diagnostics on their shifted lines', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', {
    'tsconfig.json': '{}',
    'orders.ts': ordersText,
    'other.ts': '',
  });
  seedOrders(workspace);
  const reads = path.join(workspace.reports, 'hover-reads.txt');
  const probe = path.join(workspace.base, 'observe-hover.cjs');
  fs.writeFileSync(
    probe,
    `
    const fs = require('node:fs');
    const read = fs.openSync;
    fs.openSync = function(file, ...args) {
      if (typeof file === 'string' && require('node:path').basename(file) === 'orders.ts') fs.appendFileSync(${JSON.stringify(reads)}, 'read\\n');
      return read.call(this, file, ...args);
    };`,
  );
  const client = await startServer(context, workspace, { nodeArgs: ['--require', probe] });
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 4, 'initial diagnostics');
  client.notify('textDocument/didOpen', {
    textDocument: { uri, languageId: 'typescript', version: 1, text: ordersText },
  });
  const hover = (line: number) =>
    client.request('textDocument/hover', {
      textDocument: { uri },
      position: { line, character: 1 },
    });
  assert.ok(await hover(0));
  const dirty = '// header\n'.repeat(4) + ordersText;
  client.notify('textDocument/didChange', { textDocument: { uri, version: 2 }, contentChanges: [{ text: dirty }] });
  fs.writeFileSync(reads, '');
  assert.equal(await hover(0), null);
  assert.equal(fs.readFileSync(reads, 'utf8'), '', 'unrelated dirty lines need no saved-file read');
  assert.ok(await hover(4));
  assert.ok(await hover(4));
  assert.equal(fs.readFileSync(reads, 'utf8'), '', 'repeat hovers reuse the in-memory report baseline');
  client.notify('textDocument/didOpen', {
    textDocument: { uri: fileUri(workspace, 'other.ts'), languageId: 'typescript', version: 1, text: '' },
  });
  client.notify('workspace/didChangeConfiguration', {
    settings: { loadwise: { cli: workspace.cli, severity: 'hint' } },
  });
  await until(
    () =>
      client.diagnostics.get(uri)?.every((item) => Number(startLine(item)) >= 4) === true &&
      client.diagnostics.get(uri)?.length === 4,
    'rebased dirty diagnostics',
  );
  const selected = client.diagnostics.get(uri)?.find((item) => startLine(item) === 4);
  assert.ok(selected);
  const related = list(record(selected).relatedInformation);
  const firstLocation = record(record(related[0]).location);
  assert.equal(startLine(firstLocation), 6);

  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 3 },
    contentChanges: [{ text: 'entirely();\ndifferent();\n' }],
  });
  client.notify('textDocument/didClose', { textDocument: { uri: fileUri(workspace, 'other.ts') } });
  client.notify('workspace/didChangeConfiguration', {
    settings: { loadwise: { cli: workspace.cli, severity: 'warning' } },
  });
  await until(() => client.diagnostics.get(uri)?.length === 0, 'ambiguous changed block to clear');

  // The next saved report again names the file on disk at its original positions.
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 4 },
    contentChanges: [{ text: ordersText }],
  });
  client.notify('textDocument/didSave', { textDocument: { uri } });
  await until(() => client.diagnostics.get(uri)?.some((item) => startLine(item) === 0) === true, 'saved positions');
  const saved = '// first save\n' + ordersText;
  fs.writeFileSync(path.join(workspace.root, 'orders.ts'), saved);
  client.notify('textDocument/didChange', { textDocument: { uri, version: 5 }, contentChanges: [{ text: saved }] });
  client.notify('textDocument/didSave', { textDocument: { uri } });
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 6 },
    contentChanges: [{ text: '// second edit\n' + saved }],
  });
  assert.ok(await hover(2), 'the older report retains its original baseline across a save before the next scan');
  assert.equal(await hover(1), null);

  const external = '// external 1\n// external 2\n' + saved;
  fs.writeFileSync(path.join(workspace.root, 'orders.ts'), external);
  writeReport(workspace, 'watch.json', [{ ...fixed(4, 'one();', 'ONE();'), message: 'External scan anchor.' }]);
  await until(
    () =>
      client.diagnostics
        .get(uri)
        ?.some((item) => startLine(item) === 2 && String(record(item).message).includes('External scan anchor.')) ===
      true,
    'new external scan maps its own saved positions to the dirty buffer',
  );
  assert.ok(await hover(2));
  client.notify('textDocument/didChange', {
    textDocument: { uri, version: 7 },
    contentChanges: [{ text: external }],
  });
  client.notify('textDocument/didSave', { textDocument: { uri } });
  assert.equal(await hover(2), null, 'a previous dirty range does not describe a different line after a save');
  assert.ok(await hover(3));
});

test('a reviewed edit rechecks the project sources when its server command runs', async (context) => {
  const source = "throw 'failure';";
  const setup = 'export const ready = true;';
  const workspace = createWorkspace(temporaryBase(), 'source-snapshot', {
    'tsconfig.json': '{}',
    'main.ts': source,
    'setup.ts': setup,
  });
  const hash = sourceHash([source, setup]);
  const membership = projectMembership(workspace.root);
  assert.ok(hash && membership);
  writeReport(workspace, 'watch.json', [
    {
      file: 'main.ts',
      line: 1,
      column: 1,
      ruleId: 'throw-non-error',
      message: 'Throw an Error.',
      fix: {
        changes: [{ file: 'main.ts', line: 1, before: source, after: "throw new Error('failure');" }],
        requiresReview: true,
        sourceSnapshot: { files: ['main.ts', 'setup.ts'], hash, membership: { root: '.', hash: membership } },
      },
    },
  ]);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'main.ts');
  await until(() => codes(client.diagnostics.get(uri)).includes('throw-non-error'), 'review diagnostic');
  const action = record(
    (await codeActions(client, uri, 0)).find((item) => record(item).title === 'Apply fix: throw-non-error'),
  );
  assert.equal(action.edit, undefined);
  const argument = record(commandArgument(action));
  const command = { command: 'loadwise.applyFix', arguments: [argument] };
  const lastWarning = () =>
    String(
      record(client.serverRequests.findLast(({ method }) => method === 'window/showMessageRequest')?.params).message,
    );
  const edits = () => client.serverRequests.filter(({ method }) => method === 'workspace/applyEdit').length;

  const added = path.join(workspace.root, 'another-source.ts');
  fs.writeFileSync(added, 'globalThis.Error = TypeError;');
  await client.request('workspace/executeCommand', command);
  assert.match(lastWarning(), /Project sources changed after the scan/);
  assert.equal(edits(), 0);
  fs.unlinkSync(added);

  const snapshot = record(argument.sourceSnapshot);
  const oversized = Array.from({ length: editorSnapshotFileLimit + 1 }, () => path.join(workspace.root, 'setup.ts'));
  await client.request('workspace/executeCommand', {
    ...command,
    arguments: [{ ...argument, sourceSnapshot: { ...snapshot, files: oversized } }],
  });
  assert.match(lastWarning(), /could not read this fix/);
  assert.equal(edits(), 0);

  const savedSetup = path.join(workspace.root, 'setup.ts');
  fs.truncateSync(savedSetup, snapshotByteLimit + 1);
  const offered = record(
    (await codeActions(client, uri, 0)).find((item) => record(item).title === 'Apply fix: throw-non-error'),
  );
  assert.ok(offered.command, 'listing leaves project reads until command invocation');
  await client.request('workspace/executeCommand', command);
  assert.match(lastWarning(), /Project sources changed after the scan/);
  assert.equal(edits(), 0);
  fs.writeFileSync(savedSetup, setup);

  const setupUri = fileUri(workspace, 'setup.ts');
  client.notify('textDocument/didOpen', {
    textDocument: { uri: setupUri, languageId: 'typescript', version: 1, text: setup },
  });
  client.notify('textDocument/didChange', {
    textDocument: { uri: setupUri, version: 2 },
    contentChanges: [{ text: 'globalThis.Error = TypeError;' }],
  });
  await client.request('workspace/executeCommand', command);
  const warning = client.serverRequests.findLast(({ method }) => method === 'window/showMessageRequest');
  assert.match(String(record(warning?.params).message), /Project sources changed after the scan/);
  assert.equal(client.serverRequests.filter(({ method }) => method === 'workspace/applyEdit').length, 0);

  client.notify('textDocument/didChange', {
    textDocument: { uri: setupUri, version: 3 },
    contentChanges: [{ text: setup }],
  });
  await client.request('workspace/executeCommand', command);
  assert.equal(client.serverRequests.filter(({ method }) => method === 'workspace/applyEdit').length, 1);
});

test('a fix creating a file in a missing folder makes the folder, and removes it when the edit is refused', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'shop', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  seedOrders(workspace);
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  await until(() => client.diagnostics.get(uri)?.length === 4, 'diagnostics');
  const createAction = record(
    (await codeActions(client, uri, 1)).find((action) => record(action).title === 'Apply fix: pg-transaction-on-pool'),
  );
  assert.equal(createAction.edit, undefined, 'the command makes the folder first');
  const migrations = path.join(workspace.root, 'migrations');
  let folderExisted = false;
  client.onRequest('workspace/applyEdit', () => {
    folderExisted = fs.existsSync(migrations);
    return { applied: false };
  });
  await client.request('workspace/executeCommand', {
    command: 'loadwise.applyFix',
    arguments: [commandArgument(createAction)],
  });
  assert.equal(folderExisted, true);
  assert.equal(fs.existsSync(migrations), false, 'a refused edit leaves no empty folder behind');
});

test('partial checker output publishes healthy findings and surfaces skipped coverage', async (context) => {
  const workspace = createWorkspace(temporaryBase(), 'partial', { 'tsconfig.json': '{}', 'orders.ts': ordersText });
  seedOrders(workspace);
  const output = path.join(workspace.reports, 'sec-result.json');
  const findings = JSON.parse(fs.readFileSync(path.join(workspace.reports, 'sec.json'), 'utf8'));
  // The security part of a check: a partial report is one the check marks incomplete.
  const result = (code: number, security: string, stderr: string) =>
    fs.writeFileSync(output, JSON.stringify({ code, security, stderr }));
  fs.writeFileSync(
    workspace.cli,
    fakeCliSource(`{
       const result = JSON.parse(require('node:fs').readFileSync(${JSON.stringify(output)}, 'utf8'));
       const fs = require('node:fs'), path = require('node:path');
       const folder = path.join(__dirname, path.basename(process.cwd()));
       const report = (name) => {
         try { return { findings: JSON.parse(fs.readFileSync(path.join(folder, name), 'utf8')) }; } catch { return { findings: [] }; }
       };
       const coverage = result.code === 2 ? ',"_coverage":{"security":{"status":"incomplete","exitCode":2}}' : '';
       const others = { performance: report('watch.json'), reliability: report('rel.json'),
         maintainability: report('maint.json'), accessibility: report('a11y.json') };
       require('node:fs').writeSync(1, JSON.stringify(others).slice(0, -1) + ',"security":' + result.security + coverage + '}');
       require('node:fs').writeSync(2, result.stderr);
       process.exit(result.code);
     }\n`),
  );
  result(2, JSON.stringify({ findings }), 'Skipped a sibling file.');
  const client = await startServer(context, workspace);
  const uri = fileUri(workspace, 'orders.ts');
  const hasFinding = () => codes(client.diagnostics.get(uri)).includes('pg-dynamic-query-text');
  await until(hasFinding, 'findings from healthy files in a partial report');
  await until(() => client.logs().some((line) => line.includes('Skipped a sibling file.')), 'the skipped coverage');

  for (const [code, stdout, message] of [
    [2, '{', 'Malformed partial report.'],
    [2, '{}', 'Partial report lacked findings.'],
    [2, '{"findings":[null]}', 'Partial report contained a malformed finding.'],
    [3, JSON.stringify({ findings }), 'Checker process failed.'],
  ] as const) {
    result(code, stdout, message);
    client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri, type: 2 }] });
    await until(() => client.logs().some((line) => line.includes(message)), message);
    assert.equal(hasFinding(), false);
    result(0, JSON.stringify({ findings }), '');
    client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri, type: 2 }] });
    await until(hasFinding, 'the complete report recovers after ' + message);
  }
});

for (const [file, rule] of [
  ['orders.php', 'php-eloquent-query-in-loop'],
  ['orders.rb', 'ruby-active-record-query-in-loop'],
]) {
  test(file + ' alone schedules performance before an unrelated Python file appears', async (context) => {
    const workspace = createWorkspace(temporaryBase(), 'scripts', { [file]: 'hello\n' });
    writeReport(workspace, 'perf-polyglot.json', [finding(file, rule)]);
    const client = await startServer(context, workspace);
    const current = () => codes(client.diagnostics.get(fileUri(workspace, file)));
    const starts = () => [...runLog(workspace).matchAll(/^(perf|rel|sec) polyglot /gm)].map((match) => match[1]);
    await until(() => current().includes(rule), 'the standalone performance finding', rescanTimeoutMs);
    assert.deepEqual(starts(), ['perf']);
    fs.writeFileSync(path.join(workspace.root, 'empty.py'), 'print(1)\n');
    client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, 'empty.py'), type: 1 }] });
    await until(() => starts().includes('rel'), 'all supported scanners after adding Python', rescanTimeoutMs);
    assert.deepEqual(starts(), ['perf', 'perf', 'sec', 'rel']);
    assert.deepEqual(current(), [rule]);
  });
}

test('a Kotlin-only workspace schedules only the supported standalone reliability scanner', async (context) => {
  const policy = 'loadwise.config.json';
  const workspace = createWorkspace(temporaryBase(), 'scripts', {
    'work.kts': 'runBlocking { delay(1) }\n',
    [policy]: '{"checkers":["rel"]}',
  });
  const rule = 'kotlin-run-blocking-in-suspend';
  writeReport(workspace, 'rel-polyglot.json', [finding('work.kts', rule)]);
  const client = await startServer(context, workspace, {
    initializationOptions: { loadwise: { cli: workspace.cli, useProjectCheckers: true } },
  });
  const hasFinding = () => codes(client.diagnostics.get(fileUri(workspace, 'work.kts'))).includes(rule);
  await until(hasFinding, 'the Kotlin reliability finding');
  assert.deepEqual(
    [...runLog(workspace).matchAll(/^(perf|rel|sec) polyglot /gm)].map((match) => match[1]),
    ['rel'],
  );
  fs.writeFileSync(path.join(workspace.root, policy), '{"checkers":["sec"]}');
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, policy), type: 2 }] });
  await until(() => !hasFinding(), 'the disabled reliability scan clears Kotlin diagnostics');
  assert.equal([...runLog(workspace).matchAll(/^rel polyglot /gm)].length, 1);
  fs.writeFileSync(path.join(workspace.root, policy), '{"checkers":["rel"]}');
  client.notify('workspace/didChangeWatchedFiles', { changes: [{ uri: fileUri(workspace, policy), type: 2 }] });
  await until(hasFinding, 'the re-enabled reliability scan discovers Kotlin again');
});
