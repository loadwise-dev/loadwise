import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { findAstGrepBinary } from '../../../lib/shared/system/ast-grep-binary.js';
import { packageRoot } from '../../../lib/shared/package-root.js';
import { tempProject } from '../temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const rule = 'python-interactive-debugger';

test('a saved Python debugger finding can preview one exact UTF-8/CRLF edit without writing', (context) => {
  if (!findAstGrepBinary(packageRoot)) return context.skip('the optional ast-grep binary is unavailable');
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
