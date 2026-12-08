import path from 'node:path';
import { refreshListeningEditor } from '../shared/agent/notify-editor.js';
import { editorFromTerminal, isProduct } from './editor-launcher.js';
import { hasWorkspaceTask } from './workspace-task.js';

function workspaceAncestors(directory: string): string[] {
  const ancestors = [];
  for (let folder = directory; ; folder = path.dirname(folder)) {
    ancestors.push(folder);
    if (folder === path.dirname(folder)) return ancestors;
  }
}

export async function editorSetupHint(
  directory: string,
  env: NodeJS.ProcessEnv = process.env,
  checkStartedAt?: number,
): Promise<string | undefined> {
  const editor = editorFromTerminal(env);
  const ancestors = workspaceAncestors(directory);
  const active = await Promise.all(ancestors.map((folder) => refreshListeningEditor(folder, checkStartedAt)));
  if (active.some(Boolean)) return;
  if (editor && isProduct(editor)) {
    const configured = ancestors.find(hasWorkspaceTask);
    if (configured === directory) return;
    if (configured)
      return 'A parent folder has Loadwise diagnostics configured. To set up a separate workspace, run npx loadwise editor setup --no-extension from the folder open in your editor.';
    return 'Show findings in Problems with no extension: npx loadwise editor setup --no-extension';
  }
  if (editor === 'nvim' || editor === 'helix' || editor === 'emacs')
    return `Enable Loadwise diagnostics with your built-in language client: npx loadwise editor setup --no-extension --editor ${editor}`;
  if (editor) return `Set up diagnostics for this editor: npx loadwise editor setup --editor ${editor}`;
  return 'For editor diagnostics, see the available integrations: npx loadwise editor setup --help';
}
