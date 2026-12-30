import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { runDoctor } from '../../lib/editor/doctor.js';
import { doctorWorkspace } from '../../lib/editor/doctor-workspace.js';
import { editorServerCli } from '../../lib/editor/setup-server.js';
import { setupWorkspaceTask } from '../../lib/editor/workspace-task.js';
import { signalDirectory } from '../../lib/shared/agent/notify-editor.js';
import { packageManifest } from '../../lib/shared/package-root.js';
import { removeEditorSignalFolder } from '../shared/editor-signal-cleanup.js';
import { tempDirectory } from '../shared/temp-project.js';

test('doctor detects workspace conflicts and inspects registrations without triggering a check', (context) => {
  const directory = tempDirectory(context, 'loadwise-doctor-workspace-');
  assert.equal(doctorWorkspace(directory, true).task.status, 'absent');
  setupWorkspaceTask(directory);
  assert.match(doctorWorkspace(directory, undefined).conflict ?? '', /--editor/);
  const idle = doctorWorkspace(directory, true);
  assert.equal(idle.task.status, 'configured');
  assert.match(idle.conflict ?? '', /stop the watch task/);
  assert.equal(idle.listener.status, 'inactive');
  assert.match(idle.listener.reason, /Run Task/);
  const file = path.join(directory, '.vscode', 'tasks.json');
  const config = JSON.parse(fs.readFileSync(file, 'utf8'));
  config.tasks[0].presentation.panel = 'shared';
  fs.writeFileSync(file, JSON.stringify(config));
  const customized = doctorWorkspace(directory, true);
  assert.equal(customized.task.status, 'unverified');
  assert.match(customized.conflict ?? '', /stop the watch task/);
  const folder = signalDirectory(directory);
  removeEditorSignalFolder(context, directory);
  fs.mkdirSync(folder, { mode: 0o700 });
  const registration = path.join(folder, 'watch-' + 'a'.repeat(32));
  fs.writeFileSync(registration, '');
  const unlink = context.mock.method(fs, 'unlinkSync');
  const registered = doctorWorkspace(directory, false);
  assert.equal(unlink.mock.callCount(), 0);
  assert.equal(registered.listener.status, 'registered');
  assert.equal(registered.conflict, undefined);
  assert.ok(fs.existsSync(registration));
});

test('doctor distinguishes customized, duplicate and malformed workspace tasks without changing them', (context) => {
  const directory = tempDirectory(context, 'loadwise-doctor-tasks-');
  const file = setupWorkspaceTask(directory);
  const task = '{"label":"Loadwise: watch","command":"private-path"}';
  for (const [source, expected] of [
    [' '.repeat(1024 * 1024) + '{}', 'unverified'],
    ['{', 'invalid'],
    ['{"tasks":{}}', 'invalid'],
    ['{"tasks":[],"tasks":[]}', 'invalid'],
    ['{"tasks":[]}', 'absent'],
    [`{"tasks":[${task},${task}]}`, 'duplicate'],
    [`{ // custom task\n"tasks":[${task}]}`, 'unverified'],
  ]) {
    fs.writeFileSync(file, source);
    const report = doctorWorkspace(directory, false);
    assert.equal(report.task.status, expected);
    assert.doesNotMatch(JSON.stringify(report), /private-path|loadwise-doctor-tasks-/);
    assert.equal(fs.readFileSync(file, 'utf8'), source);
  }
});

test('doctor identifies an outdated or removed task server', (context) => {
  const directory = tempDirectory(context, 'loadwise-doctor-stale-');
  context.mock.method(os, 'homedir', () => directory);
  const original = process.env;
  context.after(() => {
    process.env = original;
  });
  process.env = { HOME: directory, LOCALAPPDATA: directory, XDG_DATA_HOME: directory };
  const previous = editorServerCli().replace(packageManifest.version + '-', '0.0.1-');
  assert.ok(previous.startsWith(directory + path.sep));
  fs.mkdirSync(path.dirname(previous), { recursive: true });
  fs.writeFileSync(previous, '');
  setupWorkspaceTask(directory, previous);
  const { task } = doctorWorkspace(directory, false);
  assert.equal(task.status, 'outdated');
  assert.equal(task.version, '0.0.1');
  assert.match(task.reason ?? '', /setup --no-extension/);
  fs.unlinkSync(previous);
  assert.equal(doctorWorkspace(directory, false).task.status, 'unverified');
});

test('doctor covers language clients, missing project configs and ambiguous terminal selection offline', (context) => {
  const directory = tempDirectory(context, 'loadwise-doctor-native-');
  context.mock.method(os, 'homedir', () => directory);
  const original = process.env;
  context.after(() => {
    process.env = original;
  });
  process.env = { HOME: directory, LOCALAPPDATA: directory, XDG_DATA_HOME: directory, TERM_PROGRAM: 'vscode' };
  const output = context.mock.method(console, 'log', () => {});
  function lastReport() {
    const call = output.mock.calls.at(-1);
    assert.ok(call);
    return call.arguments[0];
  }
  for (const client of ['nvim', 'helix', 'vim', 'emacs', 'jetbrains', 'sublime', 'zed', 'stdio']) {
    assert.equal(runDoctor([directory, '--editor', client, '--json']), 0);
    const report = JSON.parse(lastReport());
    assert.match(report.projectAdvice, /tsconfig.json/);
    assert.equal(report.selectionAdvice, undefined);
    assert.equal(report.editor.status, 'check-server');
    assert.equal(report.editor.editor, client);
    assert.ok(report.editor.reason.includes('setup --editor ' + client));
  }
  process.env.VSCODE_GIT_ASKPASS_NODE = '/opt/trae/trae';
  assert.equal(runDoctor([directory, '--editor', 'nvim']), 0);
  const text = lastReport();
  assert.match(text, /--editor trae/);
  assert.match(text, /:checkhealth vim.lsp/);
  assert.doesNotMatch(text, /loadwise-doctor-native-/);
  assert.deepEqual(fs.readdirSync(directory), []);
});
