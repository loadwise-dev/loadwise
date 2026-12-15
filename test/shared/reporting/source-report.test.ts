import assert from 'node:assert/strict';
import test from 'node:test';
import { printResult } from '../../../lib/shared/reporting/source-report.js';
import { fileKey } from '../../../lib/shared/system/file-key.js';
import { tempProject } from '../temp-project.js';

test('security reports retain incomplete dependency coverage in SARIF and GitHub annotations', async (context) => {
  const projectDirectory = tempProject(context);
  const render = async (format: string, skippedIdentities: number) => {
    const output: string[] = [];
    const code = await printResult(
      {
        scannedFiles: 0,
        scannedPackages: 0,
        findings: [],
        dependencyCoverage: { lockfile: 'package-lock.json', manager: 'npm', skippedIdentities },
      },
      { projectDirectory, ignore: [], format },
      { command: 'sec', contractRules: new Set() },
      (line) => output.push(line),
    );
    assert.equal(code, skippedIdentities ? 2 : 0);
    return output.join('\n');
  };
  const reason = /none of the package identities in package-lock\.json could be checked/;
  const [run] = JSON.parse(await render('sarif', 2)).runs;
  assert.equal(run.invocations[0].executionSuccessful, false);
  assert.match(run.invocations[0].toolExecutionNotifications[0].message.text, reason);
  const warning = await render('github', 2);
  assert.match(warning, /^::warning /);
  assert.match(warning, reason);
  assert.equal(await render('github', 0), '');
});

test('changed-line dismissal instructions use the basename with either path separator', async (context) => {
  const projectDirectory = tempProject(context);
  const files = ['config\\.env.local', 'deploy\\Dockerfile.dev', 'infra/compose.yaml', 'Dockerfile\\build.ts'];
  const findings = files.map((file) => ({ file, line: 1, column: 1, ruleId: 'fixture', message: 'Test.' }));
  const changedLines = new Map<string, [number, number][]>(files.map((file) => [fileKey(file), [[1, 1]]]));
  const output: string[] = [];
  await printResult(
    { scannedFiles: files.length, findings },
    { projectDirectory, ignore: [], changedLines },
    { command: 'sec', contractRules: new Set() },
    (line) => output.push(line),
  );
  const dismissals = output.filter((line) => line.includes('dismiss:'));
  assert.deepEqual(
    dismissals,
    ['#', '#', '#', '//'].map((prefix) => '  dismiss: ' + prefix + ' loadwise-reviewed fixture -- <reason>'),
  );
});
