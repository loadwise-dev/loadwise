import assert from 'node:assert/strict';
import { execFile, spawnSync } from 'node:child_process';
import { promisify } from 'node:util';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { setTimeout as delay } from 'node:timers/promises';
import { packageManifest } from '../../lib/shared/package-root.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';
import { listenForEditorRefresh, removeEditorSignalFolder } from '../shared/editor-signal-cleanup.js';
import { installEditorServerFixture } from './setup-server-fixture.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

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

// The task an earlier setup left behind, running `server`. npm fails here, so setup writes its own CLI first.
function existingTask(directory: string, env: NodeJS.ProcessEnv, server = cli): string {
  const failingNpm = path.join(directory, 'failing-npm', 'npm-cli.js');
  fs.mkdirSync(path.dirname(failingNpm), { recursive: true });
  fs.writeFileSync(failingNpm, 'process.exitCode = 1;');
  const setup = spawnSync(process.execPath, [cli, 'editor', 'setup', '--no-extension', '--editor', 'codium'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...env, npm_execpath: failingNpm },
  });
  assert.equal(setup.status, 0, setup.stderr);
  const file = path.join(directory, '.vscode', 'tasks.json');
  const source = fs.readFileSync(file, 'utf8');
  assert.ok(source.includes(JSON.stringify(cli)), source);
  fs.writeFileSync(file, source.replace(JSON.stringify(cli), JSON.stringify(server)));
  return file;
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

for (const succeeds of [false, true]) {
  test(`a ${succeeds ? 'successful' : 'failed'} install preserves a server-backed task published by another setup`, (context) => {
    const scratch = tempDirectory(context, 'loadwise-task-race-');
    const { env, server } = perUserFixture(scratch, succeeds);
    const other = succeeds ? server.replace(packageManifest.version + '-', '999.0.0-') : server;
    const directory = path.join(scratch, 'project');
    fs.mkdirSync(directory);
    const file = existingTask(directory, env);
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
  const file = existingTask(root, env, previous);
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
    // The listener polls, so the engine can exit before the first tick fires.
    const deadline = performance.now() + 2000;
    while (requests < 1 && performance.now() < deadline) await delay(25);
    assert.equal(requests, 1);
  });
}
