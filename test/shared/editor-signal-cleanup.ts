import fs from 'node:fs';
import { signalDirectory } from '../../lib/shared/agent/notify-editor.js';
import type { CleanupContext } from './temp-project.js';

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
