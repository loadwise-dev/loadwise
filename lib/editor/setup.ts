import fs from 'node:fs';
import { mkdtemp, rm, rmdir } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { parseArgs } from 'node:util';
import { cliEntryPath, packageManifest } from '../shared/package-root.js';
import { terminalSafe } from '../shared/system/terminal-safe.js';
import { CliUsageError } from '../shared/system/sentry.js';
import { setupNativeEditor } from './native-setup.js';
import { doctorHost } from './doctor-host.js';
import { setupJetBrains } from './jetbrains-setup.js';
import { setupVim } from './setup-vim.js';
import { setupConfiguredEditor } from './configured-setup.js';
import { printStdioSetup } from './stdio-setup.js';
import { editorServerCli, ensureEditorServer } from './setup-server.js';
import { errorMessage } from '../shared/system/error-code.js';
import { currentTarget, downloadVsix } from './release-vsix.js';
import {
  canonicalEditor,
  detectEditor,
  editorEnvironment,
  editorFromTerminal,
  editorLauncher,
  extensionId,
  isProduct,
  legacyExtensionId,
  vsixEditorList,
  type EditorLauncher,
} from './editor-launcher.js';

const usage = `Usage: loadwise editor setup [--editor <name>] [--vsix <file> | --no-extension]
       loadwise editor doctor [directory] [--workspace <name|path>] [--editor <name>] [--json]

Choose the integration for your editor:
  code, code-insiders, codium       Install the Loadwise VSIX in VS Code, VS Code Insiders or VSCodium
  cursor, windsurf                  Install the VSIX (cursor or grok-build is Grok Build; windsurf or devin is Devin)
  antigravity-ide, trae, qoder      Install the VSIX in Antigravity IDE, Trae or Qoder
  kiro, positron                    Install the VSIX in Kiro or Positron
  nvim, helix, emacs, vim           Set up an editor language client
  jetbrains                        Prepare the JetBrains LSP integration
  zed                              Install the Loadwise Zed extension
  sublime                          Install the Sublime Text LSP client package
  stdio                            Get the command for another LSP client

Setup recognizes supported editor terminals and installed editor launchers.
If several editors are available, choose one in the terminal or pass --editor.
It verifies the matching release download against GitHub's SHA-256 digest.
Use --vsix with a trusted local package to install without downloading.`;

export function editorReleaseTarget(launcher: EditorLauncher): string {
  const version = spawnSync(launcher.executable, [...launcher.args, '--version'], {
    encoding: 'utf8',
    env: editorEnvironment(),
    windowsHide: true,
    timeout: 15_000,
  });
  const arch = version.stdout?.trim().split(/\r?\n/).at(-1)?.trim();
  if (version.status !== 0 || (arch !== 'x64' && arch !== 'arm64'))
    throw new Error(
      `Cannot determine a supported architecture from "${launcher.product} --version". Use --vsix <file> with a package matching your editor.`,
    );
  return currentTarget(arch);
}

function install(launcher: EditorLauncher, vsix: string): void {
  const result = spawnSync(launcher.executable, [...launcher.args, '--install-extension', vsix], {
    env: editorEnvironment(),
    stdio: 'inherit',
    windowsHide: true,
  });
  if (result.error) throw result.error;
  if (result.status !== 0)
    throw new Error(`${launcher.product} extension installation failed (${result.signal ?? result.status}).`);
  removeLegacyExtension(launcher);
}

// Keep an older local VSIX installed until the replacement is present.
function removeLegacyExtension(launcher: EditorLauncher): void {
  const listed = spawnSync(launcher.executable, [...launcher.args, '--list-extensions'], {
    encoding: 'utf8',
    env: editorEnvironment(),
    windowsHide: true,
    timeout: 15_000,
  });
  const listing = listed.stdout?.trim();
  if (listed.error || listed.status !== 0 || !listing) {
    console.error(
      `Could not verify the installed extensions. In the editor's Extensions view, uninstall ${legacyExtensionId} only if ${extensionId} is installed.`,
    );
    return;
  }
  const installed = new Set(listing.split(/\r?\n/).map((line) => line.trim().toLowerCase()));
  if (!installed.has(extensionId) || !installed.has(legacyExtensionId.toLowerCase())) return;
  const removed = spawnSync(launcher.executable, [...launcher.args, '--uninstall-extension', legacyExtensionId], {
    env: editorEnvironment(),
    stdio: 'inherit',
    windowsHide: true,
    timeout: 60_000,
  });
  if (removed.status !== 0)
    console.error(
      `Could not remove the old ${legacyExtensionId} extension. Uninstall it from the editor's Extensions view.`,
    );
}

