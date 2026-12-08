import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createHash } from 'node:crypto';
import { isEditorScan } from '../system/environment.js';
import { errorCode } from '../system/error-code.js';

const maximumRegistrationBytes = 24;
const maximumProcessId = 0x7fffffff;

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

function registeredSignals(directory: string): string[] {
  if (!isPrivateDirectory(directory)) return [];
  return fs
    .readdirSync(directory, { withFileTypes: true })
    .flatMap((entry) =>
      entry.isFile() && /^watch-[0-9a-f]{32}$/.test(entry.name) ? [path.join(directory, entry.name)] : [],
    );
}

function listenerPid(file: string): number | undefined {
  try {
    const stat = fs.lstatSync(file, { throwIfNoEntry: false });
    if (!stat?.isFile() || stat.size > maximumRegistrationBytes) return;
    const content = fs.readFileSync(file, 'utf8').trim();
    if (!/^[1-9]\d{0,9}$/.test(content)) return;
    const pid = Number(content);
    if (pid <= maximumProcessId) return pid;
  } catch {
    // A refresh or editor shutdown can remove the registration between stat and read.
  }
}

function isLiveRegistration(file: string): boolean {
  const pid = listenerPid(file);
  if (pid === undefined) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    return errorCode(error) === 'EPERM';
  }
}

function isEditorListening(root: string): boolean {
  try {
    return registeredSignals(signalDirectory(root)).some(isLiveRegistration);
  } catch {
    return false;
  }
}

function requestRefresh(root: string) {
  for (const registration of registeredSignals(signalDirectory(root))) {
    try {
      fs.unlinkSync(registration);
    } catch {
      // A second CLI or the closing editor may already have removed the registration.
    }
  }
}

function notifyEditor(input: string) {
  if (isEditorScan()) return;
  try {
    const canonical = fs.realpathSync.native(input);
    const root = fs.statSync(canonical).isDirectory() ? canonical : path.dirname(canonical);
    requestRefresh(root);
    // Running a nested config from a workspace root should also refresh that workspace.
    const cwd = fs.realpathSync.native(process.cwd());
    const relative = path.relative(cwd, root);
    if (relative && relative !== '..' && !relative.startsWith('..' + path.sep) && !path.isAbsolute(relative))
      requestRefresh(cwd);
  } catch {
    // Temp storage and editor availability must never affect a terminal or CI result.
  }
}

export { signalDirectory, isPrivateDirectory, isEditorListening, notifyEditor };
