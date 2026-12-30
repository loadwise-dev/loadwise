import assert from 'node:assert/strict';
import test, { mock } from 'node:test';
import { registerCommentBox } from '../comment-box.js';

const refreshDelayMilliseconds = 400;
mock.timers.enable({ apis: ['setTimeout'] });

function fixture(rows, { visibleFiles = ['a.ts'] } = {}) {
  const threads = [];
  const listeners = [];
  const listenersByEvent = {};
  const subscriptions = [];
  const state = { enabled: true, rows, requests: 0, tokens: [], failing: new Set(), fallbackChanges: [] };
  const makeEvent = (name) => (listener) => {
    listeners.push(listener);
    listenersByEvent[name] = listener;
    return { dispose() {} };
  };
  const editor = (scheme, name) => ({
    document: { uri: { scheme, toString: () => scheme + ':' + name }, languageId: 'typescript' },
  });
  const vscode = {
    CancellationTokenSource: class {
      token = { isCancellationRequested: false };
      cancel() {
        this.token.isCancellationRequested = true;
      }
      dispose() {
        this.token.disposed = true;
      }
    },
    CommentMode: { Preview: 1 },
    CommentThreadCollapsibleState: { Expanded: 1 },
    MarkdownString: class {
      constructor(value) {
        this.value = value;
      }
    },
    Range: class {
      constructor(startLine, startCharacter, endLine, endCharacter) {
        Object.assign(this, { startLine, startCharacter, endLine, endCharacter });
      }
    },
    comments: {
      createCommentController: () => ({
        dispose() {},
        createCommentThread: (uri, range, comments) => {
          if (state.invalidLine === range.startLine) throw new Error('invalid range');
          const thread = { uri, range, comments, disposed: false, dispose: () => (thread.disposed = true) };
          threads.push(thread);
          return thread;
        },
      }),
    },
    window: {
      visibleTextEditors: [...visibleFiles.map((name) => editor('file', name)), editor('untitled', 'b.ts')],
      onDidChangeVisibleTextEditors: makeEvent('visible'),
    },
    workspace: {
      onDidSaveTextDocument: makeEvent('save'),
      onDidChangeTextDocument: makeEvent('edit'),
      onDidChangeConfiguration: makeEvent('configuration'),
    },
    languages: { onDidChangeDiagnostics: makeEvent('diagnostics') },
  };
  const boxes = registerCommentBox(vscode, subscriptions, {
    enabled: () => state.enabled,
    onFallbackChange: (document) => state.fallbackChanges.push(document.uri.toString()),
    recommendationsFor: async (document, token) => {
      state.requests += 1;
      state.tokens.push(token);
      if (state.failing.has(document.uri.toString())) throw new Error('request failed');
      return typeof state.rows === 'function' ? state.rows(document) : state.rows;
    },
  });
  const settle = async () => {
    mock.timers.tick(refreshDelayMilliseconds);
    await new Promise((resolve) => setImmediate(resolve));
  };
  const refresh = async () => {
    listeners[0]();
    await settle();
  };
  return { threads, subscriptions, state, refresh, settle, listenersByEvent, vscode, boxes, editor };
}

const proseRow = {
  line: 2,
  ruleIds: ['a-rule', 'b-rule'],
  status: 'Manual fix',
  reason: 'Why *this* matters, see `a_b*c`.',
  steps: ['First step.', 'Second step.'],
  replacement: '',
  otherFindings: 2,
};
const replacementRow = {
  ...proseRow,
  line: 4,
  ruleIds: ['c-rule'],
  status: 'Tab to fix',
  reason: '',
  steps: [],
  replacement: 'ONE();',
  otherFindings: 0,
};

test('prose rows become bullets with escaped Markdown and a count of other findings', async () => {
  const { threads, refresh } = fixture([proseRow]);
  await refresh();
  assert.equal(threads.length, 1);
  const [thread] = threads;
  assert.equal(thread.label, 'a-rule, b-rule · Manual fix');
  assert.equal(thread.canReply, false);
  assert.equal(thread.range.startLine, 2);
  assert.equal(thread.comments[0].author.name, 'Loadwise');
  assert.equal(
    thread.comments[0].body.value,
    'Why \\*this\\* matters, see `a_b*c`.\n\n- First step.\n- Second step.\n\n_No automatic fix — apply this change manually using the steps above._\n\n_2 more findings on this line. Hover the code for details._',
  );
});

