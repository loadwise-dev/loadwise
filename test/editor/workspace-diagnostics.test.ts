import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import test from 'node:test';
import { FileChangeType, TextDocumentSyncKind, type Connection } from 'vscode-languageserver/node';
import { serverCapabilities } from '../../lib/editor/server-protocol.js';
import { createDismissals } from '../../lib/editor/dismissals.js';
import { createEditorDocument, readDiskDocument, type EditorDocument } from '../../lib/editor/editor-document.js';
import { createWorkspaceDiagnostics } from '../../lib/editor/workspace-diagnostics.js';
import { createFileChangeHandler } from '../../lib/editor/workspace-changes.js';
import { fileKey } from '../../lib/editor/workspace-paths.js';
import type { FolderState } from '../../lib/editor/language-server.js';
import type { CheckerReport, LoadwiseSettings } from '../../lib/editor/scan-session.js';
import { tempProject } from '../shared/temp-project.js';

const settings: LoadwiseSettings = {
  enabled: true,
  project: '',
  cli: '',
  severity: 'default',
  codeLens: true,
  useProjectCheckers: false,
};

function report(source: string, file: string, line = 1): CheckerReport {
  return { source, findings: [{ ruleId: 'await-in-loop', message: 'Sequential await.', file, line, column: 1 }] };
}

function workspaceFixture(
  root: string,
  logError: (message: string) => void = assert.fail,
  sendDiagnostics: Connection['sendDiagnostics'] = async () => {},
) {
  const reports = new Map<string, CheckerReport>();
  const folder: FolderState = {
    root,
    uri: pathToFileURL(root).href,
    name: 'fixture',
    entries: [],
    folderSettings: {},
    dismissals: createDismissals(root, { onProblem: assert.fail }),
    session: {
      schedule() {},
      scanNow: async () => true,
      reports: () => reports.values(),
      isScanning: () => false,
      hasInputDirectory: () => false,
      dispose() {},
    },
  };
  const reads: string[] = [];
  const openFiles = new Map<string, EditorDocument>();
  const openUris = new Map<string, string>();
  const workspace = createWorkspaceDiagnostics({
    logError,
    connection: {
      sendDiagnostics,
      sendRequest: () => Promise.reject(new Error('The fixture client has no refresh support.')),
      languages: { inlayHint: { refresh: async () => {} } },
    },
    folders: new Map([[fileKey(root), folder]]),
    capabilities: () => ({}),
    settingsFor: () => settings,
    documentFor(filename) {
      reads.push(path.basename(filename));
      return openFiles.get(fileKey(filename)) ?? readDiskDocument(filename);
    },
    uriFor: (filename) => openUris.get(fileKey(filename)) ?? pathToFileURL(filename).href,
    openFiles,
  });
  return { folder, reports, reads, openFiles, openUris, workspace };
}

test('the language server advertises incremental document changes', () => {
  const sync = serverCapabilities({}).textDocumentSync;
  assert.ok(typeof sync === 'object');
  assert.equal(sync.change, TextDocumentSyncKind.Incremental);
});

test('an editor report retains the engine occurrence even when only one matching line is visible', (context) => {
  const root = tempProject(context, { 'repeat.ts': 'run();\nrun();' });
  const { folder, reports, workspace } = workspaceFixture(root);
  const checker = report('loadwise perf', 'repeat.ts', 2);
  const dismissalOccurrence = '2/2#' + 'a'.repeat(64);
  Object.assign(checker.findings[0], { dismissalOccurrence });
  reports.set('first', checker);
  workspace.republish(folder);
  assert.equal(folder.entries[0].anchor.dismissal.occurrence, dismissalOccurrence);
});

test('republishing settings reuses nested stores while an external reload discovers new dismissals', (context) => {
  const root = tempProject(context, { 'src/repeat.ts': 'run();' });
  const { folder, reports, workspace } = workspaceFixture(root);
  reports.set('first', report('loadwise perf', 'src/repeat.ts'));
  workspace.republish(folder);
  const nested = [...workspace.dismissalStores()][1].store;
  workspace.republishAll();
  assert.equal([...workspace.dismissalStores()][1].store, nested);
  assert.equal(folder.entries.length, 1);
  const directory = path.join(root, 'src', '.loadwise');
  fs.mkdirSync(directory);
  fs.writeFileSync(
    path.join(directory, 'dismissed.json'),
    JSON.stringify([{ file: 'repeat.ts', ruleId: 'await-in-loop' }]),
  );
  assert.equal(workspace.dismissalStoreFor(path.join(directory, 'dismissed.json')), nested);
  workspace.republishAll({ reloadNestedStores: true });
  assert.equal(folder.entries.length, 0);
});

