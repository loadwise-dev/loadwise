import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { childEnvironment } from '../shared/system/child-environment.js';
import { projectFileGuard } from './doctor-host.js';
import { writeManagedConfig } from './managed-config.js';
import { absoluteSetting, ensureEditorServer, type EditorServerCommand } from './setup-server.js';

function unixVimOnWindows(): boolean {
  const inProject = projectFileGuard(process.cwd());
  const vim = (process.env.PATH ?? '')
    .split(path.delimiter)
    .filter((directory) => path.isAbsolute(directory))
    .map((directory) => path.join(directory, 'vim.exe'))
    .find((file) => fs.statSync(file, { throwIfNoEntry: false })?.isFile() && !inProject(file));
  if (!vim) return false;
  // MSYS Vim uses ~/.vim just like Unix Vim. Native Windows Vim uses ~/vimfiles.
  const version = spawnSync(vim, ['--version'], {
    encoding: 'utf8',
    windowsHide: true,
    timeout: 5_000,
    env: childEnvironment(),
  });
  return version.status === 0 && version.stdout.includes('$HOME/.vimrc');
}

export function vimDirectory(): string {
  const home = absoluteSetting(process.env.HOME) || absoluteSetting(os.homedir());
  if (!home) throw new Error('HOME must be an absolute path to install the Vim plugin.');
  if (process.platform === 'win32' && !unixVimOnWindows()) return path.join(home, 'vimfiles');
  const traditional = path.join(home, '.vim');
  const xdg = path.join(absoluteSetting(process.env.XDG_CONFIG_HOME) || path.join(home, '.config'), 'vim');
  if (fs.existsSync(path.join(home, '.vimrc')) || fs.existsSync(path.join(traditional, 'vimrc'))) return traditional;
  return fs.existsSync(path.join(xdg, 'vimrc')) ? xdg : traditional;
}

export function writeVimPlugin(directory: string, server: EditorServerCommand): string {
  const filename = path.join(directory, 'plugin', 'loadwise.vim');
  const command = JSON.stringify([server.command, ...server.args]).replaceAll("'", "''");
  const contents = [
    'function! s:project_root(server_info) abort',
    "  let root = lsp#utils#find_nearest_parent_file_directory(lsp#utils#get_buffer_path(), ['loadwise.config.json', 'loadwise.config.jsonc', 'tsconfig.json', 'jsconfig.json', 'package.json', '.git/'])",
    "  return lsp#utils#path_to_uri(empty(root) ? expand('%:p:h') : root)",
    'endfunction',
    '',
    'function! s:register() abort',
    "  if index(lsp#get_server_names(), 'loadwise') >= 0 | return | endif",
    `  let command = json_decode('${command}')`,
    // MSYS getpid() is not the Windows PID that Node checks for client liveness.
    "  if has('win32unix')",
    "    let winpid = '/proc/' . getpid() . '/winpid'",
    '    if filereadable(winpid)',
    "      let pid = get(readfile(winpid, '', 1), 0, '')",
    "      if pid =~# '^[1-9][0-9]*$'",
    "        call add(command, '--clientProcessId=' . pid)",
    '      endif',
    '    endif',
    '  endif',
    '  call lsp#register_server({',
    "        \\ 'name': 'loadwise',",
    "        \\ 'cmd': command,",
    "        \\ 'root_uri': function('s:project_root'),",
    "        \\ 'allowlist': ['javascript', 'javascriptreact', 'typescript', 'typescriptreact', 'html', 'vue', 'svelte', 'astro', 'sql', 'prisma', 'yaml', 'dockerfile', 'python', 'go', 'java', 'cs', 'rust', 'ruby', 'php', 'kotlin', 'c', 'cpp'],",
    '        \\ })',
    'endfunction',
    '',
    'augroup loadwise_vim_lsp',
    '  autocmd!',
    '  autocmd User lsp_setup call s:register()',
    'augroup END',
    '',
  ].join('\n');
  if (writeManagedConfig(filename, '"', contents) === 'conflict')
    throw new Error('Existing Vim plugin is user-managed: ' + filename);
  return filename;
}

export async function setupVim(): Promise<string> {
  const filename = writeVimPlugin(vimDirectory(), await ensureEditorServer());
  return `Installed ${filename}\nVim uses prabirshrestha/vim-lsp. Install it with your Vim plugin manager if needed, then restart Vim and open a source file. Run :LspStatus to check Loadwise.`;
}
