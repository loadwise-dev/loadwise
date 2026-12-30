import assert from 'node:assert/strict';
import { execFile, spawnSync } from 'node:child_process';
import { EventEmitter, once } from 'node:events';
import { promisify } from 'node:util';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { setTimeout as delay } from 'node:timers/promises';
import { pathToFileURL } from 'node:url';
import * as ts from 'typescript';
import { hasWorkspaceTask, setupWorkspaceTask } from '../../lib/editor/workspace-task.js';
import { retryEditorWrite } from '../../lib/editor/retry-editor-write.js';
import { editorSetupHint } from '../../lib/editor/check-setup-hint.js';
import { handleLauncherRequest } from '../../lib/shared/system/launcher-request.js';
import { listenForEditorRefresh } from '../../lib/shared/agent/editor-signal.js';
import { signalDirectory } from '../../lib/shared/agent/notify-editor.js';
import { temporarySibling } from '../../lib/shared/system/atomic-write.js';
import { packageManifest, packageRoot } from '../../lib/shared/package-root.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';
import { removeEditorSignalFolder } from '../shared/editor-signal-cleanup.js';
import { installEditorServerFixture } from './setup-server-fixture.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('task setup yields to another writer before reclaiming the task file', async (context) => {
  const directory = tempDirectory(context, 'loadwise-editor-claim-');
  const folder = path.join(directory, '.vscode');
  fs.mkdirSync(folder);
  const claim = path.join(folder, '.loadwise-tasks.reversal-active.lock');
  fs.writeFileSync(claim, 'busy');
  const release = setTimeout(() => fs.unlinkSync(claim), 0);
  context.after(() => clearTimeout(release));
  const file = await retryEditorWrite(() => setupWorkspaceTask(directory));
  assert.equal(file, path.join(folder, 'tasks.json'));
  assert.ok(hasWorkspaceTask(directory));
});

test('interactive editor hints guide setup and starting an inactive task', async (context) => {
  const directory = tempDirectory(context, 'loadwise-editor-hint-');
  const code = { TERM_PROGRAM: 'vscode' };
  const hint = (env: NodeJS.ProcessEnv) => editorSetupHint(directory, env);
  assert.match((await hint(code)) ?? '', /editor setup \(or add --no-extension for Problems only\)$/);
  assert.match((await hint({ NVIM: 'running' })) ?? '', /--no-extension --editor nvim$/);
  assert.match((await hint({ TERMINAL_EMULATOR: 'JetBrains-JediTerm' })) ?? '', /--editor jetbrains$/);
  assert.match((await hint({})) ?? '', /editor setup --help$/);
  setupWorkspaceTask(directory);
  assert.match((await hint(code)) ?? '', /automatic tasks.*Loadwise: watch/);
});

// Setup prepares the per-user server with npm.
function perUserFixture(directory: string, npmSucceeds: boolean) {
  const npmCli = path.join(directory, 'npm-cli.js');
  fs.writeFileSync(npmCli, npmSucceeds ? installEditorServerFixture : 'process.exitCode = 1;');
  const home = path.join(directory, 'home');
  const data = process.platform === 'darwin' ? path.join(home, 'Library', 'Application Support') : home;
  const servers = path.join(data, 'loadwise', 'editor', 'servers');
  const server = path.join(
    servers,
    [packageManifest.version, process.platform, process.arch].join('-'),
    'node_modules',
    'loadwise',
    'dist',
    'bin',
    'loadwise.js',
  );
  const env = {
    ...process.env,
    LOADWISE_AGENT: '0',
    HOME: home,
    USERPROFILE: home,
    LOCALAPPDATA: home,
    XDG_DATA_HOME: home,
    npm_execpath: npmCli,
  };
  return { env, server, servers };
}

test('extension-free setup without a workspace installation runs the per-user server', (context) => {
  const scratch = tempDirectory(context, 'loadwise task user ');
  const directory = path.join(scratch, 'project');
  fs.mkdirSync(directory);
  const { env, server } = perUserFixture(scratch, true);
  const setup = () =>
    spawnSync(process.execPath, [cli, 'editor', 'setup', '--no-extension', '--editor', 'codium'], {
      cwd: directory,
      encoding: 'utf8',
      env,
    });
  const first = setup();
  assert.equal(first.status, 0, first.stderr);
  assert.match(first.stdout, /Loadwise server installed for your user/);
  const file = path.join(directory, '.vscode', 'tasks.json');
  const source = fs.readFileSync(file, 'utf8');
  const config = JSON.parse(source);
  assert.equal(config.version, '2.0.0');
  assert.equal(config.tasks[0].command, 'node');
  assert.deepEqual(config.tasks[0].args, [server, 'check', '--watch', '--format', 'editor']);
  assert.equal(config.tasks[0].options.cwd, '${workspaceFolder}');
  assert.equal(config.tasks[0].runOptions.runOn, 'folderOpen');
  assert.equal(config.tasks[0].presentation.revealProblems, 'always');
  assert.equal(config.tasks[0].isBackground, true);
  assert.equal(setup().status, 0);
  assert.equal(fs.readFileSync(file, 'utf8'), source);
});

