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
  assert.match(report.native.status, /^(available|unavailable)$/);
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

test('editor doctor resolves inherited checkers within the enclosing Git repository', async (context) => {
  const { runDoctor } = await import('../../lib/editor/doctor.js');
  const directory = tempDirectory(context, 'loadwise-doctor-inheritance-');
  const workspace = path.join(directory, 'application');
  fs.mkdirSync(workspace);
  const parent = path.join(directory, 'shared-policy.json');
  fs.writeFileSync(path.join(workspace, 'loadwise.config.json'), '{"extends":"../shared-policy.json"}');
  fs.writeFileSync(parent, '{"checkers":["maint","rel"]}');

  const log = context.mock.method(console, 'log', () => {});
  function configuration() {
    assert.equal(runDoctor([workspace, '--json']), 0);
    const call = log.mock.calls.at(-1);
    assert.ok(call);
    const [output] = call.arguments;
    assert.doesNotMatch(output, /loadwise-doctor-inheritance-/);
    return JSON.parse(output).config;
  }
  const open = context.mock.method(fs, 'openSync');
  assert.match(configuration().reason, /configuration could not be read/i);
  assert.equal(
    open.mock.calls.some(({ arguments: [filename] }) => filename === parent),
    false,
  );

  fs.mkdirSync(path.join(directory, '.git'));
  assert.deepEqual(configuration(), { file: 'loadwise.config.json', checkers: ['maint', 'rel'] });
  fs.writeFileSync(parent, '{"extends":"missing-policy.json"}');
  assert.match(configuration().reason, /configuration could not be read/i);
});

test('editor doctor reports missing native binaries and stale extension versions without exposing paths', async () => {
  const { extensionStatus, nativeStatus } = await import('../../lib/editor/doctor.js');
  const missing = nativeStatus(() => {
    throw new Error('private/path/to/native/binary');
  });
  assert.equal(missing.status, 'unavailable');
  assert.match(missing.reason ?? '', /npm install --include=optional/);
  assert.doesNotMatch(JSON.stringify(missing), /private\/path/);
  assert.equal(nativeStatus(() => process.execPath).status, 'available');
  assert.equal(extensionStatus('other.editor@1.2.3\r\nloadwise.loadwise@0.6.2', '0.7.0').status, 'mismatch');
  assert.match(extensionStatus('loadwise.loadwise@0.6.2', '0.7.0').reason ?? '', /Rerun loadwise editor setup/);
  assert.match(extensionStatus('loadwise.loadwise@0.10.0', '0.7.0').reason ?? '', /Update the Loadwise CLI/);
  assert.equal(extensionStatus('Loadwise.loadwise@0.7.0', '0.7.0').status, 'matching');
  assert.equal(extensionStatus('other.editor@1.2.3', '0.7.0').status, 'missing');
});

test('editor doctor reports the old IbrahimHafez1.loadwise extension with the fix, alone or beside the new one', async () => {
  const { extensionStatus } = await import('../../lib/editor/doctor.js');
  const alone = extensionStatus('other.editor@1.2.3\nIbrahimHafez1.loadwise@0.10.3', '0.11.0');
  assert.equal(alone.status, 'legacy');
  assert.equal(alone.version, undefined);
  assert.match(alone.reason ?? '', /Only the old IbrahimHafez1\.loadwise extension is installed/);
  assert.match(alone.reason ?? '', /Run loadwise editor setup again/);
  const both = extensionStatus('ibrahimhafez1.loadwise@0.10.3\r\nloadwise.loadwise@0.11.0', '0.11.0');
  assert.equal(both.status, 'legacy');
  assert.equal(both.version, '0.11.0');
  assert.match(both.reason ?? '', /reports every finding twice/);
  assert.match(both.reason ?? '', /uninstall IbrahimHafez1\.loadwise/);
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
      assert.match(report.native.status, /^(available|unavailable)$/);
    } else {
      assert.match(result.stdout, /workspace manifests/i);
    }
  }
});

test('editor doctor isolates requested healthy workspaces from malformed siblings', async (context) => {
  const { runDoctor } = await import('../../lib/editor/doctor.js');
  const directory = tempDirectory(context, 'loadwise-doctor-workspace-selection-');
  const broken = path.join(directory, 'packages', 'broken');
  const healthy = path.join(directory, 'packages', 'healthy');
  fs.mkdirSync(broken, { recursive: true });
  fs.mkdirSync(healthy, { recursive: true });
  fs.writeFileSync(path.join(directory, 'package.json'), '{"workspaces":["packages/*"]}');
  fs.writeFileSync(path.join(broken, 'package.json'), '{');
  fs.writeFileSync(path.join(healthy, 'package.json'), '{"name":"@demo/healthy"}');

  const log = context.mock.method(console, 'log', () => {});
  function selectedWorkspace(selector: string) {
    assert.equal(runDoctor([directory, '--workspace', selector, '--json']), 0);
    const call = log.mock.calls.at(-1);
    assert.ok(call);
    return JSON.parse(call.arguments[0]);
  }
  for (const selector of ['@demo/healthy', 'packages/healthy']) {
    const report = selectedWorkspace(selector);
    assert.deepEqual(report.workspaces, [{ name: '@demo/healthy', location: 'packages/healthy', project: null }]);
    assert.equal(report.workspaceReason, undefined);
  }

  const report = selectedWorkspace('packages/broken');
  assert.deepEqual(report.workspaces, []);
  assert.match(report.workspaceReason, /workspace manifests/i);
});

