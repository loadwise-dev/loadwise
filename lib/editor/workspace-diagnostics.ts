import path from 'node:path';
import { CodeLensRefreshRequest, DiagnosticSeverity } from 'vscode-languageserver/node';
import type { ClientCapabilities, Connection, Diagnostic } from 'vscode-languageserver/node';
import { isRecord } from '../shared/system/is-record.js';
import { isPathInside, isPathInsideOrEqual } from '../shared/system/path-inside.js';
import type { Finding } from '../shared/types.js';
import { buildDiagnostics, findingFixIsApplied, type PublishedFinding } from './diagnostics.js';
import { createDismissals } from './dismissals.js';
import type { Dismissals } from './types/dismissal.js';
import { readDiskDocument, type EditorDocument } from './editor-document.js';
import type { FolderState } from './language-server.js';
import type { CheckerReport, LoadwiseSettings } from './scan-session.js';
import { fileKey, filenameOf } from './workspace-paths.js';

/** The parts of the protocol connection that publishing uses. */
type DiagnosticConnection = Pick<Connection, 'sendDiagnostics' | 'sendRequest'> & {
  languages: { inlayHint: Pick<Connection['languages']['inlayHint'], 'refresh'> };
};

interface DiagnosticWorkspace {
  connection: DiagnosticConnection;
  logError(message: string): void;
  folders: ReadonlyMap<string, FolderState>;
  capabilities(): ClientCapabilities;
  settingsFor(folder: FolderState): LoadwiseSettings;
  documentFor(filename: string): EditorDocument | undefined;
  uriFor(filename: string): string;
  /** Open buffers indexed by file key. */
  openFiles: ReadonlyMap<string, unknown>;
}

// A parent folder and a folder nested in it both report the nested files. One diagnostic is shown
// for each, taken from the deepest folder, whose settings own the file.
function findingKey({ uri, diagnostic, anchor }: PublishedFinding): string {
  return JSON.stringify([uri, diagnostic.source, diagnostic.code, diagnostic.range, anchor.message]);
}

function uniqueFindings(entries: Iterable<PublishedFinding>): PublishedFinding[] {
  const unique = new Map<string, PublishedFinding>();
  for (const entry of entries) {
    const key = findingKey(entry);
    if (!unique.has(key)) unique.set(key, entry);
  }
  return [...unique.values()];
}

function sourceKey(root: string, finding: Finding): string {
  return fileKey(path.resolve(root, typeof finding.file === 'string' ? finding.file : 'package.json'));
}

interface CachedReport {
  entries: PublishedFinding[];
  sources: Set<string>;
  relatedSources: Map<string, Set<string>>;
}

// Index the original report, including sites that become visible only when their file is opened.
function indexReport(root: string, report: CheckerReport): CachedReport {
  const sources = new Set<string>();
  const relatedSources = new Map<string, Set<string>>();
  for (const finding of report.findings) {
    const source = sourceKey(root, finding);
    sources.add(source);
    if (!Array.isArray(finding.related)) continue;
    for (const item of finding.related) {
      if (!isRecord(item) || typeof item.file !== 'string') continue;
      const key = fileKey(path.resolve(root, item.file));
      const referring = relatedSources.get(key) ?? new Set<string>();
      referring.add(source);
      relatedSources.set(key, referring);
    }
  }
  return { entries: [], sources, relatedSources };
}

// A related location can trigger a new publication for its source. All checkers' diagnostics
// for that source then need to agree on the current buffer positions.
function filesAffectedBy(reports: Iterable<CachedReport>, changedKeys: Set<string>): Set<string> {
  const affected = new Set(changedKeys);
  for (const { relatedSources } of reports) {
    if (!relatedSources.size) continue;
    for (const key of changedKeys) {
      for (const source of relatedSources.get(key) ?? []) affected.add(source);
    }
  }
  return affected;
}

function hasAffectedSource(report: CachedReport, changedSources: Set<string>): boolean {
  for (const source of changedSources) if (report.sources.has(source)) return true;
  return false;
}

