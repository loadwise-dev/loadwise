import fs from 'node:fs';
import type { FSWatcher, Stats } from 'node:fs';
import path from 'node:path';
import { debuglog } from 'node:util';
import { ignoredFolders, isBuildOutputFolder, isIgnoredProjectFolder } from './system/build-output.js';
import { errorCode } from './system/error-code.js';
import { terminalSafe } from './system/terminal-safe.js';

const filePollMilliseconds = 250;
const debug = debuglog('loadwise');

type WatchHandle = { close(): void };

function watchWithErrors(watcher: FSWatcher, failed: (error: Error) => void): WatchHandle {
  watcher.on('error', failed);
  return {
    close() {
      try {
        watcher.close();
      } finally {
        watcher.off('error', failed);
      }
    },
  };
}

function isIgnoredPath(root: string, file: string): boolean {
  const segments = path.relative(root, file).split(path.sep);
  // The marker can turn a source tree into an ignored virtual environment. Only its ancestors can hide it.
  if (segments.at(-2) === 'venv' && segments.at(-1)?.toLowerCase() === 'pyvenv.cfg') segments.splice(-2);
  let relative = '';
  for (const segment of segments) {
    relative = relative ? relative + '/' + segment : segment;
    if (isIgnoredProjectFolder(root, relative)) return true;
  }
  return false;
}

// Linux's recursive watcher walks and registers ignored subtrees before it filters any events.
function watchPrunedDirectory(
  root: string,
  changed: (file: string | null) => void,
  failed: (error: Error) => void,
): WatchHandle {
  const watchers = new Map<string, WatchHandle>();

  // A nested build folder can become source when its sibling manifest is removed. Filter its events
  // against the live layout, but only prune directories whose classification cannot change.
  function pruned(folder: string, name: string): boolean {
    return ignoredFolders.has(name) || (folder === root && isBuildOutputFolder(root, name));
  }

  function remove(directory: string): void {
    const prefix = directory.endsWith(path.sep) ? directory : directory + path.sep;
    for (const [watched, watcher] of watchers) {
      if (watched !== directory && !watched.startsWith(prefix)) continue;
      watcher.close();
      watchers.delete(watched);
    }
  }

  function add(directory: string): void {
    const pending = [directory];
    for (const folder of pending) {
      if (watchers.has(folder)) continue;
      try {
        const watcher = fs.watch(folder, (event, file) => {
          const target = file === null ? null : path.join(folder, file);
          if (file !== null && pruned(folder, file)) return;
          try {
            if (event === 'rename' && target !== null) {
              if (watchers.has(target)) remove(target);
              if (fs.lstatSync(target, { throwIfNoEntry: false })?.isDirectory()) add(target);
            }
            changed(target);
          } catch (error) {
            failed(error instanceof Error ? error : new Error(String(error)));
          }
        });
        watchers.set(folder, watchWithErrors(watcher, failed));
        for (const entry of fs.readdirSync(folder, { withFileTypes: true })) {
          if (entry.isDirectory() && !pruned(folder, entry.name)) pending.push(path.join(folder, entry.name));
        }
      } catch (error) {
        remove(folder);
        const code = errorCode(error);
        if (folder === root) throw error;
        if (code === 'ENOENT') continue;
        if (code !== 'EACCES' && code !== 'EPERM') throw error;
        debug('Watch skipped unreadable directory %s (%s)', terminalSafe(folder), code);
      }
    }
  }

  try {
    add(root);
  } catch (error) {
    remove(root);
    throw error;
  }
  return { close: () => remove(root) };
}

function outputFileIdentity(descriptor: number) {
  try {
    const output = fs.fstatSync(descriptor, { bigint: true });
    if (output.isFile() && output.ino !== 0n) return output;
  } catch {
    // A terminal, pipe or unavailable FD has no output file to filter.
  }
}

function watchCheckInputs(
  directory: string,
  dependencyFiles: readonly string[],
  rerun: () => void,
  failed: (error: Error) => void,
): WatchHandle & { updateDependencies(files: readonly string[]): void } {
  const key = (file: string) => (process.platform === 'win32' ? path.resolve(file).toLowerCase() : path.resolve(file));
  const polls = new Map<string, { file: string; changed(current: Stats, previous: Stats): void }>();
  const outputs = [outputFileIdentity(1), outputFileIdentity(2)].filter((identity) => identity !== undefined);
  function isWatchOutput(file: string): boolean {
    if (!outputs.length) return false;
    try {
      const target = fs.statSync(file, { bigint: true, throwIfNoEntry: false });
      return target !== undefined && outputs.some(({ dev, ino }) => target.dev === dev && target.ino === ino);
    } catch {
      return false;
    }
  }
  function changed(file: string | null, event?: string): void {
    if (file !== null && (isIgnoredPath(directory, file) || polls.has(key(file)) || isWatchOutput(file))) return;
    // Windows also reports a directory's metadata when a scanner opens it. Keep rename events
    // for additions and removals, and rescan if the path can no longer be inspected.
    if (process.platform === 'win32' && event === 'change' && file !== null) {
      try {
        if (fs.lstatSync(file, { throwIfNoEntry: false })?.isDirectory()) return;
      } catch {
        // An unreadable path may still be an edited input.
      }
    }
    rerun();
  }

  let tree: WatchHandle;
  if (process.platform === 'linux') {
    tree = watchPrunedDirectory(directory, changed, failed);
  } else {
    const watcher = fs.watch(directory, { recursive: true }, (event, file) => {
      changed(file === null ? null : path.join(directory, file), event);
    });
    tree = watchWithErrors(watcher, failed);
  }
  function close(): void {
    tree.close();
    for (const { file, changed } of polls.values()) fs.unwatchFile(file, changed);
  }
  function updateDependencies(files: readonly string[]): void {
    const next = new Map(files.map((file) => [key(file), file]));
    for (const [id, { file, changed }] of polls) {
      if (next.has(id)) continue;
      fs.unwatchFile(file, changed);
      polls.delete(id);
    }
    // Poll the supplied path so changes to symlink targets and symlink retargeting are both observed.
    for (const [id, file] of next) {
      if (polls.has(id)) continue;
      const changed = (current: Stats, previous: Stats) => {
        if ((current.nlink || previous.nlink) && !isWatchOutput(file)) rerun();
      };
      fs.watchFile(file, { interval: filePollMilliseconds }, changed);
      polls.set(id, { file, changed });
    }
  }
  try {
    updateDependencies(dependencyFiles);
  } catch (error) {
    close();
    throw error;
  }
  return { close, updateDependencies };
}

export { watchCheckInputs };