test('editor doctor reads workspace metadata only from within the selected project', async (context) => {
  const { runDoctor } = await import('../../lib/editor/doctor.js');
  const directory = tempDirectory(context, 'loadwise-doctor-workspace-root-');
  const application = path.join(directory, 'packages', 'application');
  const tooling = path.join(directory, 'packages', 'tooling');
  fs.mkdirSync(application, { recursive: true });
  fs.mkdirSync(tooling, { recursive: true });
  fs.writeFileSync(path.join(directory, 'package.json'), '{"workspaces":["packages/*"]}');
  fs.writeFileSync(path.join(application, 'package.json'), '{"name":"application"}');
  fs.writeFileSync(path.join(tooling, 'package.json'), '{"name":"tooling"}');
  fs.writeFileSync(path.join(tooling, 'tsconfig.json'), '{}');
  fs.writeFileSync(path.join(tooling, 'jsconfig.json'), '{}');

  const omittedManifest = path.join(application, 'package.json');
  const omittedConfig = path.join(tooling, 'tsconfig.json');
  const unrelatedDirectory = path.join(path.dirname(directory), 'unrelated-project');
  const resolve = fs.realpathSync.native;
  const read = context.mock.method(fs, 'readFileSync');
  context.mock.method(fs.realpathSync, 'native', (filename: string) => {
    if (filename === omittedManifest || filename === omittedConfig) {
      return path.join(unrelatedDirectory, path.basename(filename));
    }
    return resolve(filename);
  });
  const log = context.mock.method(console, 'log', () => {});
  assert.equal(runDoctor([directory, '--json']), 0);
  const [report] = log.mock.calls[0].arguments;
  assert.deepEqual(JSON.parse(report).workspaces, [
    { name: 'tooling', location: 'packages/tooling', project: 'packages/tooling/jsconfig.json' },
  ]);
  for (const {
    arguments: [filename],
  } of read.mock.calls) {
    assert.notEqual(filename, omittedManifest);
    assert.equal(typeof filename === 'string' && filename.startsWith(unrelatedDirectory), false);
  }
});

test('editor doctor reads a JSONC-only policy and prefers JSON when both exist', async (context) => {
  const { runDoctor } = await import('../../lib/editor/doctor.js');
  const directory = tempDirectory(context, 'loadwise-doctor-jsonc-');
  const log = context.mock.method(console, 'log', () => {});
  function configuration() {
    assert.equal(runDoctor([directory, '--json']), 0);
    const call = log.mock.calls.at(-1);
    assert.ok(call);
    return JSON.parse(call.arguments[0]).config;
  }
  fs.writeFileSync(path.join(directory, 'loadwise.config.jsonc'), '{ // local policy\n "checkers":["rel"] }');
  assert.deepEqual(configuration(), { file: 'loadwise.config.jsonc', checkers: ['rel'] });
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), '{"checkers":["perf"]}');
  assert.deepEqual(configuration(), { file: 'loadwise.config.json', checkers: ['perf'] });
});

test('editor doctor reports only root config files that resolve within the selected project', async (context) => {
  const { runDoctor } = await import('../../lib/editor/doctor.js');
  const directory = tempDirectory(context, 'loadwise-doctor-root-config-');
  const loadwiseConfig = path.join(directory, 'loadwise.config.json');
  const projectSettings = path.join(directory, 'project-settings.json');
  const tsconfig = path.join(directory, 'tsconfig.json');
  fs.writeFileSync(loadwiseConfig, '{"checkers":["perf"]}');
  fs.writeFileSync(projectSettings, '{"checkers":["rel"]}');
  fs.writeFileSync(tsconfig, '{}');
  fs.writeFileSync(path.join(directory, 'jsconfig.json'), '{}');

  const unrelatedDirectory = path.join(path.dirname(directory), 'unrelated-project');
  const resolve = fs.realpathSync.native;
  const read = context.mock.method(fs, 'readFileSync');
  const realpath = context.mock.method(fs.realpathSync, 'native', (filename: string) => {
    if (filename === loadwiseConfig || filename === tsconfig) {
      return path.join(unrelatedDirectory, path.basename(filename));
    }
    return resolve(filename);
  });
  const log = context.mock.method(console, 'log', () => {});
  assert.equal(runDoctor([directory, '--json']), 0);
  const [output] = log.mock.calls[0].arguments;
  const report = JSON.parse(output);
  assert.deepEqual(report.config, { file: null, checkers: null });
  assert.equal(report.project, 'jsconfig.json');
  for (const {
    arguments: [filename],
  } of read.mock.calls) {
    assert.notEqual(filename, loadwiseConfig);
    assert.equal(typeof filename === 'string' && filename.startsWith(unrelatedDirectory), false);
  }

  realpath.mock.mockImplementation((filename: string) =>
    resolve(filename === loadwiseConfig ? projectSettings : filename),
  );
  assert.equal(runDoctor([directory, '--json']), 0);
  const [localOutput] = log.mock.calls[1].arguments;
  assert.deepEqual(JSON.parse(localOutput).config, { file: 'loadwise.config.json', checkers: ['rel'] });
});

test('editor doctor checks POSIX execute access while preserving Windows behavior', async (context) => {
  const { nativeStatus } = await import('../../lib/editor/doctor.js');
  const resolve = () => process.execPath;
  const access = context.mock.method(fs, 'accessSync', () => {
    throw new Error('private/path/to/native/binary');
  });

  const denied = nativeStatus(resolve, 'linux');
  assert.equal(denied.status, 'unavailable');
  assert.doesNotMatch(JSON.stringify(denied), /private\/path/);
  assert.deepEqual(access.mock.calls[0].arguments, [process.execPath, fs.constants.X_OK]);

  assert.equal(nativeStatus(resolve, 'win32').status, 'available');
  assert.equal(access.mock.callCount(), 1);
  access.mock.mockImplementation(() => {});
  assert.equal(nativeStatus(resolve, 'linux').status, 'available');
  assert.equal(access.mock.callCount(), 2);
});
