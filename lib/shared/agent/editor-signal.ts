import fs from 'node:fs';
import path from 'node:path';
import type { FSWatcher } from 'node:fs';
import { randomUUID } from 'node:crypto';
import { signalDirectory, isPrivateDirectory } from './notify-editor.js';

// macOS can coalesce the removal of a registration and its directory. Check the registration
// itself well within the CLI's one-second acknowledgement window.
const registrationPollMilliseconds = 250;

function listenForEditorRefresh(root: string, onRequest: () => void): { close(): void } {
  let poll: NodeJS.Timeout | undefined;
  let watcher: FSWatcher | undefined;
  let directory: string | undefined;
  let registration: string | undefined;
  const name = 'watch-' + randomUUID().replaceAll('-', '');
  function close() {
    clearInterval(poll);
    watcher?.close();
    watcher = undefined;
    if (!registration || directory === undefined) return;
    try {
      if (isPrivateDirectory(directory)) {
        fs.rmSync(registration, { force: true });
        // The last listener leaves no folder behind in the temp directory; while other listeners are registered the
        // folder is not empty and stays.
        fs.rmdirSync(directory);
      }
    } catch {
      // Temp cleanup may race shutdown, and ENOTEMPTY means other listeners still use the folder.
    }
    registration = undefined;
  }
  function closed(): false {
    close();
    return false;
  }
  // Creates the private folder, watches it and registers. A watcher on a removed folder sees nothing in a folder
  // created in its place, so it is replaced.
  function arm(signalFolder: string, file: string): boolean {
    fs.mkdirSync(signalFolder, { recursive: true, mode: 0o700 });
    if (!isPrivateDirectory(signalFolder)) return false;
    function checkRegistration() {
      if (registration && rearm(signalFolder, file)) onRequest();
    }
    if (process.platform === 'darwin') {
      poll ??= setInterval(checkRegistration, registrationPollMilliseconds).unref();
    } else {
      watcher?.close();
      watcher = fs.watch(signalFolder, { persistent: false }, (_event, changed) => {
        if (!changed || changed === name) checkRegistration();
      });
      watcher.on('error', close);
    }
    fs.writeFileSync(file, '', { flag: 'wx', mode: 0o600 });
    registration = file;
    return true;
  }
  // Another listener may already have recreated the folder. A missing registration always needs a fresh
  // watcher, even if a private folder exists at the same path.
  function rearm(signalFolder: string, file: string): boolean {
    try {
      if (fs.existsSync(file)) return false;
      return arm(signalFolder, file) || closed();
    } catch {
      return closed();
    }
  }
  try {
    const signalFolder = signalDirectory(root);
    directory = signalFolder;
    arm(signalFolder, path.join(signalFolder, name));
  } catch {
    close();
  }
  return { close };
}

export { listenForEditorRefresh };
