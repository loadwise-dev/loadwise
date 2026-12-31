import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory, tempProject } from '../shared/temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function writeProduct(install: string, applicationName: string, vscodeVersion = '1.101.0'): void {
  const application = path.join(install, 'resources/app');
  fs.mkdirSync(application, { recursive: true });
  fs.writeFileSync(path.join(application, 'product.json'), JSON.stringify({ applicationName, vscodeVersion }));
}

function fakeEditor(root: string, product: 'code' | 'codium'): string {
  const directory = path.join(root, product);
  writeProduct(process.platform === 'win32' ? path.join(directory, 'deadbeef') : directory, product);
  const bin = path.join(directory, 'bin');
  fs.mkdirSync(bin, { recursive: true });
  if (process.platform === 'win32') {
    const executable = path.join(directory, product === 'code' ? 'Code.exe' : 'VSCodium.exe');
    fs.copyFileSync(process.execPath, executable, fs.constants.COPYFILE_FICLONE);
    const script = path.join(directory, 'deadbeef/resources/app/out/cli.js');
    fs.mkdirSync(path.dirname(script), { recursive: true });
    fs.writeFileSync(
      script,
      `const args = process.argv.slice(2);
require('node:fs').appendFileSync(process.env.EDITOR_TEST_LOG, ['${product}', ...args, ''].join('\\n'));
if (args[0] === '--version') console.log('x64');
if (args[0] === '--list-extensions') {
  console.log(process.env.EDITOR_TEST_EXTENSIONS ?? '');
  process.exitCode = Number(process.env.EDITOR_TEST_LIST_STATUS ?? 0);
}
if (args[0] === '--uninstall-extension') process.exitCode = Number(process.env.EDITOR_TEST_UNINSTALL_STATUS ?? 0);`,
    );
    fs.writeFileSync(
      path.join(bin, product + '.cmd'),
      `"%~dp0..\\${path.basename(executable)}" "%~dp0..\\deadbeef\\resources\\app\\out\\cli.js" %*`,
    );
  } else {
    fs.writeFileSync(
      path.join(bin, product),
      `#!/bin/sh
printf "%s\\n" ${product} "$@" >> "$EDITOR_TEST_LOG"
[ "$1" = --version ] && echo x64
[ "$1" = --list-extensions ] && { printf "%s\\n" "$EDITOR_TEST_EXTENSIONS"; exit "\${EDITOR_TEST_LIST_STATUS:-0}"; }
[ "$1" = --uninstall-extension ] && exit "\${EDITOR_TEST_UNINSTALL_STATUS:-0}"
exit 0
`,
      { mode: 0o755 },
    );
  }
  return bin;
}

function editorTestEnv(directories: readonly string[], log: string): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...process.env };
  for (const key of Object.keys(env)) {
    if (
      /^(?:path|VSCODE_.*|TERM_PROGRAM|__CFBundleIdentifier|NODE_OPTIONS|NVIM|VIM_TERMINAL|INSIDE_EMACS|TERMINAL_EMULATOR)$/i.test(
        key,
      )
    )
      delete env[key];
  }
  env.PATH = directories.join(path.delimiter);
  env.EDITOR_TEST_LOG = log;
  return env;
}

