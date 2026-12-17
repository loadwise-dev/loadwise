// `loadwise lsp`: the language server every editor uses. It runs the checkers on each workspace
// folder, publishes their findings as diagnostics, and offers hovers, fixes, dismissals and code
// lenses over the Language Server Protocol on stdin and stdout.
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { cliEntryPath, packageManifest } from '../shared/package-root.js';
import {
  DidChangeConfigurationNotification,
  DidChangeWatchedFilesNotification,
  FileChangeType,
  RegistrationRequest,
  TextDocuments,
  UnregistrationRequest,
  createConnection,
} from 'vscode-languageserver/node';
import { TextDocument } from 'vscode-languageserver-textdocument';
import type {
  ClientCapabilities,
  Connection,
  FileEvent,
  InitializeParams,
  InitializeResult,
  TextDocumentPositionParams,
  WorkDoneProgressServerReporter,
  WorkspaceFolder,
} from 'vscode-languageserver/node';
import { codeActions, codeLenses } from './actions.js';
import { parseArguments, serverCapabilities, usage } from './server-protocol.js';
import { hoverFor } from './diagnostics.js';
import { inlayHints, recommendationRows } from './line-recommendations.js';
import { inlineFix, suggestFix } from './inline-fix.js';
import { createDismissals } from './dismissals.js';
import { createEditorDocument, readDiskDocument } from './editor-document.js';
import { createScanSession, explicitProject } from './scan-session.js';
import { createProjectWatches } from './project-watches.js';
import { classifyChange, watchPatternsFor } from './workspace-files.js';
import { yamlFile } from '../security/files/index.js';
import { runCommand } from './server-commands.js';
import { fileKey, filenameOf, isRealPathInside, readEditorSnapshotText } from './workspace-paths.js';
import { createWorkspaceDiagnostics } from './workspace-diagnostics.js';
import { defaultSettings, scanSettingsKey, settingsFrom } from './server-settings.js';
import { createFailureNotice } from './failure-notice.js';
import type { PublishedFinding } from './diagnostics.js';
import type { EditorDocument } from './editor-document.js';
import type { FixWorkspace } from './fix-edits.js';
import type { LoadwiseSettings, ScanSession } from './scan-session.js';
import type { Dismissals } from './types/dismissal.js';
import { toPosixPath } from '../shared/system/posix-path.js';
import { isRecord } from '../shared/system/is-record.js';

/** One workspace folder: its scans, dismissals and the diagnostics last built from them. */
export interface FolderState {
  root: string;
  uri: string;
  name: string;
  session: ScanSession;
  dismissals: Dismissals;
  entries: PublishedFinding[];
  /** The folder's own settings, read with workspace/configuration. */
  folderSettings: Partial<LoadwiseSettings>;
}

/** What the command handlers need from the running server. */
export interface ServerContext {
  connection: Connection;
  folders(): Iterable<FolderState>;
  hasFolder(folder: FolderState): boolean;
  scanWorkspace(): Promise<void>;
  folderFor(filename: string): FolderState | undefined;
  entriesFor(uri: string): PublishedFinding[];
  fixWorkspace(): FixWorkspace;
  republishAll(): void;
}

const recommendationsRequest = 'loadwise/recommendations';

