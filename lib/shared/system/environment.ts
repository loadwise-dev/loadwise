// Set on the checker runs the language server starts, so they skip work meant for terminal runs.
const editorScanVariable = 'LOADWISE_EDITOR_SCAN';
// When both checkers are enabled, the editor collects their template findings in one pass.
const editorSharedMarkupVariable = 'LOADWISE_EDITOR_SHARED_MARKUP';

function isEditorScan(env: NodeJS.ProcessEnv = process.env): boolean {
  return env[editorScanVariable] === '1';
}

export { editorScanVariable, editorSharedMarkupVariable, isEditorScan };
