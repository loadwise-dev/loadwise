const controllerId = 'loadwise.recommendations';
const authorName = 'Loadwise';
const refreshDelayMilliseconds = 400;
const statusSeparator = ' · ';
const markdownSpecials = /[\\<>*_[\]#|~]/gu;
const markdownSpecialsAndBacktick = /[\\<>*_[\]#|~`]/gu;
const minimumFenceLength = 3;
const manualFixNote = '_No automatic fix — apply this change manually using the steps above._';

// Text inside backticks is already code; everything else must not turn into formatting by accident.
function escapeProse(text) {
  // An unbalanced backtick would open a code span that swallows the rest, so none of them may stay live.
  if (text.split('`').length % 2 === 0) return text.replaceAll(markdownSpecialsAndBacktick, '\\$&');
  return text
    .split('`')
    .map((segment, index) => (index % 2 === 1 ? segment : segment.replaceAll(markdownSpecials, '\\$&')))
    .join('`');
}

function otherFindingsNote(count) {
  const noun = count === 1 ? 'finding' : 'findings';
  return '_' + count + ' more ' + noun + ' on this line. Hover the code for details._';
}

function fenceFor(code) {
  const longestRun = Math.max(0, ...(code.match(/`+/gu) ?? []).map((run) => run.length));
  return '`'.repeat(Math.max(minimumFenceLength, longestRun + 1));
}

export function recommendationMarkdown(row, languageId) {
  const fence = fenceFor(row.replacement ?? '');
  const review = row.status === 'Review fix' || row.status === 'Tab to review';
  const lines = row.replacement
    ? [
        review ? 'Review this proposed replacement before applying it.' : 'Replace the line with:',
        '',
        fence + languageId,
        row.replacement,
        fence,
      ]
    : [
        escapeProse(row.reason),
        ...(row.steps.length ? ['', ...row.steps.map((step) => '- ' + escapeProse(step))] : []),
        ...(row.status === 'Manual fix' ? ['', manualFixNote] : []),
      ];
  if (row.otherFindings > 0) lines.push('', otherFindingsNote(row.otherFindings));
  return lines.join('\n');
}

function boxFor(row, languageId) {
  return {
    line: row.line,
    label: row.ruleIds.join(', ') + statusSeparator + row.status,
    body: recommendationMarkdown(row, languageId),
  };
}

export function registerCommentBox(
  vscode,
  subscriptions,
  { enabled = () => true, recommendationsFor, onFallbackChange = () => {} },
) {
  const controller = vscode.comments.createCommentController(controllerId, authorName);
  const shownByDocument = new Map();
  const failedKeys = new Set();
  // A cancelled request can still resolve if the server finished before receiving the cancellation.
  const scheduled = new Map();

  function clear(key) {
    for (const thread of shownByDocument.get(key)?.values() ?? []) thread.dispose();
    shownByDocument.delete(key);
  }

  function createThread(document, { line, label, body }) {
    const comment = {
      author: { name: authorName },
      body: new vscode.MarkdownString(body),
      mode: vscode.CommentMode.Preview,
    };
    const thread = controller.createCommentThread(document.uri, new vscode.Range(line, 0, line, 0), [comment]);
    thread.label = label;
    thread.canReply = false;
    thread.collapsibleState = vscode.CommentThreadCollapsibleState.Expanded;
    return thread;
  }

  // Threads are keyed by their content, so a changed row replaces only its own thread instead of every one.
  function show(document, boxes) {
    const key = document.uri.toString();
    const wanted = new Map(boxes.map((box) => [JSON.stringify(box), box]));
    const threads = shownByDocument.get(key) ?? new Map();
    shownByDocument.set(key, threads);
    for (const [boxKey, thread] of threads) {
      if (wanted.has(boxKey)) continue;
      thread.dispose();
      threads.delete(boxKey);
    }
    for (const [boxKey, box] of wanted) if (!threads.has(boxKey)) threads.set(boxKey, createThread(document, box));
  }

  function visibleDocuments() {
    const visible = new Map();
    for (const { document } of vscode.window.visibleTextEditors) {
      if (document.uri.scheme === 'file' && enabled(document)) visible.set(document.uri.toString(), document);
    }
    return visible;
  }

  // The editor already holds the hints it was last given, so it must ask again whenever a document switches
  // between boxes and the inlay-hint fallback.
  function markFailed(key, document, failed) {
    if (failedKeys.has(key) === failed) return;
    if (failed) failedKeys.add(key);
    else failedKeys.delete(key);
    onFallbackChange(document);
  }

  async function refresh(key, document, request) {
    const cancellation = new vscode.CancellationTokenSource();
    request.cancellation = cancellation;
    try {
      const rows = await recommendationsFor(document, cancellation.token);
      if (scheduled.get(key) !== request) return;
      show(
        document,
        rows.map((row) => boxFor(row, document.languageId)),
      );
    } catch {
      if (scheduled.get(key) !== request) return;
      // Rendering can fail partway through a document. Never show its boxes alongside the fallback.
      clear(key);
      markFailed(key, document, true);
      return;
    } finally {
      request.cancellation = undefined;
      cancellation.dispose();
    }
    markFailed(key, document, false);
  }

  function cancel(request) {
    clearTimeout(request.timer);
    request.cancellation?.cancel();
  }

  function schedule(key, document) {
    const previous = scheduled.get(key);
    if (previous) cancel(previous);
    const request = { document };
    request.timer = setTimeout(() => {
      refresh(key, document, request).catch((error) => {
        if (scheduled.get(key) === request) console.warn('Loadwise could not refresh recommendation boxes', error);
      });
    }, refreshDelayMilliseconds);
    scheduled.set(key, request);
  }

  function scheduleVisible() {
    const visible = visibleDocuments();
    for (const [key, request] of scheduled) {
      if (visible.has(key)) continue;
      cancel(request);
      scheduled.delete(key);
      failedKeys.delete(key);
      clear(key);
    }
    for (const [key, document] of visible) schedule(key, document);
  }

  function configurationChanged(event) {
    if (!event.affectsConfiguration('loadwise')) return;
    // A single notification refreshes all editors served by the file provider.
    const changed = vscode.window.visibleTextEditors.find(
      ({ document }) => document.uri.scheme === 'file' && enabled(document) !== scheduled.has(document.uri.toString()),
    );
    scheduleVisible();
    if (changed) onFallbackChange(changed.document);
  }

  function scheduleChanges(uris) {
    for (const uri of uris) {
      const key = uri.toString();
      const document = scheduled.get(key)?.document;
      if (document) schedule(key, document);
    }
  }

  subscriptions.push(
    controller,
    vscode.window.onDidChangeVisibleTextEditors(scheduleVisible),
    vscode.workspace.onDidSaveTextDocument(({ uri }) => scheduleChanges([uri])),
    // The server's answer depends on whether the document is dirty, which the first keystroke changes.
    vscode.workspace.onDidChangeTextDocument(({ document }) => scheduleChanges([document.uri])),
    vscode.workspace.onDidChangeConfiguration(configurationChanged),
    vscode.languages.onDidChangeDiagnostics(({ uris }) => scheduleChanges(uris)),
    {
      dispose: () => {
        for (const request of scheduled.values()) cancel(request);
        scheduled.clear();
        for (const key of shownByDocument.keys()) clear(key);
      },
    },
  );
  scheduleVisible();
  return { failedToLoad: (document) => failedKeys.has(document.uri.toString()) };
}
