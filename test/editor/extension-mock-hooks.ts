import type { LoadHookSync, ResolveHookSync } from 'node:module';

export const resolve: ResolveHookSync = (specifier, context, nextResolve) => {
  if (specifier === 'vscode' || specifier === 'vscode-languageclient/node') {
    return { shortCircuit: true, url: `mock:${specifier}` };
  }
  return nextResolve(specifier, context);
};

export const load: LoadHookSync = (url, context, nextLoad) => {
  if (url === 'mock:vscode') {
    return {
      shortCircuit: true,
      format: 'module',
      source: `
            import { posix } from 'node:path';
            import { fileURLToPath } from 'node:url';
            const state = globalThis[Symbol.for('loadwise.test.vscodeMockState')];
            function editorEvent(listener) {
              const subscription = { dispose() { state.editorSubscriptions.delete(subscription); } };
              state.editorSubscriptions.add(subscription);
              return subscription;
            }
            export class CancellationTokenSource {
              token = { isCancellationRequested: false };
              cancel() { this.token.isCancellationRequested = true; }
              dispose() {}
            }
            export const Uri = { parse: (value) => ({ scheme: 'file', fsPath: fileURLToPath(value) }) };
            export class RelativePattern {
              constructor(folder, glob) { this.folder = folder; this.glob = glob; }
            }
            export const workspace = {
              get isTrusted() { return state.isTrusted; },
              get workspaceFolders() { return state.workspaceFolders; },
              onDidChangeWorkspaceFolders(fn) { state.folderListeners.push(fn); return { dispose() {} }; },
              onDidGrantWorkspaceTrust(fn) { state.trustListeners.push(fn); return { dispose() {} }; },
              onDidChangeConfiguration(fn) { state.configurationListeners.push(fn); return { dispose() {} }; },
              onDidOpenTextDocument(fn) { state.openListeners.push(fn); return { dispose() {} }; },
              onDidChangeTextDocument: editorEvent,
              onDidSaveTextDocument: editorEvent,
              getWorkspaceFolder(uri) {
                return state.workspaceFolders.filter(({ uri: base }) => base.scheme === uri.scheme &&
                  (uri.fsPath === base.fsPath || uri.fsPath.startsWith(base.fsPath + '/')))
                  .sort((first, second) => second.uri.fsPath.length - first.uri.fsPath.length)[0];
              },
              getConfiguration() {
                return { get(name) { return name === 'recommendationBoxes' ? state.recommendationBoxes : state.project; } };
              },
              async findFiles(pattern, exclude, limit, token) {
                const root = pattern.folder.uri.fsPath;
                state.checkedFolders.push(root);
                await state.beforeFind();
                if (token.isCancellationRequested) return [];
                return (state.filesByFolder.get(root) ?? [])
                  .filter((file) => posix.matchesGlob(file, pattern.glob) && !posix.matchesGlob(file, exclude))
                  .slice(0, limit)
                  .map((file) => ({ scheme: 'file', fsPath: root + '/' + file }));
              },
              createFileSystemWatcher(glob, ignoreCreate, ignoreChange, ignoreDelete) {
                const listeners = new Set();
                function remove(listener) {
                  listeners.delete(listener);
                  state.createListeners = state.createListeners.filter(saved => saved !== listener);
                }
                return {
                  onDidCreate(fn) {
                    const listener = (fsPath) => {
                      const uri = { scheme: 'file', fsPath };
                      if (!ignoreCreate && listeners.has(listener) && workspace.getWorkspaceFolder(uri) &&
                        posix.matchesGlob(fsPath, glob)) fn(uri);
                    };
                    listeners.add(listener);
                    state.createListeners.push(listener);
                    return { dispose() { remove(listener); } };
                  },
                  dispose() { for (const listener of listeners) remove(listener); },
                };
              },
            };
            export const window = {
              onDidChangeActiveTextEditor: editorEvent,
              onDidChangeTextEditorSelection: editorEvent,
              onDidChangeVisibleTextEditors: editorEvent,
              get visibleTextEditors() { return state.visibleTextEditors; },
              showWarningMessage(message) { state.warnings.push(message); return Promise.resolve(); },
              showErrorMessage(message) { state.errors.push(message); return Promise.resolve(); },
            };
            export const languages = { onDidChangeDiagnostics: editorEvent };
            export const comments = {
              createCommentController() { return { dispose() {} }; },
            };
            export const commands = {
              async executeCommand(...args) { state.editorCommands.push(args); },
              registerCommand(name, handler) {
                state.commands.set(name, handler);
                return { dispose() { state.commands.delete(name); } };
              },
            };
          `,
    };
  }
  if (url === 'mock:vscode-languageclient/node') {
    return {
      shortCircuit: true,
      format: 'module',
      source: `
            const state = globalThis[Symbol.for('loadwise.test.vscodeMockState')];
            export default {
              TransportKind: { stdio: 1 },
              LanguageClient: class {
                outputChannel = { appendLine() {}, show() {} };
                constructor(id, name, serverOptions, clientOptions) { state.clientOptions.push(clientOptions); }
                start() { state.startCalls += 1; return state.nextStart(); }
                stop() { state.stopCalls += 1; return Promise.resolve(); }
                sendNotification(method, params) { state.requests.push({ method, params }); return Promise.resolve(); }
                onNotification() { return { dispose() {} }; }
                sendRequest(method, params) {
                  state.requests.push({ method, params });
                  if (method === 'loadwise/recommendations' && state.failRecommendations) return Promise.reject(new Error('down'));
                  return Promise.resolve();
                }
                getFeature() {
                  return { getProvider: () => ({ onDidChangeInlayHints: { fire() { state.inlayHintRefreshes += 1; } } }) };
                }
              },
            };
          `,
    };
  }
  return nextLoad(url, context);
};
