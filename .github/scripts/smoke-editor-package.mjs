import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { startLspClient, until } from '../../dist/test/editor/lsp-client.js';

const extension = path.join(process.env.RUNNER_TEMP, 'loadwise-vsix', 'extension');
const manifest = JSON.parse(fs.readFileSync(path.join(extension, 'package.json'), 'utf8'));
const expectedVersion = JSON.parse(fs.readFileSync('package.json', 'utf8')).version;
assert.equal(manifest.version, expectedVersion);
assert.ok(fs.statSync(path.join(extension, manifest.main)).isFile());

const cli = path.join(extension, 'server', 'dist', 'bin', 'loadwise.js');
const project = fs.mkdtempSync(path.join(fs.realpathSync.native(process.env.RUNNER_TEMP), 'loadwise-vsix-smoke-'));
process.once('exit', () => fs.rmSync(project, { recursive: true, force: true, maxRetries: 3 }));
const { projectCli } = await import(pathToFileURL(path.join(extension, 'project-cli.js')));
const workspace = path.join(project, 'workspace');
const member = path.join(workspace, 'packages', 'app');
const independent = path.join(workspace, 'independent');
const localPackage = path.join(workspace, 'node_modules', 'loadwise');
const localCli = path.join(localPackage, 'checker.js');
for (const directory of [member, independent, localPackage]) fs.mkdirSync(directory, { recursive: true });
fs.writeFileSync(path.join(workspace, 'package.json'), JSON.stringify({ workspaces: ['packages/*'] }));
fs.writeFileSync(path.join(member, 'package.json'), JSON.stringify({ name: 'workspace-app' }));
fs.writeFileSync(
  path.join(localPackage, 'package.json'),
  JSON.stringify({ name: 'loadwise', version: expectedVersion.split('-', 1)[0], bin: { loadwise: 'checker.js' } }),
);
fs.writeFileSync(localCli, '');
assert.equal(await projectCli(member), fs.realpathSync.native(localCli));
assert.equal(await projectCli(independent), undefined);

// The extension carries the scan engine, and its CLI finds and verifies it without anything installed in the project.
const engineProject = path.join(project, 'engine');
fs.mkdirSync(engineProject);
fs.writeFileSync(path.join(engineProject, 'clean.ts'), 'export const answer = 42;\n');
fs.writeFileSync(path.join(engineProject, 'tsconfig.json'), '{}');
const engine = spawnSync(process.execPath, [cli, 'check', '.'], {
  cwd: engineProject,
  env: { ...process.env, LOADWISE_ENGINE: 'go', LOADWISE_SCAN_CACHE_ROOT: path.join(project, 'cache') },
  encoding: 'utf8',
  timeout: 60_000,
});
assert.equal(engine.status, 0, engine.stderr || engine.error?.message);
const bundled = path.join(
  extension,
  'server',
  'node_modules',
  '@loadwise',
  `engine-${process.platform}-${process.arch}`,
);
assert.ok(fs.statSync(path.join(bundled, 'THIRD-PARTY-NOTICES.txt')).size > 0);

const python = path.join(project, 'scan.py');
fs.writeFileSync(python, 'import re\nfor item in items:\n    re.compile("ab")\n');
const scan = spawnSync(process.execPath, [cli, 'perf', 'polyglot', python, '--json'], {
  cwd: project,
  // The packaged scan must report this rule, which the strict default hides.
  env: { ...process.env, LOADWISE_SHOW_UNPROVEN_RULES: '1' },
  encoding: 'utf8',
  timeout: 30_000,
});
assert.equal(scan.status, 1, scan.stderr || scan.error?.message);
assert.ok(JSON.parse(scan.stdout).findings.some((finding) => finding.ruleId === 'python-fixed-regex-in-loop'));

// Exercise the packaged worker path on hosts with enough cores for parallel maintainability scans.
const workerProject = path.join(project, 'parallel');
fs.mkdirSync(workerProject);
const parallelFileCount = 600;
for (let index = 0; index < parallelFileCount; index++) {
  fs.writeFileSync(
    path.join(workerProject, 'source-' + index + '.ts'),
    'export const value' + index + ' = ' + index + ';\n',
  );
}
const parallel = spawnSync(process.execPath, [cli, 'maint', '.', '--json'], {
  cwd: workerProject,
  encoding: 'utf8',
  timeout: 60_000,
});
assert.equal(parallel.status, 0, parallel.stderr || parallel.error?.message);
assert.equal(JSON.parse(parallel.stdout).scannedFiles, parallelFileCount);

const analysis = path.join(project, 'analysis');
fs.mkdirSync(analysis);
fs.writeFileSync(path.join(analysis, 'tsconfig.json'), '{}');
// The strict default hides this rule. An explicit `error` level shows it to the CLI scan and the language server alike
// and lets it set the exit code, which `warn` never does.
fs.writeFileSync(
  path.join(analysis, 'loadwise.config.json'),
  JSON.stringify({ rules: { 'array-repeated-membership': 'error' } }),
);
const source = path.join(analysis, 'slow.ts');
fs.copyFileSync(path.join(extension, 'server/examples/slow.ts'), source);
const native = spawnSync(process.execPath, [cli, 'perf', '--native', '--json'], {
  cwd: analysis,
  encoding: 'utf8',
  timeout: 30_000,
});
assert.equal(native.status, 1, native.stderr || native.error?.message);
const report = JSON.parse(native.stdout);
assert.equal(report.engine, 'native');
assert.ok(report.findings.some((finding) => finding.ruleId === 'array-repeated-membership'));

const uri = pathToFileURL(source).href;
const client = startLspClient(analysis, cli);
const timeout = setTimeout(() => client.child.kill(), 90_000);
try {
  const initialized = await Promise.race([
    client.request('initialize', { processId: process.pid, rootUri: pathToFileURL(analysis).href, capabilities: {} }),
    client.exited.then((code) => {
      throw new Error(`Packaged language server exited before initialization (${code}): ${client.stderr()}`);
    }),
  ]);
  assert.deepEqual(initialized.serverInfo, { name: 'loadwise', version: expectedVersion });
  assert.ok(initialized.capabilities.codeActionProvider);
  client.notify('initialized', {});
  const diagnostic = await until(
    () => client.diagnostics.get(uri)?.find((item) => item.code === 'array-repeated-membership'),
    'a diagnostic from the packaged checker',
    60_000,
  );
  const actions = await client.request('textDocument/codeAction', {
    textDocument: { uri },
    range: diagnostic.range,
    context: { diagnostics: [diagnostic], only: ['quickfix'] },
  });
  const quickFix = actions.find((action) => action.title === 'Apply fix: array-repeated-membership');
  assert.ok(
    quickFix?.edit?.changes?.[uri]?.some((edit) => edit.newText.includes('.has(')),
    JSON.stringify(actions),
  );
  await Promise.race([
    client.request('shutdown'),
    client.exited.then(() => {
      throw new Error('Packaged language server exited before shutdown.');
    }),
  ]);
  client.notify('exit');
  assert.equal(await client.exited, 0, client.stderr());
} finally {
  clearTimeout(timeout);
  if (client.child.exitCode === null) client.child.kill();
}
