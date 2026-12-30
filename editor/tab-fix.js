import { isDeepStrictEqual } from 'node:util';

// Typing and cursor moves arrive in bursts. Checking the line asks every code action provider in the
// editor, so the check waits until the burst settles.
const refreshDelayMs = 100;

function isLoadwiseDiagnostic(diagnostic, line) {
  return diagnostic.source?.startsWith('loadwise ') && diagnostic.range.start.line === line;
}

function lineFix(actions, diagnostics) {
  const titles = new Set(
    diagnostics.flatMap(({ code }) => {
      const rule = typeof code === 'object' && code !== null ? code.value : code;
      return typeof rule === 'string' ? ['Apply fix: ' + rule, 'Review fix: ' + rule] : [];
    }),
  );
  // The editor's executeCodeActionProvider command can omit diagnostics from returned actions.
  const matches = (actions ?? []).filter(
    (action) =>
      !action.disabled && titles.has(action.title) && (action.edit || action.command?.command === 'loadwise.applyFix'),
  );
  return matches.length === 1 ? matches[0] : undefined;
}

// Several findings can share a rule title. Compare the actual text operations across provider requests.
function textChanges(entries) {
  return entries.map(([uri, edits]) => [
    uri.toString(),
    edits.map(({ range: { start, end }, newText, newEol }) => [
      start.line,
      start.character,
      end.line,
      end.character,
      newText,
      newEol,
    ]),
  ]);
}

export function registerTabFix(vscode, subscriptions, options = {}) {
  const { command = 'loadwise.acceptTabAutofix', enabled = () => true } = options;
  const availableKey = command + '.available';
  // The context key lives in the editor process, so it is only sent when its value changes.
  let available = false;
  // A clear (including on disposal) must run after any outstanding enable has completed.
  let contextUpdate = Promise.resolve();
  function setAvailable(value) {
    contextUpdate = contextUpdate
      .then(async () => {
        if (value === available) return;
        await vscode.commands.executeCommand('setContext', availableKey, value);
        available = value;
      })
      .catch(() => {
        // A failed write leaves the editor state unknown. Retry on the next refresh.
        available = undefined;
      });
    return contextUpdate;
  }
  let revision = 0;
  let pendingFix;
  let refreshTimer;
  let pendingRefresh;

  function currentSite() {
    const editor = vscode.window.activeTextEditor;
    const [selection] = editor?.selections ?? [];
    if (!vscode.workspace.isTrusted || !enabled() || !selection?.isEmpty || editor.selections.length !== 1) return;
    const { document } = editor;
    if (
      document.uri.scheme !== 'file' ||
      document.isDirty ||
      selection.active.character < document.lineAt(selection.active.line).firstNonWhitespaceCharacterIndex ||
      !vscode.workspace.getConfiguration('loadwise', document.uri).get('tabAutofix', true)
    )
      return;
    return {
      editor,
      version: document.version,
      line: selection.active.line,
      column: selection.active.character,
    };
  }

  function stillAt(site) {
    const current = currentSite();
    return (
      current?.editor === site.editor &&
      current.version === site.version &&
      current.line === site.line &&
      current.column === site.column
    );
  }

  async function actionAt(site) {
    const { uri } = site.editor.document;
    const diagnostics = vscode.languages
      .getDiagnostics(uri)
      .filter((diagnostic) => isLoadwiseDiagnostic(diagnostic, site.line));
    if (!diagnostics.length) return;
    const actions = await vscode.commands.executeCommand(
      'vscode.executeCodeActionProvider',
      uri,
      site.editor.document.lineAt(site.line).range,
      vscode.CodeActionKind.QuickFix.value,
    );
    return lineFix(actions, diagnostics);
  }

  async function refresh(request) {
    const site = currentSite();
    if (!site || request !== revision) return;
    const action = await actionAt(site);
    if (!action || request !== revision || !stillAt(site)) return;
    pendingFix = { site, action };
    await setAvailable(true);
  }

  async function accept() {
    const selected = pendingFix;
    if (!selected || !stillAt(selected.site)) return vscode.commands.executeCommand('tab');
    const request = ++revision;
    pendingFix = undefined;
    void setAvailable(false);
    let { action } = selected;
    // The active document's version cannot validate edits to other files. Ask the provider to recheck them.
    const activeUri = selected.site.editor.document.uri.toString();
    const prepared = action.edit?.entries();
    if (prepared?.some(([uri]) => uri.toString() !== activeUri)) {
      const refreshed = await actionAt(selected.site).catch((error) => {
        console.warn('Loadwise could not recheck the Tab fix', error);
      });
      if (request !== revision || !stillAt(selected.site)) return;
      if (
        refreshed?.title !== action.title ||
        !refreshed.edit ||
        !isDeepStrictEqual(textChanges(prepared), textChanges(refreshed.edit.entries()))
      )
        return vscode.commands.executeCommand('tab');
      action = refreshed;
    }
    if (action.edit) {
      if (!(await vscode.workspace.applyEdit(action.edit)) && request === revision && stillAt(selected.site))
        return vscode.commands.executeCommand('tab');
    } else if (action.command?.command === 'loadwise.applyFix') {
      await vscode.commands.executeCommand(action.command.command, ...(action.command.arguments ?? []));
    }
  }

  // Invalidate the old action immediately. Only the provider lookup should wait for the burst to settle.
  function update() {
    const request = ++revision;
    pendingFix = undefined;
    void setAvailable(false);
    clearTimeout(refreshTimer);
    pendingRefresh ??= Promise.withResolvers();
    refreshTimer = setTimeout(() => {
      const { resolve } = pendingRefresh;
      pendingRefresh = undefined;
      refresh(request)
        .catch((error) => {
          if (request === revision) console.warn('Loadwise could not refresh the Tab fix', error);
        })
        .finally(resolve);
    }, refreshDelayMs);
    return pendingRefresh.promise;
  }
  subscriptions.push(
    vscode.commands.registerCommand(command, accept),
    vscode.window.onDidChangeActiveTextEditor(update),
    vscode.window.onDidChangeTextEditorSelection(({ textEditor }) => {
      if (textEditor === vscode.window.activeTextEditor) return update();
    }),
    // Output channels and background documents change too; only the active editor's text matters.
    vscode.workspace.onDidChangeTextDocument(({ document }) => {
      if (document === vscode.window.activeTextEditor?.document) void update();
    }),
    vscode.workspace.onDidSaveTextDocument((document) => {
      if (document === vscode.window.activeTextEditor?.document) return update();
    }),
    vscode.workspace.onDidChangeConfiguration((event) => {
      if (event.affectsConfiguration('loadwise', vscode.window.activeTextEditor?.document.uri)) return update();
    }),
    vscode.languages.onDidChangeDiagnostics(({ uris }) => {
      const active = vscode.window.activeTextEditor?.document.uri.toString();
      if (uris.some((uri) => uri.toString() === active)) return update();
    }),
    {
      dispose: () => {
        clearTimeout(refreshTimer);
        pendingRefresh?.resolve();
        pendingRefresh = undefined;
        ++revision;
        pendingFix = undefined;
        void setAvailable(false);
      },
    },
  );
  void update();
}
