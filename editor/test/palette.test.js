import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { register } from 'node:module';
import test from 'node:test';

const manifest = JSON.parse(await readFile(new URL('../package.json', import.meta.url), 'utf8'));
const mocks = new Map([
  [
    'vscode',
    'export const { CancellationTokenSource, commands, comments, languages, workspace, window } = globalThis.loadwisePaletteMocks;',
  ],
  ['vscode-languageclient/node', 'export default globalThis.loadwisePaletteMocks.languageClient;'],
]);
register(
  'data:text/javascript,' +
    encodeURIComponent(`
      const mocks = new Map(${JSON.stringify([...mocks])});
      export function resolve(specifier, context, nextResolve) {
        const mock = mocks.get(specifier);
        if (mock) return { url: 'data:text/javascript,' + encodeURIComponent(mock), shortCircuit: true };
        return nextResolve(specifier, context);
      }
    `),
  import.meta.url,
);

test('palette commands start a trusted workspace client and invoke the existing LSP commands', async (context) => {
  const callbacks = new Map();
  const requests = [];
  const messages = [];
  const disposable = { dispose() {} };
  const workspace = {
    workspaceFolders: [{ uri: { scheme: 'file' } }],
    isTrusted: false,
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
      visibleTextEditors: [],
    },
    languageClient: {
      TransportKind: { stdio: 0 },
      LanguageClient: class {
        async start() {}
        async stop() {}
        onNotification() {}
        async sendRequest(method, params) {
          requests.push([method, params]);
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

  workspace.isTrusted = true;
  await callbacks.get(commands[0])();
  await callbacks.get(commands[1])();
  assert.deepEqual(requests, [
    ['workspace/executeCommand', { command: 'loadwise.scan' }],
    ['workspace/executeCommand', { command: 'loadwise.showDismissed' }],
  ]);
});
