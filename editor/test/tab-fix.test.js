import assert from 'node:assert/strict';
import test from 'node:test';
import { registerTabFix } from '../tab-fix.js';

function fixture() {
  const requests = [];
  const handlers = new Map();
  const disposables = [];
  const ready = 'loadwise.acceptTabAutofix.available';
  const context = new Map();
  const disposable = { dispose() {} };
  const position = { line: 4, character: 9 };
  const editor = {
    document: {
      uri: { scheme: 'file', toString: () => 'file:active.ts' },
      version: 1,
      lineAt: (line) => ({ range: { start: { line, character: 0 }, end: { line, character: 45 } } }),
    },
    selections: [{ isEmpty: true, active: position }],
  };
  const problem = { source: 'loadwise perf', code: { value: 'sample' }, range: { start: position, end: position } };
  const edit = { changes: 'exact edit' };
  const action = { title: 'Apply fix: sample', isPreferred: true, edit };
  const vscode = {
    CodeActionKind: { QuickFix: { value: 'quickfix' } },
    Selection: class {},
    languages: {
      getDiagnostics: () => [problem],
      onDidChangeDiagnostics: (callback) => {
        handlers.set('diagnostics', (event = { uris: [editor.document.uri] }) => callback(event));
        return disposable;
      },
    },
    window: {
      activeTextEditor: editor,
      showWarningMessage: async (...args) => {
        requests.push(['review', ...args]);
        return vscode.reviewChoice;
      },
      onDidChangeActiveTextEditor: () => disposable,
      onDidChangeTextEditorSelection: (callback) => {
        handlers.set('selection', (event = { textEditor: editor }) => callback(event));
        return disposable;
      },
    },
    workspace: {
      isTrusted: true,
      getConfiguration: () => ({ get: (_name, fallback) => fallback }),
      onDidChangeTextDocument: () => disposable,
      onDidSaveTextDocument: (callback) => {
        handlers.set('save', callback);
        return disposable;
      },
      onDidChangeConfiguration: (callback) => {
        handlers.set('config', callback);
        return disposable;
      },
      applyEdit: async (value) => {
        requests.push(['edit', value]);
        return true;
      },
    },
    commands: {
      registerCommand: (id, handler) => {
        handlers.set(id, handler);
        return disposable;
      },
      executeCommand: async (name, ...args) => {
        if (name === 'setContext') return context.set(...args);
        requests.push([name, ...args]);
        if (name === 'vscode.executeCodeActionProvider') return vscode.actions;
      },
    },
    actions: [action],
    reviewChoice: undefined,
  };
  registerTabFix(vscode, disposables);
  return { vscode, editor, requests, handlers, context, ready, action, edit, disposables };
}

test('Tab preserves leading indentation and ignores background events', async () => {
  const { handlers, context, ready, requests, editor } = fixture();
  const lineAt = editor.document.lineAt;
  editor.document.lineAt = (line) => ({ ...lineAt(line), firstNonWhitespaceCharacterIndex: 3 });
  await handlers.get('selection')();
  handlers.get('selection')({ textEditor: {} });
  handlers.get('diagnostics')({ uris: ['file:other.ts'] });
  handlers.get('save')({});
  handlers.get('config')({ affectsConfiguration: () => false });
  assert.equal(context.get(ready), true);
  editor.document.isDirty = true;
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['tab']);
  editor.document.isDirty = false;
  editor.selections[0].active.character = 1;
  await handlers.get('selection')();
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['tab']);
});

test('one Tab applies the preferred Loadwise edit and preserves normal Tab when stale', async () => {
  const { editor, requests, handlers, context, ready, edit } = fixture();
  await handlers.get('selection')();
  assert.equal(context.get(ready), true);
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['edit', edit]);
  editor.document.version++;
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['tab']);
});

test('Tab applies a review-marked Quick Fix without an extra prompt', async () => {
  const { vscode, handlers, context, ready, action, requests, edit } = fixture();
  vscode.actions = [{ ...action, isPreferred: false }];
  await handlers.get('selection')();
  assert.equal(context.get(ready), true);
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['edit', edit]);
  assert.ok(!requests.some(([kind]) => kind === 'review'));
});

test('Tab runs the existing Quick Fix command', async () => {
  const { vscode, handlers, action, requests } = fixture();
  vscode.actions = [
    {
      ...action,
      title: 'Review fix: sample',
      isPreferred: false,
      edit: undefined,
      command: { command: 'loadwise.applyFix', arguments: ['sample-fix'] },
    },
  ];
  await handlers.get('selection')();
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['loadwise.applyFix', 'sample-fix']);
});

test('competing fixes leave Tab alone', async () => {
  const { vscode, handlers, context, ready, action, editor, requests } = fixture();
  const [first] = vscode.languages.getDiagnostics();
  const otherPosition = { line: 4, character: 39 };
  vscode.languages.getDiagnostics = () => [
    first,
    { ...first, code: 'another', range: { start: otherPosition, end: otherPosition } },
  ];
  vscode.actions = [action, { ...action, title: 'Apply fix: another', edit: {} }];
  await handlers.get('selection')();
  // An unset context key is false in the editor; the key is only sent when it changes.
  assert.ok(!context.get(ready));
  assert.deepEqual(requests.at(-1)[2], editor.document.lineAt(4).range);
});

test('a burst of cursor moves asks the code action providers once and sets the context once', async () => {
  const { vscode, handlers, context, ready, requests } = fixture();
  let contextChanges = 0;
  const executeCommand = vscode.commands.executeCommand;
  vscode.commands.executeCommand = (name, ...args) => {
    if (name === 'setContext') contextChanges++;
    return executeCommand(name, ...args);
  };
  const moves = Array.from({ length: 10 }, () => handlers.get('selection')());
  await Promise.all(moves);
  assert.equal(context.get(ready), true);
  assert.equal(requests.filter(([name]) => name === 'vscode.executeCodeActionProvider').length, 1);
  assert.equal(contextChanges, 1);
});

test('Tab cannot apply a withdrawn diagnostic during the refresh delay', async () => {
  const { vscode, handlers, requests, context, ready } = fixture();
  await handlers.get('selection')();
  assert.equal(context.get(ready), true);
  vscode.languages.getDiagnostics = () => [];
  const updated = handlers.get('diagnostics')();
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['tab']);
  await updated;
  assert.equal(context.get(ready), false);
});

test('disposing while a Tab context update is in flight clears the key after that update', async () => {
  const { vscode, handlers, context, ready, disposables } = fixture();
  const started = Promise.withResolvers();
  const release = Promise.withResolvers();
  const executeCommand = vscode.commands.executeCommand;
  vscode.commands.executeCommand = async (name, ...args) => {
    if (name === 'setContext' && args[1]) {
      started.resolve();
      await release.promise;
    }
    return executeCommand(name, ...args);
  };
  const pending = handlers.get('selection')();
  await started.promise;
  for (const disposable of disposables) disposable.dispose();
  release.resolve();
  await pending;
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(context.get(ready), false);
});

test('disposing a queued refresh releases the burst without asking providers', async () => {
  const { handlers, requests, disposables } = fixture();
  const first = handlers.get('selection')();
  const last = handlers.get('selection')();
  assert.equal(first, last);
  for (const disposable of disposables) disposable.dispose();
  await Promise.all([first, last]);
  assert.deepEqual(requests, []);
});
