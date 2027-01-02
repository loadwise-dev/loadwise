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
  const edit = { changes: 'exact edit', entries: () => [[editor.document.uri, []]] };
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
      textDocuments: [editor.document],
      fs: { readFile: async () => new TextEncoder().encode('old') },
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
  assert.equal(requests.filter(([name]) => name === 'vscode.executeCodeActionProvider').length, 1);
  editor.document.version++;
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['tab']);
});

function multiFileAction(action, { file = 'file:other.ts', line = 0, newText = 'batch()' } = {}) {
  const other = { toString: () => file };
  const range = { start: { line, character: 0 }, end: { line, character: 3 } };
  return { ...action, edit: { entries: () => [...action.edit.entries(), [other, [{ range, newText }]]] } };
}

test('Tab rechecks edits to other files and leaves withdrawn fixes alone', async () => {
  const { vscode, handlers, action, requests } = fixture();
  const original = multiFileAction(action);
  vscode.actions = [original];
  await handlers.get('selection')();
  vscode.actions = [{ ...original, disabled: 'The other file changed.' }];
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['tab']);
  assert.ok(!requests.some(([name]) => name === 'edit'));

  vscode.actions = [original];
  await handlers.get('selection')();
  const refreshed = multiFileAction(action);
  vscode.actions = [refreshed];
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.equal(requests.at(-1)[1], refreshed.edit);
});

test('Tab rejects a multi-file edit when a target changes during the provider recheck', async () => {
  const { vscode, handlers, action, requests } = fixture();
  const target = { uri: { toString: () => 'file:other.ts' }, version: 1 };
  const unrelated = { uri: { toString: () => 'file:unrelated.ts' }, version: 1 };
  const documents = vscode.workspace.textDocuments;
  documents.push(target, unrelated);
  const recheck = async (change) => {
    vscode.actions = [multiFileAction(action)];
    await handlers.get('selection')();
    const refresh = Promise.withResolvers();
    vscode.actions = refresh.promise;
    const acceptance = handlers.get('loadwise.acceptTabAutofix')();
    change();
    const refreshed = multiFileAction(action);
    refresh.resolve([refreshed]);
    await acceptance;
    return refreshed.edit;
  };

  await recheck(() => target.version++);
  assert.deepEqual(requests.at(-1), ['tab']);
  await recheck(() => documents.splice(documents.indexOf(target), 1, { ...target }));
  assert.deepEqual(requests.at(-1), ['tab']);
  assert.ok(!requests.some(([name]) => name === 'edit'));

  const edit = await recheck(() => unrelated.version++);
  assert.deepEqual(requests.at(-1), ['edit', edit]);
});

test('Tab detects a same-size rewrite of a closed target even when timestamps stay unchanged', async () => {
  const { vscode, handlers, action, requests } = fixture();
  let contents = 'old';
  const checked = [];
  vscode.workspace.fs.stat = async () => ({ type: 1, ctime: 1, mtime: 1, size: 3 });
  vscode.workspace.fs.readFile = async (uri) => {
    checked.push(uri.toString());
    return new TextEncoder().encode(contents);
  };
  vscode.actions = [multiFileAction(action)];
  await handlers.get('selection')();
  assert.deepEqual(checked, []);
  const execute = vscode.commands.executeCommand;
  vscode.commands.executeCommand = async (name, ...args) => {
    const result = await execute(name, ...args);
    if (name === 'vscode.executeCodeActionProvider') contents = 'new';
    return result;
  };
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(checked, ['file:other.ts', 'file:other.ts']);
  assert.deepEqual(requests.at(-1), ['tab']);
  assert.ok(!requests.some(([name]) => name === 'edit'));

  await handlers.get('selection')();
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.equal(requests.at(-1)[0], 'edit');
});

test('Tab distinguishes an absent target from a newly created empty file', async () => {
  const { vscode, handlers, action, requests } = fixture();
  vscode.actions = [multiFileAction(action)];
  const snapshots = [null, null, null, new Uint8Array()];
  vscode.workspace.fs.readFile = async () => {
    const contents = snapshots.shift();
    if (contents !== null) return contents;
    throw Object.assign(new Error('Missing file'), { code: 'FileNotFound' });
  };
  await handlers.get('selection')();
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.equal(requests.at(-1)[0], 'edit');
  await handlers.get('selection')();
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['tab']);
});

test('a multi-file Tab refresh cannot apply after the user moves away', async () => {
  const { vscode, handlers, action, requests, editor } = fixture();
  const refresh = Promise.withResolvers();
  vscode.actions = [multiFileAction(action)];
  await handlers.get('selection')();
  vscode.actions = refresh.promise;
  const acceptance = handlers.get('loadwise.acceptTabAutofix')();
  editor.selections[0].active.line++;
  refresh.resolve([multiFileAction(action)]);
  await acceptance;
  assert.ok(!requests.some(([name]) => name === 'edit' || name === 'tab'));
});

test('a refreshed Tab action cannot switch to another edit with the same rule title', async () => {
  const { vscode, handlers, action, requests } = fixture();
  for (const change of [{ file: 'file:different.ts' }, { line: 1 }, { newText: 'different()' }]) {
    const original = multiFileAction(action);
    const other = multiFileAction(action, change);
    vscode.actions = [original, { ...other, disabled: 'Unavailable' }];
    await handlers.get('selection')();
    vscode.actions = [{ ...original, disabled: 'Unavailable' }, other];
    await handlers.get('loadwise.acceptTabAutofix')();
    assert.deepEqual(requests.at(-1), ['tab']);
  }
  assert.ok(!requests.some(([name]) => name === 'edit'));
});

test('a rejected edit cannot insert a delayed Tab after the user moves away and back', async () => {
  const { vscode, handlers, requests, editor } = fixture();
  const applied = Promise.withResolvers();
  vscode.workspace.applyEdit = () => applied.promise;
  await handlers.get('selection')();
  const acceptance = handlers.get('loadwise.acceptTabAutofix')();
  editor.selections[0].active.line++;
  handlers.get('selection')();
  editor.selections[0].active.line--;
  const returned = handlers.get('selection')();
  applied.resolve(false);
  await Promise.all([acceptance, returned]);
  assert.ok(!requests.some(([name]) => name === 'tab'));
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

test('disabling Loadwise leaves Tab alone even while old diagnostics are visible', async () => {
  const { vscode, handlers, context, ready, requests } = fixture();
  await handlers.get('selection')();
  assert.equal(context.get(ready), true);
  vscode.workspace.getConfiguration = () => ({ get: (name, fallback) => (name === 'enabled' ? false : fallback) });
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['tab']);
  await handlers.get('config')({ affectsConfiguration: () => true });
  assert.equal(context.get(ready), false);
  assert.equal(requests.at(-1)[0], 'tab');
});

test('Tab ignores same-title fixes attributed to a different diagnostic', async () => {
  const { vscode, handlers, context, ready, action, requests, edit } = fixture();
  const [problem] = vscode.languages.getDiagnostics();
  const unrelated = { ...action, diagnostics: [{ ...problem, source: 'another provider' }] };
  vscode.actions = [unrelated];
  await handlers.get('selection')();
  assert.ok(!context.get(ready));
  vscode.actions = [unrelated, { ...action, diagnostics: [{ ...problem, code: 'sample' }] }];
  await handlers.get('selection')();
  await handlers.get('loadwise.acceptTabAutofix')();
  assert.deepEqual(requests.at(-1), ['edit', edit]);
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
