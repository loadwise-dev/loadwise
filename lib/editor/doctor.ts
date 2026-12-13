import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { executable } from '../performance/engine/native-runtime.js';
import { loadEditorConfigFile, projectConfigFile } from '../shared/config.js';
import { packageManifest } from '../shared/package-root.js';
import { relativePosix } from '../shared/system/posix-path.js';
import { terminalSafe } from '../shared/system/terminal-safe.js';
import {
  discoverResolvedWorkspaces,
  projectConfig,
  projectPathWithin,
  selectWorkspaces,
  type WorkspaceDirectory,
} from '../shared/workspaces.js';
import {
  canonicalEditor,
  editorEnvironment,
  editorFromTerminal,
  editorLauncher,
  extensionId,
  isProduct,
  legacyExtensionId,
} from './editor-launcher.js';
import { doctorHost } from './doctor-host.js';
import { doctorRuntime } from './doctor-runtime.js';
import { doctorWorkspace } from './doctor-workspace.js';

const usage = 'Usage: loadwise editor doctor [directory] [--workspace <name|path>] [--editor <name>] [--json]';

function displayPath(root: string, filename: string | undefined): string | null {
  if (!filename) return null;
  const relative = relativePosix(root, filename);
  return path.isAbsolute(relative) || relative === '..' || relative.startsWith('../') ? '(outside project)' : relative;
}

function configStatus(directory: string, resolvePath: ReturnType<typeof projectPathWithin>) {
  try {
    const filename = projectConfigFile(directory);
    if (!filename) return { file: null, checkers: null };
    const resolved = resolvePath(filename);
    if (resolved === undefined || !fs.statSync(resolved, { throwIfNoEntry: false })?.isFile()) {
      return { file: null, checkers: null };
    }
    const { config } = loadEditorConfigFile(filename, fs.readFileSync(resolved, 'utf8'), directory);
    return {
      file: displayPath(directory, filename),
      checkers: config.checkers ?? null,
    };
  } catch {
    return { file: null, checkers: null, reason: 'Loadwise configuration could not be read. Run check for details.' };
  }
}

function workspaceStatus(
  directory: string,
  selectors: readonly string[],
  resolvePath: ReturnType<typeof projectPathWithin>,
) {
  let unreadableWorkspace = false;
  const noteUnreadableWorkspace = () => {
    unreadableWorkspace = true;
  };
  try {
    const { packages, withoutConfig } = discoverResolvedWorkspaces(
      directory,
      resolvePath,
      selectors.length ? noteUnreadableWorkspace : undefined,
    );
    const workspaces = selectWorkspaces<WorkspaceDirectory & { config?: string }>(
      [...packages, ...withoutConfig],
      directory,
      selectors,
    ).map((workspace) => ({
      name: workspace.name,
      location: displayPath(directory, workspace.directory),
      project: displayPath(directory, workspace.config),
    }));
    return { workspaces };
  } catch (error) {
    if (!unreadableWorkspace && error instanceof Error && error.message.startsWith('--workspace ')) {
      throw new Error('Invalid --workspace selector. Use a workspace package name or path within the project.');
    }
    return {
      workspaces: [],
      workspaceReason: 'Workspace configuration could not be read. Check the workspace manifests for errors.',
    };
  }
}

export function nativeStatus(
  resolveExecutable: () => string = executable,
  platform: NodeJS.Platform = process.platform,
) {
  try {
    const filename = resolveExecutable();
    if (fs.statSync(filename, { throwIfNoEntry: false })?.isFile()) {
      if (platform !== 'win32') fs.accessSync(filename, fs.constants.X_OK);
      return { status: 'available' };
    }
  } catch {
    // The loader's error can contain machine paths, which are excluded from this report.
  }
  return {
    status: 'unavailable',
    reason:
      'The optional native TypeScript binary is missing, incompatible, or cannot be executed. Run npm install --include=optional.',
  };
}