test('editor setup detects the terminal, requires a choice for two editors, and passes a local VSIX as one argument', (context) => {
  const root = tempDirectory(context, 'loadwise-editor-setup-');
  const workspace = tempDirectory(context, 'loadwise-editor-project-');
  const directories = [fakeEditor(root, 'code'), fakeEditor(root, 'codium')];
  fs.writeFileSync(path.join(directories[0], process.platform === 'win32' ? 'hx.exe' : 'hx'), '', { mode: 0o755 });
  const log = path.join(root, 'arguments.txt');
  const env = editorTestEnv(directories, log);
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [cli, 'editor', ...args], { env, encoding: 'utf8', cwd: workspace, windowsHide: true });
  const file = path.join(root, "demo & user's.vsix");
  fs.writeFileSync(file, '');
  assert.equal(run('setup', '--help').status, 0);
  const mixed = run('setup');
  assert.equal(mixed.status, 2, mixed.stderr);
  assert.match(mixed.stderr, /Choose one of the detected editors/);
  assert.match(mixed.stderr, /\bhelix\b/);
  assert.match(mixed.stderr, /\bcodium\b/);
  const ambiguous = run('setup', '--vsix', file);
  assert.equal(ambiguous.status, 2);
  assert.match(ambiguous.stderr, /Choose one of the detected editors/);
  assert.doesNotMatch(ambiguous.stderr, /\bhelix\b/);
  const unsafe = spawnSync(process.execPath, [cli, 'editor', 'setup', '--editor', 'code', '--vsix', file], {
    env,
    encoding: 'utf8',
    cwd: root,
    windowsHide: true,
  });
  assert.equal(unsafe.status, 2, unsafe.stderr);
  assert.match(unsafe.stderr, /project or dependency launcher/);
  assert.ok(!fs.existsSync(log));
  const explicit = run('setup', '--editor', 'code', '--vsix', file);
  assert.equal(explicit.status, 0, explicit.stderr);
  assert.deepEqual(fs.readFileSync(log, 'utf8').trimEnd().split('\n'), [
    'code',
    '--install-extension',
    file,
    'code',
    '--list-extensions',
  ]);
  fs.unlinkSync(log);
  env.VSCODE_GIT_ASKPASS_NODE = '/Applications/VSCodium.app/Contents/MacOS/Electron';
  const detected = run('setup', '--vsix', file);
  assert.equal(detected.status, 0, detected.stderr);
  assert.deepEqual(fs.readFileSync(log, 'utf8').trimEnd().split('\n'), [
    'codium',
    '--install-extension',
    file,
    'codium',
    '--list-extensions',
  ]);
  assert.equal(run('setup', '--editor', 'invalid', '--vsix', file).status, 2);
});

test('moving a global task to the project and installing the extension preserves the shared task', (context) => {
  const root = tempProject(context, {
    'global/node_modules/loadwise/dist/bin/loadwise.js': 'console.log("global")',
    'project/.vscode/tasks.json': '{"version":"2.0.0","tasks":[{"label":"Build"}]}',
    'install/loadwise/dist/bin/loadwise.js': 'console.log("local")',
    'install/loadwise/dist/lib/shared/formats/editor.js': '',
    'npm-cli.js': 'process.exitCode = 1;',
    'loadwise.vsix': '',
  });
  const project = path.join(root, 'project');
  const globalCli = path.join(root, 'global/node_modules/loadwise/dist/bin/loadwise.js');
  const tasksFile = path.join(project, '.vscode', 'tasks.json');
  const log = path.join(root, 'arguments.txt');
  const env = editorTestEnv([fakeEditor(root, 'code')], log);
  env.EDITOR_TEST_EXTENSIONS = 'loadwise.loadwise';
  env.npm_execpath = path.join(root, 'npm-cli.js');
  env.HOME = env.USERPROFILE = env.LOCALAPPDATA = env.XDG_DATA_HOME = path.join(root, 'home');
  const setup = (...args: string[]) =>
    spawnSync(process.execPath, [cli, 'editor', 'setup', '--editor', 'code', ...args], {
      env,
      cwd: project,
      encoding: 'utf8',
    });
  // A setup from a global install left a task that runs it: npm fails here, so setup writes its own CLI first.
  assert.equal(setup('--no-extension').status, 0);
  const written = fs.readFileSync(tasksFile, 'utf8');
  assert.ok(written.includes(JSON.stringify(cli)), written);
  const initial = written.replace(JSON.stringify(cli), JSON.stringify(globalCli));
  fs.writeFileSync(tasksFile, initial);
  const buildTask = { label: 'Build' };
  assert.deepEqual(
    JSON.parse(initial).tasks.find((task: { label: string }) => task.label === 'Build'),
    buildTask,
  );
  const localCli = './node_modules/loadwise/dist/bin/loadwise.js';
  fs.renameSync(path.join(root, 'install'), path.join(project, 'node_modules'));
  const migrated = setup('--no-extension');
  assert.equal(migrated.status, 0, migrated.stderr);
  const local = fs.readFileSync(tasksFile, 'utf8');
  assert.deepEqual(
    JSON.parse(local).tasks.find((task: { label: string }) => task.label === 'Build'),
    buildTask,
  );
  assert.equal(local, initial.replace(JSON.stringify(globalCli), JSON.stringify(localCli)));
  const vsix = path.join(root, 'loadwise.vsix');
  const installed = setup('--vsix', vsix);
  assert.equal(installed.status, 0, installed.stderr);
  assert.deepEqual(fs.readFileSync(log, 'utf8').trimEnd().split('\n'), [
    'code',
    '--install-extension',
    vsix,
    'code',
    '--list-extensions',
  ]);
  assert.equal(fs.readFileSync(tasksFile, 'utf8'), local);
});

