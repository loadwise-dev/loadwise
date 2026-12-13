import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createInterface } from 'node:readline';
import { childEnvironment } from '../shared/system/child-environment.js';
import { CliUsageError } from '../shared/system/sentry.js';
import { absoluteSetting } from './setup-server.js';

// Devin (formerly Windsurf) and Grok Build (formerly Cursor) keep their old product ids; windsurf also accepts the new
// Devin launcher, executable and folder.
const products = {
  'antigravity-ide': {
    folders: ['Antigravity IDE'],
    apps: ['Antigravity IDE.app'],
    exes: ['Antigravity IDE.exe'],
    commands: ['antigravity-ide'],
  },
  cursor: { folders: ['cursor'], apps: ['Cursor.app'], exes: ['Cursor.exe'], commands: ['cursor'] },
  windsurf: {
    folders: ['Devin', 'Windsurf'],
    apps: ['Devin.app', 'Windsurf.app'],
    exes: ['Devin.exe', 'Windsurf.exe'],
    commands: ['devin-desktop', 'windsurf'],
  },
  code: { folders: ['Microsoft VS Code'], apps: ['Visual Studio Code.app'], exes: ['Code.exe'], commands: ['code'] },
  codium: { folders: ['VSCodium'], apps: ['VSCodium.app'], exes: ['VSCodium.exe'], commands: ['codium'] },
};
const productAliases: Record<string, string> = { devin: 'windsurf' };
type Product = keyof typeof products;

export const extensionId = 'loadwise.loadwise';
// Earlier releases shipped the desktop extension under the maintainer's personal publisher.
export const legacyExtensionId = 'IbrahimHafez1.loadwise';

export interface EditorLauncher {
  product: Product;
  executable: string;
  args: string[];
}

function pathDirectories(): string[] {
  return (process.env.PATH ?? '').split(path.delimiter).filter((dir) => path.isAbsolute(dir));
}

function binDirectories(product: Product): string[] {
  const directories = pathDirectories();
  if (process.platform === 'win32') {
    const local = absoluteSetting(process.env.LOCALAPPDATA);
    const bases = [
      local && path.join(local, 'Programs'),
      absoluteSetting(process.env.ProgramFiles),
      absoluteSetting(process.env['ProgramFiles(x86)']),
    ];
    for (const base of bases) {
      if (!base) continue;
      for (const folder of products[product].folders) {
        const root = path.join(base, folder);
        directories.push(path.join(root, 'bin'), path.join(root, 'resources', 'app', 'bin'));
      }
    }
  }
  if (process.platform === 'darwin') {
    for (const base of ['/Applications', path.join(os.homedir(), 'Applications')])
      for (const app of products[product].apps)
        directories.push(path.join(base, app, 'Contents', 'Resources', 'app', 'bin'));
  }
  return directories;
}

function launcherFromFile(product: Product, directory: string, file: string): EditorLauncher | undefined {
  if (!fs.statSync(file, { throwIfNoEntry: false })?.isFile()) return;
  if (process.platform !== 'win32')
    return fs.statSync(file).mode & 0o111 ? { product, executable: file, args: [] } : undefined;
  // Windows distributions may move the CLI under a build hash. Read the official
  // launcher's relative path, then execute Electron directly with an argument array.
  const launch =
    /^"%~dp0((?:\.\.\\){1,3}[^"\\]+\.exe)"\s+"%~dp0((?:\.\.\\){1,3}(?:[\da-f]+\\)?(?:resources\\app\\)?out\\cli\.js)"(?:\s|$)/im.exec(
      fs.readFileSync(file, 'utf8'),
    );
  if (!launch || !products[product].exes.some((exe) => exe.toLowerCase() === path.basename(launch[1]).toLowerCase()))
    return;
  const executable = path.resolve(directory, launch[1]);
  const script = path.resolve(directory, launch[2]);
  if (fs.existsSync(executable) && fs.existsSync(script)) return { product, executable, args: [script] };
}

function locate(product: Product): EditorLauncher | undefined {
  for (const directory of binDirectories(product)) {
    for (const command of products[product].commands) {
      const file = path.join(directory, process.platform === 'win32' ? command + '.cmd' : command);
      const launcher = launcherFromFile(product, directory, file);
      if (launcher) return launcher;
    }
  }
}

function terminalProduct(env: NodeJS.ProcessEnv = process.env): Product | undefined {
  const evidence = [
    env.VSCODE_GIT_ASKPASS_NODE,
    env.VSCODE_GIT_ASKPASS_MAIN,
    env.__CFBundleIdentifier,
    env.TERM_PROGRAM,
  ]
    .filter(Boolean)
    .join('\n');
  if (/antigravity[ -]ide/i.test(evidence)) return 'antigravity-ide';
  // Devin is the renamed Windsurf. Match its product files, not a bare "devin" that could be a user name.
  if (/windsurf|devin-desktop|devin\.(?:exe|app)|programs[/\\]devin[/\\]|^devin$/im.test(evidence)) return 'windsurf';
  if (/cursor/i.test(evidence)) return 'cursor';
  if (/vscodium|com\.vscodium\.codium|[/\\]codium[/\\]/i.test(evidence)) return 'codium';
  if (/visual studio code|microsoft vs code|com\.microsoft\.vscode|[/\\]code(?:\.exe|[/\\]resources)/i.test(evidence))
    return 'code';
  // Both products set TERM_PROGRAM=vscode in integrated terminals.
}

export function isProduct(value: string): value is Product {
  return Object.hasOwn(products, value);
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
    'goland',
    'clion',
    'rider',
    'rustrover',
    'rubymine',
    'phpstorm',
    'datagrip',
  ],
  zed: ['zed'],
  sublime: ['subl', 'sublime_text'],
};

function hasNativeExecutable(command: string, directories: readonly string[]): boolean {
  const suffixes = process.platform === 'win32' ? ['.exe', '.cmd', '.bat'] : [''];
  return directories.some((directory) =>
    suffixes.some((suffix) => {
      const file = fs.statSync(path.join(directory, command + suffix), { throwIfNoEntry: false });
      return file?.isFile() && (process.platform === 'win32' || (file.mode & 0o111) !== 0);
    }),
  );
}

export async function detectEditor(vsixOnly: boolean): Promise<string> {
  const preferred = (!vsixOnly && nativeTerminal()) || terminalProduct();
  if (preferred) return preferred;
  const available: string[] = Object.keys(products)
    .filter(isProduct)
    .filter((product) => locate(product));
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

export function editorFromTerminal(env: NodeJS.ProcessEnv = process.env): string | undefined {
  return nativeTerminal(env) ?? terminalProduct(env) ?? (env.TERM_PROGRAM === 'vscode' ? 'code' : undefined);
}
