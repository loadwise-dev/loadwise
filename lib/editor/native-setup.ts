import os from 'node:os';
import path from 'node:path';
import { isPathInside } from '../shared/system/path-inside.js';
import { CliUsageError } from '../shared/system/sentry.js';
import { writeManagedConfig } from './managed-config.js';
import { absoluteSetting, type EditorServerCommand } from './setup-server.js';

type NativeEditor = 'nvim' | 'helix' | 'emacs';

function configDirectory(editor: NativeEditor): string {
  const windows = process.platform === 'win32';
  if (editor === 'nvim') {
    const base =
      absoluteSetting(process.env.XDG_CONFIG_HOME) ||
      (windows && absoluteSetting(process.env.LOCALAPPDATA)) ||
      path.join(os.homedir(), windows ? 'AppData/Local' : '.config');
    const profile = process.env.NVIM_APPNAME || 'nvim';
    const directory = path.resolve(base, profile);
    if (/[\\/:]/.test(profile) || !isPathInside(base, directory) || (windows && /[. ]$/.test(profile)))
      throw new CliUsageError('NVIM_APPNAME must name a single profile directory inside the Neovim config directory.');
    return directory;
  }
  const base = windows ? absoluteSetting(process.env.APPDATA) : absoluteSetting(process.env.XDG_CONFIG_HOME);
  return path.join(
    base || path.join(os.homedir(), windows ? 'AppData/Roaming' : '.config'),
    editor === 'helix' ? 'helix' : 'loadwise',
  );
}

function luaString(value: string): string {
  // Lua accepts three-digit decimal byte escapes on every supported runtime.
  const escaped = value.replaceAll(/["\\\p{Cc}]/gu, (character) =>
    Array.from(Buffer.from(character), (byte) => '\\' + String(byte).padStart(3, '0')).join(''),
  );
  return '"' + escaped + '"';
}

function nvimSetup(server: EditorServerCommand) {
  const content = `if vim.fn.has('nvim-0.11') == 0 then return end
if not vim.lsp.config.loadwise then
  vim.lsp.config('loadwise', {
    cmd = { ${[server.command, ...server.args].map(luaString).join(', ')} },
    filetypes = { 'javascript', 'javascriptreact', 'typescript', 'typescriptreact', 'html', 'vue', 'svelte', 'astro', 'sql', 'prisma', 'yaml', 'dockerfile', 'python', 'go', 'java', 'cs', 'rust', 'ruby', 'php', 'kotlin', 'c', 'cpp' },
    root_dir = function(bufnr, on_dir)
      local file = vim.api.nvim_buf_get_name(bufnr)
      if file == '' then return end
      local root = vim.fs.root(bufnr, { 'loadwise.config.json', 'loadwise.config.jsonc', 'tsconfig.json', 'jsconfig.json', 'package.json', 'Gemfile', '.git' })
      on_dir(root or vim.fs.dirname(file))
    end,
  })
end
vim.lsp.enable('loadwise')
`;
  return {
    file: path.join(configDirectory('nvim'), 'plugin', 'loadwise.lua'),
    comment: '--',
    content,
    next: 'Restart Neovim 0.11+ in your project and open a source file. Check :checkhealth vim.lsp.',
  };
}

function helixSetup(server: EditorServerCommand) {
  const serverTable = `[language-server.loadwise]
command = ${JSON.stringify(server.command)}
args = ${JSON.stringify(server.args)}`;
  // Helix 23.10 knows the Astro language but has no astro-ls definition.
  const astroServer = `[language-server.astro-ls]
command = "astro-ls"
args = ["--stdio"]
config = { typescript = { tsdk = "node_modules/typescript/lib" } }`;
  // A language-servers entry replaces the editor defaults. Keep the existing servers alongside Loadwise.
  const typescript = ['typescript-language-server'];
  const languages = Object.entries({
    javascript: typescript,
    jsx: typescript,
    typescript,
    tsx: typescript,
    sql: [],
    prisma: ['prisma-language-server'],
    astro: ['astro-ls'],
    yaml: ['yaml-language-server', 'ansible-language-server'],
    dockerfile: ['docker-langserver'],
    html: ['vscode-html-language-server'],
    vue: ['vuels'],
    svelte: ['svelteserver'],
    python: ['pylsp'],
    go: ['gopls'],
    java: ['jdtls'],
    'c-sharp': ['omnisharp'],
    rust: ['rust-analyzer'],
    ruby: ['solargraph'],
    php: ['intelephense'],
    kotlin: ['kotlin-language-server'],
    c: ['clangd'],
    cpp: ['clangd'],
  }).map(
    ([name, defaults]) =>
      `[[language]]\nname = "${name}"\nlanguage-servers = [${[...defaults, 'loadwise'].map((serverName) => JSON.stringify(serverName)).join(', ')}]`,
  );
  return {
    file: path.join(configDirectory('helix'), 'languages.toml'),
    comment: '#',
    content: [serverTable, astroServer, ...languages, ''].join('\n\n'),
    next: 'Restart Helix 23.10+ and open a supported file. Check hx --health typescript.',
    merge:
      'Add the server table once and append "loadwise" to the enabled server lists for your languages. Keep each existing language table and its other servers.',
  };
}

function emacsSetup(server: EditorServerCommand) {
  const file = path.join(configDirectory('emacs'), 'loadwise-eglot.el');
  const content = `(require 'eglot)

(defun loadwise-eglot ()
  "Start Loadwise with Eglot in this buffer's project."
  (interactive)
  (when (eglot-current-server)
    (user-error "This buffer already has an Eglot server. Use M-x eglot-shutdown to switch"))
  (let ((eglot-server-programs
         (cons (cons major-mode '(${[server.command, ...server.args].map((value) => JSON.stringify(value)).join(' ')}))
               eglot-server-programs)))
    (call-interactively #'eglot)))

(provide 'loadwise-eglot)
`;
  return {
    file,
    comment: ';;',
    content,
    next: `Add (load ${JSON.stringify(file)}) to your Emacs init file. Open a project file and run M-x loadwise-eglot with Eglot (bundled in Emacs 29+). Eglot uses one server per buffer. To switch an active buffer, use M-x eglot-shutdown first.`,
  };
}

export function setupNativeEditor(editor: NativeEditor, server: EditorServerCommand): string {
  const setup = editor === 'nvim' ? nvimSetup(server) : editor === 'helix' ? helixSetup(server) : emacsSetup(server);
  const { file, comment, content, next } = setup;
  const status = writeManagedConfig(file, comment, content);
  if (status === 'unchanged') return `Already configured in ${file}.\n${next}`;
  if (status === 'updated') return `Updated ${file}.\n${next}`;
  if (status === 'conflict') {
    const merge = 'merge' in setup ? setup.merge : 'Merge the following configuration manually.';
    return `Existing configuration at ${file} requires a manual merge. ${merge}\n\n${content}\n${next}`;
  }
  return `Configured ${file}.\n${next}`;
}
