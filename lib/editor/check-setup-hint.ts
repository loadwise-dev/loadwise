import path from 'node:path';
import { refreshListeningEditor } from '../shared/agent/notify-editor.js';
import { editorFromTerminal, isProduct } from './editor-launcher.js';
import { hasWorkspaceTask } from './workspace-task.js';

async function hasConfiguredWorkspace(directory: string, includeTasks: boolean): Promise<boolean> {
  const ancestors = [];
  for (let folder = directory; ; folder = path.dirname(folder)) {
    ancestors.push(folder);
    if (folder === path.dirname(folder)) break;
  }
  if (includeTasks && ancestors.some(hasWorkspaceTask)) return true;
  const active = await Promise.all(ancestors.map(refreshListeningEditor));
  return active.some(Boolean);
}

export async function editorSetupHint(
  directory: string,
  env: NodeJS.ProcessEnv = process.env,
): Promise<string | undefined> {
  const editor = editorFromTerminal(env);
  if (editor && isProduct(editor)) {
    if (await hasConfiguredWorkspace(directory, true)) return;
    return 'Show findings in Problems with no extension: npx loadwise editor setup --no-extension';
  }
  if (await hasConfiguredWorkspace(directory, false)) return;
  if (editor === 'nvim' || editor === 'helix' || editor === 'emacs')
    return `Enable Loadwise diagnostics with your built-in language client: npx loadwise editor setup --no-extension --editor ${editor}`;
  if (editor) return `Set up diagnostics for this editor: npx loadwise editor setup --editor ${editor}`;
  return 'For editor diagnostics, see the available integrations: npx loadwise editor setup --help';
}
