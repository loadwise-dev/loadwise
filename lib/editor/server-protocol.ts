import { CodeActionKind, TextDocumentSyncKind } from 'vscode-languageserver/node';
import type { ClientCapabilities, InitializeResult } from 'vscode-languageserver/node';
import { commands, fixAllKind } from './actions.js';

export const usage = 'Usage: loadwise lsp [--stdio]';

export function parseArguments(args: readonly string[]): void {
  // Editors pass the transport flag; the parent process id is read by the protocol library itself.
  for (let index = 0; index < args.length; index++) {
    const arg = args[index];
    if (arg === '--stdio' || /^--clientProcessId=\d+$/.test(arg)) continue;
    if (arg === '--clientProcessId' && /^\d+$/.test(args[index + 1])) {
      index++;
      continue;
    }
    throw new Error(usage);
  }
}

export function serverCapabilities(clientCapabilities: ClientCapabilities): InitializeResult['capabilities'] {
  return {
    textDocumentSync: { openClose: true, change: TextDocumentSyncKind.Incremental, save: { includeText: false } },
    hoverProvider: true,
    codeActionProvider: { codeActionKinds: [CodeActionKind.QuickFix, fixAllKind] },
    codeLensProvider: { resolveProvider: false },
    inlayHintProvider: true,
    ...(clientCapabilities.textDocument?.inlineCompletion
      ? { inlineCompletionProvider: true }
      : { completionProvider: {} }),
    executeCommandProvider: { commands: Object.values(commands) },
    workspace: { workspaceFolders: { supported: true, changeNotifications: true } },
  };
}
