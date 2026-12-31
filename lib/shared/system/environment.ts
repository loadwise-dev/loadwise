// Set on the checker runs the language server starts, so they skip work meant for terminal runs.
const editorScanVariable = 'LOADWISE_EDITOR_SCAN';

function isEditorScan(env: NodeJS.ProcessEnv = process.env): boolean {
  return env[editorScanVariable] === '1';
}

export { editorScanVariable, isEditorScan };
