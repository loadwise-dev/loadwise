import fs from 'node:fs';
import path from 'node:path';
import type { FSWatcher } from 'node:fs';
import { randomUUID } from 'node:crypto';
import { signalDirectory, isPrivateDirectory } from './notify-editor.js';
import { errorCode } from '../system/error-code.js';

function listenForEditorRefresh(root: string, onRequest: () => void): { close(): void } {
  let watcher: FSWatcher | undefined;
  let directory: string | undefined;
  let registration: string | undefined;
  const name = 'watch-' + randomUUID().replaceAll('-', '');
  function close() {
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
    watcher?.close();
    watcher = fs.watch(signalFolder, { persistent: false }, (_event, changed) => {
      if (!registration || (changed && changed !== name)) return;
      if (rearm(signalFolder, file)) onRequest();
    });
    watcher.on('error', close);
    fs.writeFileSync(file, '', { flag: 'wx', mode: 0o600 });
    registration = file;
    return true;
  }
  // A removed registration is one request. Re-arm before scanning to coalesce concurrent CLIs. Another listener that
  // closes right after a request can remove the emptied folder first, so a missing folder is created again, once.
  function rearm(signalFolder: string, file: string): boolean {
    try {
      if (fs.existsSync(signalFolder)) {
        if (!isPrivateDirectory(signalFolder)) return closed();
        fs.writeFileSync(file, '', { flag: 'wx', mode: 0o600 });
        return true;
      }
    } catch (error) {
      if (errorCode(error) === 'EEXIST') return false;
      if (errorCode(error) !== 'ENOENT') return closed();
    }
    try {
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
