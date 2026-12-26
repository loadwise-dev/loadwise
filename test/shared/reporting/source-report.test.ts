import assert from 'node:assert/strict';
import test, { type TestContext } from 'node:test';
import { printResult } from '../../../lib/shared/reporting/source-report.js';
import { tempProject } from '../temp-project.js';

function captureLog(context: TestContext): string[] {
  const output: string[] = [];
  context.mock.method(console, 'log', (line: string) => output.push(line));
  return output;
}

test('security reports retain incomplete dependency coverage in SARIF and GitHub annotations', (context) => {
  const projectDirectory = tempProject(context);
  const output = captureLog(context);
  const render = (format: string, skippedIdentities: number) => {
    output.length = 0;
    const code = printResult(
      {
        scannedFiles: 0,
        scannedPackages: 0,
        findings: [],
        dependencyCoverage: { lockfile: 'package-lock.json', manager: 'npm', skippedIdentities },
      },
      { projectDirectory, ignore: [], format },
      new Set(),
    );
    assert.equal(code, skippedIdentities ? 2 : 0);
    return output.join('\n');
  };
  const reason = /none of the package identities in package-lock\.json could be checked/;
  const [run] = JSON.parse(render('sarif', 2)).runs;
  assert.equal(run.invocations[0].executionSuccessful, false);
  assert.match(run.invocations[0].toolExecutionNotifications[0].message.text, reason);
  const warning = render('github', 2);
  assert.match(warning, /^::warning /);
  assert.match(warning, reason);
  assert.equal(render('github', 0), '');
});
