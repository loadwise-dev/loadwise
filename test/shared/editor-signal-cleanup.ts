// The editor refresh signals as the Go engine writes them (engine/internal/checkrun and engine/internal/watch), for
// tests that drive the real command. An editor registers an empty file named `watch-<32 hex digits>` in a private
// folder of the OS temp folder; a check asks for a refresh by deleting it, and the editor registers it again.
import { createHash, randomUUID } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import type { CleanupContext } from './temp-project.js';

const signalName = /^watch-[0-9a-f]{32}$/;
const registrationPollMilliseconds = 100;

/** `loadwise-` and the SHA-256 of the user, a NUL and the real folder, which Windows spells in lower case. */
export function signalDirectory(root: string): string {
  let canonical = fs.realpathSync.native(root);
  if (process.platform === 'win32') canonical = canonical.toLowerCase();
  const user = String(process.getuid?.() ?? os.homedir());
  const key = createHash('sha256').update(user).update('\0').update(canonical).digest('hex');
  return path.join(fs.realpathSync.native(os.tmpdir()), 'loadwise-' + key);
}

/** Asks the listening editors of `root` to scan again, the way a finished check does. */
export function requestEditorRefresh(root: string): void {
  const directory = signalDirectory(root);
  for (const name of fs.readdirSync(directory)) {
    if (signalName.test(name)) fs.rmSync(path.join(directory, name), { force: true });
  }
}

/** Stands in for an editor: registers for `root` and calls `onRequest` each time a check asks for a refresh. */
export function listenForEditorRefresh(root: string, onRequest: () => void): { close(): void } {
  const directory = signalDirectory(root);
  const registration = path.join(directory, 'watch-' + randomUUID().replaceAll('-', ''));
  function register() {
    fs.mkdirSync(directory, { recursive: true, mode: 0o700 });
    fs.writeFileSync(registration, '', { flag: 'wx', mode: 0o600 });
  }
  register();
  const poll = setInterval(() => {
    if (fs.existsSync(registration)) return;
    register();
    onRequest();
  }, registrationPollMilliseconds);
  return {
    close() {
      clearInterval(poll);
      fs.rmSync(registration, { force: true });
      try {
        fs.rmdirSync(directory);
      } catch {
        // Other listeners still use the folder, or the last one already removed it.
      }
    },
  };
}

/**
 * Removes the editor refresh folder that an LSP server or an editor-format watch creates in the OS temp folder for
 * `root`. Every test project is a new path, so each would otherwise leave one folder behind for good. The folder is
 * located now, while `root` exists and under the platform the code under test sees, because the project folder is
 * gone by the time the cleanup runs.
 */
export function removeEditorSignalFolder(context: CleanupContext, root: string): void {
  const folder = signalDirectory(root);
  context.after(() => fs.rmSync(folder, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }));
}
