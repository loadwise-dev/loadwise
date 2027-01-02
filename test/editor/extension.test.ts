import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { packageManifest, packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';
import { registerTestHooks } from '../shared/register-test-hooks.js';

interface MockState {
  isTrusted: boolean;
  workspaceFolders: Array<{ uri: { scheme: string; fsPath: string } }>;
  folderListeners: Array<() => void>;
  trustListeners: Array<() => void>;
  openListeners: Array<(document: { uri: { scheme: string; fsPath: string } }) => void>;
  createListeners: Array<(filename: string) => void>;
  configurationListeners: Array<
    (event: { affectsConfiguration: (section: string, scope: { scheme: string; fsPath: string }) => boolean }) => void
  >;
  filesByFolder: Map<string, string[]>;
  checkedFolders: string[];
  warnings: string[];
  errors: string[];
  project?: string;
  recommendationBoxes: boolean;
  visibleTextEditors: unknown[];
  failRecommendations: boolean;
  inlayHintRefreshes: number;
  clientOptions: Array<{
    middleware: {
      workspace: {
        configuration: (params: unknown, token: unknown, next: () => unknown) => Promise<unknown[]>;
      };
      provideInlayHints: (document: unknown, range: unknown, token: unknown, next: () => unknown) => unknown;
    };
  }>;
  beforeFind: () => Promise<void>;
  commands: Map<string, () => Promise<void>>;
  editorCommands: unknown[][];
  editorSubscriptions: Set<{ dispose(): void }>;
  requests: Array<{ method: string; params: unknown }>;
  startCalls: number;
  stopCalls: number;
  nextStart: () => Promise<void>;
}

const stateKey = Symbol.for('loadwise.test.vscodeMockState');
const state: MockState = {
  isTrusted: true,
  workspaceFolders: [],
  folderListeners: [],
  trustListeners: [],
  openListeners: [],
  createListeners: [],
  configurationListeners: [],
  filesByFolder: new Map(),
  checkedFolders: [],
  warnings: [],
  errors: [],
  recommendationBoxes: true,
  visibleTextEditors: [],
  failRecommendations: false,
  inlayHintRefreshes: 0,
  clientOptions: [],
  beforeFind: async () => {},
  commands: new Map(),
  editorCommands: [],
  editorSubscriptions: new Set(),
  requests: [],
  startCalls: 0,
  stopCalls: 0,
  nextStart: async () => {},
};
Reflect.set(globalThis, stateKey, state);

async function loadExtension() {
  await registerTestHooks('./extension-mock-hooks.js', import.meta.url);
  const extUrl = pathToFileURL(packagePath('editor/extension.js')).href;
  const extension: {
    activate: (context: {
      asAbsolutePath: (p: string) => string;
      subscriptions: unknown[];
    }) => Promise<void> | undefined;
    deactivate: () => Promise<void>;
  } = await import(extUrl);
  return extension;
}

function reset() {
  state.isTrusted = true;
  state.workspaceFolders = [];
  state.folderListeners = [];
  state.trustListeners = [];
  state.openListeners = [];
  state.createListeners = [];
  state.configurationListeners = [];
  state.filesByFolder = new Map([['/repo', ['src/app.ts']]]);
  state.checkedFolders = [];
  state.warnings = [];
  state.errors = [];
  state.project = undefined;
  state.recommendationBoxes = true;
  state.visibleTextEditors = [];
  state.failRecommendations = false;
  state.inlayHintRefreshes = 0;
  state.clientOptions = [];
  state.beforeFind = async () => {};
  state.commands.clear();
  state.editorCommands = [];
  state.editorSubscriptions.clear();
  state.requests = [];
  state.startCalls = 0;
  state.stopCalls = 0;
  state.nextStart = async () => {};
}

test('extension retries startup after initial rejection, deduplicates pending starts, and cleans up on deactivate', async () => {
  const mod = await loadExtension();

  // Empty workspace does not start; granting trust or adding a folder later does.
  reset();
  const subscriptions: Array<{ dispose(): void }> = [];
  const ctx = { asAbsolutePath: (p: string) => p, subscriptions };
  await mod.activate(ctx);
  assert.equal(state.startCalls, 0);

  // First start rejects, second succeeds on workspace/trust event.
  let attempt = 0;
  state.nextStart = async () => {
    attempt += 1;
    if (attempt === 1) throw new Error('boom');
  };
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/repo' } }];
  for (const listener of state.folderListeners) listener();
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.equal(state.startCalls, 1);

  for (const listener of state.trustListeners) listener();
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.equal(state.startCalls, 2);
  assert.deepEqual(state.errors, [], 'retries after the activation attempt stay silent');

  assert.deepEqual(
    [...state.commands.keys()],
    ['loadwise.acceptTabAutofix', 'loadwise.rescanWorkspace', 'loadwise.manageDismissed'],
  );
  for (const run of state.commands.values()) await run();
  // The Tab context key is only sent when it changes, and nothing has set it yet.
  assert.deepEqual(state.editorCommands, [['tab']]);
  assert.deepEqual(state.requests, [
    { method: 'workspace/didChangeConfiguration', params: { settings: null } },
    { method: 'workspace/executeCommand', params: { command: 'loadwise.scan' } },
    { method: 'workspace/executeCommand', params: { command: 'loadwise.showDismissed' } },
  ]);
  assert.equal(state.startCalls, 2);

  // The failed first candidate is stopped too, so a restarting client cannot leak.
  await mod.deactivate();
  assert.equal(state.stopCalls, 2);
  assert.equal(state.editorSubscriptions.size, 9);
  for (const subscription of subscriptions) subscription.dispose();
  assert.equal(state.commands.size, 0);
  assert.equal(state.editorSubscriptions.size, 0);
  assert.deepEqual(state.editorCommands, [['tab']], 'the Tab context key was never set, so nothing resets it');

  // Pending start deduplicates concurrent folder/trust triggers and stops cleanly if deactivated mid-flight.
  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/repo' } }];
  let releasePending: () => void = () => {};
  state.nextStart = () =>
    new Promise<void>((resolve) => {
      releasePending = resolve;
    });
  const pendingActivate = mod.activate({ asAbsolutePath: (p: string) => p, subscriptions: [] });
  for (const listener of state.folderListeners) listener();
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.equal(state.startCalls, 1);
  const deactivating = mod.deactivate();
  releasePending();
  await pendingActivate;
  await deactivating;
  // Stopped once by deactivate() and again when startup finishes after deactivation.
  assert.equal(state.stopCalls, 2);

  // A rejected first start must not reject activation, so the host keeps deactivate() ownership.
  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/repo' } }];
  state.nextStart = async () => {
    throw new Error('boom');
  };
  const originalConsoleError = console.error;
  console.error = () => {};
  try {
    await assert.doesNotReject(async () => mod.activate({ asAbsolutePath: (p: string) => p, subscriptions: [] }));
  } finally {
    console.error = originalConsoleError;
  }
  assert.equal(state.startCalls, 1);
  assert.deepEqual(
    state.errors,
    [],
    'the language client reports a failed start, so the extension adds no second popup',
  );
  await mod.deactivate();

  // deactivate() stops a startup that never settles instead of waiting on it.
  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/repo' } }];
  state.nextStart = () => new Promise<void>(() => {});
  void mod.activate({ asAbsolutePath: (p: string) => p, subscriptions: [] });
  await new Promise<void>((resolve) => setImmediate(resolve));
  await mod.deactivate();
  assert.equal(state.stopCalls, 1);
});

test('extension waits for an analyzable workspace and starts once when a supported file is created or opened', async () => {
  const extension = await loadExtension();
  const context = { asAbsolutePath: (file: string) => file, subscriptions: [] };
  const settle = () => new Promise<void>((resolve) => setImmediate(resolve));
  reset();
  const notes = { uri: { scheme: 'file', fsPath: '/notes' } };
  state.workspaceFolders = [notes];
  state.filesByFolder.set('/notes', [
    'README.md',
    'node_modules/example/app.ts',
    'node_modules/example/deployment.yaml',
  ]);
  await extension.activate(context);
  assert.equal(state.startCalls, 0, 'unrelated trusted folder');
  state.filesByFolder.get('/notes')?.push('src/New.TS');
  for (const listener of state.createListeners) listener('/notes/src/New.TS');
  for (const listener of state.openListeners) listener({ uri: { scheme: 'file', fsPath: '/notes/src/New.TS' } });
  await settle();
  assert.equal(state.startCalls, 1, 'overlapping create and open events');
  assert.equal(state.createListeners.length, 0, 'release startup watcher once the client starts');
  await extension.deactivate();

  reset();
  state.workspaceFolders = [notes];
  await extension.activate(context);
  assert.equal(state.startCalls, 0);
  state.filesByFolder.set('/notes', ['component.HTML']);
  for (const listener of state.openListeners) listener({ uri: { scheme: 'file', fsPath: '/notes/component.HTML' } });
  await settle();
  assert.equal(state.startCalls, 1, 'supported file opened without a creation notification');
  await extension.deactivate();
});

test('startup coalesces creates and discovers a populated folder from a directory-only event', async (context) => {
  const extension = await loadExtension();
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const settle = async () => {
    context.mock.timers.tick(1000);
    await new Promise<void>((resolve) => setImmediate(resolve));
  };
  for (const [event, file] of [
    ['src', 'src/vendor/main.js'],
    ['index.js', 'index.js'],
  ]) {
    reset();
    state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/notes' } }];
    await extension.activate({ asAbsolutePath: (file) => file, subscriptions: [] });
    const create = state.createListeners[0];
    assert.ok(create);
    for (const ignored of ['/notes/dist', '/notes/src/node_modules/lib', '/other/index.js']) create(ignored);
    await settle();
    assert.equal(state.checkedFolders.length, 1, 'ignored paths do not trigger discovery');
    for (let i = 0; i < 20; i++) create('/notes/documents-' + i);
    await settle();
    assert.equal(state.checkedFolders.length, 2, 'one search for the burst of new directories');
    state.filesByFolder.set('/notes', [file]);
    create('/notes/' + event);
    await settle();
    assert.equal(state.startCalls, 1, event);
    assert.equal(state.createListeners.length, 0);
    for (const listener of state.configurationListeners) {
      listener({ affectsConfiguration: (key) => key === 'loadwise.enabled' });
    }
    await settle();
    assert.equal(state.startCalls, 1, 'the running client handles enabling scans');
    await extension.deactivate();
  }
});

test('directory discovery respects nested roots and drops queued creates after deactivation', async (context) => {
  const extension = await loadExtension();
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const nested = '/notes/node_modules/package';
  for (const dispose of [true, false]) {
    reset();
    state.workspaceFolders = ['/notes', nested].map((fsPath) => ({ uri: { scheme: 'file', fsPath } }));
    await extension.activate({ asAbsolutePath: (file) => file, subscriptions: [] });
    const create = state.createListeners[0];
    assert.ok(create);
    state.filesByFolder.set(nested, ['src/main.ts']);
    create(nested + '/src');
    if (dispose) await extension.deactivate();
    context.mock.timers.tick(1000);
    await new Promise<void>((resolve) => setImmediate(resolve));
    assert.equal(state.startCalls, dispose ? 0 : 1);
    if (!dispose) await extension.deactivate();
  }
});

test('extension finds unopened inputs in other local roots and defers probing until workspace trust', async () => {
  const extension = await loadExtension();
  reset();
  state.workspaceFolders = [
    { uri: { scheme: 'vscode-remote', fsPath: '/remote' } },
    { uri: { scheme: 'file', fsPath: '/notes' } },
    { uri: { scheme: 'file', fsPath: '/infra' } },
  ];
  state.filesByFolder.set('/remote', ['server.ts']);
  state.filesByFolder.set('/notes', ['guide.md']);
  state.filesByFolder.set('/infra', ['configs/docker-compose.dev.yml']);
  state.isTrusted = false;
  await extension.activate({ asAbsolutePath: (file) => file, subscriptions: [] });
  assert.deepEqual(state.checkedFolders, []);
  assert.equal(state.startCalls, 0, 'untrusted workspace');
  state.isTrusted = true;
  for (const listener of state.trustListeners) listener();
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.deepEqual(state.checkedFolders, ['/notes', '/infra']);
  assert.equal(state.startCalls, 1, 'unopened project in the second local folder');
  await extension.deactivate();
});

test('extension starts for standalone markup, Kubernetes and polyglot inputs', async () => {
  const extension = await loadExtension();
  for (const file of [
    'k8s/deployment.yaml',
    'page.astro',
    'view.html.jinja',
    'view.htm.j2',
    'view.html.jinja2',
    'orders.php',
    'orders.rb',
  ]) {
    reset();
    state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/cluster' } }];
    state.filesByFolder.set('/cluster', ['README.md', file]);
    await extension.activate({ asAbsolutePath: (file) => file, subscriptions: [] });
    assert.equal(state.startCalls, 1, file);
    await extension.deactivate();
  }
});

test('a dormant extension starts when its local workspace gains a custom project setting', async () => {
  const extension = await loadExtension();
  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/notes' } }];
  await extension.activate({ asAbsolutePath: (file) => file, subscriptions: [] });
  const changed = async (section: string, root: string) => {
    for (const listener of state.configurationListeners) {
      listener({ affectsConfiguration: (key, scope) => key === section && scope.fsPath === root });
    }
    await new Promise<void>((resolve) => setImmediate(resolve));
  };
  state.project = 'config/custom.json';
  await changed('loadwise.enabled', '/notes');
  await changed('loadwise.project', '/other-workspace');
  assert.equal(state.startCalls, 0);
  state.project = '';
  await changed('loadwise.project', '/notes');
  assert.equal(state.startCalls, 0, 'removing the project remains dormant');
  state.project = 'config/custom.json';
  await changed('loadwise.project', '/notes');
  assert.equal(state.startCalls, 1, 'setting a project triggers startup without a file event');
  await extension.deactivate();
});

test('a failed server start is retried by a trust change but not by every opened document', async () => {
  const extension = await loadExtension();
  const settle = () => new Promise<void>((resolve) => setImmediate(resolve));
  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/repo' } }];
  state.nextStart = async () => {
    throw new Error('boom');
  };
  const originalConsoleError = console.error;
  console.error = () => {};
  try {
    await extension.activate({ asAbsolutePath: (file) => file, subscriptions: [] });
  } finally {
    console.error = originalConsoleError;
  }
  assert.equal(state.startCalls, 1);
  for (const listener of state.openListeners) listener({ uri: { scheme: 'file', fsPath: '/repo/src/app.ts' } });
  for (const listener of state.createListeners) listener('/repo/src/app.ts');
  await settle();
  assert.equal(state.startCalls, 1, 'opening or creating a file does not retry a failed start');
  for (const section of ['loadwise.cli', 'loadwise.enabled']) {
    for (const listener of state.configurationListeners) {
      listener({ affectsConfiguration: (key, scope) => key === section && scope.fsPath === '/repo' });
    }
    await settle();
  }
  assert.equal(state.startCalls, 3, 'CLI and enabled changes each retry a failed start');
  state.nextStart = async () => {};
  for (const listener of state.trustListeners) listener();
  await settle();
  assert.equal(state.startCalls, 4);
  await extension.deactivate();
});

test('a failed workspace search reports a single warning and a later event can recover', async () => {
  const extension = await loadExtension();
  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/repo' } }];
  state.beforeFind = async () => {
    throw new Error('file search unavailable');
  };
  await extension.activate({ asAbsolutePath: (file) => file, subscriptions: [] });
  assert.equal(state.startCalls, 0);
  assert.equal(state.warnings.length, 1);
  assert.match(state.warnings[0], /Loadwise: Rescan Workspace/);
  const folderChanged = async () => {
    for (const listener of state.folderListeners) listener();
    await new Promise<void>((resolve) => setImmediate(resolve));
  };
  await folderChanged();
  assert.equal(state.startCalls, 0);
  assert.equal(state.warnings.length, 1, 'repeated failures do not repeat the warning');
  state.beforeFind = async () => {};
  await folderChanged();
  assert.equal(state.startCalls, 1);
  await extension.deactivate();
});

test('a failed root search does not block a supported local root', async () => {
  const extension = await loadExtension();
  reset();
  state.workspaceFolders = [
    { uri: { scheme: 'file', fsPath: '/unavailable' } },
    { uri: { scheme: 'file', fsPath: '/repo' } },
  ];
  state.beforeFind = async () => {
    if (state.checkedFolders.at(-1) === '/unavailable') throw new Error('file search unavailable');
  };
  await extension.activate({ asAbsolutePath: (file) => file, subscriptions: [] });
  assert.deepEqual(state.checkedFolders, ['/unavailable', '/repo']);
  assert.equal(state.startCalls, 1);
  assert.deepEqual(state.warnings, []);
  await extension.deactivate();
});

test('extension cancelling discovery does not start a client, and manual commands keep their trusted-workspace behavior', async () => {
  const extension = await loadExtension();
  const context = { asAbsolutePath: (file: string) => file, subscriptions: [] };
  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/repo' } }];
  let release = () => {};
  state.beforeFind = () =>
    new Promise<void>((resolve) => {
      release = resolve;
    });
  const activation = extension.activate(context);
  await extension.deactivate();
  release();
  await activation;
  assert.equal(state.startCalls, 0);

  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/notes' } }];
  await extension.activate(context);
  assert.equal(state.startCalls, 0);
  const rescan = state.commands.get('loadwise.rescanWorkspace');
  assert.ok(rescan);
  await rescan();
  assert.equal(state.startCalls, 1);
  // The settings are read again first, so a project CLI installed or removed since startup is picked up.
  assert.deepEqual(state.requests, [
    { method: 'workspace/didChangeConfiguration', params: { settings: null } },
    { method: 'workspace/executeCommand', params: { command: 'loadwise.scan' } },
  ]);
  await extension.deactivate();
});

test('the inlay hint middleware stays silent while recommendation boxes are on and otherwise passes through', async () => {
  const mod = await loadExtension();
  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/repo' } }];
  const subscriptions: Array<{ dispose(): void }> = [];
  await mod.activate({ asAbsolutePath: (p: string) => p, subscriptions });
  const [options] = state.clientOptions;
  const document = { uri: { scheme: 'file', fsPath: '/repo/src/app.ts' } };
  const hints = [{ label: 'Manual' }];
  const provide = () => options.middleware.provideInlayHints(document, {}, {}, () => hints);
  assert.deepEqual(provide(), []);
  state.recommendationBoxes = false;
  assert.equal(provide(), hints);
  await mod.deactivate();
});

test('a document whose recommendation boxes fail to load asks the editor for its inlay hints again', async (context) => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const mod = await loadExtension();
  reset();
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: '/repo' } }];
  state.failRecommendations = true;
  const uri = { scheme: 'file', fsPath: '/repo/src/app.ts', toString: () => 'file:///repo/src/app.ts' };
  state.visibleTextEditors = [{ document: { uri, languageId: 'typescript' } }];
  await mod.activate({ asAbsolutePath: (p: string) => p, subscriptions: [] });
  context.mock.timers.tick(400);
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.equal(state.inlayHintRefreshes, 1);
  await mod.deactivate();
});

