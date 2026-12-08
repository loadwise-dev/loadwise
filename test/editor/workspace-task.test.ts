import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import * as ts from 'typescript';
import { setupWorkspaceTask } from '../../lib/editor/workspace-task.js';
import { editorSetupHint } from '../../lib/editor/check-setup-hint.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('interactive editor hints offer one command and stop once the task is configured', (context) => {
  const directory = tempDirectory(context, 'loadwise-editor-hint-');
  const code = { TERM_PROGRAM: 'vscode' };
  const hint = (env: NodeJS.ProcessEnv) => editorSetupHint(directory, env, directory);
  assert.match(hint(code) ?? '', /editor setup --no-extension$/);
  assert.match(hint({ NVIM: 'running' }) ?? '', /--no-extension --editor nvim$/);
  assert.match(hint({ TERMINAL_EMULATOR: 'JetBrains-JediTerm' }) ?? '', /--editor jetbrains$/);
  assert.match(hint({}) ?? '', /editor setup --help$/);
  setupWorkspaceTask(directory);
  assert.equal(hint(code), undefined);
});

test('extension-free setup adds a portable built-in workspace task without launching an editor', (context) => {
  const directory = tempDirectory(context, 'loadwise task project ');
  const setup = spawnSync(process.execPath, [cli, 'editor', 'setup', '--no-extension', '--editor', 'codium'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  assert.equal(setup.status, 0, setup.stderr);
  const file = path.join(directory, '.vscode', 'tasks.json');
  const source = fs.readFileSync(file, 'utf8');
  const config = JSON.parse(source);
  assert.equal(config.version, '2.0.0');
  assert.equal(config.tasks[0].command, 'node');
  assert.deepEqual(config.tasks[0].args, [
    './node_modules/loadwise/dist/bin/loadwise.js',
    'check',
    '--watch',
    '--format',
    'editor',
  ]);
  assert.equal(config.tasks[0].options.cwd, '${workspaceFolder}');
  assert.equal(config.tasks[0].runOptions.runOn, 'folderOpen');
  assert.equal(config.tasks[0].presentation.revealProblems, 'always');
  assert.equal(config.tasks[0].isBackground, true);
  setupWorkspaceTask(directory);
  assert.equal(fs.readFileSync(file, 'utf8'), source);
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
