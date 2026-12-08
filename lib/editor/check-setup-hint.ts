import path from 'node:path';
import { refreshListeningEditor } from '../shared/agent/notify-editor.js';
import { editorFromTerminal, isProduct } from './editor-launcher.js';
import { hasWorkspaceTask } from './workspace-task.js';

async function configuredDirectory(directory: string, includeTasks: boolean): Promise<string | undefined> {
  for (let folder = directory; ; folder = path.dirname(folder)) {
    if ((includeTasks && hasWorkspaceTask(folder)) || (await refreshListeningEditor(folder))) return folder;
    if (folder === path.dirname(folder)) return;
  }
}

export async function editorSetupHint(
  directory: string,
  env: NodeJS.ProcessEnv = process.env,
  terminalDirectory = process.cwd(),
): Promise<string | undefined> {
  const editor = editorFromTerminal(env);
  if (editor && isProduct(editor)) {
    const configured = await configuredDirectory(directory, true);
    if (configured === directory || configured === terminalDirectory) return;
    if (configured)
      return 'A parent folder has Loadwise diagnostics. If this folder is open on its own, run npx loadwise editor setup --no-extension';
    return 'Show findings in Problems with no extension: npx loadwise editor setup --no-extension';
  }
  if (
    (await configuredDirectory(directory, false)) ||
    (directory !== terminalDirectory && (await configuredDirectory(terminalDirectory, false)))
  )
    return;
  if (editor === 'nvim' || editor === 'helix' || editor === 'emacs')
    return `Enable Loadwise diagnostics with your built-in language client: npx loadwise editor setup --no-extension --editor ${editor}`;
  if (editor) return `Set up diagnostics for this editor: npx loadwise editor setup --editor ${editor}`;
  return 'For editor diagnostics, see the available integrations: npx loadwise editor setup --help';
}
