import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createHash } from 'node:crypto';
import { setTimeout as delay } from 'node:timers/promises';
import { isEditorScan } from '../system/environment.js';

// A task's own check must not trigger another editor scan. Its coverage still matches a terminal check.
const skipEditorRefreshVariable = 'LOADWISE_SKIP_EDITOR_REFRESH';
const refreshWaitMilliseconds = 1000;
const refreshPollMilliseconds = 25;

// Both standalone CLIs refresh the editor by deleting a registered signal file.
function signalDirectory(root: string) {
  let canonical = fs.realpathSync.native(root);
  if (process.platform === 'win32') canonical = canonical.toLowerCase();
  const user = String(process.getuid?.() ?? os.homedir());
  const key = createHash('sha256').update(user).update('\0').update(canonical).digest('hex');
  return path.join(fs.realpathSync.native(os.tmpdir()), 'loadwise-' + key);
}

function isPrivateDirectory(directory: string) {
  const stat = fs.lstatSync(directory, { throwIfNoEntry: false });
  return stat?.isDirectory() && (!process.getuid || (stat.uid === process.getuid() && (stat.mode & 0o077) === 0));
}

export function registeredSignals(directory: string): string[] {
  if (!isPrivateDirectory(directory)) return [];
  return fs
    .readdirSync(directory, { withFileTypes: true })
    .flatMap((entry) =>
      entry.isFile() && /^watch-[0-9a-f]{32}$/.test(entry.name) ? [path.join(directory, entry.name)] : [],
    );
}

function requestRefresh(registrations: readonly string[]): string[] {
  const requested: string[] = [];
  for (const registration of registrations) {
    try {
      fs.unlinkSync(registration);
      requested.push(registration);
    } catch {
      // A second CLI or the closing editor may already have removed the registration.
    }
  }
  return requested;
}

async function refreshListeningEditor(root: string, checkStartedAt?: number): Promise<boolean> {
  try {
    const directory = signalDirectory(root);
    const registrations = registeredSignals(directory);
    const rearmedDuringCheck = (file: string) => {
      const stat = fs.lstatSync(file, { throwIfNoEntry: false });
      return checkStartedAt !== undefined && stat?.isFile() && stat.mtimeMs > checkStartedAt;
    };
    if (checkStartedAt !== undefined && registrations.some(rearmedDuringCheck)) return true;
    let requested = requestRefresh(registrations);
    if (!requested.length) {
      const touched = fs.lstatSync(directory, { throwIfNoEntry: false })?.mtimeMs;
      if (touched === undefined || Date.now() - touched > refreshWaitMilliseconds || !isPrivateDirectory(directory))
        return false;
    }
    // A live watch re-arms the signal it accepted, without making the terminal wait for its scan to finish.
    // An orphan cannot acknowledge a request, and older integrations with empty signal files still work.
    const deadline = performance.now() + refreshWaitMilliseconds;
    do {
      if (requested.some((file) => fs.lstatSync(file, { throwIfNoEntry: false })?.isFile())) return true;
      await delay(refreshPollMilliseconds);
      // A different check may have deleted the registration just before this one arrived.
      if (!requested.length) {
        const rearmed = registeredSignals(directory);
        if (checkStartedAt !== undefined && rearmed.some(rearmedDuringCheck)) return true;
        requested = requestRefresh(rearmed);
      }
    } while (performance.now() < deadline);
  } catch {
    // A missing editor or unavailable signal directory must not affect command results.
  }
  return false;
}

function notifyEditor(input: string) {
  if (isEditorScan() || process.env[skipEditorRefreshVariable] === '1') return;
  try {
    const canonical = fs.realpathSync.native(input);
    const root = fs.statSync(canonical).isDirectory() ? canonical : path.dirname(canonical);
    requestRefresh(registeredSignals(signalDirectory(root)));
    // Running a nested config from a workspace root should also refresh that workspace.
    const cwd = fs.realpathSync.native(process.cwd());
    const relative = path.relative(cwd, root);
    if (relative && relative !== '..' && !relative.startsWith('..' + path.sep) && !path.isAbsolute(relative))
      requestRefresh(registeredSignals(signalDirectory(cwd)));
  } catch {
    // Temp storage and editor availability must never affect a terminal or CI result.
  }
}

export { signalDirectory, isPrivateDirectory, refreshListeningEditor, notifyEditor, skipEditorRefreshVariable };