function installedVersion(lines: readonly string[], id: string): string | undefined {
  const prefix = id.toLowerCase() + '@';
  const version = lines.find((entry) => entry.toLowerCase().startsWith(prefix))?.slice(prefix.length);
  return version && /^\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.+-]+)?$/.test(version) ? version : undefined;
}

export function extensionStatus(output: string, expected: string) {
  const lines = output.split(/\r?\n/);
  const version = installedVersion(lines, extensionId);
  if (installedVersion(lines, legacyExtensionId)) {
    return version
      ? {
          status: 'legacy',
          version,
          reason: `The old ${legacyExtensionId} extension is also installed and reports every finding twice. Run loadwise editor setup again, or uninstall ${legacyExtensionId}.`,
        }
      : {
          status: 'legacy',
          reason: `Only the old ${legacyExtensionId} extension is installed. Run loadwise editor setup again to replace it with ${extensionId}, or uninstall ${legacyExtensionId}.`,
        };
  }
  if (!version) {
    return {
      status: 'missing',
      reason:
        'Loadwise was not found in this profile. For extension diagnostics, run loadwise editor setup --editor <name>.',
    };
  }
  return version === expected
    ? { status: 'matching', version }
    : {
        status: 'mismatch',
        version,
        reason:
          'The installed extension and this CLI have different versions. Update the older installation and reload the editor.',
      };
}

const languageClients = new Map([
  ['nvim', 'Open a source file and run :checkhealth vim.lsp.'],
  ['vim', 'Open a source file and check :LspStatus in vim-lsp.'],
  ['helix', 'Check hx --health typescript.'],
  ['emacs', 'Open a source file and run M-x loadwise-eglot.'],
  ['jetbrains', 'Import the Loadwise template into LSP4IJ and check LSP Consoles.'],
  ['sublime', 'Check that LSP and LSP-loadwise are enabled.'],
  ['zed', 'Check the Loadwise extension and language server logs.'],
  ['stdio', 'Check that the client uses the command and arguments from loadwise editor setup --editor stdio.'],
]);

function editorStatus(requestedEditor: string | undefined, directory: string, serverAvailable: boolean) {
  if (!requestedEditor) return { status: 'not-requested', reason: undefined };
  const editor = canonicalEditor(requestedEditor);
  if (!isProduct(editor)) {
    const hint = languageClients.get(editor);
    if (!hint) throw new Error('Choose one of the VSIX editors or language clients listed in loadwise editor --help.');
    return serverAvailable
      ? { editor, status: 'server-available', reason: `Client activation was not tested. ${hint}` }
      : {
          editor,
          status: 'check-server',
          reason: `For a managed server, run loadwise editor setup --editor ${editor}. ${hint}`,
        };
  }
  let host: ReturnType<typeof doctorHost> | undefined;
  try {
    const launcher = editorLauncher(editor);
    host = doctorHost(editor, launcher, directory);
    if (host.status !== 'compatible' && host.status !== 'incompatible')
      return {
        editor,
        host,
        status: 'unavailable',
        reason: 'Extension listing skipped because the launcher could not be verified.',
      };
    const result = spawnSync(launcher.executable, [...launcher.args, '--list-extensions', '--show-versions'], {
      encoding: 'utf8',
      env: editorEnvironment(),
      windowsHide: true,
      timeout: 15_000,
    });
    if (result.status === 0) return { editor, host, ...extensionStatus(result.stdout, packageManifest.version) };
  } catch {
    // Map launcher errors to a path-free diagnostic.
  }
  return {
    editor,
    host,
    status: 'unavailable',
    reason: `The local editor CLI could not list installed extensions. Check the ${editor} installation and its bin directory on PATH.`,
  };
}

function selectionAdvice(requested: string | undefined) {
  if (!requested) return;
  // A generic TERM_PROGRAM=vscode does not identify which fork opened the terminal.
  const terminal = editorFromTerminal({
    ...process.env,
    TERM_PROGRAM: process.env.TERM_PROGRAM === 'vscode' ? undefined : process.env.TERM_PROGRAM,
  });
  if (terminal && terminal !== canonicalEditor(requested))
    return `This terminal suggests ${terminal}. To inspect that editor, rerun with --editor ${terminal}.`;
}