test('extension-free setup uses a hoisted project CLI without installing a per-user server', (context) => {
  const scratch = tempProject(context, {
    'node_modules/loadwise/dist/bin/loadwise.js': '',
    'node_modules/loadwise/dist/lib/shared/formats/editor.js': '',
    'project/.git/config': '',
  });
  const { env, server } = perUserFixture(scratch, true);
  const setup = spawnSync(process.execPath, [cli, 'editor', 'setup', '--no-extension', '--editor', 'codium'], {
    cwd: path.join(scratch, 'project'),
    encoding: 'utf8',
    env,
  });
  assert.equal(setup.status, 0, setup.stderr);
  assert.match(setup.stdout, /local Loadwise CLI/);
  const file = path.join(scratch, 'project', '.vscode', 'tasks.json');
  const task = JSON.parse(fs.readFileSync(file, 'utf8')).tasks[0];
  const hoisted = path.join(scratch, 'node_modules/loadwise/dist/bin/loadwise.js');
  assert.deepEqual(task.args, [hoisted, 'check', '--watch', '--format', 'editor']);
  assert.equal(fs.existsSync(server), false);
});

test('extension-free setup warns and uses the running CLI when the per-user server cannot be installed', (context) => {
  const scratch = tempDirectory(context, 'loadwise task fallback ');
  const directory = path.join(scratch, 'project');
  fs.mkdirSync(directory);
  const { env, server } = perUserFixture(scratch, false);
  const setup = spawnSync(process.execPath, [cli, 'editor', 'setup', '--no-extension', '--editor', 'codium'], {
    cwd: directory,
    encoding: 'utf8',
    env,
  });
  assert.equal(setup.status, 0, setup.stderr);
  assert.ok(setup.stderr.includes(server), setup.stderr);
  assert.match(setup.stderr, /npm i -D loadwise/);
  assert.match(setup.stderr, /CLI that ran this setup/);
  assert.doesNotMatch(setup.stdout, /local Loadwise CLI|Loadwise server installed for your user/);
  const config = JSON.parse(fs.readFileSync(path.join(directory, '.vscode', 'tasks.json'), 'utf8'));
  assert.deepEqual(config.tasks[0].args, [cli, 'check', '--watch', '--format', 'editor']);
});

test('extension-free setup falls back after a stalled npm install and cleans the staging folder', (context) => {
  const scratch = tempDirectory(context, 'loadwise task timeout ');
  const directory = path.join(scratch, 'project');
  fs.mkdirSync(directory);
  const { env, server, servers } = perUserFixture(scratch, true);
  const preload = path.join(scratch, 'short-timeout.mjs');
  const installMarker = path.join(scratch, 'install-attempted');
  // Only stall a timed install. Otherwise the stand-in succeeds and the assertion fails.
  fs.writeFileSync(
    preload,
    `
    import childProcess from 'node:child_process';
    import { appendFileSync, writeFileSync } from 'node:fs';
    import { syncBuiltinESMExports } from 'node:module';
    const execute = childProcess.execFile;
    childProcess.execFile = (command, args, options, callback) => {
      if (args.includes('--install-links') && options.timeout > 0 && options.killSignal === 'SIGKILL') {
        // Keep npm alive on its stdin pipe even if the parent is slow to run the timeout.
        appendFileSync(${JSON.stringify(env.npm_execpath)}, '\\nprocess.stdin.resume();');
        writeFileSync(${JSON.stringify(installMarker)}, String(options.timeout));
        return execute(command, args, { ...options, timeout: 1 }, callback);
      }
      return execute(command, args, options, callback);
    };
    syncBuiltinESMExports();
  `,
  );
  const setup = spawnSync(
    process.execPath,
    ['--import', pathToFileURL(preload).href, cli, 'editor', 'setup', '--no-extension', '--editor', 'codium'],
    {
      cwd: directory,
      encoding: 'utf8',
      env,
      timeout: 30_000,
    },
  );
  assert.equal(setup.status, 0, setup.stderr);
  assert.ok(fs.existsSync(installMarker), 'expected to intercept a timed npm install');
  assert.match(setup.stderr, /CLI that ran this setup/);
  const config = JSON.parse(fs.readFileSync(path.join(directory, '.vscode', 'tasks.json'), 'utf8'));
  assert.equal(config.tasks[0].args[0], cli);
  assert.equal(fs.existsSync(server), false);
  assert.deepEqual(fs.readdirSync(servers), []);
});

