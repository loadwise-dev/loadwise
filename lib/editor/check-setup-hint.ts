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
  showSetup = true,
): Promise<string | undefined> {
  const ancestors = workspaceAncestors(directory);
  const active = await Promise.all(ancestors.map((folder) => refreshListeningEditor(folder, checkStartedAt)));
  if (active.some(Boolean) || !showSetup) return;
  const editor = editorFromTerminal(env);
  if (editor && isProduct(editor)) {
    const configured = ancestors.find(hasWorkspaceTask);
    if (configured === directory)
      return 'To show Loadwise findings in Problems, trust this workspace and allow automatic tasks, or start Loadwise: watch from Terminal → Run Task.';
    if (configured)
      return 'A parent folder has Loadwise diagnostics configured. In the workspace open in your editor, allow automatic tasks or run Loadwise: watch. If you opened a separate folder, run npx loadwise editor setup --no-extension there.';
    return 'Show findings and quick fixes in your editor: npx loadwise editor setup (or add --no-extension for Problems only)';
  }
  if (editor === 'nvim' || editor === 'helix' || editor === 'emacs')
    return `Enable Loadwise diagnostics with your built-in language client: npx loadwise editor setup --no-extension --editor ${editor}`;
  if (editor) return `Set up diagnostics for this editor: npx loadwise editor setup --editor ${editor}`;
  return 'For editor diagnostics, see the available integrations: npx loadwise editor setup --help';
}
