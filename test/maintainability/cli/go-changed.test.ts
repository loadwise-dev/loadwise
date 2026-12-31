import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { findAstGrepBinary } from '../../../lib/shared/system/ast-grep-binary.js';
import { cliEntryPath, packageRoot } from '../../../lib/shared/package-root.js';
import { tempProject } from '../../shared/temp-project.js';
import { parseReport } from '../../types/cli-report.js';

function git(root: string, ...args: string[]) {
  execFileSync('git', ['-C', root, '-c', 'user.name=test', '-c', 'user.email=test@example.org', ...args], {
    stdio: 'pipe',
  });
}

function project(context: TestContext) {
  const root = tempProject(context, {
    'app.js': 'export const current = 1;\n',
    'unchanged.js': 'export const previous = 0;\n',
  });
  git(root, 'init', '-q');
  git(root, 'add', '.');
  git(root, 'commit', '-qm', 'base');
  return root;
}

function scanChanged(root: string, expectedStatus: number) {
  const args = [cliEntryPath, 'maint', '--changed-since', 'HEAD', '--json', '.'];
  const { status, stdout, stderr } = spawnSync(process.execPath, args, { cwd: root, encoding: 'utf8' });
  assert.equal(status, expectedStatus, stderr || stdout);
  return { report: parseReport(stdout), stderr };
}

test('a changed-line scan reports only enabled cross-file rules when a source is unchanged', (context) => {
  const root = project(context);
  fs.writeFileSync(path.join(root, 'app.js'), 'export const current = 2;\n');
  const scanWithDisabledRules = (...disabled: string[]) => {
    const rules = Object.fromEntries(disabled.map((ruleId) => [ruleId, 'off']));
    fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ rules }));
    return scanChanged(root, 0);
  };

  const filtered = scanWithDisabledRules('duplicate-implementation', 'unused-export', 'dependency-cycle');
  assert.equal(filtered.report.scannedFiles, 1);
  assert.deepEqual(filtered.report.skippedRules, ['unreferenced-file', 'unused-dependency']);
  assert.equal(filtered.report.partialRules, undefined);
  assert.match(
    filtered.stderr,
    /skipped rules that need every file \(unreferenced-file, unused-dependency\)\. Run a full scan/,
  );

  const crossFile = ['duplicate-implementation', 'unused-export', 'unreferenced-file', 'unused-dependency'];
  const cyclesOnly = scanWithDisabledRules(...crossFile);
  assert.equal(cyclesOnly.report.skippedRules, undefined);
  assert.deepEqual(cyclesOnly.report.partialRules, ['dependency-cycle']);
  assert.match(cyclesOnly.stderr, /skipped dependency cycles that pass through unchanged files\./);

  const disabled = scanWithDisabledRules(...crossFile, 'dependency-cycle');
  assert.equal(disabled.report.skippedRules, undefined);
  assert.equal(disabled.report.partialRules, undefined);
  assert.doesNotMatch(disabled.stderr, /changed-lines maintainability scan skipped/);
});

test('a changed-line scan reports changed Python findings and omits ignored files from coverage', (context) => {
  if (!findAstGrepBinary(packageRoot)) return context.skip('Optional parser unavailable');
  const root = project(context);
  const nested = [
    'def run(ok):',
    '    if ok:',
    '        if ok:',
    '            if ok:',
    '                if ok:',
    '                    pass',
    '',
  ].join('\n');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), '{"ignore":["ignored.py"]}');
  fs.writeFileSync(path.join(root, 'ignored.py'), 'def @@@:\n');
  fs.writeFileSync(path.join(root, 'changed.py'), nested);
  git(root, 'add', 'changed.py', 'ignored.py');

  const { report } = scanChanged(root, 1);
  assert.equal(report.scannedFiles, 1);
  assert.equal(report.dependencyFiles, 0);
  assert.deepEqual(report.languageCounts, { Python: 1 });
  assert.deepEqual(report.skippedRules, ['duplicate-implementation', 'unreferenced-file', 'unused-export']);
  assert.deepEqual(report.partialRules, ['dependency-cycle']);
  assert.deepEqual(
    report.findings.map(({ file, line, ruleId }) => [file, line, ruleId]),
    [['changed.py', 5, 'deep-control-flow']],
  );
});