test('dismissal notifications debounce across batches and reload before publishing', async (context) => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const root = tempProject(context, { '.loadwise/dismissed.json': '[]' });
  const { folder, workspace } = workspaceFixture(root);
  const published = Promise.withResolvers<void>();
  const reads = context.mock.method(folder.dismissals, 'reloadAsync');
  const { filesChanged, flushDismissals } = createFileChangeHandler({
    foldersFor: () => [folder],
    settingsFor: () => settings,
    inheritedPolicyWatches: new Map(),
    dismissalStoreFor: workspace.dismissalStoreFor,
    republishAll: published.resolve,
  });
  const filename = path.join(root, '.loadwise', 'dismissed.json');
  filesChanged([
    { filename, type: FileChangeType.Created },
    { filename, type: FileChangeType.Changed },
  ]);
  filesChanged([{ filename, type: FileChangeType.Changed }]);
  fs.writeFileSync(filename, JSON.stringify([{ file: 'repeat.ts', ruleId: 'await-in-loop' }]));
  assert.equal(reads.mock.callCount(), 0);
  context.mock.timers.runAll();
  await published.promise;
  assert.equal(reads.mock.callCount(), 1);
  assert.equal(folder.dismissals.entries().length, 1);
  fs.unlinkSync(filename);
  filesChanged([{ filename, type: FileChangeType.Deleted }]);
  flushDismissals();
  assert.equal(folder.dismissals.entries().length, 0);
  context.mock.timers.runAll();
  assert.equal(reads.mock.callCount(), 1);
});

test('an explicit dismissal reload takes precedence over a watcher read already in flight', async (context) => {
  const root = tempProject(context, { '.loadwise/dismissed.json': '[]' });
  const { folder } = workspaceFixture(root);
  const filename = path.join(root, '.loadwise', 'dismissed.json');
  const stale = await fs.promises.open(filename, 'r');
  const resumed = Promise.withResolvers<void>();
  context.mock.method(fs.promises, 'open', async () => {
    await resumed.promise;
    return stale;
  });
  const pending = folder.dismissals.reloadAsync(new AbortController().signal);
  fs.renameSync(filename, filename + '.previous');
  fs.writeFileSync(filename, JSON.stringify([{ file: 'new.ts', ruleId: 'await-in-loop' }]));
  folder.dismissals.reload();
  resumed.resolve();
  await pending;
  assert.equal(folder.dismissals.entries().length, 1);
});