test('only a CLI the extension found in the project is marked as one the server may replace', async (context) => {
  const mod = await loadExtension();
  reset();
  const root = fs.realpathSync.native(tempProject(context, { '.git/HEAD': '' }));
  const install = path.join(root, 'node_modules', 'loadwise');
  fs.mkdirSync(install, { recursive: true });
  const manifest = { name: 'loadwise', version: packageManifest.version, bin: { loadwise: 'cli.js' } };
  fs.writeFileSync(path.join(install, 'package.json'), JSON.stringify(manifest));
  fs.writeFileSync(path.join(install, 'cli.js'), '');
  state.workspaceFolders = [{ uri: { scheme: 'file', fsPath: root } }];
  state.filesByFolder.set(root, ['src/app.ts']);
  await mod.activate({ asAbsolutePath: (p: string) => p, subscriptions: [] });
  const [{ middleware }] = state.clientOptions;
  const params = { items: [{ section: 'loadwise', scopeUri: pathToFileURL(root).href }] };
  const settingsWith = async (cli: string) =>
    (await middleware.workspace.configuration(params, {}, () => [{ cli }]))[0];
  assert.deepEqual(await settingsWith(''), { cli: path.join(install, 'cli.js'), cliFromProject: true });
  assert.deepEqual(await settingsWith('/chosen/cli.js'), { cli: '/chosen/cli.js' });
  fs.rmSync(install, { recursive: true });
  assert.deepEqual(await settingsWith(''), { cli: '' });
  await mod.deactivate();
});