for (const succeeds of [false, true]) {
  test(`a ${succeeds ? 'successful' : 'failed'} install preserves a server-backed task published by another setup`, (context) => {
    const scratch = tempDirectory(context, 'loadwise-task-race-');
    const { env, server } = perUserFixture(scratch, succeeds);
    const other = succeeds ? server.replace(packageManifest.version + '-', '999.0.0-') : server;
    const directory = path.join(scratch, 'project');
    fs.mkdirSync(directory);
    const file = setupWorkspaceTask(directory);
    const published = fs.readFileSync(file, 'utf8').replace(JSON.stringify(cli), JSON.stringify(other));
    fs.appendFileSync(
      env.npm_execpath,
      `
const publisher = require('node:fs');
publisher.mkdirSync(${JSON.stringify(path.dirname(other))}, { recursive: true });
publisher.writeFileSync(${JSON.stringify(other)}, '');
publisher.writeFileSync(${JSON.stringify(file)}, ${JSON.stringify(published)});`,
    );
    const run = () =>
      spawnSync(process.execPath, [cli, 'editor', 'setup', '--no-extension', '--editor', 'codium'], {
        cwd: directory,
        encoding: 'utf8',
        env,
      });
    const setup = run();
    assert.equal(setup.status, 0, setup.stderr);
    assert.equal(fs.readFileSync(file, 'utf8'), published);
    assert.ok(setup.stdout.includes(other), setup.stdout);
    assert.doesNotMatch(setup.stderr, /CLI that ran this setup/);
    if (succeeds) {
      fs.unlinkSync(server);
      fs.appendFileSync(env.npm_execpath, '\nthrow new Error("unexpected reinstall");');
      const repeated = run();
      assert.equal(repeated.status, 0, repeated.stderr);
      assert.doesNotMatch(repeated.stderr, /could not install/);
      assert.equal(fs.readFileSync(file, 'utf8'), published);
    }
  });
}

test('a failed server upgrade keeps the previous task runnable until a successful retry', (context) => {
  const root = tempDirectory(context, 'loadwise-server-upgrade-');
  const { env, server, servers } = perUserFixture(root, false);
  const previous = server.replace(packageManifest.version + '-', '0.0.1-');
  fs.mkdirSync(path.dirname(previous), { recursive: true });
  fs.writeFileSync(previous, 'console.log("previous server")');
  const file = setupWorkspaceTask(root, previous);
  const original = fs.readFileSync(file, 'utf8');
  const setup = () =>
    spawnSync(process.execPath, [cli, 'editor', 'setup', '--no-extension', '--editor', 'codium'], {
      cwd: root,
      encoding: 'utf8',
      env,
    });
  const failed = setup();
  assert.equal(failed.status, 0, failed.stderr);
  assert.match(failed.stderr, /could not install the Loadwise server/);
  assert.ok(failed.stdout.includes(previous), failed.stdout);
  assert.equal(fs.readFileSync(file, 'utf8'), original);
  assert.equal(fs.readdirSync(servers).length, 1);
  const task = JSON.parse(original).tasks[0];
  const run = spawnSync(process.execPath, task.args, { cwd: root, encoding: 'utf8', env });
  assert.equal(run.status, 0, run.stderr);
  assert.match(run.stdout, /previous server/);

  perUserFixture(root, true);
  const retry = setup();
  assert.equal(retry.status, 0, retry.stderr);
  assert.ok(retry.stdout.includes(server), retry.stdout);
  assert.equal(fs.readFileSync(file, 'utf8'), original.replace(JSON.stringify(previous), JSON.stringify(server)));
  assert.ok(fs.existsSync(server));
  assert.ok(fs.existsSync(previous));
});

test('inactive server tasks remain recognizable across upgrades until explicit project migration', async (context) => {
  const directory = tempDirectory(context, 'loadwise-task-upgrade-');
  const { env, server } = perUserFixture(directory, false);
  // macOS derives its data directory from os.homedir(), independent of a replaced process.env.
  context.mock.method(os, 'homedir', () => env.HOME);
  const original = process.env;
  process.env = env;
  context.after(() => {
    process.env = original;
  });
  const previous = server.replace(packageManifest.version + '-', '0.0.1-');
  fs.mkdirSync(path.dirname(previous), { recursive: true });
  fs.writeFileSync(previous, '');
  const file = setupWorkspaceTask(directory, previous);
  const hint = () => editorSetupHint(directory, { TERM_PROGRAM: 'vscode' });
  assert.match((await hint()) ?? '', /automatic tasks/);
  const project = path.join(directory, 'node_modules/loadwise/dist');
  fs.mkdirSync(path.join(project, 'bin'), { recursive: true });
  fs.mkdirSync(path.join(project, 'lib/shared/formats'), { recursive: true });
  fs.writeFileSync(path.join(project, 'bin/loadwise.js'), '');
  fs.writeFileSync(path.join(project, 'lib/shared/formats/editor.js'), '');
  assert.match((await hint()) ?? '', /automatic tasks/);
  fs.unlinkSync(previous);
  assert.equal(hasWorkspaceTask(directory), false);
  fs.writeFileSync(previous, '');
  setupWorkspaceTask(directory);
  assert.equal(
    JSON.parse(fs.readFileSync(file, 'utf8')).tasks[0].args[0],
    './node_modules/loadwise/dist/bin/loadwise.js',
  );
});

