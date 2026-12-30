import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { vimDirectory, writeVimPlugin } from '../../lib/editor/setup-vim.js';
import type { EditorServerCommand } from '../../lib/editor/setup-server.js';
import { tempDirectory } from '../shared/temp-project.js';

test('Vim registers the durable server as literal arguments alongside other vim-lsp clients', (context) => {
  const directory = tempDirectory(context, 'loadwise-vim-');
  const server: EditorServerCommand = {
    command: path.join(directory, "user's | node"),
    args: [path.join(directory, 'language server.js'), 'lsp', '--stdio'],
  };
  const filename = writeVimPlugin(directory, server);
  assert.equal(filename, path.join(directory, 'plugin', 'loadwise.vim'));
  const original = fs.readFileSync(filename, 'utf8');
  for (const language of ['sql', 'prisma', 'astro', 'yaml', 'dockerfile'])
    assert.ok(original.includes(`'${language}'`));
  const serialized = /json_decode\('(.*)'\)/.exec(original)?.[1];
  assert.ok(serialized);
  assert.deepEqual(JSON.parse(serialized.replaceAll("''", "'")), [server.command, ...server.args]);
  assert.match(
    original,
    /^  let root = lsp#utils#find_nearest_parent_file_directory\(lsp#utils#get_buffer_path\(\), \['loadwise\.config\.json', 'loadwise\.config\.jsonc',/m,
  );
  assert.match(original, /autocmd User lsp_setup/);
  assert.match(original, /lsp#get_server_names\(\)/);
  assert.equal(writeVimPlugin(directory, server), filename);
  assert.equal(fs.readFileSync(filename, 'utf8'), original);
  server.command = path.join(directory, 'new node');
  writeVimPlugin(directory, server);
  assert.ok(fs.readFileSync(filename, 'utf8').includes('new node'));
});

test('only MSYS Vim passes its native Windows PID to the server watchdog', (context) => {
  const directory = tempDirectory(context, 'loadwise-vim-msys-');
  const filename = writeVimPlugin(directory, { command: process.execPath, args: ['server.js', 'lsp', '--stdio'] });
  const plugin = fs.readFileSync(filename, 'utf8');
  const guard = [
    "  if has('win32unix')",
    "    let winpid = '/proc/' . getpid() . '/winpid'",
    '    if filereadable(winpid)',
    "      let pid = get(readfile(winpid, '', 1), 0, '')",
    "      if pid =~# '^[1-9][0-9]*$'",
    "        call add(command, '--clientProcessId=' . pid)",
    '      endif',
    '    endif',
    '  endif',
  ].join('\n');
  const registration = plugin.indexOf('  call lsp#register_server({');
  assert.ok(registration > 0);
  assert.ok(plugin.slice(0, registration).includes(guard));
  assert.ok(!plugin.replace(guard, '').includes('--clientProcessId='));
  assert.ok(plugin.slice(registration).includes("'cmd': command,"));
});

test('Vim setup preserves a user-owned plugin and the vimrc', (context) => {
  const directory = tempDirectory(context, 'loadwise-vim-owned-');
  const existing = 'let g:my_settings = 1\n';
  const filename = path.join(directory, 'plugin', 'loadwise.vim');
  const vimrc = path.join(directory, 'vimrc');
  fs.mkdirSync(path.dirname(filename));
  fs.writeFileSync(filename, existing);
  fs.writeFileSync(vimrc, existing);
  assert.throws(
    () => writeVimPlugin(directory, { command: process.execPath, args: ['server.js', 'lsp', '--stdio'] }),
    /user-managed/,
  );
  assert.equal(fs.readFileSync(filename, 'utf8'), existing);
  assert.equal(fs.readFileSync(vimrc, 'utf8'), existing);
});

test('rerunning Vim setup preserves edits beneath the generated header', (context) => {
  const directory = tempDirectory(context, 'loadwise-vim-edited-');
  const server: EditorServerCommand = { command: process.execPath, args: ['server.js', 'lsp', '--stdio'] };
  const filename = writeVimPlugin(directory, server);
  const edited = fs.readFileSync(filename, 'utf8') + '" User customizations\n';
  fs.writeFileSync(filename, edited);
  assert.throws(() => writeVimPlugin(directory, server), /user-managed/);
  assert.equal(fs.readFileSync(filename, 'utf8'), edited);
});

test('an edit saved while setup stages a plugin upgrade survives the replacement', (context) => {
  const directory = tempDirectory(context, 'loadwise-vim-concurrent-');
  const server: EditorServerCommand = { command: process.execPath, args: ['server.js', 'lsp', '--stdio'] };
  const filename = writeVimPlugin(directory, server);
  const edited = fs.readFileSync(filename, 'utf8') + '" User customizations\n';
  const synchronize = fs.fsyncSync;
  context.mock.method(fs, 'fsyncSync', (descriptor: number) => {
    synchronize(descriptor);
    fs.writeFileSync(filename, edited);
  });
  server.args[0] = 'new-server.js';
  assert.throws(() => writeVimPlugin(directory, server), /changed during setup/);
  assert.equal(fs.readFileSync(filename, 'utf8'), edited);
  assert.deepEqual(fs.readdirSync(path.dirname(filename)), [path.basename(filename)]);
});

test('Vim setup accepts CRLF conversion and keeps the original line endings across updates', (context) => {
  const directory = tempDirectory(context, 'loadwise-vim-crlf-');
  const server: EditorServerCommand = { command: process.execPath, args: ['server.js', 'lsp', '--stdio'] };
  const filename = writeVimPlugin(directory, server);
  const converted = fs.readFileSync(filename, 'utf8').replaceAll('\n', '\r\n');
  fs.writeFileSync(filename, converted);
  writeVimPlugin(directory, server);
  assert.equal(fs.readFileSync(filename, 'utf8'), converted);
  server.args[0] = 'new-server.js';
  writeVimPlugin(directory, server);
  const updated = fs.readFileSync(filename, 'utf8');
  assert.ok(updated.includes('new-server.js'));
  assert.doesNotMatch(updated, /(?<!\r)\n/);
  fs.appendFileSync(filename, '" user change\r\n');
  assert.throws(() => writeVimPlugin(directory, server), /user-managed/);
});

test('an untouched Vim plugin from setup before checksums is upgraded', (context) => {
  const directory = tempDirectory(context, 'loadwise-vim-legacy-');
  const server: EditorServerCommand = { command: process.execPath, args: ['server.js', 'lsp', '--stdio'] };
  const filename = writeVimPlugin(directory, server);
  const generated = fs.readFileSync(filename, 'utf8');
  const legacy = generated.replace(/ sha256=[a-f0-9]{64}\n/, '\n');
  assert.notEqual(legacy, generated);
  fs.writeFileSync(filename, legacy);
  writeVimPlugin(directory, server);
  assert.equal(fs.readFileSync(filename, 'utf8'), generated);
});

test('Vim setup refuses a relative HOME instead of writing into the working directory', (context) => {
  const originalHome = process.env.HOME;
  const originalUserProfile = process.env.USERPROFILE;
  context.after(() => {
    if (originalHome === undefined) delete process.env.HOME;
    else process.env.HOME = originalHome;
    if (originalUserProfile === undefined) delete process.env.USERPROFILE;
    else process.env.USERPROFILE = originalUserProfile;
  });
  // os.homedir() falls back to USERPROFILE on Windows, so both must be invalid.
  process.env.HOME = 'relative-home';
  process.env.USERPROFILE = 'relative-home';
  assert.throws(() => vimDirectory(), /HOME must be an absolute path/);
});
