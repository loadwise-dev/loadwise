import assert from 'node:assert/strict';
import test from 'node:test';
import { workflowTestBash } from './workflow-test-bash.mjs';

test('workflow tests honor an explicit Bash before checking for Git for Windows', () => {
  assert.equal(workflowTestBash('D:/tools/bash.exe', 'win32', assert.fail), 'D:/tools/bash.exe');
});

test('only Windows prefers an installed Git Bash over the PATH launcher', () => {
  const installed = 'C:/Program Files/Git/bin/bash.exe';
  assert.equal(
    workflowTestBash('', 'win32', (file) => file === installed),
    installed,
  );
  assert.equal(
    workflowTestBash('', 'win32', () => false),
    'bash',
  );
  assert.equal(workflowTestBash('', 'linux', assert.fail), 'bash');
});
