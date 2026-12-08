import { isEditorListening } from '../shared/agent/notify-editor.js';
import { editorFromTerminal, isProduct } from './editor-launcher.js';
import { workspaceTaskDirectory } from './workspace-task.js';

export function editorSetupHint(
  directory: string,
  env: NodeJS.ProcessEnv = process.env,
  terminalDirectory = process.cwd(),
): string | undefined {
  if (isEditorListening(directory) || (directory !== terminalDirectory && isEditorListening(terminalDirectory))) return;
  const editor = editorFromTerminal(env);
  if (editor && isProduct(editor)) {
    const configured = workspaceTaskDirectory(directory);
    if (configured === directory || configured === terminalDirectory) return;
    if (configured)
      return 'A parent folder has a Loadwise task. If this folder is open on its own, run npx loadwise editor setup --no-extension';
    return 'Show findings in Problems with no extension: npx loadwise editor setup --no-extension';
  }
  if (editor === 'nvim' || editor === 'helix' || editor === 'emacs')
    return `Enable Loadwise diagnostics with your built-in language client: npx loadwise editor setup --no-extension --editor ${editor}`;
  if (editor) return `Set up diagnostics for this editor: npx loadwise editor setup --editor ${editor}`;
  return 'For editor diagnostics, see the available integrations: npx loadwise editor setup --help';
}