test('setup falls back to the running CLI when an installed version lacks editor format', (context) => {
  const directory = tempProject(context, { 'node_modules/loadwise/dist/bin/loadwise.js': '' });
  const file = setupWorkspaceTask(directory);
  assert.equal(JSON.parse(fs.readFileSync(file, 'utf8')).tasks[0].args[0], cli);
});

test('configured task uses a portable relative path to a hoisted CLI', (context) => {
  const root = tempProject(context, {
    'node_modules/loadwise/dist/bin/loadwise.js': 'console.log("hoisted CLI")',
    'node_modules/loadwise/dist/lib/shared/formats/editor.js': '',
    'packages/project/node_modules/loadwise/dist/bin/loadwise.js': 'console.log("older local CLI")',
    'packages/project/package.json': '{}',
  });
  const directory = path.join(root, 'packages', 'project');
  const file = setupWorkspaceTask(directory);
  const task = JSON.parse(fs.readFileSync(file, 'utf8')).tasks[0];
  assert.equal(task.args[0], '../../node_modules/loadwise/dist/bin/loadwise.js');
  const result = spawnSync(process.execPath, task.args, { cwd: directory, encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /hoisted CLI/);
});

test('a valid ancestor task gives scoped guidance while a task with only the label does not', async (context) => {
  const directory = tempProject(context, {
    '.vscode/tasks.json': '{"version":"2.0.0","tasks":[{"label":"Loadwise: watch","command":"echo"}]}',
    'src/.git/config': '',
    'src/components/photo.html': '<img src="photo.png">',
  });
  const nested = path.join(directory, 'src', 'components');
  const file = path.join(directory, '.vscode', 'tasks.json');
  const env = { TERM_PROGRAM: 'vscode' };
  assert.equal(hasWorkspaceTask(directory), false);
  assert.match((await editorSetupHint(nested, env)) ?? '', /editor setup/);
  fs.writeFileSync(file, '{}');
  setupWorkspaceTask(directory);
  assert.match(
    (await editorSetupHint(nested, env)) ?? '',
    /workspace open in your editor.*Loadwise: watch.*separate folder/,
  );
  const config = JSON.parse(fs.readFileSync(file, 'utf8'));
  config.tasks[0].problemMatcher.pattern.file = 100;
  fs.writeFileSync(file, JSON.stringify(config));
  assert.match((await editorSetupHint(nested, env)) ?? '', /editor setup/);
});

test('setup recognizes the checked-in contributor task with an editor-assigned owner', () => {
  assert.equal(hasWorkspaceTask(packageRoot), true);
});

test('workspace setup recognizes the Loadwise checkout through a directory link', (context) => {
  const temp = tempDirectory(context, 'loadwise-symlinked-checkout-');
  const linked = path.join(temp, 'checkout');
  fs.symlinkSync(packageRoot, linked, process.platform === 'win32' ? 'junction' : 'dir');
  assert.equal(hasWorkspaceTask(linked), true);
});

test('a generated task lets each editor folder allocate its own matcher owner', (context) => {
  const directory = tempDirectory(context, 'loadwise-task-owner-');
  const file = setupWorkspaceTask(directory);
  const config = JSON.parse(fs.readFileSync(file, 'utf8'));
  assert.equal(Object.hasOwn(config.tasks[0].problemMatcher, 'owner'), false);
  assert.equal(hasWorkspaceTask(directory), true);
});

test('setup preserves a watch task whose only customization is its CLI argument', (context) => {
  const directory = tempProject(context, {
    'node_modules/loadwise/dist/bin/loadwise.js': '',
    'node_modules/loadwise/dist/lib/shared/formats/editor.js': '',
  });
  const file = setupWorkspaceTask(directory);
  const task = JSON.parse(fs.readFileSync(file, 'utf8'));
  for (const wrapper of [
    '${workspaceFolder}/scripts/loadwise-wrapper.js',
    './scripts/loadwise.js',
    path.join(directory, 'tools/dist/bin/loadwise.js'),
  ]) {
    task.tasks[0].args[0] = wrapper;
    const custom = JSON.stringify(task);
    fs.writeFileSync(file, custom);
    assert.equal(hasWorkspaceTask(directory), false);
    assert.throws(() => setupWorkspaceTask(directory), /already exists/);
    assert.equal(fs.readFileSync(file, 'utf8'), custom);
  }
});

test('setup repairs a moved generated CLI without rewriting the other task text', (context) => {
  const home = tempProject(context, {
    'node_modules/loadwise/dist/bin/loadwise.js': '',
    'node_modules/loadwise/dist/lib/shared/formats/editor.js': '',
    'packages/example/package.json': '{}',
    'packages/example/node_modules/loadwise/dist/bin/loadwise.js': '',
    'packages/example/node_modules/loadwise/dist/lib/shared/formats/editor.js': '',
    'packages/example/.vscode/tasks.json': '{ "tasks": [{"label":"Build"}] }',
  });
  const directory = path.join(home, 'packages', 'example');
  const file = setupWorkspaceTask(directory);
  const getTask = () => JSON.parse(fs.readFileSync(file, 'utf8')).tasks[0];
  const originalText = fs.readFileSync(file, 'utf8');
  fs.writeFileSync(file, originalText.replace('"problemMatcher": {', '"problemMatcher": {"owner":"loadwise-legacy",'));
  assert.equal(hasWorkspaceTask(directory), true);
  const original = getTask();
  const abandoned = temporarySibling(file);
  fs.linkSync(file, abandoned);
  const unrelated = temporarySibling(file);
  fs.writeFileSync(unrelated, 'unrelated staged data');
  assert.equal(original.args[0], './node_modules/loadwise/dist/bin/loadwise.js');
  fs.unlinkSync(path.join(directory, original.args[0]));
  assert.equal(hasWorkspaceTask(directory), false);
  assert.equal(setupWorkspaceTask(directory), file);
  const repaired = getTask();
  assert.equal(repaired.args[0], '../../node_modules/loadwise/dist/bin/loadwise.js');
  assert.equal(repaired.problemMatcher.owner, 'loadwise-legacy');
  assert.equal(fs.existsSync(abandoned), false);
  assert.equal(fs.readFileSync(unrelated, 'utf8'), 'unrelated staged data');
  assert.match(fs.readFileSync(file, 'utf8'), /\{"label":"Build"\}/);
});

test('a hoisted CLI outside the repository uses a machine-specific path', (context) => {
  const root = tempProject(context, {
    'node_modules/loadwise/dist/bin/loadwise.js': 'console.log("outside checkout")',
    'node_modules/loadwise/dist/lib/shared/formats/editor.js': '',
    'checkout/.git/config': '',
    'checkout/packages/project/package.json': '{}',
  });
  const directory = path.join(root, 'checkout', 'packages', 'project');
  const file = setupWorkspaceTask(directory);
  assert.equal(
    JSON.parse(fs.readFileSync(file, 'utf8')).tasks[0].args[0],
    path.join(root, 'node_modules', 'loadwise', 'dist', 'bin', 'loadwise.js'),
  );
});

test('an empty private signal directory does not hide setup help', async (context) => {
  const directory = tempDirectory(context, 'loadwise-editor-empty-signal-');
  const signal = signalDirectory(directory);
  fs.mkdirSync(signal, { mode: 0o700 });
  context.after(() => fs.rmdirSync(signal));
  assert.match((await editorSetupHint(directory, { TERM_PROGRAM: 'vscode' })) ?? '', /editor setup/);
});

test('editor hints distinguish live workspace listeners from stale registrations', async (context) => {
  const directory = tempProject(context, { 'src/nested/fixture.html': '<img src="photo.png">' });
  const nested = path.join(directory, 'src', 'nested');
  const signal = signalDirectory(directory);
  fs.mkdirSync(signal, { mode: 0o700 });
  const registration = path.join(signal, 'watch-' + 'a'.repeat(32));
  fs.writeFileSync(registration, process.pid + '\n');
  // Closing the last listener removes the folder itself.
  context.after(() => fs.rmSync(signal, { recursive: true, force: true }));
  const env = { TERM_PROGRAM: 'vscode' };
  assert.match((await editorSetupHint(directory, env)) ?? '', /editor setup/);
  assert.equal(fs.existsSync(registration), false);
  let refreshCount = 0;
  const listener = listenForEditorRefresh(directory, () => refreshCount++);
  try {
    // The on-disk protocol still supports older editor servers with empty registrations.
    const live = fs.readdirSync(signal);
    assert.equal(live.length, 1);
    assert.equal(fs.readFileSync(path.join(signal, live[0]), 'utf8'), '');
    assert.equal(await editorSetupHint(directory, env), undefined);
    assert.equal(await editorSetupHint(nested, env), undefined);
    assert.equal(await editorSetupHint(nested, { NVIM: 'running' }), undefined);
    assert.equal(refreshCount, 3);
  } finally {
    listener.close();
  }
});

test('a stale registration at the scan start time does not count as a refresh', async (context) => {
  const directory = tempDirectory(context, 'loadwise-editor-equal-timestamp-');
  const signal = signalDirectory(directory);
  fs.mkdirSync(signal, { mode: 0o700 });
  const file = path.join(signal, 'watch-' + 'd'.repeat(32));
  fs.writeFileSync(file, '');
  const seconds = Math.floor(Date.now() / 1000);
  fs.utimesSync(file, seconds, seconds);
  const start = fs.statSync(file).mtimeMs;
  try {
    assert.match((await editorSetupHint(directory, { NVIM: 'running' }, start)) ?? '', /--editor nvim/);
  } finally {
    fs.rmSync(file, { force: true });
    fs.rmdirSync(signal);
  }
});

test('a task plus an active listener refreshes once when the check has not notified it', async (context) => {
  const directory = tempDirectory(context, 'loadwise-task-with-lsp-');
  setupWorkspaceTask(directory);
  const signal = signalDirectory(directory);
  let refreshCount = 0;
  const listener = listenForEditorRefresh(directory, () => refreshCount++);
  try {
    const env = { TERM_PROGRAM: 'vscode' };
    assert.equal(await editorSetupHint(directory, env, Date.now() - 10_000), undefined);
    assert.equal(refreshCount, 0);
    assert.equal(await editorSetupHint(directory, env, Date.now() + 10_000), undefined);
    assert.equal(refreshCount, 1);
  } finally {
    listener.close();
    fs.rmSync(signal, { recursive: true, force: true });
  }
});

test('setup hint waits for an editor acknowledging an in-flight refresh', { timeout: 10_000 }, async (context) => {
  const directory = tempDirectory(context, 'loadwise-editor-in-flight-');
  const signal = signalDirectory(directory);
  fs.mkdirSync(signal, { mode: 0o700 });
  const registration = path.join(signal, 'watch-' + 'c'.repeat(32));
  const events = new EventEmitter();
  let requests = 0;
  let elapsed = 0;
  context.mock.method(performance, 'now', () => elapsed);
  const unlink = fs.unlinkSync;
  context.mock.method(fs, 'unlinkSync', (file: fs.PathLike) => {
    unlink(file);
    if (file !== registration) return;
    requests++;
    events.emit('request');
  });
  const requested = once(events, 'request', { signal: context.signal });
  const hint = editorSetupHint(directory, { TERM_PROGRAM: 'vscode' });
  try {
    // Re-arm the previous request. The CLI can then make its own request.
    fs.writeFileSync(registration, '');
    await requested;
    assert.equal(requests, 1);
    assert.equal(fs.existsSync(registration), false);

    fs.writeFileSync(registration, '');
    assert.equal(await hint, undefined);
    assert.equal(requests, 1);
    assert.ok(fs.existsSync(registration));
  } finally {
    elapsed = 10_000;
    await hint;
    fs.rmSync(registration, { force: true });
    fs.rmdirSync(signal);
  }
});

test('a listener in the terminal workspace does not cover a different scan root', async (context) => {
  const workspace = tempDirectory(context, 'loadwise-editor-workspace-');
  const other = tempDirectory(context, 'loadwise-editor-unrelated-');
  const signal = signalDirectory(workspace);
  const listener = listenForEditorRefresh(workspace, () => {});
  const previous = process.cwd();
  try {
    process.chdir(workspace);
    assert.match((await editorSetupHint(other, { NVIM: 'running' })) ?? '', /--editor nvim/);
  } finally {
    process.chdir(previous);
    listener.close();
    fs.rmSync(signal, { recursive: true, force: true });
  }
});

test('nested stale registrations share one acknowledgment wait', async (context) => {
  const root = tempProject(context, { 'sub/.keep': '' });
  const sub = path.join(root, 'sub');
  const registrations = [root, sub].map((directory) => {
    const signal = signalDirectory(directory);
    fs.mkdirSync(signal, { mode: 0o700 });
    const file = path.join(signal, 'watch-' + 'b'.repeat(32));
    fs.writeFileSync(file, '');
    return { file, signal };
  });
  const hint = editorSetupHint(sub, { NVIM: 'running' });
  try {
    assert.ok(registrations.every(({ file }) => !fs.existsSync(file)));
  } finally {
    await hint;
    for (const { signal } of registrations) fs.rmdirSync(signal);
  }
  assert.match((await hint) ?? '', /--editor nvim/);
});

test('a check that asks the launcher for the editor hint prints setup guidance', async (context) => {
  const directory = tempProject(context, {
    'photo.html': '<img src="photo.png">',
  });
  const request = path.join(directory, 'request.json');
  fs.writeFileSync(request, JSON.stringify({ editorHint: { directory, showSetup: true } }));
  const saved = { ...process.env };
  context.after(() => {
    process.env = saved;
  });
  process.env = { ...saved, TERM_PROGRAM: 'vscode', NVIM: '' };
  const printed: string[] = [];
  context.mock.method(console, 'error', (line: string) => printed.push(line));
  await handleLauncherRequest(request, ['check'], Date.now());
  assert.match(printed.join('\n'), /npx loadwise editor setup \(or add --no-extension for Problems only\)/);
});

for (const format of ['json', 'text'] as const) {
  test(`${format} checks request one editor refresh without setup guidance`, async (context) => {
    const directory = tempProject(context, { 'page.html': '<p>Home</p>' });
    removeEditorSignalFolder(context, directory);
    let requests = 0;
    const listener = listenForEditorRefresh(directory, () => requests++);
    context.after(() => listener.close());
    const env = { ...process.env, CI: '', LOADWISE_AGENT: '0', LOADWISE_EDITOR_SCAN: '0' };
    const result = await promisify(execFile)(process.execPath, [cli, 'check', '--only', 'a11y', '--format', format], {
      cwd: directory,
      encoding: 'utf8',
      env,
    });
    assert.doesNotMatch(result.stderr, /editor setup/);
    // On macOS listenForEditorRefresh polls every 250 ms, so the Go engine can exit before the first tick fires.
    const deadline = performance.now() + 2000;
    while (requests < 1 && performance.now() < deadline) await delay(25);
    assert.equal(requests, 1);
  });
}

test('setup inserts the version without rewriting existing comments or task text', (context) => {
  const directory = tempProject(context, {
    '.vscode/tasks.json': '{\n  // Keep this\n  "tasks":[{"label":"Build"}]\n}\n',
  });
  const file = setupWorkspaceTask(directory);
  const text = fs.readFileSync(file, 'utf8');
  const { config, error } = ts.parseConfigFileTextToJson(file, text);
  assert.equal(error, undefined);
  assert.equal(config.version, '2.0.0');
  assert.equal(config.tasks.length, 2);
  assert.match(text, /  \/\/ Keep this/);
  assert.match(text, /\{"label":"Build"\}/);
});

test('setup preserves an edit it detects before replacing the task file', (context) => {
  const original = '{"version":"2.0.0","tasks":[{"label":"Build"}]}';
  const edited = '{"version":"2.0.0","tasks":[{"label":"Saved by editor"}]}';
  const directory = tempProject(context, { '.vscode/tasks.json': original });
  const file = path.join(directory, '.vscode', 'tasks.json');
  const read = fs.readFileSync;
  let editedOnce = false;
  context.mock.method(fs, 'readFileSync', (filename: unknown, ...args: unknown[]) => {
    if (!editedOnce && filename === file && fs.readdirSync(path.dirname(file)).some((name) => name.endsWith('.tmp'))) {
      editedOnce = true;
      fs.writeFileSync(file, edited);
    }
    return Reflect.apply(read, fs, [filename, ...args]);
  });
  assert.throws(() => setupWorkspaceTask(directory), /changed during setup/);
  assert.equal(fs.readFileSync(file, 'utf8'), edited);
  assert.deepEqual(fs.readdirSync(path.dirname(file)), ['tasks.json']);
});

test('an existing task file remains present through the atomic replacement', (context) => {
  const original = '{"version":"2.0.0","tasks":[{"label":"Build"}]}';
  const directory = tempProject(context, { '.vscode/tasks.json': original });
  const file = path.join(directory, '.vscode', 'tasks.json');
  const rename = fs.renameSync;
  const snapshots: boolean[] = [];
  context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    if (to === file) snapshots.push(fs.existsSync(file));
    rename(from, to);
    if (to === file) snapshots.push(fs.existsSync(file));
  });
  setupWorkspaceTask(directory);
  assert.deepEqual(snapshots, [true, true]);
});

