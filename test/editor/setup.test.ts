import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { editorReleaseTarget, runEditor } from '../../lib/editor/setup.js';
import {
  canonicalEditor,
  detectEditor,
  editorFromTerminal,
  editorLauncher,
  isProduct,
} from '../../lib/editor/editor-launcher.js';
import { downloadVsix, vsixFilename } from '../../lib/editor/release-vsix.js';
import { setupWorkspaceTask } from '../../lib/editor/workspace-task.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function writeProduct(install: string, applicationName: string, vscodeVersion = '1.101.0'): void {
  const application = path.join(install, 'resources/app');
  fs.mkdirSync(application, { recursive: true });
  fs.writeFileSync(path.join(application, 'product.json'), JSON.stringify({ applicationName, vscodeVersion }));
}

function fakeEditor(root: string, product: 'code' | 'codium', vscodeVersion?: string): string {
  const directory = path.join(root, product);
  writeProduct(process.platform === 'win32' ? path.join(directory, 'deadbeef') : directory, product, vscodeVersion);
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
  const tasksFile = setupWorkspaceTask(project, globalCli);
  const initial = fs.readFileSync(tasksFile, 'utf8');
  const buildTask = { label: 'Build' };
  assert.deepEqual(
    JSON.parse(initial).tasks.find((task: { label: string }) => task.label === 'Build'),
    buildTask,
  );
  assert.ok(initial.includes(JSON.stringify(globalCli)));
  const localCli = './node_modules/loadwise/dist/bin/loadwise.js';
  fs.renameSync(path.join(root, 'install'), path.join(project, 'node_modules'));
  const log = path.join(root, 'arguments.txt');
  const env = editorTestEnv([fakeEditor(root, 'code')], log);
  env.EDITOR_TEST_EXTENSIONS = 'loadwise.loadwise';
  env.npm_execpath = path.join(root, 'npm-cli.js');
  const setup = (...args: string[]) =>
    spawnSync(process.execPath, [cli, 'editor', 'setup', '--editor', 'code', ...args], {
      env,
      cwd: project,
      encoding: 'utf8',
    });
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

const vsCodeHosts = [
  { editor: 'trae', command: 'trae', executable: 'Trae.exe' },
  { editor: 'qoder', command: 'qoder', executable: 'Qoder.exe' },
  { editor: 'kiro', command: 'kiro', executable: 'Kiro.exe' },
  { editor: 'positron', command: 'positron', executable: 'Positron.exe' },
  { editor: 'code-insiders', command: 'code-insiders', executable: 'Code - Insiders.exe' },
  { editor: 'cursor', command: 'grok-build', executable: 'Cursor.exe' },
  { editor: 'grok-build', command: 'grok-build', executable: 'Cursor.exe' },
];

function fakeLauncher(root: string, command: string, executable: string, runnable = false): string {
  const bin = path.join(root, 'bin');
  fs.mkdirSync(bin, { recursive: true });
  if (process.platform === 'win32') {
    // Discovery only checks that the executable exists, so only the end-to-end run needs a real one.
    if (runnable) fs.copyFileSync(process.execPath, path.join(root, executable), fs.constants.COPYFILE_FICLONE);
    else fs.writeFileSync(path.join(root, executable), '');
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

for (const { editor, command, executable } of vsCodeHosts) {
  test(`${editor} launcher discovery finds the ${command} launcher in a fake install`, (context) => {
    const root = tempDirectory(context, 'loadwise-editor-discovery-');
    const bin = fakeLauncher(root, command, executable);
    const packages = path.join(root, 'node_modules');
    const dependencyBin = path.join(packages, '.bin');
    fs.renameSync(fakeLauncher(packages, command, executable), dependencyBin);
    const product = canonicalEditor(editor);
    assert.ok(isProduct(product));
    const originalPath = process.env.PATH;
    process.env.PATH = [dependencyBin, bin].join(path.delimiter);
    try {
      assert.deepEqual(editorLauncher(product), {
        product,
        executable: process.platform === 'win32' ? path.resolve(root, executable) : path.join(bin, command),
        args: process.platform === 'win32' ? [path.resolve(root, 'resources/app/out/cli.js')] : [],
      });
    } finally {
      process.env.PATH = originalPath;
    }
  });
}

test(
  'Qoder IDE uses its native Windows launcher without accepting VS Code or a redirected bridge',
  { skip: process.platform !== 'win32' },
  (context) => {
    const root = tempDirectory(context, 'loadwise-qoder-bridge-');
    const install = path.join(root, 'Programs', 'Qoder IDE');
    const bin = fakeLauncher(install, 'code', 'Qoder IDE.exe');
    const bridge = path.join(bin, 'qoder.cmd');
    const original = process.env;
    process.env = { LOCALAPPDATA: root };
    context.after(() => {
      process.env = original;
    });
    assert.throws(() => editorLauncher('qoder'), /Cannot find/);
    fs.writeFileSync(bridge, 'set "BRIDGE_NATIVE=%~dp0elsewhere\\code.cmd"\r\n');
    assert.throws(() => editorLauncher('qoder'), /Cannot find/);
    fs.writeFileSync(bridge, 'set "BRIDGE_NATIVE=%~dp0code.cmd"\r\n"%BRIDGE_NATIVE%" %*\r\n');
    assert.deepEqual(editorLauncher('qoder'), {
      product: 'qoder',
      executable: path.join(install, 'Qoder IDE.exe'),
      args: [path.join(install, 'resources/app/out/cli.js')],
    });
    fakeLauncher(install, 'code', 'Code.exe');
    assert.throws(() => editorLauncher('qoder'), /Cannot find/);
  },
);

// The executable-bit check cannot be satisfied on Windows file systems, so this runs on POSIX hosts only.
test(
  'on macOS the Insiders bundle launcher is `code`, which stable VS Code on PATH does not satisfy',
  {
    skip: process.platform === 'win32',
  },
  (context) => {
    const root = tempDirectory(context, 'loadwise-editor-insiders-bundle-');
    const writeExecutable = (directory: string, name: string) => {
      fs.mkdirSync(directory, { recursive: true });
      fs.writeFileSync(path.join(directory, name), '#!/bin/sh\n', { mode: 0o755 });
      return path.join(directory, name);
    };
    const stableBin = path.join(root, 'stable-bin');
    writeExecutable(stableBin, 'code');
    const bundleBin = path.join(root, 'Applications/Visual Studio Code - Insiders.app/Contents/Resources/app/bin');
    writeExecutable(bundleBin, 'code');
    const originals = { platform: process.platform, path: process.env.PATH, home: process.env.HOME };
    Object.defineProperty(process, 'platform', { value: 'darwin' });
    process.env.PATH = stableBin;
    process.env.HOME = root;
    try {
      // A machine with Insiders in /Applications finds that bundle first, so only the bundle path shape is asserted.
      assert.match(
        editorLauncher('code-insiders').executable,
        /Visual Studio Code - Insiders\.app\/Contents\/Resources\/app\/bin\/code$/,
      );
    } finally {
      Object.defineProperty(process, 'platform', { value: originals.platform });
      process.env.PATH = originals.path;
      process.env.HOME = originals.home;
    }
  },
);

{
  const { editor, command, executable } = vsCodeHosts[0];
  test(`${editor} setup finds the ${command} launcher from a fake install and installs a local VSIX`, (context) => {
    const root = tempDirectory(context, 'loadwise-editor-host-');
    const log = path.join(root, 'arguments.txt');
    const env = editorTestEnv([fakeLauncher(root, command, executable, true)], log);
    writeProduct(root, command);
    const file = path.join(root, 'loadwise.vsix');
    fs.writeFileSync(file, '');
    const result = spawnSync(process.execPath, [cli, 'editor', 'setup', '--editor', editor, '--vsix', file], {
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
}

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

test('terminal detection recognizes the new hosts and tests Insiders before stable VS Code', () => {
  const detect = (evidence: string) =>
    editorFromTerminal({ VSCODE_GIT_ASKPASS_NODE: evidence, TERM_PROGRAM: 'vscode' });
  assert.equal(
    detect('C:\\Users\\me\\AppData\\Local\\Programs\\Microsoft VS Code Insiders\\Code - Insiders.exe'),
    'code-insiders',
  );
  assert.equal(detect('/Applications/Visual Studio Code - Insiders.app/Contents/MacOS/Electron'), 'code-insiders');
  assert.equal(detect('C:\\Users\\me\\AppData\\Local\\Programs\\Microsoft VS Code\\Code.exe'), 'code');
  assert.equal(detect('C:\\Users\\me\\AppData\\Local\\Programs\\Trae\\Trae.exe'), 'trae');
  assert.equal(detect('/Applications/Qoder.app/Contents/MacOS/Electron'), 'qoder');
  assert.equal(detect('C:\\Users\\me\\AppData\\Local\\Programs\\Kiro\\Kiro.exe'), 'kiro');
  assert.equal(detect('C:\\Program Files\\Positron\\Positron.exe'), 'positron');
  assert.equal(detect('/Applications/Cursor.app/Contents/MacOS/Cursor'), 'cursor');
  assert.equal(detect('/Applications/Trae.app/Contents/MacOS/Electron'), 'trae');
  assert.equal(detect('com.trae.app'), 'trae');
  assert.equal(detect('com.qoder.ide'), 'qoder');
  assert.equal(detect('C:\\Users\\me\\AppData\\Local\\Programs\\Qoder\\Qoder.exe'), 'qoder');
  assert.equal(detect('C:\\Users\\me\\AppData\\Local\\Programs\\Qoder IDE\\Qoder IDE.exe'), 'qoder');
});

test('a home folder named after a product does not hide stable VS Code', () => {
  const stableCode = 'AppData\\Local\\Programs\\Microsoft VS Code\\Code.exe';
  for (const user of [
    'Trae',
    'Qoder',
    'Kiro',
    'Positron',
    'Cursor',
    'grok-build',
    'code-insiders',
    'Windsurf',
    'VSCodium',
  ])
    assert.equal(
      editorFromTerminal({ VSCODE_GIT_ASKPASS_NODE: `C:\\Users\\${user}\\${stableCode}`, TERM_PROGRAM: 'vscode' }),
      'code',
      user,
    );
});

test('generic terminal executables and askpass scripts ignore product names in parent folders', () => {
  assert.equal(
    editorFromTerminal({
      VSCODE_GIT_ASKPASS_NODE: '/Users/Cursor/Applications/Visual Studio Code.app/Contents/MacOS/Electron',
    }),
    'code',
  );
  assert.equal(
    editorFromTerminal({
      VSCODE_GIT_ASKPASS_MAIN:
        'C:\\Users\\grok-build\\Programs\\Microsoft VS Code\\fd90a6deb0\\resources\\app\\extensions\\git\\dist\\askpass-main.js',
    }),
    'code',
  );
  assert.equal(
    editorFromTerminal({
      VSCODE_GIT_ASKPASS_NODE: '/Users/Cursor/bin/node',
      __CFBundleIdentifier: 'com.microsoft.VSCodeInsiders',
    }),
    'code-insiders',
  );
  assert.equal(editorFromTerminal({ TERM_PROGRAM: '/Users/Windsurf/bin/node' }), undefined);
  assert.equal(editorFromTerminal({ VSCODE_GIT_ASKPASS_NODE: '/usr/share/codium/codium' }), 'codium');
  for (const product of ['trae', 'qoder', 'kiro', 'positron']) {
    assert.equal(
      editorFromTerminal({ TERM_PROGRAM: 'vscode', VSCODE_GIT_ASKPASS_NODE: `/opt/${product}/${product}` }),
      product,
    );
  }
  assert.equal(
    editorFromTerminal({
      VSCODE_GIT_ASKPASS_MAIN: 'C:\\Programs\\Devin\\resources\\app\\extensions\\git\\dist\\askpass-main.js',
    }),
    'windsurf',
  );
  assert.equal(
    editorFromTerminal({ VSCODE_GIT_ASKPASS_MAIN: '/opt/Cursor/resources/app/extensions/git/dist/askpass-main.js' }),
    'cursor',
  );
});

for (const command of ['studio64', 'webstorm64', 'rustrover64', 'studio']) {
  test(`a lone ${command} launcher selects the JetBrains integration`, async (context) => {
    const root = tempDirectory(context, 'loadwise-jetbrains-discovery-');
    const program = path.join(root, command + (process.platform === 'win32' ? '.exe' : ''));
    fs.writeFileSync(program, '', { mode: 0o755 });
    const environment = process.env;
    process.env = { PATH: root };
    context.after(() => {
      process.env = environment;
    });
    const stat = fs.statSync;
    context.mock.method(fs, 'statSync', (file: string) => (file === program ? stat(file) : undefined));
    assert.equal(await detectEditor(false), 'jetbrains');
  });
}

test('a single native executable in a plain terminal selects that integration', async (context) => {
  const root = tempDirectory(context, 'loadwise-native-discovery-');
  const program = path.join(root, process.platform === 'win32' ? 'nvim.exe' : 'nvim');
  fs.writeFileSync(program, '', { mode: 0o755 });
  const environment = process.env;
  const isolatedEnv: NodeJS.ProcessEnv = { PATH: root };
  process.env = isolatedEnv;
  context.after(() => {
    process.env = environment;
  });
  // Exclude real editors in /Applications and other machine-wide install folders.
  const stat = fs.statSync;
  context.mock.method(fs, 'statSync', (file: string) => (file === program ? stat(file) : undefined));
  assert.equal(await detectEditor(false), 'nvim');
  await assert.rejects(detectEditor(true), /full --editor list/);
});

test('an inaccessible launcher cannot hide a usable PATH entry or create an ambiguous editor choice', async (context) => {
  const root = tempDirectory(context, 'loadwise-editor-access-');
  const denied = path.join(root, 'denied');
  const allowed = path.join(root, 'allowed');
  const blockedBin = fakeLauncher(denied, 'trae', 'Trae.exe');
  const workingBin = fakeLauncher(allowed, 'trae', 'Trae.exe');
  fs.writeFileSync(path.join(blockedBin, process.platform === 'win32' ? 'nvim.exe' : 'nvim'), '', { mode: 0o755 });
  const original = process.env;
  process.env = { PATH: [blockedBin, workingBin].join(path.delimiter) };
  context.after(() => {
    process.env = original;
  });
  const stat = fs.statSync;
  context.mock.method(fs, 'statSync', (file: string) =>
    file.startsWith(root) ? stat(file, { throwIfNoEntry: false }) : undefined,
  );
  const modes = new Set<number>();
  context.mock.method(fs, 'accessSync', (file: string, mode: number) => {
    modes.add(mode);
    if (file.startsWith(denied)) throw new Error('access denied');
  });
  assert.equal(await detectEditor(false), 'trae');
  assert.ok(editorLauncher('trae').executable.startsWith(allowed));
  assert.deepEqual([...modes], [process.platform === 'win32' ? fs.constants.R_OK : fs.constants.X_OK]);
});

test('discovery skips unresolvable files and locked Windows launchers on PATH', (context) => {
  const root = tempDirectory(context, 'loadwise-editor-probes-');
  const broken = fakeLauncher(path.join(root, 'broken'), 'trae', 'Trae.exe');
  const locked = fakeLauncher(path.join(root, 'locked'), 'trae', 'Trae.exe');
  const usable = fakeLauncher(path.join(root, 'usable'), 'trae', 'Trae.exe');
  const original = process.env;
  process.env = { PATH: [broken, ...(process.platform === 'win32' ? [locked] : []), usable].join(path.delimiter) };
  context.after(() => {
    process.env = original;
  });
  const realpath = fs.realpathSync.native;
  context.mock.method(fs.realpathSync, 'native', (file: string) => {
    if (file.startsWith(broken)) throw Object.assign(new Error('link loop'), { code: 'ELOOP' });
    return realpath(file);
  });
  const read = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (file: string, encoding: BufferEncoding) => {
    if (file.startsWith(locked)) throw Object.assign(new Error('access denied'), { code: 'EACCES' });
    return read(file, encoding);
  });
  assert.ok(editorLauncher('trae').executable.startsWith(path.dirname(usable)));
});

test('setup skips the release download for an older host but lets it evaluate an explicit local VSIX', async (context) => {
  const root = tempDirectory(context, 'loadwise-editor-older-');
  const log = path.join(root, 'arguments.txt');
  const original = process.env;
  process.env = editorTestEnv([fakeEditor(root, 'code', '1.100.0')], log);
  context.after(() => {
    process.env = original;
  });
  const download = context.mock.method(globalThis, 'fetch', () => {
    throw new Error('unexpected release request');
  });
  await assert.rejects(runEditor(['setup', '--editor', 'code']), /Update the editor.*--no-extension --editor code/);
  assert.equal(download.mock.callCount(), 0);
  assert.equal(fs.existsSync(log), false);

  const vsix = path.join(root, 'older.vsix');
  fs.writeFileSync(vsix, '');
  process.env.EDITOR_TEST_EXTENSIONS = 'loadwise.loadwise';
  assert.equal(await runEditor(['setup', '--editor', 'code', '--vsix', vsix]), 0);
  assert.match(fs.readFileSync(log, 'utf8'), /--install-extension/);
});

test('a nonempty VSIX staging folder does not mask the download error', async (context) => {
  const root = tempDirectory(context, 'loadwise-editor-cleanup-');
  const original = process.env;
  process.env = editorTestEnv([fakeEditor(root, 'code')], path.join(root, 'arguments.txt'));
  context.after(() => {
    process.env = original;
  });
  context.mock.method(os, 'tmpdir', () => root);
  const warning = context.mock.method(console, 'warn', () => {});
  context.mock.method(globalThis, 'fetch', () => {
    const stage = fs.readdirSync(root).find((name) => name.startsWith('loadwise-editor-'));
    assert.ok(stage);
    fs.writeFileSync(path.join(root, stage, 'unexpected.txt'), '');
    throw new Error('metadata request failed');
  });
  await assert.rejects(runEditor(['setup', '--editor', 'code']), /metadata request failed/);
  assert.equal(warning.mock.callCount(), 1);
});

test('setup downloads exactly the matching official asset and verifies its release digest', async (context) => {
  const root = tempDirectory(context, 'loadwise-editor-release-');
  const version = '1.2.3';
  const bytes = Buffer.from('test VSIX archive');
  const target = process.platform + (process.arch === 'arm64' ? '-x64' : '-arm64');
  const name = vsixFilename(version, target);
  const tag = 'v' + version;
  const metadataUrl = 'https://api.github.com/repos/loadwise-dev/loadwise/releases/tags/' + tag;
  const downloadUrl = `https://github.com/loadwise-dev/loadwise/releases/download/${tag}/${name}`;
  const digest = 'sha256:' + createHash('sha256').update(bytes).digest('hex');
  const asset = { name, size: bytes.length, digest };
  const metadata = { tag_name: tag, assets: [asset] };
  const requests: string[] = [];
  const request: typeof fetch = async (input) => {
    const url = String(input);
    requests.push(url);
    if (url === metadataUrl) return Response.json(metadata);
    assert.equal(url, downloadUrl);
    return new Response(
      new ReadableStream({
        start(stream) {
          stream.enqueue(bytes.subarray(0, 4));
          stream.enqueue(bytes.subarray(4));
          stream.close();
        },
      }),
    );
  };
  const output = path.join(root, 'verified.vsix');
  await downloadVsix(output, version, target, request);
  assert.deepEqual(requests, [metadataUrl, downloadUrl]);
  assert.deepEqual(fs.readFileSync(output), bytes);
  asset.digest = 'sha256:' + '1'.repeat(64);
  const mismatch = path.join(root, 'mismatch.vsix');
  await assert.rejects(downloadVsix(mismatch, version, target, request), /integrity check failed/);
  assert.equal(fs.existsSync(mismatch), false);
  await assert.rejects(downloadVsix(output, version, target, request), { code: 'EEXIST' });
  assert.deepEqual(fs.readFileSync(output), bytes);
  asset.digest = '';
  const before = requests.length;
  await assert.rejects(downloadVsix(path.join(root, 'missing.vsix'), version, target, request), /valid SHA-256 digest/);
  assert.equal(requests.length, before + 1);
  await assert.rejects(
    downloadVsix(output, version, target, async () => new Response(null, { status: 404 })),
    new RegExp('HTTP 404.*publication.*releases/tag/' + tag.replaceAll('.', '\\.')),
  );
  assert.deepEqual(fs.readFileSync(output), bytes);
});

test('VSIX metadata failures explain pending releases, missing assets and rate limits without writing files', async (context) => {
  const root = tempDirectory(context, 'loadwise-editor-metadata-');
  const destination = path.join(root, 'pending.vsix');
  const version = '0.7.0';
  const target = 'linux-arm64';
  const reloadPage = /https:\/\/github\.com\/loadwise-dev\/loadwise\/releases\/tag\/v0\.7\.0/;
  const cases: { response: Response; expected: RegExp; releasePage: boolean }[] = [
    { response: new Response(null, { status: 404 }), expected: /v0\.7\.0.*after publication/, releasePage: true },
    {
      response: Response.json({ tag_name: 'v0.7.0', assets: [] }),
      expected: /v0\.7\.0.*loadwise-0\.7\.0-linux-arm64\.vsix.*report/,
      releasePage: true,
    },
    {
      response: new Response(null, { status: 403, headers: { 'x-ratelimit-remaining': '0' } }),
      expected: /rate limit.*retry/i,
      releasePage: true,
    },
    {
      response: new Response(null, { status: 429, headers: { 'retry-after': '120' } }),
      expected: /rate limit.*120 seconds/i,
      releasePage: true,
    },
    {
      response: new Response(null, { status: 429, headers: { 'retry-after': 'Wed, 02 Dec 2026 16:00:00 GMT' } }),
      expected: /rate limit.*after Wed, 02 Dec 2026 16:00:00 GMT/i,
      releasePage: true,
    },
    {
      response: new Response(null, {
        status: 403,
        headers: { 'x-ratelimit-remaining': '0', 'x-ratelimit-reset': '1796227200' },
      }),
      expected: /rate limit.*after Wed, 02 Dec 2026 16:00:00 GMT/i,
      releasePage: true,
    },
    {
      response: new Response(null, { status: 403 }),
      expected: /HTTP 403.*--vsix/,
      releasePage: false,
    },
    {
      response: Response.json({ tag_name: 'v0.6.0', assets: [{ name: vsixFilename(version, target) }] }),
      expected: /v0\.7\.0.*loadwise-0\.7\.0-linux-arm64\.vsix/,
      releasePage: true,
    },
  ];
  for (const { response, expected, releasePage } of cases) {
    let requests = 0;
    await assert.rejects(
      downloadVsix(destination, version, target, async () => {
        requests++;
        return response;
      }),
      (error: unknown) => {
        assert.ok(error instanceof Error);
        assert.match(error.message, expected);
        assert.equal(reloadPage.test(error.message), releasePage);
        return true;
      },
    );
    assert.equal(requests, 1);
    assert.equal(fs.existsSync(destination), false);
  }
});

test('VSIX asset failures distinguish rate limits from ordinary download errors', async (context) => {
  const root = tempDirectory(context, 'loadwise-editor-asset-rate-limit-');
  const destination = path.join(root, 'asset.vsix');
  const version = '0.7.0';
  const target = 'linux-arm64';
  const name = vsixFilename(version, target);
  const releasePage = /https:\/\/github\.com\/loadwise-dev\/loadwise\/releases\/tag\/v0\.7\.0/;
  const metadata = { tag_name: 'v0.7.0', assets: [{ name, size: 1, digest: 'sha256:' + '0'.repeat(64) }] };
  const cases = [
    {
      response: new Response(null, { status: 429, headers: { 'retry-after': '30' } }),
      expected: /rate limit.*loadwise-0\.7\.0-linux-arm64\.vsix.*30 seconds/i,
      rateLimited: true,
    },
    {
      response: new Response(null, { status: 403, headers: { 'x-ratelimit-remaining': '0' } }),
      expected: /rate limit.*loadwise-0\.7\.0-linux-arm64\.vsix.*retry/i,
      rateLimited: true,
    },
    {
      response: new Response(null, { status: 403 }),
      expected: /Cannot download loadwise-0\.7\.0-linux-arm64\.vsix \(GitHub HTTP 403\)/,
      rateLimited: false,
    },
  ];
  for (const { response, expected, rateLimited } of cases) {
    let requests = 0;
    await assert.rejects(
      downloadVsix(destination, version, target, async () => {
        return ++requests === 1 ? Response.json(metadata) : response;
      }),
      (error: unknown) => {
        assert.ok(error instanceof Error);
        assert.match(error.message, expected);
        assert.equal(releasePage.test(error.message), rateLimited);
        return true;
      },
    );
    assert.equal(requests, 2);
    assert.equal(fs.existsSync(destination), false);
  }
});

test('automatic setup targets the editor architecture and requires an explicit VSIX when a fork omits it', (context) => {
  const root = tempDirectory(context, 'loadwise-editor-version-');
  const script = path.join(root, 'version.cjs');
  const launcher = { product: 'code' as const, executable: process.execPath, args: [script] };
  const editorArch = process.arch === 'arm64' ? 'x64' : 'arm64';
  fs.writeFileSync(
    script,
    `if(process.argv[2] !== '--version') process.exit(1);console.log('1.99.0\\ncommit\\n${editorArch}');`,
  );
  assert.equal(editorReleaseTarget(launcher), process.platform + '-' + editorArch);
  fs.writeFileSync(script, "console.log('1.99.0');");
  assert.throws(() => editorReleaseTarget(launcher), /--vsix <file> with a package matching your editor/);
});
