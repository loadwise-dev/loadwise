import { FileChangeType } from 'vscode-languageserver/node';
import { isPathInside } from '../shared/system/path-inside.js';
import type { FolderState } from './language-server.js';
import type { LoadwiseSettings } from './scan-session.js';
import type { Dismissals } from './types/dismissal.js';
import { classifyChange } from './workspace-files.js';
import { fileKey } from './workspace-paths.js';

interface ChangeWorkspace {
  foldersFor(filename: string): FolderState[];
  settingsFor(folder: FolderState): LoadwiseSettings;
  inheritedPolicyWatches: ReadonlyMap<FolderState, ReadonlyMap<string, object>>;
  dismissalStoreFor(filename: string): Dismissals | undefined;
  republishAll(): void;
}

interface FileChange {
  filename: string;
  type: FileChangeType;
}

interface ScanOptions {
  restart: boolean;
  filesAddedOrRemoved: boolean;
  /** Set only while every added or removed file was created. */
  createdFiles?: string[];
  savedSource?: string;
  sourceEditsOnly: boolean;
}

function recordChange(
  options: ScanOptions,
  { filename, type }: FileChange,
  kind: ReturnType<typeof classifyChange>,
  saved?: { knownExisting: boolean },
): void {
  options.restart ||= kind === 'config';
  options.filesAddedOrRemoved ||= type !== FileChangeType.Changed;
  if (type === FileChangeType.Created) options.createdFiles?.push(filename);
  if (type === FileChangeType.Deleted) options.createdFiles = undefined;
  if (saved && kind === 'source') options.savedSource = filename;
  options.sourceEditsOnly &&=
    (saved?.knownExisting ?? true) &&
    type === FileChangeType.Changed &&
    kind === 'source' &&
    /\.(?:[cm]?[jt]s|[jt]sx)$/i.test(filename);
}

// A deleted directory may be the only event for every reported file under it.
function deletedInput(folder: FolderState, { filename, type }: FileChange): boolean {
  return (
    type === FileChangeType.Deleted &&
    (folder.session.hasInputDirectory(filename) ||
      folder.entries.some((entry) => isPathInside(filename, entry.filename)))
  );
}

const dismissalDebounceMs = 50;

function createFileChangeHandler({
  foldersFor,
  settingsFor,
  inheritedPolicyWatches,
  dismissalStoreFor,
  republishAll,
}: ChangeWorkspace) {
  const pending = new Set<Dismissals>();
  let timer: NodeJS.Timeout | undefined;
  let active: AbortController | undefined;

  function cancelReload(): void {
    clearTimeout(timer);
    active?.abort();
    active = undefined;
  }

  async function reloadPending(): Promise<void> {
    const controller = new AbortController();
    active = controller;
    // A checkout may update every nested store. Keep only one file buffer open at a time.
    for (const store of pending) {
      await store.reloadAsync(controller.signal);
      if (controller.signal.aborted) return;
    }
    active = undefined;
    pending.clear();
    republishAll();
  }

  // An explicit command must see earlier watcher events even during the debounce interval.
  function flushDismissals(): void {
    if (!pending.size) return;
    cancelReload();
    for (const store of pending) store.reload();
    pending.clear();
    republishAll();
  }

  function affectedFolders(filename: string, key: string): Set<FolderState> {
    const affected = new Set(foldersFor(filename));
    for (const [folder, watches] of inheritedPolicyWatches) {
      if (watches.has(key)) affected.add(folder);
    }
    return affected;
  }

  function queueDismissal(filename: string): boolean {
    const store = dismissalStoreFor(filename);
    if (!store) return false;
    pending.add(store);
    return true;
  }

  // A change can affect several nested folders. Schedule each once per notification.
  function filesChanged(changes: readonly FileChange[], saved?: { knownExisting: boolean }): void {
    const touched = new Map<FolderState, ScanOptions>();
    let changedDismissals = false;
    for (const change of changes) {
      const { filename, type } = change;
      const key = fileKey(filename);
      for (const folder of affectedFolders(filename, key)) {
        const kind = inheritedPolicyWatches.get(folder)?.has(key)
          ? 'config'
          : classifyChange(folder.root, filename, settingsFor(folder).project, type === FileChangeType.Deleted);
        if (kind === 'ignored' && !deletedInput(folder, change)) continue;
        if (kind === 'dismissals') {
          changedDismissals = queueDismissal(filename) || changedDismissals;
          continue;
        }
        const options = touched.get(folder) ?? {
          restart: false,
          filesAddedOrRemoved: false,
          createdFiles: [],
          sourceEditsOnly: true,
        };
        recordChange(options, change, kind, saved);
        touched.set(folder, options);
      }
    }
    // A nested folder's dismissals also hide its files' findings from the parent folder.
    if (changedDismissals) {
      cancelReload();
      timer = setTimeout(reloadPending, dismissalDebounceMs);
    }
    for (const [folder, options] of touched) folder.session.schedule(options);
  }
  return { filesChanged, flushDismissals, cancelReload };
}

export { createFileChangeHandler };
