import * as vscode from 'vscode';
import languageClient from 'vscode-languageclient/node';
import { projectCli } from './project-cli.js';
import { registerTabFix } from './tab-fix.js';

let client;
let starting;
let startingCandidate;
let deactivated = false;
let stopDiscovering;

// These inputs mirror the source, markup, and named infrastructure inputs of the server.
const sourceSuffixes =
  'js jsx ts tsx mjs mts cjs cts py go java cs rs rb php kt kts c h cc cpp cxx hpp hh hxx html htm vue svelte astro sql';
const startupInputs = [
  ...sourceSuffixes.split(' ').map((suffix) => '*.' + suffix),
  ...['html', 'htm'].flatMap((suffix) => ['jinja', 'jinja2', 'j2'].map((dialect) => '*.' + suffix + '.' + dialect)),
  'tsconfig*.json',
  'jsconfig*.json',
  'schema.prisma',
  '.env',
  '.env.*',
  'Dockerfile',
  'Dockerfile.*',
  '*.Dockerfile',
  '*.Dockerfile.*',
  // The server reads every YAML file as a Compose file by name or a Kubernetes manifest by content
  // (`yamlFile` and `isKubernetesCandidate` in lib/security/files), so any YAML file is a startup input.
  '*.yml',
  '*.yaml',
];
const inputGlob =
  '**/{' +
  startupInputs.join(',').replaceAll(/[a-z]/gi, (letter) => `[${letter.toLowerCase()}${letter.toUpperCase()}]`) +
  '}';
const ignoredInputGlob =
  '**/{.git,node_modules,dist,build,coverage,.next,.nuxt,.venv,venv,__pycache__,target,vendor}/**';

async function configuration(params, token, next) {
  const settings = await next(params, token);
  return Promise.all(
    params.items.map(async (item, index) => {
      const current = settings[index];
      if (item.section !== 'loadwise' || !item.scopeUri || current?.cli) return current;
      const folder = vscode.workspace.getWorkspaceFolder(vscode.Uri.parse(item.scopeUri));
      if (folder?.uri.scheme !== 'file') return current;
      const cli = await projectCli(folder.uri.fsPath);
      return cli ? { ...current, cli } : current;
    }),
  );
}

export function activate(context) {
  deactivated = false;
  registerTabFix(vscode, context.subscriptions);
  const discovery = new vscode.CancellationTokenSource();
  const token = discovery.token;
  const creationWatcher = vscode.workspace.createFileSystemWatcher(inputGlob, false, true, true);
  function stopDiscovery() {
    if (token.isCancellationRequested) return;
    discovery.cancel();
    discovery.dispose();
    creationWatcher.dispose();
  }
  stopDiscovering = stopDiscovery;
  let checking;
  let checkAgain = false;
  let warnedSearchFailure = false;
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
        middleware: { workspace: { configuration } },
      },
    );
    const promise = Promise.resolve(candidate.start())
      .then(
        async () => {
          // A stop() issued by deactivate() mid-startup can be a no-op, so stop the finished candidate here.
          if (deactivated) {
            await candidate.stop().catch(() => {});
          } else {
            client = candidate;
            stopDiscovery();
          }
        },
        async (error) => {
          client = undefined;
          // Stopping disables the default error handler's restart so a failed attempt cannot leave an unowned client running.
          await candidate.stop().catch(() => {});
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
    startWhenReady()?.catch(() => {});
  };
  const runServerCommand = (command) => async () => {
    try {
      await start();
      if (!client) {
        void vscode.window.showInformationMessage('Open a trusted local workspace to use Loadwise commands.');
        return;
      }
      await client.sendRequest('workspace/executeCommand', { command });
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      void vscode.window.showErrorMessage('Loadwise: ' + message);
    }
  };
  context.subscriptions.push(
    { dispose: stopDiscovery },
    creationWatcher.onDidCreate(retryStart),
    vscode.workspace.onDidOpenTextDocument(({ uri }) => {
      if (uri.scheme === 'file' && vscode.workspace.getWorkspaceFolder(uri)) retryStart();
    }),
    vscode.workspace.onDidChangeWorkspaceFolders(retryStart),
    vscode.workspace.onDidGrantWorkspaceTrust(retryStart),
    vscode.workspace.onDidChangeConfiguration((event) => {
      if (
        !token.isCancellationRequested &&
        vscode.workspace.workspaceFolders?.some(
          (folder) => folder.uri.scheme === 'file' && event.affectsConfiguration('loadwise.project', folder.uri),
        )
      ) {
        retryStart();
      }
    }),
    vscode.commands.registerCommand('loadwise.rescanWorkspace', runServerCommand('loadwise.scan')),
    vscode.commands.registerCommand('loadwise.manageDismissed', runServerCommand('loadwise.showDismissed')),
  );
  // Swallow the initial rejection so the host records a successful activation and still calls deactivate().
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
  const pending = startingCandidate;
  starting = undefined;
  startingCandidate = undefined;
  // Stop an unsettled startup directly instead of waiting on it, which may never resolve.
  await Promise.all([active?.stop(), pending?.stop().catch(() => {})]);
}