test('a competing setup cannot publish between the final task check and rename', (context) => {
  const directory = tempProject(context, { '.vscode/tasks.json': '{"version":"2.0.0","tasks":[]}' });
  const { env, server } = perUserFixture(directory, false);
  context.mock.method(os, 'homedir', () => env.HOME);
  const original = process.env;
  process.env = env;
  context.after(() => {
    process.env = original;
  });
  const newer = server.replace(packageManifest.version + '-', '999.0.0-');
  fs.mkdirSync(path.dirname(newer), { recursive: true });
  fs.writeFileSync(newer, '');
  const file = path.join(directory, '.vscode', 'tasks.json');
  const rename = fs.renameSync;
  let attempted = false;
  context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    if (to === file && !attempted) {
      attempted = true;
      assert.throws(
        () => setupWorkspaceTask(directory, newer),
        /already in progress.*claim file .*\.loadwise-tasks.*\.lock and retry/,
      );
    }
    rename(from, to);
  });
  assert.equal(setupWorkspaceTask(directory, null), undefined);
  assert.equal(fs.readFileSync(file, 'utf8'), '{"version":"2.0.0","tasks":[]}');
  setupWorkspaceTask(directory);
  assert.ok(attempted);
  fs.mkdirSync(path.dirname(server), { recursive: true });
  fs.writeFileSync(server, '');
  setupWorkspaceTask(directory, server);
  assert.equal(JSON.parse(fs.readFileSync(file, 'utf8')).tasks[0].args[0], server);
  setupWorkspaceTask(directory, newer);
  setupWorkspaceTask(directory, server);
  setupWorkspaceTask(directory);
  assert.equal(JSON.parse(fs.readFileSync(file, 'utf8')).tasks[0].args[0], newer);
  assert.deepEqual(fs.readdirSync(path.dirname(file)), ['tasks.json']);
});

