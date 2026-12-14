import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createInterface } from 'node:readline';
import { CliUsageError } from '../shared/system/sentry.js';
import { childEnvironment } from '../shared/system/child-environment.js';
import { absoluteSetting } from './setup-server.js';
import { accessibleFile } from './doctor-runtime.js';

// Devin (formerly Windsurf) and Grok Build (formerly Cursor) keep their old product ids; windsurf also accepts the new
// Devin launcher, executable and folder, and cursor the grok-build launcher. `terminal` matches the environment
// evidence of an integrated terminal. Products are tested in table order, so a product whose evidence also matches
// another (Insiders and stable VS Code) comes first.
const products = {
  'antigravity-ide': {
    folders: ['Antigravity IDE'],
    apps: ['Antigravity IDE.app'],
    exes: ['Antigravity IDE.exe'],
    commands: ['antigravity-ide'],
    terminal: /antigravity[ -]ide/i,
  },
  cursor: {
    folders: ['cursor'],
    apps: ['Cursor.app'],
    exes: ['Cursor.exe'],
    commands: ['cursor', 'grok-build'],
    terminal: /cursor|grok-build/i,
  },
  windsurf: {
    folders: ['Devin', 'Windsurf'],
    apps: ['Devin.app', 'Windsurf.app'],
    exes: ['Devin.exe', 'Windsurf.exe'],
    commands: ['devin-desktop', 'windsurf'],
    // Match Devin's product files, not a bare "devin" that could be a user name.
    terminal: /windsurf|devin-desktop|devin\.(?:exe|app)|\/devin\/resources\/|^devin$/i,
  },
  trae: {
    folders: ['Trae'],
    apps: ['Trae.app'],
    exes: ['Trae.exe'],
    commands: ['trae'],
    terminal: /trae\.(?:exe|app)|[/\\]trae[/\\]resources[/\\]|com\.trae\./i,
  },
  qoder: {
    folders: ['Qoder IDE', 'Qoder'],
    apps: ['Qoder.app'],
    exes: ['Qoder IDE.exe', 'Qoder.exe'],
    commands: ['qoder'],
    terminal: /qoder(?: ide)?\.(?:exe|app)|[/\\]qoder(?: ide)?[/\\]resources[/\\]|com\.qoder\./i,
  },
  kiro: {
    folders: ['Kiro'],
    apps: ['Kiro.app'],
    exes: ['Kiro.exe'],
    commands: ['kiro'],
    terminal: /kiro\.(?:exe|app)|[/\\]kiro[/\\]resources[/\\]/i,
  },
  positron: {
    folders: ['Positron'],
    apps: ['Positron.app'],
    exes: ['Positron.exe'],
    commands: ['positron'],
    terminal: /positron\.(?:exe|app)|[/\\]positron[/\\]resources[/\\]/i,
  },
  'code-insiders': {
    folders: ['Microsoft VS Code Insiders'],
    apps: ['Visual Studio Code - Insiders.app'],
    exes: ['Code - Insiders.exe'],
    commands: ['code-insiders'],
    terminal: /code[ -]+insiders|vscodeinsiders/i,
  },
  codium: {
    folders: ['VSCodium'],
    apps: ['VSCodium.app'],
    exes: ['VSCodium.exe'],
    commands: ['codium'],
    terminal: /vscodium|com\.vscodium\.codium|[/\\]codium[/\\]|^codium$/i,
  },
  code: {
    folders: ['Microsoft VS Code'],
    apps: ['Visual Studio Code.app'],
    exes: ['Code.exe'],
    commands: ['code'],
    terminal: /visual studio code|microsoft vs code|com\.microsoft\.vscode|[/\\]code(?:\.exe|[/\\]resources)/i,
  },
};
const productAliases: Record<string, string> = { devin: 'windsurf', 'grok-build': 'cursor' };
type Product = keyof typeof products;

export const extensionId = 'loadwise.loadwise';
// Earlier releases shipped the desktop extension under the maintainer's personal publisher.
export const legacyExtensionId = 'IbrahimHafez1.loadwise';

export interface EditorLauncher {
  product: Product;
  executable: string;
  args: string[];
}

// The macOS Insiders bundle ships `bin/code`; the `code-insiders` name exists only as the shim on PATH. Only that
// product's own bundle may use the stable name, because on PATH `code` would be stable VS Code.
const macBundleCommands: Partial<Record<string, string[]>> = { 'code-insiders': ['code'] };

interface BinDirectory {
  directory: string;
  commands: string[];
}

// npm prepends dependency launchers to PATH. They must not shadow an installed editor.
function dependencyPath(file: string): boolean {
  return path.normalize(file).toLowerCase().split(path.sep).includes('node_modules');
}

function pathDirectories(): string[] {
  return (process.env.PATH ?? '').split(path.delimiter).filter((dir) => path.isAbsolute(dir) && !dependencyPath(dir));
}

function launcherFile(file: string): boolean {
  if (dependencyPath(file) || !accessibleFile(file, true)) return false;
  try {
    return !dependencyPath(fs.realpathSync.native(file));
  } catch {
    return false;
  }
}