function escapeReportLineBreaks(line: string): string {
  return line
    .replaceAll('\r', '\\r')
    .replaceAll('\n', '\\n')
    .replaceAll('\u2028', '\\u2028')
    .replaceAll('\u2029', '\\u2029');
}

function diagnosticLine(label: string, check: { status: string; version?: string; reason?: string }) {
  return `${label}  ${[check.status, check.version, check.reason].filter(Boolean).join('  ')}`;
}

export function runDoctor(args: readonly string[]): number {
  const { positionals, values } = parseArgs({
    args: [...args],
    allowPositionals: true,
    options: {
      editor: { type: 'string' },
      workspace: { type: 'string', multiple: true, default: [] },
      json: { type: 'boolean' },
      help: { type: 'boolean', short: 'h' },
    },
  });
  if (values.help) {
    console.log(usage);
    return 0;
  }
  if (positionals.length > 1) throw new Error(usage);
  const directory = path.resolve(positionals[0] ?? '.');
  if (!fs.statSync(directory, { throwIfNoEntry: false })?.isDirectory()) {
    throw new Error('Expected a project directory.');
  }
  const resolvePath = projectPathWithin(directory);
  const project = displayPath(directory, projectConfig(directory, resolvePath));
  const workspaces = workspaceStatus(directory, values.workspace, resolvePath);
  const runtime = doctorRuntime();
  const editor = editorStatus(values.editor, directory, runtime.server.status === 'available');
  const host = 'host' in editor ? editor.host : undefined;
  const extensionInstalled = ['legacy', 'matching', 'mismatch'].includes(editor.status);
  const report = {
    loadwise: packageManifest.version,
    node: process.versions.node,
    project,
    projectAdvice:
      !project && !workspaces.workspaces.some((workspace) => workspace.project)
        ? 'For project-aware JS/TS checks, open the folder with tsconfig.json or jsconfig.json, or add one covering your sources.'
        : undefined,
    config: configStatus(directory, resolvePath),
    ...workspaces,
    ...runtime,
    ...doctorWorkspace(directory, extensionInstalled),
    native: nativeStatus(),
    editor,
    selectionAdvice: selectionAdvice(values.editor),
  };
  if (values.json) {
    console.log(JSON.stringify(report, null, 2));
  } else {
    console.log(
      terminalSafe(
        [
          `Loadwise ${report.loadwise} on Node.js ${report.node}`,
          diagnosticLine('Node.js on PATH', report.nodePath),
          diagnosticLine('npm', report.npm),
          `Project config  ${report.project ?? 'none at the project root'}`,
          ...(report.projectAdvice ? [report.projectAdvice] : []),
          `Loadwise config  ${report.config.file ?? report.config.reason ?? 'defaults'}`,
          `Checkers  ${report.config.checkers?.join(', ') ?? 'defaults'}`,
          ...(report.workspaceReason ? [`Workspaces  ${report.workspaceReason}`] : []),
          ...report.workspaces.map(
            ({ name, location, project }) => `Workspace  ${name} (${location})  ${project ?? 'no config'}`,
          ),
          diagnosticLine('Native TypeScript', report.native),
          diagnosticLine('Per-user server', report.server),
          diagnosticLine('Watch task', report.task),
          diagnosticLine('Refresh listener', report.listener),
          ...(host
            ? [diagnosticLine('Editor host', host), `VS Code API  ${host.api ?? 'unknown'}  required ${host.required}`]
            : []),
          diagnosticLine('Editor', report.editor),
          ...(report.selectionAdvice ? [report.selectionAdvice] : []),
          ...(report.conflict ? [report.conflict] : []),
        ]
          .map(escapeReportLineBreaks)
          .join('\n'),
      ),
    );
  }
  return 0;
}