test('task creation falls back without overwriting concurrent edits on filesystems without hard links', (context) => {
  const root = tempDirectory(context, 'loadwise-task-copy-');
  const codes = ['EXDEV', 'ENOTSUP', 'EPERM'];
  const competing = path.join(root, 'competing');
  const competingFile = path.join(competing, '.vscode', 'tasks.json');
  const userTask = '{"tasks":[{"label":"Build"}]}';
  context.mock.method(fs, 'linkSync', (_from: string, to: string) => {
    if (to === competingFile) fs.writeFileSync(to, userTask, { flag: 'wx' });
    throw Object.assign(new Error('hard links unsupported'), { code: codes.shift() ?? 'ENOTSUP' });
  });
  for (const directory of ['network', 'container', 'fat']) {
    const project = path.join(root, directory);
    const file = setupWorkspaceTask(project);
    assert.ok(hasWorkspaceTask(project));
    assert.deepEqual(fs.readdirSync(path.dirname(file)), ['tasks.json']);
  }
  assert.throws(() => setupWorkspaceTask(competing), /changed during setup/);
  assert.equal(fs.readFileSync(competingFile, 'utf8'), userTask);
});

test('a second setup succeeds after another invocation installs the same task', (context) => {
  const directory = tempDirectory(context, 'loadwise-task-competing-');
  const expectedFile = path.join(directory, '.vscode', 'tasks.json');
  const link = fs.linkSync;
  context.mock.method(fs, 'linkSync', (from: string, to: string) => {
    if (to === expectedFile) fs.copyFileSync(from, to);
    link(from, to);
  });
  assert.equal(setupWorkspaceTask(directory), expectedFile);
  assert.ok(hasWorkspaceTask(directory));
});