test('a replacement row shows a code block in the document language', async () => {
  const { threads, refresh } = fixture([replacementRow]);
  await refresh();
  assert.equal(threads[0].comments[0].body.value, 'Replace the line with:\n\n```typescript\nONE();\n```');
});

test('prose for an available fix does not tell the user to apply it manually', async () => {
  for (const status of ['Quick Fix', 'Tab to fix', 'Review fix', 'Tab to review']) {
    const { threads, refresh } = fixture([{ ...proseRow, status }]);
    await refresh();
    const [thread] = threads;
    assert.ok(thread.label.endsWith(status));
    const body = thread.comments[0].body.value;
    assert.match(body, /First step\./);
    assert.doesNotMatch(body, /No automatic fix/);
    assert.match(body, /2 more findings/);
  }
});

test('a review-required replacement asks for review with or without the Tab shortcut', async () => {
  for (const status of ['Review fix', 'Tab to review']) {
    const { threads, refresh } = fixture([{ ...replacementRow, status }]);
    await refresh();
    assert.match(threads[0].comments[0].body.value, /^Review this proposed replacement before applying it\./);
  }
});

test('only visible file editors get threads, and unchanged content is not recreated', async () => {
  const { threads, refresh, state } = fixture([proseRow]);
  await refresh();
  await refresh();
  assert.equal(state.requests, 2);
  assert.equal(threads.length, 1);
  assert.equal(threads[0].disposed, false);
  state.rows = [replacementRow];
  await refresh();
  assert.equal(threads.length, 2);
  assert.equal(threads[0].disposed, true);
});

test('switching between boxes and hints refreshes the inlay provider in both directions', async () => {
  const { threads, refresh, settle, state, listenersByEvent } = fixture([proseRow]);
  await refresh();
  state.enabled = false;
  listenersByEvent.configuration({ affectsConfiguration: () => false });
  await settle();
  assert.equal(threads[0].disposed, false);
  listenersByEvent.configuration({ affectsConfiguration: (section) => section === 'loadwise' });
  await settle();
  assert.equal(threads[0].disposed, true);
  assert.equal(state.requests, 1);
  assert.deepEqual(state.fallbackChanges, ['file:a.ts']);
  state.enabled = true;
  listenersByEvent.configuration({ affectsConfiguration: () => true });
  await settle();
  assert.equal(threads.length, 2);
  assert.deepEqual(state.fallbackChanges, ['file:a.ts', 'file:a.ts']);
});

test('disposing the registration removes every thread', async () => {
  const { threads, refresh, subscriptions } = fixture([proseRow]);
  await refresh();
  for (const subscription of subscriptions) subscription.dispose();
  assert.equal(threads[0].disposed, true);
});

test('a replacement containing backticks gets a longer fence so it cannot close early', async () => {
  const { threads, refresh } = fixture([{ ...replacementRow, replacement: 'x = ```[a](b)```;' }]);
  await refresh();
  assert.equal(threads[0].comments[0].body.value, 'Replace the line with:\n\n````typescript\nx = ```[a](b)```;\n````');
});

test('prose with an unbalanced backtick renders literally', async () => {
  const { threads, refresh } = fixture([
    { ...proseRow, reason: 'Avoid `open *bold* here.', steps: [], otherFindings: 0 },
  ]);
  await refresh();
  assert.equal(
    threads[0].comments[0].body.value,
    'Avoid \\`open \\*bold\\* here.\n\n_No automatic fix — apply this change manually using the steps above._',
  );
});

test('a failing document does not stop the others and falls back to hints until a refresh succeeds', async () => {
  const { threads, refresh, state, boxes } = fixture([proseRow], { visibleFiles: ['a.ts', 'c.ts'] });
  state.failing.add('file:a.ts');
  await refresh();
  const first = { uri: { toString: () => 'file:a.ts' } };
  const second = { uri: { toString: () => 'file:c.ts' } };
  assert.equal(threads.length, 1);
  assert.equal(boxes.failedToLoad(first), true);
  assert.equal(boxes.failedToLoad(second), false);
  state.failing.clear();
  await refresh();
  assert.equal(threads.length, 2);
  assert.equal(boxes.failedToLoad(first), false);
});

test('the editor is asked for hints again when a document enters and when it leaves the fallback', async () => {
  const { refresh, state } = fixture([proseRow], { visibleFiles: ['a.ts', 'c.ts'] });
  state.failing.add('file:a.ts');
  await refresh();
  assert.deepEqual(state.fallbackChanges, ['file:a.ts']);
  await refresh();
  assert.deepEqual(state.fallbackChanges, ['file:a.ts'], 'a document that keeps failing is not announced again');
  state.failing.clear();
  await refresh();
  assert.deepEqual(state.fallbackChanges, ['file:a.ts', 'file:a.ts']);
});

