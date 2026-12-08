import { isPrivateDirectory, signalDirectory } from '../shared/agent/notify-editor.js';
import { editorFromTerminal, isProduct } from './editor-launcher.js';
import { hasWorkspaceTask } from './workspace-task.js';

function hasEditorSession(directory: string): boolean {
  try {
    return isPrivateDirectory(signalDirectory(directory)) === true;
  } catch {
    return false;
  }
}

export function editorSetupHint(
  directory: string,
  env: NodeJS.ProcessEnv = process.env,
  terminalDirectory = process.cwd(),
): string | undefined {
  if (hasEditorSession(directory) || (directory !== terminalDirectory && hasEditorSession(terminalDirectory))) return;
  const editor = editorFromTerminal(env);
  if (editor && isProduct(editor)) {
    if (hasWorkspaceTask(directory) || (directory !== terminalDirectory && hasWorkspaceTask(terminalDirectory))) return;
    return 'Show findings in Problems with no extension: npx loadwise editor setup --no-extension';
  }
  if (editor === 'nvim' || editor === 'helix' || editor === 'emacs')
    return `Enable Loadwise diagnostics with your built-in language client: npx loadwise editor setup --no-extension --editor ${editor}`;
  if (editor) return `Set up diagnostics for this editor: npx loadwise editor setup --editor ${editor}`;
  return 'For editor diagnostics, see the available integrations: npx loadwise editor setup --help';
}