test('repeating setup after an interrupted publish accepts the complete installed task', (context) => {
  const directory = tempDirectory(context, 'loadwise-task-recover-');
  const file = setupWorkspaceTask(directory);
  const live = fs.readFileSync(file, 'utf8');
  const abandoned = temporarySibling(file);
  fs.linkSync(file, abandoned);
  assert.equal(setupWorkspaceTask(directory), file);
  assert.equal(fs.readFileSync(file, 'utf8'), live);
  assert.equal(fs.existsSync(abandoned), false);
});

test('setup and hints reject ambiguous watch tasks before provisioning a server', (context) => {
  const directory = tempDirectory(context, 'loadwise-task-duplicate-');
  const file = setupWorkspaceTask(directory);
  const { tasks } = JSON.parse(fs.readFileSync(file, 'utf8'));
  for (const source of [
    JSON.stringify({ version: '2.0.0', tasks: [...tasks, { label: 'Loadwise: watch', command: 'custom' }] }),
    `{"version":"2.0.0","tasks":[],"tasks":${JSON.stringify(tasks)}}`,
  ]) {
    fs.writeFileSync(file, source);
    assert.equal(hasWorkspaceTask(directory), false);
    assert.throws(() => setupWorkspaceTask(directory, null), /already exists|Expected one tasks array/);
    assert.throws(() => setupWorkspaceTask(directory), /already exists|Expected one tasks array/);
    assert.equal(fs.readFileSync(file, 'utf8'), source);
  }
});