test('a change to one row replaces only the thread of that row', async () => {
  const { threads, refresh, state } = fixture([proseRow, replacementRow]);
  await refresh();
  assert.equal(threads.length, 2);
  state.rows = [proseRow, { ...replacementRow, replacement: 'TWO();' }];
  await refresh();
  assert.equal(threads.length, 3);
  assert.deepEqual(
    threads.map((thread) => thread.disposed),
    [false, true, false],
  );
});

test('editing a visible document refreshes its boxes, and other documents do not', async () => {
  const { refresh, settle, listenersByEvent, state } = fixture([proseRow]);
  await refresh();
  const requestsBefore = state.requests;
  listenersByEvent.edit({ document: { uri: { toString: () => 'file:elsewhere.ts' } } });
  await settle();
  assert.equal(state.requests, requestsBefore);
  listenersByEvent.edit({ document: { uri: { toString: () => 'file:a.ts' } } });
  await settle();
  assert.equal(state.requests, requestsBefore + 1);
});

test('diagnostics for documents that are not visible do not trigger a refresh', async () => {
  const { refresh, settle, listenersByEvent, state } = fixture([proseRow]);
  await refresh();
  const requestsBefore = state.requests;
  listenersByEvent.diagnostics({ uris: [{ toString: () => 'file:elsewhere.ts' }] });
  await settle();
  assert.equal(state.requests, requestsBefore);
  listenersByEvent.diagnostics({ uris: [{ toString: () => 'file:a.ts' }] });
  await settle();
  assert.equal(state.requests, requestsBefore + 1);
});

test('editing one split does not reload recommendations in the other, and hidden saves do no work', async () => {
  const { refresh, settle, state, listenersByEvent, vscode, editor } = fixture([proseRow], {
    visibleFiles: ['a.ts', 'c.ts'],
  });
  await refresh();
  assert.equal(state.requests, 2);
  listenersByEvent.edit(vscode.window.visibleTextEditors[0]);
  listenersByEvent.save(editor('file', 'hidden.ts').document);
  await settle();
  assert.equal(state.requests, 3);
});

test('an edit invalidates an outstanding answer immediately, before the debounce ends', async () => {
  const pending = Promise.withResolvers();
  const { refresh, settle, state, listenersByEvent, vscode, threads } = fixture(pending.promise);
  await refresh();
  listenersByEvent.edit(vscode.window.visibleTextEditors[0]);
  assert.equal(state.tokens[0].isCancellationRequested, true);
  pending.resolve([replacementRow]);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(state.tokens[0].disposed, true);
  assert.equal(threads.length, 0);
  state.rows = [proseRow];
  await settle();
  assert.equal(threads.length, 1);
  assert.equal(threads[0].range.startLine, proseRow.line);
});

test('hiding or disposing an editor cancels pending requests without switching to fallback hints', async () => {
  for (const event of ['hide', 'dispose']) {
    const pending = Promise.withResolvers();
    const { refresh, state, listenersByEvent, vscode, subscriptions } = fixture(pending.promise);
    await refresh();
    if (event === 'hide') {
      vscode.window.visibleTextEditors = [];
      listenersByEvent.visible();
    } else {
      for (const subscription of subscriptions) subscription.dispose();
    }
    assert.equal(state.tokens[0].isCancellationRequested, true);
    pending.reject(new Error('cancelled'));
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(state.tokens[0].disposed, true);
    assert.deepEqual(state.fallbackChanges, []);
  }
});

test('a rendering failure cleans up partial threads and keeps the other split working', async () => {
  const { refresh, state, threads, boxes, vscode } = fixture([proseRow], { visibleFiles: ['a.ts', 'c.ts'] });
  state.invalidLine = replacementRow.line;
  state.rows = (document) => (document.uri.toString() === 'file:a.ts' ? [proseRow, replacementRow] : [proseRow]);
  await refresh();
  assert.equal(boxes.failedToLoad(vscode.window.visibleTextEditors[0].document), true);
  assert.deepEqual(
    threads.filter((thread) => !thread.disposed).map((thread) => thread.uri.toString()),
    ['file:c.ts'],
  );
  state.invalidLine = undefined;
  await refresh();
  assert.deepEqual(state.fallbackChanges, ['file:a.ts', 'file:a.ts']);
});