function startServer(connection: Connection): void {
  const documents = new TextDocuments(TextDocument);
  let openSnapshots = new WeakMap<TextDocument, EditorDocument>();
  const openUris = new Map<string, string[]>();
  const savedVersions = new Map<string, number>();
  const pendingDiskChecks = new Map<string, number>();
  const existingOnOpen = new Set<string>();
  let configurationVersion = 0;
  const previousScanSettings = new Map<FolderState, string>();
  const folders = new Map<string, FolderState>();
  // The latest workspace/configuration request per folder; an older answer arriving later is dropped.
  const settingsRequests = new Map<FolderState, { promise: Promise<void>; resolve(): void }>();
  const inheritedPolicyWatches = new Map<FolderState, Map<string, object>>();
  const watchMethod = DidChangeWatchedFilesNotification.type.method;
  const projectWatches = createProjectWatches({
    register: (id, globPattern) =>
      connection.sendRequest(RegistrationRequest.type, {
        registrations: [{ id, method: watchMethod, registerOptions: { watchers: [{ globPattern }] } }],
      }),
    unregister: (id) =>
      connection.sendRequest(UnregistrationRequest.type, { unregisterations: [{ id, method: watchMethod }] }),
    logError: (message) => connection.console.error(message),
  });
  let capabilities: ClientCapabilities = {};
  let clientShowsOutput = false;
  const notifyScanFailure = createFailureNotice(connection, () => clientShowsOutput);
  let initialSettings: Partial<LoadwiseSettings> = {};
  let pushedSettings: Partial<LoadwiseSettings> = {};
  let progress: WorkDoneProgressServerReporter | undefined;
  let progressStarting = false;
  let disposed = false;

  function settingsFor(folder: FolderState): LoadwiseSettings {
    return { ...defaultSettings, ...initialSettings, ...pushedSettings, ...folder.folderSettings };
  }
  function documentFor(filename: string, diskFile = filename): EditorDocument | undefined {
    const key = fileKey(filename);
    const uri = openUris.get(key)?.at(-1);
    const open = uri === undefined ? undefined : documents.get(uri);
    if (!open) return readDiskDocument(diskFile);
    const previous = openSnapshots.get(open);
    const dirty = savedVersions.get(open.uri) !== open.version;
    if (previous?.version === open.version && previous.isDirty === dirty) return previous;
    const text = open.getText();
    const initialVersion = pendingDiskChecks.get(open.uri);
    if (initialVersion !== undefined) {
      pendingDiskChecks.delete(open.uri);
      if (initialVersion === open.version) {
        const owner = folderFor(filename);
        const saved = owner && isRealPathInside(owner.root, filename) ? readDiskDocument(diskFile) : undefined;
        if (saved?.getText() === text.replace(/^\uFEFF/, '')) savedVersions.set(open.uri, initialVersion);
      }
    }
    const snapshot = createEditorDocument(filename, text, {
      languageId: open.languageId,
      version: open.version,
      isDirty: savedVersions.get(open.uri) !== open.version,
    });
    openSnapshots.set(open, snapshot);
    return snapshot;
  }
  function uriFor(filename: string): string {
    return openUris.get(fileKey(filename))?.at(-1) ?? pathToFileURL(filename).href;
  }
  const {
    folderFor,
    foldersFor,
    entriesFor,
    anyFolderScanning,
    flushPresentationRefresh,
    republish,
    republishAll,
    republishDocument,
    refreshAppliedFixes,
  } = createWorkspaceDiagnostics({
    connection,
    logError: (message) => connection.console.error(message),
    folders,
    capabilities: () => capabilities,
    settingsFor,
    documentFor,
    uriFor,
    openFileKeys: () => openUris.keys(),
  });

  function snapshotText(filename: string, maximumBytes: number, diskFile = filename): string | undefined {
    const uri = openUris.get(fileKey(filename))?.at(-1);
    const open = uri === undefined ? undefined : documents.get(uri);
    return readEditorSnapshotText(open?.getText(), diskFile, maximumBytes);
  }

  function fixWorkspace(): FixWorkspace {
    const workspaceEdit = capabilities.workspace?.workspaceEdit;
    const supportsDocumentChanges = workspaceEdit?.documentChanges === true;
    return {
      rootFor: (filename) => folderFor(filename)?.root,
      documentFor,
      snapshotText,
      uriFor,
      keyOf: fileKey,
      supportsDocumentChanges,
      failureHandling: workspaceEdit?.failureHandling,
      canCreateFiles: supportsDocumentChanges && Boolean(workspaceEdit?.resourceOperations?.includes('create')),
    };
  }

  function updateProgress(): void {
    if (disposed) return;
    flushPresentationRefresh();
    const scanning = anyFolderScanning();
    if (!scanning && progress) {
      progress.done();
      progress = undefined;
    }
    if (!scanning || progress || progressStarting) return;
    progressStarting = true;
    connection.window.createWorkDoneProgress().then(
      (reporter) => {
        progressStarting = false;
        if (disposed || !anyFolderScanning()) {
          reporter.done();
          return;
        }
        progress = reporter;
        reporter.begin('Loadwise', undefined, 'Scanning');
        updateProgress();
      },
      () => {
        progressStarting = false;
      },
    );
  }

  async function pullSettings(folder: FolderState): Promise<void> {
    if (!capabilities.workspace?.configuration) return;
    const pending = Promise.withResolvers<void>();
    settingsRequests.get(folder)?.resolve();
    settingsRequests.set(folder, pending);
    try {
      const settings = await connection.workspace.getConfiguration({ scopeUri: folder.uri, section: 'loadwise' });
      if (settingsRequests.get(folder) === pending) folder.folderSettings = settingsFrom(settings);
    } catch (error: unknown) {
      connection.console.error('Could not read the loadwise settings: ' + String(error));
    } finally {
      if (settingsRequests.get(folder) === pending) settingsRequests.delete(folder);
      pending.resolve();
    }
  }
  function hasFolder(folder: FolderState): boolean {
    return folders.get(fileKey(folder.root)) === folder;
  }

  async function scanWorkspace(): Promise<void> {
    const remaining = new Set(folders.values());
    for (const folder of remaining) folder.dismissals.reload();
    republishAll();
    while (remaining.size) {
      for (const folder of remaining) {
        if (!hasFolder(folder)) {
          remaining.delete(folder);
          continue;
        }
        const ready = () => !settingsRequests.has(folder);
        if (ready() && (await folder.session.scanNow(ready))) remaining.delete(folder);
      }
      // Keep the scans serial, but only wait for settings after serving every ready folder.
      if (remaining.size) await Promise.race([...remaining].map((folder) => settingsRequests.get(folder)?.promise));
    }
  }

  function updateProjectWatch(folder: FolderState): void {
    const watch = capabilities.workspace?.didChangeWatchedFiles;
    if (!watch?.dynamicRegistration || !hasFolder(folder)) return;
    const project = explicitProject(folder.root, settingsFor(folder).project);
    const pattern = toPosixPath(project).replaceAll(/[?*[\]{}]/g, '[$&]');
    const choice =
      project && pattern
        ? { project, pattern: watch.relativePatternSupport ? { baseUri: folder.uri, pattern } : '**/' + pattern }
        : undefined;
    projectWatches.update(folder, choice, () => folder.session.schedule({ restart: true }));
  }
  function updateInheritedPolicyWatches(folder: FolderState, filenames: readonly string[]): void {
    if (!hasFolder(folder)) return;
    const next = new Map(filenames.map((filename) => [fileKey(filename), filename]));
    const owners = inheritedPolicyWatches.get(folder) ?? new Map<string, object>();
    for (const [key, owner] of owners) {
      if (next.has(key)) continue;
      projectWatches.remove(owner);
      owners.delete(key);
    }
    const watch = capabilities.workspace?.didChangeWatchedFiles;
    for (const [key, filename] of next) {
      if (owners.has(key)) continue;
      const owner = {};
      owners.set(key, owner);
      if (!watch?.dynamicRegistration) continue;
      const pattern = toPosixPath(watch.relativePatternSupport ? path.basename(filename) : filename).replaceAll(
        /[?*[\]{}]/g,
        '[$&]',
      );
      projectWatches.update(
        owner,
        {
          project: filename,
          pattern: watch.relativePatternSupport
            ? { baseUri: pathToFileURL(path.dirname(filename)).href, pattern }
            : pattern,
        },
        () => folder.session.schedule({ restart: true }),
      );
    }
    if (owners.size) inheritedPolicyWatches.set(folder, owners);
    else inheritedPolicyWatches.delete(folder);
  }
  async function addFolder({ uri, name }: WorkspaceFolder): Promise<void> {
    const root = filenameOf(uri);
    if (root === undefined || folders.has(fileKey(root)) || disposed) return;
    const folder: FolderState = {
      root,
      uri,
      name,
      dismissals: createDismissals(root, { onProblem: (message) => connection.console.error(message) }),
      entries: [],
      folderSettings: {},
      session: createScanSession({
        root,
        name,
        defaultCli: cliEntryPath,
        settings: () => settingsFor(folder),
        log: (text) => connection.console.info(text),
        logError: (text) => connection.console.error(text),
        onFailure: (coverageGap) => notifyScanFailure(folder, coverageGap),
        onPolicyFiles: (filenames) => updateInheritedPolicyWatches(folder, filenames),
        onReports: () => {
          openSnapshots = new WeakMap();
          republish(folder);
        },
        onStatus: updateProgress,
      }),
    };
    folders.set(fileKey(root), folder);
    await pullSettings(folder);
    if (!hasFolder(folder)) return;
    updateProjectWatch(folder);
    // A nested folder takes over the dismissals and the enabled setting of its files from the
    // folders around it.
    republishAll();
    folder.session.schedule();
  }
  function removeFolder({ uri }: WorkspaceFolder): void {
    const root = filenameOf(uri);
    const folder = root === undefined ? undefined : folders.get(fileKey(root));
    if (!folder || root === undefined) return;
    folder.session.dispose();
    projectWatches.remove(folder);
    updateInheritedPolicyWatches(folder, []);
    folders.delete(fileKey(root));
    settingsRequests.get(folder)?.resolve();
    settingsRequests.delete(folder);
    // The enclosing folders own its files again, with their own dismissals and settings.
    republishAll();
    updateProgress();
  }
  function disposeAll(): void {
    disposed = true;
    progress?.done();
    progress = undefined;
    for (const folder of folders.values()) folder.session.dispose();
    folders.clear();
    inheritedPolicyWatches.clear();
    for (const pending of settingsRequests.values()) pending.resolve();
    settingsRequests.clear();
  }

  // Groups the changes of one notification, so each folder rescans once. A file inside nested
  // folders changes the scans of each of them.
  function filesChanged(
    changes: readonly { filename: string; type: FileChangeType }[],
    saved?: { knownExisting: boolean },
  ): void {
    const knownExisting = saved?.knownExisting ?? true;
    const touched = new Map<
      FolderState,
      {
        restart: boolean;
        filesAddedOrRemoved: boolean;
        /** Every added or removed file, as long as none was removed. */
        createdFiles?: string[];
        savedSource?: string;
        sourceEditsOnly: boolean;
        yamlChanged: boolean;
      }
    >();
    let dismissalsChanged = false;
    for (const { filename, type } of changes) {
      const key = fileKey(filename);
      const affected = new Set(foldersFor(filename));
      for (const [folder, watches] of inheritedPolicyWatches) {
        if (watches.has(key)) affected.add(folder);
      }
      for (const folder of affected) {
        const kind = inheritedPolicyWatches.get(folder)?.has(key)
          ? 'config'
          : classifyChange(folder.root, filename, settingsFor(folder).project, type === FileChangeType.Deleted);
        if (kind === 'ignored') continue;
        if (kind === 'dismissals') {
          folder.dismissals.reload();
          dismissalsChanged = true;
          continue;
        }
        const flags = touched.get(folder) ?? {
          restart: false,
          filesAddedOrRemoved: false,
          createdFiles: [],
          sourceEditsOnly: true,
          yamlChanged: false,
        };
        touched.set(folder, flags);
        flags.restart ||= kind === 'config';
        flags.filesAddedOrRemoved ||= type !== FileChangeType.Changed;
        if (type === FileChangeType.Created) flags.createdFiles?.push(filename);
        if (type === FileChangeType.Deleted) flags.createdFiles = undefined;
        flags.yamlChanged ||= yamlFile.test(filename);
        if (saved && kind === 'source') flags.savedSource = filename;
        flags.sourceEditsOnly &&=
          knownExisting &&
          type === FileChangeType.Changed &&
          kind === 'source' &&
          /\.(?:[cm]?[jt]s|[jt]sx)$/i.test(filename);
      }
    }
    // A nested folder's dismissals also hide its files' findings from the parent folder.
    if (dismissalsChanged) republishAll();
    for (const [folder, options] of touched) folder.session.schedule(options);
  }
  function watchedFileEvents(events: readonly FileEvent[]): { filename: string; type: FileChangeType }[] {
    return events.flatMap(({ uri, type }) => {
      const filename = filenameOf(uri);
      return filename === undefined ? [] : [{ filename, type }];
    });
  }

  // Editors can restore unsaved buffers. Check the unchanged initial version against disk when a
  // finding needs it, so opening an unrelated document does not read it again.
  function documentOpened(document: TextDocument): void {
    const filename = filenameOf(document.uri);
    if (filename === undefined) return;
    const key = fileKey(filename);
    const aliases = openUris.get(key) ?? [];
    openUris.set(key, [...aliases.filter((uri) => uri !== document.uri), document.uri]);
    pendingDiskChecks.set(document.uri, document.version);
    existingOnOpen.delete(document.uri);
    const owner = folderFor(filename);
    if (owner && isRealPathInside(owner.root, filename) && fs.existsSync(filename)) existingOnOpen.add(document.uri);
    savedVersions.delete(document.uri);
    republishDocument(filename);
  }
  function documentClosed(uri: string): void {
    const filename = filenameOf(uri);
    if (filename === undefined) return;
    const key = fileKey(filename);
    const aliases = openUris.get(key) ?? [];
    const remaining = aliases.filter((open) => open !== uri);
    if (remaining.length) openUris.set(key, remaining);
    else openUris.delete(key);
    pendingDiskChecks.delete(uri);
    existingOnOpen.delete(uri);
    savedVersions.delete(uri);
    if (aliases.at(-1) === uri) republishDocument(filename);
  }

  const context: ServerContext = {
    connection,
    folders: () => folders.values(),
    hasFolder,
    scanWorkspace,
    folderFor,
    entriesFor,
    fixWorkspace,
    // A dismissal in a nested folder also hides the finding the parent folder reports.
    republishAll,
  };

  connection.onInitialize((params: InitializeParams): InitializeResult => {
    capabilities = params.capabilities;
    initialSettings = settingsFrom(params.initializationOptions);
    clientShowsOutput = isRecord(params.initializationOptions) && params.initializationOptions.showOutput === true;
    const legacyRoot = params.rootPath && path.isAbsolute(params.rootPath) ? params.rootPath : undefined;
    const rootUri = params.rootUri ?? (legacyRoot && pathToFileURL(legacyRoot).href);
    const rootFilename = rootUri ? filenameOf(rootUri) : undefined;
    const rootFolder = rootUri && rootFilename ? [{ uri: rootUri, name: path.basename(rootFilename) }] : [];
    const initialFolders = params.workspaceFolders ?? rootFolder;
    connection.onInitialized(async () => {
      // A client that advertises dynamic registration can still refuse it; the folders are scanned either way.
      if (capabilities.workspace?.didChangeWatchedFiles?.dynamicRegistration) {
        void connection.client
          .register(DidChangeWatchedFilesNotification.type, {
            watchers: watchPatternsFor(params.clientInfo?.name).map((globPattern) => ({ globPattern })),
          })
          .catch((error: unknown) => connection.console.error('Could not watch files: ' + String(error)));
      }
      if (capabilities.workspace?.didChangeConfiguration?.dynamicRegistration) {
        void connection.client
          .register(DidChangeConfigurationNotification.type, { section: 'loadwise' })
          .catch((error: unknown) =>
            connection.console.error('Could not watch the loadwise settings: ' + String(error)),
          );
      }
      if (capabilities.workspace?.workspaceFolders) {
        connection.workspace.onDidChangeWorkspaceFolders(({ added, removed }) => {
          removed.forEach(removeFolder);
          for (const folder of added) void addFolder(folder);
        });
      }
      await Promise.all(initialFolders.map(addFolder));
    });
    return {
      capabilities: serverCapabilities(capabilities),
      serverInfo: { name: 'loadwise', version: packageManifest.version },
    };
  });

  documents.onDidOpen(({ document }) => documentOpened(document));
  documents.onDidClose(({ document }) => documentClosed(document.uri));
  documents.onDidChangeContent(({ document }) => {
    const filename = filenameOf(document.uri);
    if (filename === undefined || openUris.get(fileKey(filename))?.at(-1) !== document.uri) return;
    refreshAppliedFixes(filename);
  });
  documents.onDidSave(({ document }) => {
    const filename = filenameOf(document.uri);
    if (filename === undefined) return;
    // Another alias of the file may hold different text, so its saved record no longer matches disk.
    for (const alias of openUris.get(fileKey(filename)) ?? []) {
      if (alias === document.uri) continue;
      pendingDiskChecks.delete(alias);
      savedVersions.delete(alias);
    }
    const knownExisting = existingOnOpen.delete(document.uri) || savedVersions.has(document.uri);
    pendingDiskChecks.delete(document.uri);
    savedVersions.set(document.uri, document.version);
    filesChanged([{ filename, type: FileChangeType.Changed }], { knownExisting });
  });
  connection.onDidChangeWatchedFiles(({ changes }) => filesChanged(watchedFileEvents(changes)));
  connection.onDidChangeConfiguration(async ({ settings }) => {
    const version = ++configurationVersion;
    // Changes can overlap while the client resolves folder settings. Compare with the last applied configuration.
    for (const folder of folders.values()) {
      if (!previousScanSettings.has(folder)) previousScanSettings.set(folder, scanSettingsKey(settingsFor(folder)));
    }
    if (settings !== null && settings !== undefined) pushedSettings = settingsFrom(settings);
    await Promise.all([...folders.values()].map(pullSettings));
    if (disposed || version !== configurationVersion) return;
    republishAll();
    for (const folder of folders.values()) {
      updateProjectWatch(folder);
      const previous = previousScanSettings.get(folder);
      // A folder added while the settings were read scans on its own.
      if (previous !== undefined && previous !== scanSettingsKey(settingsFor(folder))) {
        folder.session.schedule({ restart: true });
      }
    }
    previousScanSettings.clear();
  });

  connection.onHover(({ textDocument, position }, token) => {
    if (token.isCancellationRequested) return null;
    const findings = entriesFor(textDocument.uri);
    if (!findings.length) return null;
    const filename = filenameOf(textDocument.uri);
    const document = filename === undefined ? undefined : documentFor(filename);
    if (!document) return null;
    const folder = folderFor(document.filename);
    if (!folder) return null;
    const hover = hoverFor(document, findings, position, folder.root);
    return hover ? { contents: { kind: 'markdown', value: hover.markdown }, range: hover.range } : null;
  });
  connection.onCodeAction((params, token) => {
    if (token.isCancellationRequested) return [];
    const findings = entriesFor(params.textDocument.uri);
    const folder = findings.length ? folderFor(findings[0].filename) : undefined;
    return folder ? codeActions(findings, params, fixWorkspace(), folder.root) : [];
  });
  connection.languages.inlayHint.on(({ textDocument, range }, token) => {
    if (token.isCancellationRequested) return [];
    const findings = entriesFor(textDocument.uri);
    if (!findings.length) return [];
    const folder = folderFor(findings[0].filename);
    if (!folder || settingsFor(folder).inlineRecommendations === false) return [];
    const document = documentFor(findings[0].filename);
    if (!document) return [];
    const tabAutofix = !document.isDirty && settingsFor(folder).tabAutofix === true;
    return inlayHints(document, findings, range, folder.root, tabAutofix);
  });
  // The boxes have their own client-side setting, but turning off inline recommendations turns off the boxes too.
  connection.onRequest(recommendationsRequest, (params: unknown, token) => {
    if (token.isCancellationRequested) return [];
    if (!isRecord(params) || !isRecord(params.textDocument) || typeof params.textDocument.uri !== 'string') return [];
    const findings = entriesFor(params.textDocument.uri);
    if (!findings.length) return [];
    const folder = folderFor(findings[0].filename);
    const document = folder && documentFor(findings[0].filename);
    if (!folder || !document || settingsFor(folder).inlineRecommendations === false) return [];
    const tabAutofix = !document.isDirty && settingsFor(folder).tabAutofix === true;
    return recommendationRows(document, findings, folder.root, tabAutofix);
  });
  function completionFix({ textDocument, position }: TextDocumentPositionParams) {
    const open = documents.get(textDocument.uri);
    if (!open || (savedVersions.get(open.uri) !== open.version && pendingDiskChecks.get(open.uri) !== open.version))
      return;
    const findings = entriesFor(textDocument.uri);
    if (!findings.length) return;
    const folder = folderFor(findings[0].filename);
    if (!folder || settingsFor(folder).inlineRecommendations === false) return;
    const document = documentFor(findings[0].filename);
    return document && inlineFix(document, findings, position);
  }
  connection.languages.inlineCompletion.on((params) => {
    const fix = params.context.selectedCompletionInfo ? undefined : completionFix(params);
    return fix ? [fix] : [];
  });
  connection.onCompletion((params) => {
    const fix = capabilities.textDocument?.inlineCompletion ? undefined : completionFix(params);
    return fix ? [suggestFix(fix)] : [];
  });
  connection.onCodeLens(({ textDocument }) => {
    const filename = filenameOf(textDocument.uri);
    const folder = filename === undefined ? undefined : folderFor(filename);
    if (filename === undefined || !folder || !settingsFor(folder).codeLens) return [];
    const findings = entriesFor(textDocument.uri);
    const document = findings.length ? documentFor(filename) : undefined;
    return document ? codeLenses(findings, textDocument.uri, document, folder.root) : [];
  });
  connection.onExecuteCommand(({ command, arguments: commandArguments }) =>
    runCommand(context, command, commandArguments ?? []),
  );

  connection.onShutdown(() => {
    // The protocol is still open here, so unregister watches before dropping their handles.
    projectWatches.stop();
    disposeAll();
  });
  function closeAll(): void {
    projectWatches.close();
    disposeAll();
  }
  connection.onExit(closeAll);
  // The protocol library exits the process when the editor goes away; the checkers must not outlive it.
  process.on('exit', closeAll);
  documents.listen(connection);
  connection.listen();
}

function runLanguageServer(args: readonly string[]): number {
  if (args.length === 1 && (args[0] === '--help' || args[0] === '-h')) {
    console.log(usage);
    return 0;
  }
  parseArguments(args);
  startServer(createConnection(process.stdin, process.stdout));
  return 0;
}

export { runLanguageServer };