test('a missing syntax helper leaves repeated diagnostics visible on each republish path', (context) => {
  const root = tempProject(context, { 'repeat.ts': 'run();\nrun();' });
  const original = process.env.LOADWISE_ENGINE_BINARY;
  process.env.LOADWISE_ENGINE_BINARY = path.join(root, 'missing');
  context.after(() => {
    if (original === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = original;
  });
  const errors: string[] = [];
  const { folder, reports, workspace } = workspaceFixture(root, (message) => errors.push(message));
  const repeated = [...report('', 'repeat.ts', 1).findings, ...report('', 'repeat.ts', 2).findings];
  reports.set('first', {
    source: 'loadwise perf',
    findings: repeated.map((finding, index) => ({
      ...finding,
      dismissalOccurrence: index + 1 + '/2#' + 'a'.repeat(64),
    })),
  });
  workspace.republish(folder);
  assert.deepEqual(errors, [], 'engine occurrences avoid a synchronous scope request');
  reports.set('first', {
    source: 'loadwise perf',
    findings: repeated.map((finding) => ({ ...finding, ruleId: 'pg-transaction-on-pool' })),
  });
  workspace.republish(folder);
  assert.deepEqual(errors, [], 'protected rules never need a dismissal scope');
  assert.equal(folder.entries.length, 2);
  reports.set('first', { source: 'loadwise perf', findings: repeated });
  workspace.republish(folder);
  workspace.republishAll();
  workspace.republishDocument(path.join(root, 'repeat.ts'));
  assert.equal(folder.entries.length, 2);
  assert.notEqual(folder.entries[0].anchor.dismissal.occurrence, folder.entries[1].anchor.dismissal.occurrence);
  assert.match(errors[0], /scope/i);
});

test('repeated diagnostics survive a deeply nested operator chain in the same source', (context) => {
  const terms = 8_000;
  const source = 'const total = ' + 'value + '.repeat(terms) + '1;\nrun();\nrun();';
  const root = tempProject(context, { 'deep.ts': source });
  const { folder, reports, workspace } = workspaceFixture(root);
  reports.set('first', {
    source: 'loadwise perf',
    findings: [...report('', 'deep.ts', 2).findings, ...report('', 'deep.ts', 3).findings],
  });
  workspace.republish(folder);
  assert.equal(folder.entries.length, 2);
  assert.notEqual(folder.entries[0].anchor.dismissal.occurrence, folder.entries[1].anchor.dismissal.occurrence);
});

test('a deleted file loses its diagnostics on close while database findings keep their synthetic site', (context) => {
  const root = tempProject(context, { 'a.ts': 'load();' }, { isolate: false });
  const { folder, reports, openFiles, workspace } = workspaceFixture(root);
  const filename = path.join(root, 'a.ts');
  const uri = pathToFileURL(filename).href;
  reports.set('first', report('loadwise perf', 'a.ts'));
  reports.set('database', {
    source: 'loadwise db',
    findings: [{ target: 'orders', ruleId: 'index', message: 'Missing index.' }],
  });
  openFiles.set(fileKey(filename), createEditorDocument(filename, 'load();', { version: 1 }));
  fs.unlinkSync(filename);
  workspace.republish(folder);
  assert.equal(workspace.entriesFor(uri).length, 1);
  openFiles.delete(fileKey(filename));
  workspace.republishDocument(filename);
  assert.deepEqual(workspace.entriesFor(uri), []);
  assert.deepEqual(
    folder.entries.map(({ filename }) => filename),
    [path.join(root, 'package.json')],
  );
});

test('a new report from one checker rebuilds only that report', (context) => {
  const root = tempProject(context, { 'a.ts': 'one();\n', 'b.ts': 'two();\n' });
  const { folder, reports, reads, workspace } = workspaceFixture(root);
  reports.set('first', report('loadwise perf', 'a.ts'));
  reports.set('second', report('loadwise maint', 'b.ts'));
  workspace.republish(folder);
  assert.deepEqual(reads.sort(), ['a.ts', 'b.ts']);

  reads.length = 0;
  const cached = reports.get('first');
  assert.ok(cached);
  const original = cached.findings;
  Object.defineProperty(cached, 'findings', {
    configurable: true,
    get: () => assert.fail('no open buffers changed, so the cached report should not be traversed'),
  });
  reports.set('second', report('loadwise maint', 'b.ts'));
  workspace.republish(folder);
  Object.defineProperty(cached, 'findings', { value: original });
  assert.deepEqual(reads, ['b.ts']);
  assert.deepEqual(
    folder.entries.map(({ filename }) => path.basename(filename)),
    ['a.ts', 'b.ts'],
  );

  reports.delete('first');
  workspace.republish(folder);
  assert.deepEqual(
    folder.entries.map(({ filename }) => path.basename(filename)),
    ['b.ts'],
  );

  reads.length = 0;
  workspace.republishAll();
  assert.deepEqual(reads, ['b.ts']);
});

test('a new report also rebuilds the other reports in open files, whose buffers may have changed', (context) => {
  const root = tempProject(context, { 'a.ts': 'one();\n', 'b.ts': 'two();\n', 'c.ts': 'three();\n' });
  const { folder, reports, reads, openFiles, workspace } = workspaceFixture(root);
  reports.set('first', {
    source: 'loadwise perf',
    findings: [...report('', 'a.ts').findings, ...report('', 'c.ts').findings],
  });
  reports.set('second', report('loadwise maint', 'b.ts'));
  workspace.republish(folder);
  const filename = path.join(root, 'a.ts');
  const uri = pathToFileURL(filename).href;
  assert.equal(workspace.entriesFor(uri)[0].diagnostic.range.start.line, 0);
  openFiles.set(
    fileKey(filename),
    createEditorDocument(filename, '// unsaved\none();\n', { version: 2, isDirty: true }),
  );
  reads.length = 0;
  reports.set('second', report('loadwise maint', 'b.ts'));
  workspace.republish(folder);
  assert.deepEqual(reads.toSorted(), ['a.ts', 'b.ts']);
  assert.equal(folder.entries.length, 3);
  assert.equal(workspace.entriesFor(uri)[0].diagnostic.range.start.line, 1);
});

test('unrelated tabs skip cached findings and related locations still follow their buffers', (context) => {
  const root = tempProject(context, { 'a.ts': 'one();\n', 'b.ts': 'two();\n', 'c.ts': 'three();\n' });
  const { folder, reports, reads, openFiles, workspace } = workspaceFixture(root);
  const first = report('loadwise maint', 'a.ts');
  first.findings[0].related = [{ file: 'b.ts', line: 1, column: 1 }];
  const other = report('loadwise perf', 'c.ts');
  reports.set('first', first);
  reports.set('same file', report('loadwise perf', 'a.ts'));
  reports.set('other', other);
  workspace.republish(folder);
  const original = folder.entries;
  reads.length = 0;
  Object.defineProperty(other, 'findings', {
    get: () => assert.fail('an unrelated file should not traverse a cached report'),
  });
  workspace.republishDocument(path.join(root, 'extra.ts'));
  assert.equal(folder.entries, original);
  assert.deepEqual(reads, []);

  const related = path.join(root, 'b.ts');
  const source = path.join(root, 'a.ts');
  const sourceUri = pathToFileURL(source).href;
  const relatedLine = () =>
    workspace.entriesFor(sourceUri)[0].diagnostic.relatedInformation?.[0].location.range.start.line;
  assert.equal(relatedLine(), 0);
  openFiles.set(fileKey(source), createEditorDocument(source, '// unsaved\none();\n', { version: 1, isDirty: true }));
  openFiles.set(fileKey(related), createEditorDocument(related, '// unsaved\ntwo();\n', { version: 1, isDirty: true }));
  workspace.republishDocument(related);
  assert.equal(relatedLine(), 1);
  assert.deepEqual(
    workspace.entriesFor(sourceUri).map((entry) => entry.diagnostic.range.start.line),
    [1, 1],
    'the client replaces all diagnostics of the source file at once',
  );
  openFiles.delete(fileKey(related));
  workspace.republishDocument(related);
  assert.equal(relatedLine(), 0);
});

test('failed publications and clears retry on the next refresh, then skip identical updates', async (context) => {
  const root = tempProject(context, { 'a.ts': 'one();\n' });
  const attempts: number[] = [];
  const errors: string[] = [];
  const { folder, reports, workspace } = workspaceFixture(
    root,
    (message) => errors.push(message),
    async ({ diagnostics }) => {
      attempts.push(diagnostics.length);
      if (attempts.length % 2) throw new Error('delivery failed');
    },
  );
  async function publishRetryAndRefresh() {
    workspace.republish(folder);
    await Promise.resolve();
    workspace.republish(folder);
    await Promise.resolve();
    workspace.republish(folder);
  }
  reports.set('first', report('loadwise perf', 'a.ts'));
  await publishRetryAndRefresh();
  reports.clear();
  await publishRetryAndRefresh();
  assert.deepEqual(attempts, [1, 1, 0, 0]);
  assert.match(errors[0], /publish diagnostics/);
  assert.match(errors[1], /clear diagnostics/);
});

test('a config error follows the editor URI even when no checker produced a report', (context) => {
  const root = tempProject(context, { 'loadwise.config.json': '{' });
  const published = new Set<string>();
  const { folder, workspace, openUris } = workspaceFixture(root, assert.fail, async ({ uri, diagnostics }) => {
    if (diagnostics.length) published.add(uri);
    else published.delete(uri);
  });
  const file = path.join(root, 'loadwise.config.json');
  const diskUri = pathToFileURL(file).href;
  const editorUri = diskUri.replace('loadwise.config.json', '%6Coadwise.config.json');
  folder.configProblem = { file, message: 'Invalid JSON', line: 1, column: 1 };
  workspace.republish(folder);
  assert.deepEqual([...published], [diskUri]);
  openUris.set(fileKey(file), editorUri);
  workspace.republishDocument(file);
  assert.deepEqual([...published], [editorUri]);
  openUris.clear();
  workspace.republishDocument(file);
  assert.deepEqual([...published], [diskUri]);
});

test('requests read only the diagnostics of their own file', (context) => {
  const root = tempProject(context, { 'a.ts': 'one();\n', 'b.ts': 'two();\n' });
  const { folder, reports, workspace } = workspaceFixture(root);
  reports.set('first', report('loadwise perf', 'a.ts'));
  reports.set('second', report('loadwise maint', 'b.ts'));
  workspace.republish(folder);
  const entries = folder.entries;
  folder.entries = new Proxy(entries, {
    get: () => assert.fail('a file request accessed the folder-wide diagnostics'),
  });
  const found = workspace.entriesFor(pathToFileURL(path.join(root, 'a.ts')).href);
  folder.entries = entries;
  assert.deepEqual(
    found.map(({ diagnostic }) => diagnostic.source),
    ['loadwise perf'],
  );

  fs.writeFileSync(path.join(root, 'a.ts'), 'changed();\n');
  workspace.republishDocument(path.join(root, 'a.ts'));
  assert.deepEqual(
    workspace.entriesFor(pathToFileURL(path.join(root, 'b.ts')).href).map(({ diagnostic }) => diagnostic.source),
    ['loadwise maint'],
  );
});
