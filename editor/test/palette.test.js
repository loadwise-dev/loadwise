import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { registerHooks } from 'node:module';
import test from 'node:test';

const manifest = JSON.parse(await readFile(new URL('../package.json', import.meta.url), 'utf8'));
const mocks = new Map([
  [
    'vscode',
    'export const { CancellationTokenSource, commands, comments, languages, workspace, window } = globalThis.loadwisePaletteMocks;',
  ],
  ['vscode-languageclient/node', 'export default globalThis.loadwisePaletteMocks.languageClient;'],
]);

test('palette commands start a trusted workspace client and invoke the existing LSP commands', async (context) => {
  const hooks = registerHooks({
    resolve(specifier, options, nextResolve) {
      const mock = mocks.get(specifier);
      if (mock) return { url: 'data:text/javascript,' + encodeURIComponent(mock), shortCircuit: true };
      return nextResolve(specifier, options);
    },
  });
  context.after(() => hooks.deregister());
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const refreshDelayMilliseconds = 400;
  const uri = { scheme: 'file', toString: () => 'file:///repo/app.ts' };
  const disabledUri = { scheme: 'file', toString: () => 'file:///disabled/app.ts' };
  const folderSettings = new Map([[disabledUri, { enabled: false }]]);
  let provideInlayHints;
  const callbacks = new Map();
  const requests = [];
  const messages = [];
  const notifications = [];
  const disposable = { dispose() {} };
  const workspace = {
    workspaceFolders: [{ uri: { scheme: 'file' } }, { uri: { scheme: 'file' } }],
    isTrusted: false,
    getConfiguration: (_section, resource) => ({
      get: (name, fallback) => folderSettings.get(resource)?.[name] ?? fallback,
    }),
    createFileSystemWatcher: () => ({ ...disposable, onDidCreate: () => disposable }),
    onDidChangeWorkspaceFolders: () => disposable,
    onDidChangeConfiguration: () => disposable,
    onDidGrantWorkspaceTrust: () => disposable,
    onDidOpenTextDocument: () => disposable,
    onDidChangeTextDocument: () => disposable,
    onDidSaveTextDocument: () => disposable,
  };
  globalThis.loadwisePaletteMocks = {
    CancellationTokenSource: class {
      token = { isCancellationRequested: false };
      cancel() {
        this.token.isCancellationRequested = true;
      }
      dispose() {}
    },
    languages: { onDidChangeDiagnostics: () => disposable },
    comments: { createCommentController: () => disposable },
    commands: {
      executeCommand: async () => {},
      registerCommand(command, callback) {
        callbacks.set(command, callback);
        return disposable;
      },
    },
    workspace,
    window: {
      showInformationMessage: (message) => messages.push(message),
      onDidChangeActiveTextEditor: () => disposable,
      onDidChangeTextEditorSelection: () => disposable,
      onDidChangeVisibleTextEditors: () => disposable,
      visibleTextEditors: [uri, disabledUri].map((resource) => ({
        document: { uri: resource, languageId: 'typescript' },
      })),
    },
    languageClient: {
      TransportKind: { stdio: 0 },
      LanguageClient: class {
        constructor(_id, _name, _server, options) {
          provideInlayHints = options.middleware.provideInlayHints;
        }
        async start() {}
        async stop() {}
        onNotification() {}
        async sendNotification(method) {
          notifications.push(method);
        }
        async sendRequest(method, params) {
          requests.push([method, params]);
          if (method === 'loadwise/recommendations') return [];
        }
      },
    },
  };
  const extension = await import('../extension.js');
  context.after(async () => {
    await extension.deactivate();
    delete globalThis.loadwisePaletteMocks;
  });
  await extension.activate({ subscriptions: [], asAbsolutePath: (relative) => relative });
  const commands = manifest.contributes.commands.map(({ command }) => command);
  assert.deepEqual(commands, ['loadwise.rescanWorkspace', 'loadwise.manageDismissed']);
  assert.deepEqual([...callbacks.keys()], ['loadwise.acceptTabAutofix', ...commands]);
  await callbacks.get(commands[0])();
  assert.equal(requests.length, 0);
  assert.match(messages[0], /trusted local workspace/i);

  // The document was already visible long before the client started. No new editor event is required.
  context.mock.timers.tick(refreshDelayMilliseconds);
  await new Promise((resolve) => setImmediate(resolve));
  workspace.isTrusted = true;
  await callbacks.get(commands[0])();
  await callbacks.get(commands[1])();
  // Only a rescan has the server read the settings, and so choose the project CLI, again.
  assert.deepEqual(notifications, ['workspace/didChangeConfiguration']);
  assert.deepEqual(requests, [
    ['workspace/executeCommand', { command: 'loadwise.scan' }],
    ['workspace/executeCommand', { command: 'loadwise.showDismissed' }],
  ]);
  context.mock.timers.tick(refreshDelayMilliseconds);
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(requests.slice(commands.length), [
    ['loadwise/recommendations', { textDocument: { uri: uri.toString() } }],
  ]);

  const hints = [{ label: 'Manual' }];
  const provide = () => provideInlayHints({ uri: disabledUri }, {}, {}, () => hints);
  folderSettings.set(disabledUri, { enabled: false, recommendationBoxes: false });
  assert.deepEqual(provide(), []);
  folderSettings.set(disabledUri, { inlineRecommendations: false });
  assert.deepEqual(provide(), []);
  folderSettings.set(disabledUri, { recommendationBoxes: false });
  assert.equal(provide(), hints);
});