test('editor setup keeps the old extension when a local VSIX installs only the legacy publisher package', (context) => {
  const root = tempDirectory(context, 'loadwise-editor-legacy-vsix-');
  const log = path.join(root, 'arguments.txt');
  const env = editorTestEnv([fakeEditor(root, 'code')], log);
  env.EDITOR_TEST_EXTENSIONS = 'other.editor\nIbrahimHafez1.loadwise';
  const file = path.join(root, 'legacy.vsix');
  fs.writeFileSync(file, '');

  const result = spawnSync(process.execPath, [cli, 'editor', 'setup', '--editor', 'code', '--vsix', file], {
    env,
    encoding: 'utf8',
    cwd: tempDirectory(context, 'loadwise-editor-project-'),
    windowsHide: true,
  });

  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(fs.readFileSync(log, 'utf8').trimEnd().split('\n'), [
    'code',
    '--install-extension',
    file,
    'code',
    '--list-extensions',
  ]);
});

test('editor setup removes the old IbrahimHafez1.loadwise extension and only warns when that fails', (context) => {
  const root = tempDirectory(context, 'loadwise-editor-legacy-');
  const workspace = tempDirectory(context, 'loadwise-editor-project-');
  const log = path.join(root, 'arguments.txt');
  const env = editorTestEnv([fakeEditor(root, 'code')], log);
  env.EDITOR_TEST_EXTENSIONS = 'other.editor\nIbrahimHafez1.loadwise\nloadwise.loadwise';
  const file = path.join(root, 'loadwise.vsix');
  fs.writeFileSync(file, '');
  const run = () =>
    spawnSync(process.execPath, [cli, 'editor', 'setup', '--editor', 'code', '--vsix', file], {
      env,
      encoding: 'utf8',
      cwd: workspace,
      windowsHide: true,
    });
  const removed = run();
  assert.equal(removed.status, 0, removed.stderr);
  assert.deepEqual(fs.readFileSync(log, 'utf8').trimEnd().split('\n').slice(3), [
    'code',
    '--list-extensions',
    'code',
    '--uninstall-extension',
    'IbrahimHafez1.loadwise',
  ]);
  assert.doesNotMatch(removed.stderr, /Could not remove/);
  fs.unlinkSync(log);
  env.EDITOR_TEST_UNINSTALL_STATUS = '1';
  const failed = run();
  assert.equal(failed.status, 0, failed.stderr);
  assert.match(failed.stderr, /Could not remove the old IbrahimHafez1\.loadwise extension.*Extensions view/);
  fs.unlinkSync(log);
  env.EDITOR_TEST_LIST_STATUS = '1';
  const failedListing = run();
  assert.equal(failedListing.status, 0, failedListing.stderr);
  assert.match(failedListing.stderr, /Could not verify the installed extensions/);
  assert.match(failedListing.stderr, /IbrahimHafez1\.loadwise.*only if loadwise\.loadwise is installed/);
  assert.doesNotMatch(fs.readFileSync(log, 'utf8'), /--uninstall-extension/);

  fs.unlinkSync(log);
  env.EDITOR_TEST_LIST_STATUS = '0';
  env.EDITOR_TEST_EXTENSIONS = '';
  const emptyListing = run();
  assert.equal(emptyListing.status, 0, emptyListing.stderr);
  assert.match(emptyListing.stderr, /Could not verify the installed extensions/);
  assert.doesNotMatch(fs.readFileSync(log, 'utf8'), /--uninstall-extension/);
});