function launcherScript(file: string): string | undefined {
  try {
    return fs.readFileSync(file, 'utf8');
  } catch {
    // A locked Windows shim should not hide a later installation on PATH.
    return undefined;
  }
}

function windowsInstallBinDirectories(product: Product): BinDirectory[] {
  const { commands, folders } = products[product];
  const local = absoluteSetting(process.env.LOCALAPPDATA);
  const bases = [
    local === undefined ? undefined : path.join(local, 'Programs'),
    absoluteSetting(process.env.ProgramFiles),
    absoluteSetting(process.env['ProgramFiles(x86)']),
  ].filter((base): base is string => base !== undefined);
  return bases.flatMap((base) =>
    folders.flatMap((folder) => [
      { directory: path.join(base, folder, 'bin'), commands },
      { directory: path.join(base, folder, 'resources', 'app', 'bin'), commands },
    ]),
  );
}

function macBundleBinDirectories(product: Product): BinDirectory[] {
  const { commands, apps } = products[product];
  return ['/Applications', path.join(os.homedir(), 'Applications')].flatMap((base) =>
    apps.map((app) => ({
      directory: path.join(base, app, 'Contents', 'Resources', 'app', 'bin'),
      commands: macBundleCommands[product] ?? commands,
    })),
  );
}

function binDirectories(product: Product): BinDirectory[] {
  const { commands } = products[product];
  const directories = pathDirectories().map((directory) => ({ directory, commands }));
  if (process.platform === 'win32') directories.push(...windowsInstallBinDirectories(product));
  if (process.platform === 'darwin') directories.push(...macBundleBinDirectories(product));
  return directories;
}

function launcherFromFile(product: Product, directory: string, file: string): EditorLauncher | undefined {
  if (!launcherFile(file)) return;
  if (process.platform !== 'win32') return { product, executable: file, args: [] };
  let source = launcherScript(file);
  if (!source) return;
  // Qoder IDE's bridge can dispatch to a user script. Read only its fixed sibling launcher,
  // then validate the Qoder executable below without executing either batch file.
  if (product === 'qoder' && /^set "BRIDGE_NATIVE=%~dp0code\.cmd"$/im.test(source)) {
    const nativeLauncher = path.join(directory, 'code.cmd');
    if (!launcherFile(nativeLauncher)) return;
    source = launcherScript(nativeLauncher);
    if (!source) return;
  }
  // Windows distributions may move the CLI under a build hash. Read the official
  // launcher's relative path, then execute Electron directly with an argument array.
  const launch =
    /^"%~dp0((?:\.\.\\){1,3}[^"\\]+\.exe)"\s+"%~dp0((?:\.\.\\){1,3}(?:[\da-f]+\\)?(?:resources\\app\\)?out\\cli\.js)"(?:\s|$)/im.exec(
      source,
    );
  if (!launch || !products[product].exes.some((exe) => exe.toLowerCase() === path.basename(launch[1]).toLowerCase()))
    return;
  const executable = path.resolve(directory, launch[1]);
  const script = path.resolve(directory, launch[2]);
  if (launcherFile(executable) && launcherFile(script)) return { product, executable, args: [script] };
}

function locate(product: Product): EditorLauncher | undefined {
  for (const { directory, commands } of binDirectories(product)) {
    for (const command of commands) {
      const file = path.join(directory, process.platform === 'win32' ? command + '.cmd' : command);
      const launcher = launcherFromFile(product, directory, file);
      if (launcher) return launcher;
    }
  }
}

// Electron and askpass scripts often have generic names. Keep the enclosing app or
// resources directory as evidence, but never search unrelated ancestors such as the user's home.
function terminalPathEvidence(value: string): string {
  const normalized = value.replaceAll('\\', '/');
  const bundle = /(?:^|\/)([^/]+\.app)\/Contents\//i.exec(normalized);
  if (bundle) return bundle[1];
  const resources = /(?:^|\/)([^/]+)\/(?:[\da-f]+\/)?resources\/app\//i.exec(normalized);
  if (resources) return '/' + resources[1] + '/resources/';
  return path.posix.basename(normalized);
}

function terminalProduct(env: NodeJS.ProcessEnv = process.env): Product | undefined {
  // A known executable is stronger evidence than a product name in a parent directory.
  const executable = path.win32.basename(env.VSCODE_GIT_ASKPASS_NODE ?? '').toLowerCase();
  const host = productNames().find(
    (product) =>
      products[product].commands.some((command) => command === executable) ||
      products[product].exes.some((exe) => exe.toLowerCase() === executable),
  );
  if (host) return host;
  // Every VS Code host sets TERM_PROGRAM=vscode, so that value alone names no product.
  for (const value of [
    env.VSCODE_GIT_ASKPASS_NODE,
    env.VSCODE_GIT_ASKPASS_MAIN,
    env.__CFBundleIdentifier,
    env.TERM_PROGRAM,
  ]) {
    if (!value) continue;
    const evidence = terminalPathEvidence(value);
    const product = productNames().find((name) => products[name].terminal.test(evidence));
    if (product) return product;
  }
}