test('setup refuses to rewrite non-UTF-8 comments in a workspace task file', (context) => {
  const directory = tempProject(context, { '.vscode/tasks.json': '' });
  const file = path.join(directory, '.vscode', 'tasks.json');
  const original = Buffer.from('// Café\n{"version":"2.0.0","tasks":[]}', 'latin1');
  fs.writeFileSync(file, original);
  assert.throws(() => setupWorkspaceTask(directory), /UTF-8/);
  assert.deepEqual(fs.readFileSync(file), original);
});

test('extension-free setup preserves existing JSONC tasks and customized tasks', (context) => {
  const original =
    '{\r\n  // Keep this comment\r\n  "version": "2.0.0",\r\n  "tasks": [\r\n    {"label":"Build"},\r\n  ],\r\n}\r\n';
  const directory = tempProject(context, { '.vscode/tasks.json': original });
  const file = setupWorkspaceTask(directory);
  const source = fs.readFileSync(file, 'utf8');
  assert.match(source, /  \/\/ Keep this comment\r\n/);
  assert.match(source, /    \{"label":"Build"\},\r\n/);
  assert.doesNotMatch(source, /(?<!\r)\n/);
  const config = ts.parseConfigFileTextToJson(file, source);
  assert.equal(config.error, undefined);
  assert.deepEqual(
    config.config.tasks.map(({ label }: { label: string }) => label),
    ['Loadwise: watch', 'Build'],
  );
  const customized = source.replace('"command": "node"', '"command": "custom-node"');
  fs.writeFileSync(file, customized);
  assert.throws(() => setupWorkspaceTask(directory), /already exists/);
  assert.equal(fs.readFileSync(file, 'utf8'), customized);
});