test('windsurf setup finds the renamed Devin launcher, accepts devin as an alias and reports a missing editor as usage', (context) => {
  const root = tempDirectory(context, 'loadwise-editor-devin-');
  const workspace = tempDirectory(context, 'loadwise-editor-project-');
  writeProduct(root, 'devin-desktop');
  const bin = path.join(root, 'bin');
  fs.mkdirSync(bin, { recursive: true });
  const log = path.join(root, 'arguments.txt');
  if (process.platform === 'win32') {
    fs.copyFileSync(process.execPath, path.join(root, 'Devin.exe'), fs.constants.COPYFILE_FICLONE);
    const script = path.join(root, 'resources/app/out/cli.js');
    fs.mkdirSync(path.dirname(script), { recursive: true });
    fs.writeFileSync(
      script,
      "require('node:fs').appendFileSync(process.env.EDITOR_TEST_LOG,['devin', ...process.argv.slice(2), ''].join('\\n'))",
    );
    fs.writeFileSync(
      path.join(bin, 'devin-desktop.cmd'),
      '"%~dp0..\\Devin.exe" "%~dp0..\\resources\\app\\out\\cli.js" %*',
    );
  } else {
    fs.writeFileSync(path.join(bin, 'devin-desktop'), '#!/bin/sh\nprintf "%s\\n" devin "$@" >> "$EDITOR_TEST_LOG"\n', {
      mode: 0o755,
    });
  }
  const file = path.join(root, 'loadwise.vsix');
  fs.writeFileSync(file, '');
  const env: NodeJS.ProcessEnv = { ...process.env, EDITOR_TEST_LOG: log };
  for (const key of Object.keys(env)) if (/^(?:path|VSCODE_.*|TERM_PROGRAM)$/i.test(key)) delete env[key];
  env.PATH = bin;
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [cli, 'editor', 'setup', ...args], {
      env,
      encoding: 'utf8',
      cwd: workspace,
      windowsHide: true,
    });
  for (const editor of ['windsurf', 'devin']) {
    const result = run('--editor', editor, '--vsix', file);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(fs.readFileSync(log, 'utf8').trimEnd().split('\n'), [
      'devin',
      '--install-extension',
      file,
      'devin',
      '--list-extensions',
    ]);
    fs.unlinkSync(log);
  }
  env.PATH = path.join(root, 'empty');
  // Keep a real Devin install on this machine out of the lookup.
  for (const key of ['LOCALAPPDATA', 'ProgramFiles', 'ProgramFiles(x86)']) env[key] = path.join(root, 'none');
  const missing = run('--editor', 'devin', '--vsix', file);
  assert.equal(missing.status, 2);
  assert.match(missing.stderr, /devin-desktop or windsurf/);
  assert.match(missing.stderr, /add its bin directory to PATH/);
  assert.doesNotMatch(missing.stderr, /Unexpected Loadwise error|Install from VSIX/);
});

function fakeLauncher(root: string, command: string, executable: string): string {
  const bin = path.join(root, 'bin');
  fs.mkdirSync(bin, { recursive: true });
  if (process.platform === 'win32') {
    fs.copyFileSync(process.execPath, path.join(root, executable), fs.constants.COPYFILE_FICLONE);
    const script = path.join(root, 'resources/app/out/cli.js');
    fs.mkdirSync(path.dirname(script), { recursive: true });
    fs.writeFileSync(
      script,
      "require('node:fs').appendFileSync(process.env.EDITOR_TEST_LOG,[...process.argv.slice(2), ''].join('\\n'))",
    );
    fs.writeFileSync(
      path.join(bin, command + '.cmd'),
      `"%~dp0..\\${executable}" "%~dp0..\\resources\\app\\out\\cli.js" %*`,
    );
  } else {
    fs.writeFileSync(path.join(bin, command), '#!/bin/sh\nprintf "%s\\n" "$@" >> "$EDITOR_TEST_LOG"\n', {
      mode: 0o755,
    });
  }
  return bin;
}

test('trae setup finds the trae launcher from a fake install and installs a local VSIX', (context) => {
  const root = tempDirectory(context, 'loadwise-editor-host-');
  const log = path.join(root, 'arguments.txt');
  const env = editorTestEnv([fakeLauncher(root, 'trae', 'Trae.exe')], log);
  writeProduct(root, 'trae');
  const file = path.join(root, 'loadwise.vsix');
  fs.writeFileSync(file, '');
  const result = spawnSync(process.execPath, [cli, 'editor', 'setup', '--editor', 'trae', '--vsix', file], {
    env,
    encoding: 'utf8',
    cwd: tempDirectory(context, 'loadwise-editor-project-'),
    windowsHide: true,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(fs.readFileSync(log, 'utf8').trimEnd().split('\n'), [
    '--install-extension',
    file,
    '--list-extensions',
  ]);
});

test('the usage text and the --vsix error name every VS Code host', (context) => {
  const root = tempDirectory(context, 'loadwise-editor-names-');
  const env = editorTestEnv([], path.join(root, 'arguments.txt'));
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [cli, 'editor', ...args], { env, encoding: 'utf8', cwd: root, windowsHide: true });
  const names = ['code-insiders', 'trae', 'qoder', 'kiro', 'positron', 'grok-build'];
  const usage = run('--help').stdout;
  const rejected = run('setup', '--editor', 'nvim', '--vsix', path.join(root, 'x.vsix')).stderr;
  for (const name of names) assert.match(usage, new RegExp(`\\b${name}\\b`));
  for (const name of names.filter((product) => product !== 'grok-build'))
    assert.match(rejected, new RegExp(`\\b${name}\\b`));
});
