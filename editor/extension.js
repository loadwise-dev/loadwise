import path from 'node:path';
import * as vscode from 'vscode';
import languageClient from 'vscode-languageclient/node';
import { registerCommentBox } from './comment-box.js';
import { projectCli } from './project-cli.js';
import { registerTabFix } from './tab-fix.js';
import { ignoredCreation, ignoredInputGlob, inputGlob } from './startup-inputs.js';

let client;
let starting;
let startingCandidate;
let deactivated = false;
let stopDiscovering;
let commentBoxes;

const inlayHintMethod = 'textDocument/inlayHint';
const creationDelayMs = 250;

async function stopCandidate(candidate) {
  try {
    await candidate.stop();
  } catch (error) {
    console.warn('Loadwise could not stop the pending language client', error);
  }
}

function logLine(message) {
  (client ?? startingCandidate)?.outputChannel.appendLine(message);
}

async function configuration(params, token, next) {
  const settings = await next(params, token);
  return Promise.all(
    params.items.map(async (item, index) => {
      const current = settings[index];
      if (item.section !== 'loadwise' || !item.scopeUri || current?.cli) return current;
      const folder = vscode.workspace.getWorkspaceFolder(vscode.Uri.parse(item.scopeUri));
      if (folder?.uri.scheme !== 'file') return current;
      const cli = await projectCli(folder.uri.fsPath, undefined, { log: logLine });
      logLine(
        cli
          ? `Using the project CLI ${cli} for ${folder.uri.fsPath}.`
          : `Using the bundled checkers for ${folder.uri.fsPath}.`,
      );
      // The flag lets the server fall back to its own CLI when this one is removed. A path the user set never has it.
      return cli ? { ...current, cli, cliFromProject: true } : current;
    }),
  );
}

function recommendationMode(document) {
  const settings = vscode.workspace.getConfiguration('loadwise', document.uri);
  if (settings.get('enabled', true) === false || settings.get('inlineRecommendations', true) === false) return 'off';
  return settings.get('recommendationBoxes', true) === false ? 'hints' : 'boxes';
}

// A document that shows boxes must not also show the same recommendation as an inlay hint.
// A document whose boxes could not be loaded keeps its hints so the recommendation is not lost.
function provideInlayHints(document, range, token, next) {
  const mode = recommendationMode(document);
  if (mode === 'off' || (mode === 'boxes' && !commentBoxes?.failedToLoad(document))) return [];
  return next(document, range, token);
}

// Makes the editor request this document's inlay hints again through the language client's own provider.
function refreshInlayHints(document) {
  client?.getFeature(inlayHintMethod)?.getProvider(document)?.onDidChangeInlayHints?.fire();
}

async function recommendationsFor(document, token) {
  if (!client) return [];
  return client.sendRequest('loadwise/recommendations', { textDocument: { uri: document.uri.toString() } }, token);
}