/** Own publication state for one server, including open buffers shared by nested folders. */
export function createWorkspaceDiagnostics({
  connection,
  logError,
  folders,
  capabilities,
  settingsFor,
  documentFor,
  uriFor,
  openFiles,
}: DiagnosticWorkspace) {
  const published = new Map<string, { text?: string }>();
  // Only inspect ancestors of files with findings. A nested project may have saved a decision in
  // another editor, even when this client opens the whole repository as one workspace folder.
  const nestedStores = new Map<string, { folder: FolderState; store: Dismissals }>();
  function* dismissalStores() {
    for (const folder of folders.values()) yield { folder, store: folder.dismissals };
    yield* nestedStores.values();
  }
  function dismissalStoreFor(filename: string): Dismissals | undefined {
    // Stores are created lazily for ancestors with findings, including missing files.
    const key = fileKey(path.dirname(path.dirname(filename)));
    return folders.get(key)?.dismissals ?? nestedStores.get(key)?.store;
  }
  function storesFor(directory: string): Dismissals[] {
    const owners = foldersFor(directory);
    const outermost = owners.at(-1);
    if (!outermost) return [];
    const stores = owners.map((owner) => owner.dismissals);
    for (let current = directory; isPathInside(outermost.root, current); current = path.dirname(current)) {
      const key = fileKey(current);
      if (folders.has(key)) continue;
      let nested = nestedStores.get(key);
      if (!nested) {
        nested = { folder: folderFor(current) ?? outermost, store: createDismissals(current, { onProblem: logError }) };
        nestedStores.set(key, nested);
      }
      stores.push(nested.store);
    }
    return stores;
  }
  function deepestFirst(): FolderState[] {
    return [...folders.values()].sort((left, right) => right.root.length - left.root.length);
  }
  /** Every folder that contains the file, the deepest first. */
  function foldersFor(filename: string): FolderState[] {
    return deepestFirst().filter((folder) => isPathInsideOrEqual(folder.root, filename));
  }
  function folderFor(filename: string): FolderState | undefined {
    // Diagnostics look up ownership several times per finding. Avoid sorting all roots for each lookup.
    let owner: FolderState | undefined;
    for (const folder of folders.values()) {
      if (owner && owner.root.length >= folder.root.length) continue;
      if (isPathInsideOrEqual(folder.root, filename)) owner = folder;
    }
    return owner;
  }
  const appliedInBuffer = new WeakSet<PublishedFinding>();
  // A folder with loadwise.enabled off also hides what an enclosing folder reports for its files.
  function visibleFindings(entries: Iterable<PublishedFinding>): PublishedFinding[] {
    return uniqueFindings(entries).filter((entry) => {
      const owner = folderFor(entry.filename);
      return !appliedInBuffer.has(entry) && (!owner || settingsFor(owner).enabled);
    });
  }
  function entriesFor(uri: string): PublishedFinding[] {
    const filename = filenameOf(uri);
    if (filename === undefined) return [];
    const key = fileKey(filename);
    // Separate buffers can name the same file. Only the one that owns the diagnostics can use its edits.
    if (openFiles.has(key) && uriFor(filename) !== uri) return [];
    return visibleFindings(deepestFirst().flatMap((folder) => fileEntries(folder, key)));
  }
  // Folders finish their checkers at different times, so refreshes asked for while any folder is
  // still scanning wait and go out once, after the last one finishes, for the final combined view.
  let presentationRefreshPending = false;
  function anyFolderScanning(): boolean {
    return [...folders.values()].some((folder) => folder.session.isScanning());
  }
  function flushPresentationRefresh(): void {
    if (!presentationRefreshPending || anyFolderScanning()) return;
    presentationRefreshPending = false;
    if (capabilities().workspace?.codeLens?.refreshSupport)
      connection
        .sendRequest(CodeLensRefreshRequest.type)
        .catch((error: unknown) => logError('Could not refresh code lenses: ' + String(error)));
    if (capabilities().workspace?.inlayHint?.refreshSupport)
      connection.languages.inlayHint
        .refresh()
        .catch((error: unknown) => logError('Could not refresh inlay hints: ' + String(error)));
  }
  function refreshEditorPresentation(): void {
    presentationRefreshPending = true;
    flushPresentationRefresh();
  }
  // Keep pending sends deduplicated. A rejected send, including a clear, needs another attempt
  // on the next refresh without invalidating a newer publication for the same URI.
  function publishFile(uri: string, diagnostics: Diagnostic[]): void {
    const text = JSON.stringify(diagnostics);
    if (published.get(uri)?.text === text) return;
    const delivery: { text?: string } = { text };
    published.set(uri, delivery);
    connection.sendDiagnostics({ uri, diagnostics }).then(
      () => {
        if (!diagnostics.length && published.get(uri) === delivery) published.delete(uri);
      },
      (error: unknown) => {
        delete delivery.text;
        const action = diagnostics.length ? 'publish' : 'clear';
        logError('Could not ' + action + ' diagnostics: ' + String(error));
      },
    );
  }
  // Unchanged files are not resent, and files whose findings are gone get an empty list.
  function sendDiagnostics(): void {
    const next = new Map<string, Diagnostic[]>();
    for (const entry of visibleFindings(deepestFirst().flatMap((folder) => folder.entries))) {
      const list = next.get(entry.uri);
      if (list) list.push(entry.diagnostic);
      else next.set(entry.uri, [entry.diagnostic]);
    }
    for (const { configProblem } of folders.values()) {
      if (!configProblem) continue;
      const { file, line, column, message } = configProblem;
      const uri = uriFor(file);
      const start = { line: line - 1, character: column - 1 };
      const range = { start, end: { ...start, character: column } };
      next.set(uri, [
        ...(next.get(uri) ?? []),
        { range, source: 'loadwise', severity: DiagnosticSeverity.Error, message },
      ]);
    }
    for (const uri of published.keys()) if (!next.has(uri)) publishFile(uri, []);
    for (const [uri, diagnostics] of next) publishFile(uri, diagnostics);
    refreshEditorPresentation();
  }
  const maxDirtySnapshotBytes = 4 * 1024 * 1024;
  // Each report's diagnostics stay valid until the report, a document, a setting or a dismissal
  // changes, so a new report from one checker leaves the others' diagnostics as they are.
  const builtReports = new WeakMap<FolderState, Map<CheckerReport, CachedReport>>();
  const entriesByFile = new WeakMap<FolderState, Map<string, PublishedFinding[]>>();
  function reportBuilder(folder: FolderState) {
    const settings = settingsFor(folder);
    const byDirectory = new Map<string, Dismissals[]>();
    // One read per file for the whole rebuild, however many findings it has.
    const read = new Map<string, EditorDocument | undefined>();
    const cachedDocumentFor = (filename: string) => {
      const key = fileKey(filename);
      if (!read.has(key)) read.set(key, documentFor(filename));
      return read.get(key);
    };
    const saved = new Map<string, EditorDocument | undefined>();
    const savedDocumentFor = (filename: string) => {
      const key = fileKey(filename);
      if (!saved.has(key)) saved.set(key, readDiskDocument(filename, maxDirtySnapshotBytes));
      return saved.get(key);
    };
    return (source: string, findings: readonly Finding[]): PublishedFinding[] => {
      const rebuilt = buildDiagnostics(folder.root, source, findings, {
        logError,
        isDismissed(entry) {
          const directory = path.dirname(entry.file);
          let stores = byDirectory.get(directory);
          if (!stores) {
            stores = storesFor(directory);
            byDirectory.set(directory, stores);
          }
          return stores.some((store) => store.has(entry));
        },
        severity: settings.severity,
        severityFor: (filename) => settingsFor(folderFor(filename) ?? folder).severity,
        documentFor: cachedDocumentFor,
        savedDocumentFor,
        uriFor,
      });
      for (const entry of rebuilt) {
        if (entry.anchor.fix && findingFixIsApplied(entry, cachedDocumentFor(entry.filename)))
          appliedInBuffer.add(entry);
      }
      return rebuilt;
    };
  }
  /**
   * Rebuilds every report, only the files a document change affects, or the reports that are new.
   * Diagnostics follow open buffers only when rebuilt, so with new reports the open files' findings
   * of the other reports are rebuilt too.
   */
  function rebuildEntries(
    folder: FolderState,
    scope: { changedFile?: string; newReportsOnly?: boolean } = {},
  ): boolean {
    const previous = builtReports.get(folder);
    const next = new Map<CheckerReport, CachedReport>();
    for (const report of folder.session.reports()) {
      next.set(report, previous?.get(report) ?? indexReport(folder.root, report));
    }
    let changedKeys: Set<string> | undefined;
    if (scope.changedFile !== undefined) changedKeys = new Set([fileKey(scope.changedFile)]);
    else if (scope.newReportsOnly) changedKeys = new Set(openFiles.keys());
    const affected = changedKeys && filesAffectedBy(next.values(), changedKeys);
    let build: ReturnType<typeof reportBuilder> | undefined;
    let changed = !affected || (previous?.size ?? 0) !== next.size;
    for (const [report, cached] of next) {
      const changedSources = previous?.has(report) ? affected : undefined;
      if (changedSources && !hasAffectedSource(cached, changedSources)) continue;
      const findings = changedSources
        ? report.findings.filter((finding) => changedSources.has(sourceKey(folder.root, finding)))
        : report.findings;
      build ??= reportBuilder(folder);
      let entries = build(report.source, findings);
      if (changedSources) {
        const retained = cached.entries.filter((entry) => !changedSources.has(fileKey(entry.filename)));
        entries = retained.concat(entries);
      }
      next.set(report, { ...cached, entries });
      changed = true;
    }
    if (!changed) return false;
    builtReports.set(folder, next);
    folder.entries = [...next.values()].flatMap((report) => report.entries);
    entriesByFile.set(
      folder,
      Map.groupBy(folder.entries, (entry) => fileKey(entry.filename)),
    );
    return true;
  }
  /** After a checker reported: rebuild only its report. */
  function republish(folder: FolderState): void {
    rebuildEntries(folder, { newReportsOnly: true });
    sendDiagnostics();
  }
  function republishAll({ reloadNestedStores = false } = {}): void {
    // A settings change or a write through a live store needs no disk reads for other stores.
    if (reloadNestedStores) nestedStores.clear();
    for (const folder of folders.values()) rebuildEntries(folder);
    sendDiagnostics();
  }
  function republishDocument(filename: string): void {
    let changed = false;
    for (const folder of foldersFor(filename)) {
      if (rebuildEntries(folder, { changedFile: filename })) changed = true;
      // A config error can be the only diagnostic when the editor opens a different spelling of its URI.
      if (folder.configProblem && fileKey(folder.configProblem.file) === fileKey(filename)) changed = true;
    }
    if (changed) sendDiagnostics();
  }
  function fileEntries(folder: FolderState, key: string): readonly PublishedFinding[] {
    return entriesByFile.get(folder)?.get(key) ?? [];
  }

  function refreshAppliedFixes(filename: string): void {
    const key = fileKey(filename);
    const candidates = foldersFor(filename).flatMap((folder) =>
      fileEntries(folder, key).filter((entry) => entry.anchor.fix),
    );
    if (!candidates.length) return;
    const snapshot = documentFor(filename);
    let changed = false;
    for (const entry of candidates) {
      const applied = findingFixIsApplied(entry, snapshot);
      if (applied === appliedInBuffer.has(entry)) continue;
      if (applied) appliedInBuffer.add(entry);
      else appliedInBuffer.delete(entry);
      changed = true;
    }
    if (changed) sendDiagnostics();
  }

  return {
    dismissalStores,
    dismissalStoreFor,
    folderFor,
    foldersFor,
    entriesFor,
    anyFolderScanning,
    flushPresentationRefresh,
    republish,
    republishAll,
    republishDocument,
    refreshAppliedFixes,
  };
}
