import path from 'node:path';
import { CodeLensRefreshRequest } from 'vscode-languageserver/node';
import type { ClientCapabilities, Connection, Diagnostic } from 'vscode-languageserver/node';
import { isRecord } from '../shared/system/is-record.js';
import { isPathInsideOrEqual } from '../shared/system/path-inside.js';
import type { Finding } from '../shared/types.js';
import { buildDiagnostics, findingFixIsApplied, type PublishedFinding } from './diagnostics.js';
import { readDiskDocument, type EditorDocument } from './editor-document.js';
import type { FolderState } from './language-server.js';
import type { LoadwiseSettings } from './scan-session.js';
import { fileKey, filenameOf } from './workspace-paths.js';

interface DiagnosticWorkspace {
  connection: Connection;
  folders: ReadonlyMap<string, FolderState>;
  capabilities(): ClientCapabilities;
  settingsFor(folder: FolderState): LoadwiseSettings;
  documentFor(filename: string): EditorDocument | undefined;
  uriFor(filename: string): string;
}

// A parent folder and a folder nested in it both report the nested files. One diagnostic is shown
// for each, taken from the deepest folder, whose settings and dismissals own the file.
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

/** Own publication state for one server, including open buffers shared by nested folders. */
export function createWorkspaceDiagnostics({
  connection,
  folders,
  capabilities,
  settingsFor,
  documentFor,
  uriFor,
}: DiagnosticWorkspace) {
  const published = new Map<string, string>();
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
    return visibleFindings(
      deepestFirst().flatMap((folder) => folder.entries.filter((entry) => fileKey(entry.filename) === key)),
    );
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
      connection.sendRequest(CodeLensRefreshRequest.type).catch(() => {});
    if (capabilities().workspace?.inlayHint?.refreshSupport) connection.languages.inlayHint.refresh().catch(() => {});
  }
  function refreshEditorPresentation(): void {
    presentationRefreshPending = true;
    flushPresentationRefresh();
  }
  // Unchanged files are not resent, and files whose findings are gone get an empty list.
  function sendDiagnostics(): void {
    const next = new Map<string, Diagnostic[]>();
    for (const entry of visibleFindings(deepestFirst().flatMap((folder) => folder.entries))) {
      const list = next.get(entry.uri);
      if (list) list.push(entry.diagnostic);
      else next.set(entry.uri, [entry.diagnostic]);
    }
    for (const uri of published.keys()) {
      if (next.has(uri)) continue;
      published.delete(uri);
      connection.sendDiagnostics({ uri, diagnostics: [] }).catch(() => {});
    }
    for (const [uri, diagnostics] of next) {
      const text = JSON.stringify(diagnostics);
      if (published.get(uri) === text) continue;
      published.set(uri, text);
      connection.sendDiagnostics({ uri, diagnostics }).catch(() => {});
    }
    refreshEditorPresentation();
  }
  const maxDirtySnapshotBytes = 4 * 1024 * 1024;
  function rebuildEntries(folder: FolderState, changedFile?: string): boolean {
    const sourceKey = (finding: Finding) =>
      fileKey(path.resolve(folder.root, typeof finding.file === 'string' ? finding.file : 'package.json'));
    let reports = [...folder.session.reports()];
    let retained: PublishedFinding[] = [];
    if (changedFile !== undefined) {
      const changedKey = fileKey(changedFile);
      const affected = new Set([changedKey]);
      // Related diagnostic ranges also depend on the open buffer of the changed file.
      const refersToChange = (finding: Finding) =>
        Array.isArray(finding.related) &&
        finding.related.some(
          (item: unknown) =>
            isRecord(item) &&
            typeof item.file === 'string' &&
            fileKey(path.resolve(folder.root, item.file)) === changedKey,
        );
      for (const { findings } of reports) {
        for (const finding of findings.filter(refersToChange)) affected.add(sourceKey(finding));
      }
      reports = reports.map((report) => ({
        ...report,
        findings: report.findings.filter((finding) => affected.has(sourceKey(finding))),
      }));
      retained = folder.entries.filter((entry) => !affected.has(fileKey(entry.filename)));
      if (retained.length === folder.entries.length && reports.every((report) => !report.findings.length)) return false;
    }
    const settings = settingsFor(folder);
    // One read per file for the whole report, however many findings it has.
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
    const rebuilt = reports.flatMap(({ source, findings }) =>
      buildDiagnostics(folder.root, source, findings, {
        // A nested folder's own dismissal file decides for its files.
        isDismissed: (entry) => (folderFor(entry.file) ?? folder).dismissals.has(entry),
        severity: settings.severity,
        severityFor: (filename) => settingsFor(folderFor(filename) ?? folder).severity,
        documentFor: cachedDocumentFor,
        savedDocumentFor,
        uriFor,
      }),
    );
    for (const entry of rebuilt) {
      if (entry.anchor.fix && findingFixIsApplied(entry, cachedDocumentFor(entry.filename))) appliedInBuffer.add(entry);
    }
    folder.entries = retained.concat(rebuilt);
    return true;
  }
  function republish(folder: FolderState): void {
    rebuildEntries(folder);
    sendDiagnostics();
  }
  function republishAll(): void {
    for (const folder of folders.values()) rebuildEntries(folder);
    sendDiagnostics();
  }
  function republishDocument(filename: string): void {
    let changed = false;
    for (const folder of foldersFor(filename)) {
      if (rebuildEntries(folder, filename)) changed = true;
    }
    if (changed) sendDiagnostics();
  }

  function refreshAppliedFixes(filename: string): void {
    const key = fileKey(filename);
    const candidates = foldersFor(filename).flatMap((folder) =>
      folder.entries.filter((entry) => entry.anchor.fix && fileKey(entry.filename) === key),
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