export function isProduct(value: string): value is Product {
  return Object.hasOwn(products, value);
}

function productNames(): Product[] {
  return Object.keys(products).filter(isProduct);
}

/** The product names that install the VSIX, in table order, for usage and error messages. */
export function vsixEditorList(): string {
  const names = productNames();
  return `${names.slice(0, -1).join(', ')} and ${names.at(-1)}`;
}

/** Maps editor names that alias a product, such as `devin` for the renamed Windsurf. */
export function canonicalEditor(value: string): string {
  return Object.hasOwn(productAliases, value) ? productAliases[value] : value;
}

async function chooseEditor(available: string[]): Promise<string> {
  const names = available.join(', ');
  if (!process.stdin.isTTY || !process.stdout.isTTY)
    throw new Error(
      `Choose one of the detected editors with --editor: ${names}. See loadwise editor --help for all integrations.`,
    );
  const input = createInterface({ input: process.stdin, output: process.stdout });
  try {
    const choices = available.map((product, index) => `${index + 1}) ${product}`).join('  ');
    process.stdout.write(`Install Loadwise in which editor? ${choices}\nEnter a name or number: `);
    const { value: line, done } = await input[Symbol.asyncIterator]().next();
    if (!done) {
      const answer = line.trim().toLowerCase();
      const selected = available.find((product, index) => answer === product || answer === String(index + 1));
      if (selected) return selected;
    }
    throw new Error(`Invalid editor selection. Use --editor with one of: ${names}.`);
  } finally {
    input.close();
  }
}

// Only editor CLI commands run with this (version, extension listing, install and uninstall); none
// opens a window the user then works in, so none needs a connection string.
export function editorEnvironment(): NodeJS.ProcessEnv {
  const env = childEnvironment();
  if (process.platform === 'win32') {
    env.ELECTRON_RUN_AS_NODE = '1';
    delete env.VSCODE_DEV;
  }
  return env;
}

export function editorLauncher(product: Product): EditorLauncher {
  const launcher = locate(product);
  if (launcher) return launcher;
  throw new CliUsageError(
    `Cannot find the ${product} editor CLI (${products[product].commands.join(' or ')}). Install the editor, add its bin directory to PATH, or choose another editor with --editor.`,
  );
}

const nativeCommands = {
  nvim: ['nvim'],
  helix: ['hx', 'helix'],
  vim: ['vim', 'gvim'],
  emacs: ['emacs', 'emacsclient'],
  jetbrains: [
    'idea',
    'idea64',
    'pycharm',
    'pycharm64',
    'webstorm',
    'webstorm64',
    'goland',
    'goland64',
    'clion',
    'clion64',
    'rider',
    'rider64',
    'rustrover',
    'rustrover64',
    'rubymine',
    'rubymine64',
    'phpstorm',
    'phpstorm64',
    'datagrip',
    'datagrip64',
    'studio',
    'studio64',
  ],
  zed: ['zed'],
  sublime: ['subl', 'sublime_text'],
};

function hasNativeExecutable(command: string, directories: readonly string[]): boolean {
  const suffixes = process.platform === 'win32' ? ['.exe', '.cmd', '.bat'] : [''];
  return directories.some((directory) =>
    suffixes.some((suffix) => launcherFile(path.join(directory, command + suffix))),
  );
}

export async function detectEditor(vsixOnly: boolean): Promise<string> {
  const preferred = (!vsixOnly && nativeTerminal()) || terminalProduct();
  if (preferred) return preferred;
  const available: string[] = productNames().filter((product) => locate(product));
  if (!vsixOnly) {
    const directories = pathDirectories();
    for (const [editor, commands] of Object.entries(nativeCommands)) {
      if (commands.some((command) => hasNativeExecutable(command, directories))) available.push(editor);
    }
  }
  if (available.length === 1) return available[0];
  if (available.length > 1) return chooseEditor(available);
  throw new Error(
    '--editor must be supplied when no supported editor is detected. See loadwise editor --help for the full --editor list.',
  );
}

function nativeTerminal(env: NodeJS.ProcessEnv = process.env): string | undefined {
  if (env.NVIM) return 'nvim';
  if (env.VIM_TERMINAL) return 'vim';
  if (env.INSIDE_EMACS) return 'emacs';
  if (env.TERM_PROGRAM?.toLowerCase() === 'zed') return 'zed';
  if (env.TERMINAL_EMULATOR === 'JetBrains-JediTerm') return 'jetbrains';
}

/** A generic TERM_PROGRAM=vscode is shared by forks and cannot identify the host. */
export function identifiedTerminal(env: NodeJS.ProcessEnv = process.env): string | undefined {
  return nativeTerminal(env) ?? terminalProduct(env);
}

export function editorFromTerminal(env: NodeJS.ProcessEnv = process.env): string | undefined {
  return identifiedTerminal(env) ?? (env.TERM_PROGRAM === 'vscode' ? 'code' : undefined);
}