async function setupWithoutExtension(requestedEditor: string | undefined): Promise<void> {
  const editor = canonicalEditor(requestedEditor ?? editorFromTerminal() ?? 'code');
  if (isProduct(editor)) {
    const { projectCli, setupWorkspaceTask, workspaceTaskServer } = await import('./workspace-task.js');
    const directory = process.cwd();
    // Release the task claim before npm runs, then check for a project install again under the claim.
    const { retryEditorWrite } = await import('./retry-editor-write.js');
    let file = await retryEditorWrite(() => setupWorkspaceTask(directory, null));
    if (!file) {
      const fallback = await perUserTaskCli();
      file = await retryEditorWrite(() => setupWorkspaceTask(directory, fallback));
    }
    const localCli = projectCli(directory);
    const taskFile = terminalSafe(file).replaceAll(/[\r\n\t]/g, ' ');
    const runner = localCli ? undefined : workspaceTaskServer(directory);
    console.log(`Configured ${taskFile}.`);
    console.log('Use setup from the folder open in your editor, including when a parent folder is the workspace.');
    console.log('Open the trusted workspace and allow automatic tasks.');
    if (localCli) console.log('The task uses the project’s local Loadwise CLI.');
    else if (runner)
      console.log(
        `The task uses the Loadwise server installed for your user at ${terminalSafe(runner)}. To use the project’s own version, run npm i -D loadwise and rerun setup.`,
      );
    else
      console.warn(
        `The task uses the CLI that ran this setup, ${terminalSafe(cliEntryPath)}, which stops working if that folder is removed. ` +
          'Run npm i -D loadwise in the project and rerun setup.',
      );
    console.log('You can also start "Loadwise: watch" from Terminal > Run Task.');
  } else if (editor === 'nvim' || editor === 'helix' || editor === 'emacs' || editor === 'stdio') {
    await configureLanguageClient(editor);
  } else {
    throw new Error(
      `${editor} has no Loadwise setup using built-in diagnostics. Run loadwise check --watch in its terminal.`,
    );
  }
}

export async function runEditor(args: readonly string[]): Promise<number> {
  if (!args.length || (args.length === 1 && ['--help', '-h'].includes(args[0]))) {
    console.log(usage);
    return 0;
  }
  if (args[0] === 'doctor') return (await import('./doctor.js')).runDoctor(args.slice(1));
  if (args[0] !== 'setup') throw new Error(usage);
  const { values } = parseArgs({
    args: args.slice(1),
    options: {
      editor: { type: 'string' },
      vsix: { type: 'string' },
      'no-extension': { type: 'boolean' },
      help: { type: 'boolean', short: 'h' },
    },
  });
  if (values.help) {
    console.log(usage);
    return 0;
  }
  if (values['no-extension']) {
    if (values.vsix !== undefined) throw new Error('--no-extension cannot be combined with --vsix.');
    await setupWithoutExtension(values.editor);
    return 0;
  }
  const editor = canonicalEditor(values.editor ?? (await detectEditor(values.vsix !== undefined)));
  if (!isProduct(editor)) {
    if (values.vsix !== undefined) throw new Error(`--vsix is available for ${vsixEditorList()}.`);
    await configureLanguageClient(editor);
    return 0;
  }
  const launcher = editorLauncher(editor);
  const host = doctorHost(editor, launcher, process.cwd());
  // A local VSIX can target an older API than this release. Let the host check its own manifest.
  const checkLocalVsix = values.vsix !== undefined && host.status === 'incompatible';
  if (host.status !== 'compatible' && !checkLocalVsix)
    throw new CliUsageError(host.reason ?? 'Cannot verify the editor launcher.');
  if (values.vsix !== undefined) {
    const local = path.resolve(values.vsix);
    if (path.extname(local).toLowerCase() !== '.vsix' || !fs.statSync(local, { throwIfNoEntry: false })?.isFile())
      throw new Error('--vsix must be an existing VSIX file.');
    install(launcher, local);
    return 0;
  }
  const target = editorReleaseTarget(launcher);
  const directory = await mkdtemp(path.join(os.tmpdir(), 'loadwise-editor-'));
  const vsix = path.join(directory, 'loadwise.vsix');
  try {
    await downloadVsix(vsix, packageManifest.version, target);
    install(launcher, vsix);
  } finally {
    // Leave unexpected files alone and keep any installation failure as the primary error.
    try {
      await rm(vsix, { force: true });
      await rmdir(directory);
    } catch (error) {
      console.warn(`Could not clean up ${terminalSafe(directory)} (${terminalSafe(errorMessage(error))}).`);
    }
  }
  return 0;
}

// A project without its own install gets the stable per-user server, as the native editors do, rather
// than the CLI that ran setup, which can live in an npx cache that is cleaned at any time.
async function perUserTaskCli(): Promise<string | undefined> {
  try {
    const [cli] = (await ensureEditorServer()).args;
    return cli;
  } catch (error) {
    console.warn(
      `Warning: could not install the Loadwise server for your user at ${terminalSafe(editorServerCli())} (${terminalSafe(errorMessage(error))}).`,
    );
    return undefined;
  }
}

async function configureLanguageClient(editor: string): Promise<void> {
  switch (editor) {
    case 'nvim':
    case 'helix':
    case 'emacs':
      console.log(setupNativeEditor(editor, await ensureEditorServer()));
      return;
    case 'jetbrains':
      console.log(await setupJetBrains());
      return;
    case 'vim':
      console.log(await setupVim());
      return;
    case 'zed':
    case 'sublime':
      console.log(await setupConfiguredEditor(editor));
      return;
    case 'stdio':
      await printStdioSetup();
      return;
    default:
      throw new Error(`Invalid editor "${editor}". See loadwise editor --help.`);
  }
}
