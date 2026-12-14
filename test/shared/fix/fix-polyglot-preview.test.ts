import assert from 'node:assert/strict';
import childProcess, { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import { resolveAstGrepBinary } from '../../../lib/performance/polyglot.js';
import { previewPythonDebugger } from '../../../lib/shared/fix/fix-polyglot-preview.js';
import { tempProject } from '../temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const rule = 'python-interactive-debugger';

test('the Python preview ignores launcher notices and rejects truncated parser matches', async (context) => {
  if (!(await resolveAstGrepBinary())) return context.skip('the optional ast-grep binary is unavailable');
  const source = 'def service():\n    breakpoint()\n';
  const directory = tempProject(context, { 'service.Py': source });
  const parser = context.mock.method(childProcess, 'spawnSync', () => ({
    status: 0,
    stdout: 'launcher notice\n{"ruleId":',
  }));
  syncBuiltinESMExports();
  try {
    await assert.rejects(
      previewPythonDebugger(
        { file: 'service.Py', line: 2, column: 5, ruleId: rule, message: 'Saved debugger finding' },
        { directory, sourceHash: createHash('sha256').update(source).digest('hex'), json: true },
      ),
      /ast-grep returned malformed match JSON/,
    );
  } finally {
    parser.mock.restore();
    syncBuiltinESMExports();
  }
});

test('a saved Python debugger finding can preview one exact UTF-8/CRLF edit without writing', async (context) => {
  if (!(await resolveAstGrepBinary())) return context.skip('the optional ast-grep binary is unavailable');
  const original = Buffer.from('# crème 😀\r\n\r\ndef service():\r\n    breakpoint() # retain\r\n');
  const root = tempProject(context, { 'service.py': original.toString('utf8') });
  const file = path.join(root, 'service.py');
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [cli, ...args], {
      cwd: root,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
    });
  const check = run('check', '--only', 'maint', '--json');
  assert.notEqual(check.status, 2, check.stderr);
  const saved = JSON.parse(check.stdout).maintainability.findings.find(
    ({ ruleId }: { ruleId: string }) => ruleId === rule,
  );
  assert.ok(saved?.id, check.stdout);
  const hash = createHash('sha256').update(original).digest('hex');
  const options = ['fix', '--polyglot-preview', hash, '--id', saved.id, '--json'];
  const preview = run(...options);
  assert.equal(preview.status, 0, preview.stderr);
  const report = JSON.parse(preview.stdout);
  assert.equal(report.dryRun, true);
  assert.equal(report.requiresReview, true);
  assert.equal(report.id, saved.id);
  assert.equal(report.sourceHash, hash);
  assert.deepEqual(report.edit, {
    startByte: 37,
    endByte: 49,
    startUtf16: 34,
    endUtf16: 46,
    before: 'breakpoint()',
    after: 'pass',
  });
  const { startByte, endByte, after } = report.edit;
  const changed = Buffer.concat([original.subarray(0, startByte), Buffer.from(after), original.subarray(endByte)]);
  assert.deepEqual(changed, Buffer.from('# crème 😀\r\n\r\ndef service():\r\n    pass # retain\r\n'));
  assert.deepEqual(fs.readFileSync(file), original);
  const ordinaryFix = run('fix', '--all', '--only', 'maint', '--json');
  assert.equal(ordinaryFix.status, 0, ordinaryFix.stderr);
  assert.equal(JSON.parse(ordinaryFix.stdout).changedFiles, 0);
  assert.deepEqual(fs.readFileSync(file), original);
  assert.equal(run(...options, '--apply').status, 2);
  assert.equal(run(...options, '--all').status, 2);
  assert.equal(run('fix', '--polyglot-preview', hash, '--id', saved.id + ',' + saved.id).status, 2);
  const git = (...args: string[]) => {
    const result = spawnSync('git', ['-c', 'core.autocrlf=false', ...args], { cwd: root, encoding: 'utf8' });
    assert.equal(result.status, 0, result.stderr);
  };
  git('init', '--quiet');
  git('add', 'service.py');
  assert.equal(run(...options, '--staged').status, 0);
  git('-c', 'user.name=Test', '-c', 'user.email=test@example.test', 'commit', '--quiet', '-m', 'fixture');
  fs.writeFileSync(file, original.toString('utf8').replace('crème', 'changed'));
  const stale = run(...options);
  assert.equal(stale.status, 2);
  assert.match(stale.stderr, /saved source hash/i);
  const changedHash = createHash('sha256').update(fs.readFileSync(file)).digest('hex');
  const outsideChangedLines = run(
    'fix',
    '--polyglot-preview',
    changedHash,
    '--id',
    saved.id,
    '--changed-since',
    'HEAD',
  );
  assert.equal(outsideChangedLines.status, 2);
  assert.equal(outsideChangedLines.stdout, '');
});

