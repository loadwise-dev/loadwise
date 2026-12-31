import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('editor doctor diagnoses a selected workspace without printing machine paths', (context) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-editor-doctor-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const workspace = path.join(directory, 'packages', 'application');
  fs.mkdirSync(workspace, { recursive: true });
  fs.writeFileSync(path.join(directory, 'package.json'), '{"workspaces":["packages/*"]}');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), '{"checkers":["perf","rel"]}');
  fs.writeFileSync(path.join(workspace, 'package.json'), '{"name":"application"}');
  fs.writeFileSync(path.join(workspace, 'tsconfig.json'), '{}');

  const run = spawnSync(
    process.execPath,
    [cli, 'editor', 'doctor', directory, '--workspace', 'application', '--json'],
    {
      encoding: 'utf8',
    },
  );
  assert.equal(run.status, 0, run.stderr);
  assert.doesNotMatch(run.stdout, /loadwise-editor-doctor-/);
  const report = JSON.parse(run.stdout);
  assert.equal(report.node, process.versions.node);
  assert.match(report.loadwise, /^\d+\.\d+\.\d+/);
  assert.equal(report.config.file, 'loadwise.config.json');
  assert.deepEqual(report.config.checkers, ['perf', 'rel']);
  assert.deepEqual(report.workspaces, [
    {
      name: 'application',
      location: 'packages/application',
      project: 'packages/application/tsconfig.json',
    },
  ]);
  assert.equal(report.editor.status, 'not-requested');
  assert.equal(fs.readdirSync(directory).length, 3);

  for (const [args, reason] of [
    [['--editor', 'unknown'], /Choose one of the VSIX editors/],
    [['--workspace', path.join(directory, 'missing')], /Invalid --workspace selector/],
  ] as const) {
    const rejected = spawnSync(process.execPath, [cli, 'editor', 'doctor', directory, ...args], {
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_CRASH_REPORTS: '0' },
    });
    assert.equal(rejected.status, 2);
    assert.match(rejected.stderr, reason);
    assert.doesNotMatch(rejected.stderr, /loadwise-editor-doctor-|Unexpected Loadwise error|--report-crashes/);
    assert.equal(rejected.stdout, '');
  }
});

test('editor doctor prints each workspace on one text row and preserves its name in JSON', (context) => {
  const directory = tempDirectory(context, 'loadwise-doctor-workspace-name-');
  const workspace = path.join(directory, 'packages', 'application');
  const name = 'application\r\ncontinued\u2028section\u2029end';
  fs.mkdirSync(workspace, { recursive: true });
  fs.writeFileSync(path.join(directory, 'package.json'), '{"workspaces":["packages/*"]}');
  fs.writeFileSync(path.join(workspace, 'package.json'), JSON.stringify({ name }));

  const args = [cli, 'editor', 'doctor', directory];
  const text = spawnSync(process.execPath, args, { encoding: 'utf8', windowsHide: true });
  assert.equal(text.status, 0, text.stderr);
  assert.match(
    text.stdout,
    /^Workspace  application\\r\\ncontinued\\u2028section\\u2029end \(packages\/application\)/m,
  );
  assert.doesNotMatch(text.stdout, /^continued|[\u2028\u2029]/m);

  const json = spawnSync(process.execPath, [...args, '--json'], { encoding: 'utf8', windowsHide: true });
  assert.equal(json.status, 0, json.stderr);
  assert.equal(JSON.parse(json.stdout).workspaces[0].name, name);
});

test('editor doctor reports malformed workspace manifests in path-free JSON and text', (context) => {
  const directory = tempDirectory(context, 'loadwise-doctor-invalid-workspace-');
  const workspace = path.join(directory, 'packages', 'application');
  fs.mkdirSync(workspace, { recursive: true });
  fs.writeFileSync(path.join(directory, 'package.json'), '{"workspaces":["packages/*"]}');
  fs.writeFileSync(path.join(workspace, 'package.json'), '{');

  for (const format of [[], ['--json']]) {
    const result = spawnSync(process.execPath, [cli, 'editor', 'doctor', directory, ...format], {
      encoding: 'utf8',
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stderr, '');
    assert.doesNotMatch(result.stdout, /loadwise-doctor-invalid-workspace-/);
    if (format.length) {
      const report = JSON.parse(result.stdout);
      assert.deepEqual(report.workspaces, []);
      assert.match(report.workspaceReason, /workspace manifests/i);
    } else {
      assert.match(result.stdout, /workspace manifests/i);
    }
  }
});
