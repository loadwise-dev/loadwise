import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { tempProject } from '../shared/temp-project.js';

const setupModule = new URL('../../lib/editor/native-setup.js', import.meta.url).href;
const configure = `import {setupNativeEditor} from ${JSON.stringify(setupModule)};
const [editor, cli] = process.argv.slice(1);
console.log(setupNativeEditor(editor, {command: process.execPath, args: [cli, 'lsp', '--stdio']}));`;

test('native editor setup creates, repeats and upgrades generated files while preserving custom configurations', (context) => {
  const directory = tempProject(context, {}, { prefix: 'loadwise-native-setup-' });
  const config = path.join(directory, 'config');
  const env = { ...process.env, XDG_CONFIG_HOME: config, APPDATA: config, NVIM_APPNAME: 'nvim-test' };
  function setup(editor: string, cli: string) {
    return execFileSync(process.execPath, ['--input-type=module', '-e', configure, editor, cli], {
      cwd: directory,
      env,
      encoding: 'utf8',
      windowsHide: true,
    });
  }
  const servers = ['server v1', 'server v2'].map((name) => path.join(directory, name, 'loadwise.js'));
  const editors = [
    { name: 'nvim', config: 'nvim-test/plugin/loadwise.lua', expected: "vim.lsp.enable('loadwise')" },
    {
      name: 'helix',
      config: 'helix/languages.toml',
      expected: 'language-servers = ["typescript-language-server", "loadwise"]',
    },
    { name: 'emacs', config: 'loadwise/loadwise-eglot.el', expected: '(defun loadwise-eglot ()' },
  ];
  for (const editor of editors) {
    const file = path.join(config, editor.config);
    assert.match(setup(editor.name, servers[0]), /Configured/);
    const before = fs.readFileSync(file, 'utf8');
    assert.ok(before.includes(editor.expected), before);
    if (editor.name === 'nvim') {
      const filetypes = /filetypes = \{(.*?)\}/.exec(before)?.[1];
      for (const language of [
        'typescript',
        'ruby',
        'php',
        'kotlin',
        'c',
        'cpp',
        'sql',
        'prisma',
        'astro',
        'yaml',
        'dockerfile',
      ])
        assert.ok(filetypes?.includes("'" + language + "'"), filetypes);
      assert.match(before, /root_dir = function\(bufnr, on_dir\)/);
      assert.match(before, /if file == '' then return end/);
      assert.match(
        before,
        /^ +local root = vim\.fs\.root\(bufnr, \{ 'loadwise\.config\.json', 'loadwise\.config\.jsonc', .*'Gemfile'.*'\.git'.*\}\)/m,
      );
      assert.match(before, /on_dir\(root or vim\.fs\.dirname\(file\)\)/);
    }
    if (editor.name === 'helix') {
      assert.ok(before.includes('[language-server.astro-ls]'));
      for (const language of [
        'sql',
        'prisma',
        'astro',
        'yaml',
        'dockerfile',
        'html',
        'vue',
        'svelte',
        'python',
        'go',
        'java',
        'c-sharp',
        'rust',
        'ruby',
        'php',
        'kotlin',
        'c',
        'cpp',
      ])
        assert.ok(before.includes(`name = "${language}"\nlanguage-servers = [`));
      assert.ok(before.includes('["yaml-language-server", "ansible-language-server", "loadwise"]'));
    }
    assert.match(setup(editor.name, servers[0]), /Already configured/);
    assert.match(setup(editor.name, servers[1]), /Updated/);
    const updated = fs.readFileSync(file, 'utf8');
    assert.ok(updated.includes('server v2'));
    const custom = updated + '\nuser changes\n';
    fs.writeFileSync(file, custom);
    const instructions = setup(editor.name, servers[0]);
    assert.match(instructions, /manual merge/);
    assert.ok(instructions.includes('server v1'));
    assert.equal(fs.readFileSync(file, 'utf8'), custom);
  }
  const lisp = fs.readFileSync(path.join(config, 'loadwise/loadwise-eglot.el'), 'utf8');
  assert.match(lisp, /eglot-current-server/);
  assert.match(lisp, /let \(\(eglot-server-programs/);
});

test('native editor setup ignores relative config-home env values and preserves absolute paths with spaces', (context) => {
  const project = tempProject(context, {}, { prefix: 'loadwise-native-rel-' });
  const home = tempProject(context, {}, { prefix: 'loadwise-native-home-' });
  const spacedConfig = path.join(home, 'my config dir');
  function runNvimSetup(extraEnv: Record<string, string | undefined>) {
    return execFileSync(
      process.execPath,
      ['--input-type=module', '-e', configure, 'nvim', path.join(project, 'cli.js')],
      {
        cwd: project,
        env: { ...process.env, HOME: home, USERPROFILE: home, ...extraEnv },
        encoding: 'utf8',
        stdio: 'pipe',
        windowsHide: true,
      },
    );
  }
  const relativeOut = runNvimSetup({
    XDG_CONFIG_HOME: 'relative-editor-profile',
    LOCALAPPDATA: 'relative-local',
    NVIM_APPNAME: 'nvim-profile',
  });
  assert.match(relativeOut, /Configured/);
  assert.equal(fs.existsSync(path.join(project, 'relative-editor-profile')), false);
  assert.equal(fs.existsSync(path.join(project, 'relative-local')), false);

  const unsetOut = runNvimSetup({
    XDG_CONFIG_HOME: '',
    LOCALAPPDATA: '',
    NVIM_APPNAME: 'nvim-unset',
  });
  assert.match(unsetOut, /Configured/);
  assert.ok(unsetOut.includes('nvim-unset'));

  const spacedOut = runNvimSetup({
    XDG_CONFIG_HOME: spacedConfig,
    NVIM_APPNAME: 'nvim-spaced',
  });
  assert.match(spacedOut, /Configured/);
  assert.ok(fs.existsSync(path.join(spacedConfig, 'nvim-spaced', 'plugin', 'loadwise.lua')));
  for (const profile of ['../outside', '..\\outside', '.', '..']) {
    assert.throws(() => runNvimSetup({ XDG_CONFIG_HOME: spacedConfig, NVIM_APPNAME: profile }), /NVIM_APPNAME/);
  }
  assert.equal(fs.existsSync(path.join(home, 'outside')), false);
});