test('the Python preview refuses a file swapped between checking its path and opening it', async (context) => {
  const source = 'def service():\n    breakpoint()\n';
  const root = tempProject(context, { 'service.py': source, 'replacement.py': source });
  const file = path.join(root, 'service.py');
  const open = fs.openSync;
  const read = context.mock.method(fs, 'readSync', fs.readSync);
  context.mock.method(fs, 'openSync', (target: fs.PathLike, flags: fs.OpenMode, mode?: fs.Mode | null) => {
    if (target === file) {
      fs.renameSync(file, path.join(root, 'original.py'));
      fs.renameSync(path.join(root, 'replacement.py'), file);
    }
    return open(target, flags, mode);
  });
  await assert.rejects(
    previewPythonDebugger(
      { file: 'service.py', line: 2, column: 5, ruleId: rule, message: 'Saved debugger finding' },
      { directory: root, sourceHash: createHash('sha256').update(source).digest('hex'), json: true },
    ),
    /file changed while opening/,
  );
  assert.equal(read.mock.calls.length, 0);
});

test('parser recovery, ambiguous bindings and multiple statement sites do not produce a preview', async (context) => {
  if (!(await resolveAstGrepBinary())) return context.skip('the optional ast-grep binary is unavailable');
  const wildcardFile = 'dynamic.py';
  const wildcardSource = 'from hooks import *\ndef service():\n    breakpoint()\n';
  const samples = {
    'broken.py': 'def broken(:\n    breakpoint()\n',
    'multiple.py': 'def service():\n    breakpoint()\n    breakpoint()\n',
    'semicolon.py': 'def service():\n    breakpoint(); keep()\n',
  };
  const root = tempProject(context, { ...samples, [wildcardFile]: wildcardSource });
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [cli, ...args], {
      cwd: root,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
    });
  const check = run('check', '--only', 'maint', '--json');
  assert.notEqual(check.status, 2, check.stderr);
  const findings = JSON.parse(check.stdout).maintainability.findings.filter(
    ({ ruleId }: { ruleId: string }) => ruleId === rule,
  );
  assert.equal(
    findings.some(({ file }: { file: string }) => file === wildcardFile),
    false,
  );
  await assert.rejects(
    previewPythonDebugger(
      { file: wildcardFile, line: 3, column: 5, ruleId: rule, message: 'Previously reported debugger call' },
      { directory: root, sourceHash: createHash('sha256').update(wildcardSource).digest('hex'), json: true },
    ),
    /standalone breakpoint/,
  );
  assert.equal(fs.readFileSync(path.join(root, wildcardFile), 'utf8'), wildcardSource);
  for (const [file, text] of Object.entries(samples)) {
    const saved = findings.find((finding: { file: string }) => finding.file === file);
    assert.ok(saved?.id, file + ': ' + check.stdout);
    const hash = createHash('sha256').update(text).digest('hex');
    const preview = run('fix', '--polyglot-preview', hash, '--id', saved.id, '--json');
    assert.equal(preview.status, 2, file + ': ' + preview.stdout);
    assert.equal(preview.stdout, '');
    assert.match(preview.stderr, /standalone breakpoint/);
    assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), text);
  }
});