export function activate(context) {
  deactivated = false;
  registerTabFix(vscode, context.subscriptions);
  const discovery = new vscode.CancellationTokenSource();
  const token = discovery.token;
  // Moving a populated directory can produce just one create event for the directory.
  const creationWatcher = vscode.workspace.createFileSystemWatcher('**/*', false, true, true);
  let creationTimer;
  function stopDiscovery() {
    if (token.isCancellationRequested) return;
    clearTimeout(creationTimer);
    discovery.cancel();
    discovery.dispose();
    creationWatcher.dispose();
  }
  stopDiscovering = stopDiscovery;
  let checking;
  let checkAgain = false;
  let warnedSearchFailure = false;
  let startFailed = false;
  function start() {
    if (
      deactivated ||
      client ||
      starting ||
      !vscode.workspace.isTrusted ||
      !vscode.workspace.workspaceFolders?.some((folder) => folder.uri.scheme === 'file')
    )
      return starting;
    const candidate = new languageClient.LanguageClient(
      'loadwise',
      'Loadwise',
      {
        module: context.asAbsolutePath('server/dist/bin/loadwise.js'),
        args: ['lsp'],
        transport: languageClient.TransportKind.stdio,
      },
      {
        documentSelector: [{ scheme: 'file' }],
        // The server then offers "Show Output" with its notice about a failed scan.
        initializationOptions: { showOutput: true },
        middleware: { workspace: { configuration }, provideInlayHints },
      },
    );
    const promise = Promise.resolve(candidate.start())
      .then(
        async () => {
          // A stop() issued by deactivate() mid-startup can be a no-op, so stop the finished candidate here.
          if (deactivated || startingCandidate !== candidate) {
            await stopCandidate(candidate);
          } else {
            client = candidate;
            // The initial refresh needs a ready client even if no editor events follow startup.
            commentBoxes = registerCommentBox(vscode, context.subscriptions, {
              enabled: (document) => recommendationMode(document) === 'boxes',
              recommendationsFor,
              onFallbackChange: refreshInlayHints,
            });
            candidate.onNotification('loadwise/showOutput', () => candidate.outputChannel.show(true));
            stopDiscovery();
          }
        },
        async (error) => {
          startFailed = true;
          // Stopping disables the default error handler's restart so a failed attempt cannot leave an unowned client running.
          await stopCandidate(candidate);
          throw error;
        },
      )
      .finally(() => {
        if (starting === promise) {
          starting = undefined;
          startingCandidate = undefined;
        }
      });
    starting = promise;
    startingCandidate = candidate;
    return promise;
  }
  async function discoverInputs() {
    let searchFailed;
    do {
      checkAgain = false;
      searchFailed = false;
      for (const folder of vscode.workspace.workspaceFolders ?? []) {
        if (token.isCancellationRequested || !vscode.workspace.isTrusted) return;
        if (folder.uri.scheme !== 'file') continue;
        const project = vscode.workspace.getConfiguration('loadwise', folder.uri).get('project');
        if (typeof project === 'string' && project.trim()) return start();
        let match;
        try {
          [match] = await vscode.workspace.findFiles(
            new vscode.RelativePattern(folder, inputGlob),
            ignoredInputGlob,
            1,
            token,
          );
        } catch {
          searchFailed = true;
          continue;
        }
        if (
          !token.isCancellationRequested &&
          match &&
          vscode.workspace.getWorkspaceFolder(match)?.uri.scheme === 'file'
        ) {
          return start();
        }
      }
    } while (checkAgain && !token.isCancellationRequested);
    if (
      searchFailed &&
      !warnedSearchFailure &&
      !token.isCancellationRequested &&
      vscode.workspace.isTrusted &&
      !starting
    ) {
      warnedSearchFailure = true;
      void vscode.window.showWarningMessage(
        'Loadwise could not search the workspace for supported files. Run Loadwise: Rescan Workspace to start it manually.',
      );
    }
  }

  function startWhenReady() {
    if (token.isCancellationRequested || client || starting || !vscode.workspace.isTrusted) return starting;
    if (checking) {
      checkAgain = true;
      return checking;
    }
    checking = discoverInputs().finally(() => {
      checking = undefined;
    });
    return checking;
  }
  const retryStart = () => {
    startWhenReady()?.catch((error) => console.warn('Loadwise language client retry failed', error));
  };
  // Each failed start can bring the language client's own error popup. Opening or creating another
  // file cannot fix it, so after a failure only trust, folder and setting changes or the Rescan
  // command try again.
  const retryOnInput = () => {
    if (!startFailed) retryStart();
  };
  const retryAfterChange = () => {
    startFailed = false;
    retryStart();
  };
  const runServerCommand =
    (command, { rereadSettings = false } = {}) =>
    async () => {
      try {
        await start();
        if (!client) {
          void vscode.window.showInformationMessage('Open a trusted local workspace to use Loadwise commands.');
          return;
        }
        // The project CLI is chosen when the server reads the settings, so one installed or removed since then needs this.
        if (rereadSettings) await client.sendNotification('workspace/didChangeConfiguration', { settings: null });
        await client.sendRequest('workspace/executeCommand', { command });
      } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        void vscode.window.showErrorMessage('Loadwise: ' + message);
      }
    };
  context.subscriptions.push(
    { dispose: stopDiscovery },
    creationWatcher.onDidCreate((uri) => {
      if (creationTimer || startFailed || !vscode.workspace.isTrusted || uri.scheme !== 'file') return;
      const folder = vscode.workspace.getWorkspaceFolder(uri);
      if (!folder || ignoredCreation(path.relative(folder.uri.fsPath, uri.fsPath).split(path.sep))) return;
      creationTimer = setTimeout(() => {
        creationTimer = undefined;
        retryOnInput();
      }, creationDelayMs);
    }),
    vscode.workspace.onDidOpenTextDocument(({ uri }) => {
      if (uri.scheme === 'file' && vscode.workspace.getWorkspaceFolder(uri)) retryOnInput();
    }),
    vscode.workspace.onDidChangeWorkspaceFolders(retryAfterChange),
    vscode.workspace.onDidGrantWorkspaceTrust(retryAfterChange),
    vscode.workspace.onDidChangeConfiguration((event) => {
      if (
        !token.isCancellationRequested &&
        vscode.workspace.workspaceFolders?.some(
          (folder) =>
            folder.uri.scheme === 'file' &&
            (event.affectsConfiguration('loadwise.project', folder.uri) ||
              (startFailed &&
                (event.affectsConfiguration('loadwise.cli', folder.uri) ||
                  event.affectsConfiguration('loadwise.enabled', folder.uri)))),
        )
      ) {
        retryAfterChange();
      }
    }),
    vscode.commands.registerCommand(
      'loadwise.rescanWorkspace',
      runServerCommand('loadwise.scan', { rereadSettings: true }),
    ),
    vscode.commands.registerCommand('loadwise.manageDismissed', runServerCommand('loadwise.showDismissed')),
  );
  // Swallow the initial rejection so the host records a successful activation and still calls deactivate().
  // The language client has already told the user about the failure.
  return startWhenReady()?.catch((error) => {
    console.error('Loadwise language client failed to start', error);
  });
}

export async function deactivate() {
  deactivated = true;
  stopDiscovering?.();
  stopDiscovering = undefined;
  const active = client;
  client = undefined;
  commentBoxes = undefined;
  const pending = startingCandidate;
  starting = undefined;
  startingCandidate = undefined;
  // Stop an unsettled startup directly instead of waiting on it, which may never resolve.
  await Promise.all([active?.stop(), pending && stopCandidate(pending)]);
}
