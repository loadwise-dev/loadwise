import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';

import { tempDirectory, tempProject } from '../shared/temp-project.js';

const modestHeapOption = '--max-old-space-size=192';
const childTimeoutMilliseconds = 60_000;
const libraryUrl = pathToFileURL(path.resolve(import.meta.dirname, '../../lib/maintainability/')).href;

// The heap flag is process-wide, so the scan runs in its own process to leave the test runner alone.
// It is a file rather than `-e` source because the scan workers would inherit `--input-type`.
const scanBetweenProbes = `
  import { once } from 'node:events';
  import os from 'node:os';
  import { Worker } from 'node:worker_threads';

  // The scan keeps one processor for the main thread, so three allow parallel work on any machine.
  os.availableParallelism = () => 3;
  const { scan } = await import(process.argv[2] + '/scan.js');
  const { loadPolicy } = await import(process.argv[2] + '/project.js');

  async function workerHeapLimit() {
    const probe = "const { parentPort } = require('node:worker_threads');"
      + "parentPort.postMessage(require('node:v8').getHeapStatistics().heap_size_limit);";
    const [limit] = await once(new Worker(probe, { eval: true }), 'message');
    return limit;
  }

  const before = await workerHeapLimit();
  let scanThreads = 0;
  const countThread = () => (scanThreads += 1);
  process.on('worker', countThread);
  const { scannedFiles, findings } = await scan(process.cwd(), loadPolicy(undefined, { limits: { largeModuleLines: 1 } }), { parallelFrom: 1 });
  process.off('worker', countThread);
  const after = await workerHeapLimit();
  console.log(JSON.stringify({ before, after, scanThreads, scannedFiles, findings }));
`;

test('a parallel scan keeps the heap limit the caller chose for later workers', (context) => {
  const root = tempProject(
    context,
    {
      'index.ts': "export { value } from './value.js';\n",
      'value.ts': 'export const value = 1;\nexport const other = 2;\n',
    },
    { prefix: 'loadwise-scan-heap-' },
  );
  // The helper lives outside the project so the scan does not count it.
  const helper = path.join(tempDirectory(context, 'loadwise-scan-heap-helper-'), 'scan-between-probes.mjs');
  fs.writeFileSync(helper, scanBetweenProbes);

  const runScan = (workerLimit: string | undefined) =>
    spawnSync(process.execPath, [modestHeapOption, helper, libraryUrl], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
      timeout: childTimeoutMilliseconds,
      // An inherited heap option would compete with the one under test.
      env: { ...process.env, NODE_OPTIONS: '', LOADWISE_MAINT_WORKERS: workerLimit },
    });
  const run = runScan(undefined);
  assert.equal(run.status, 0, run.error?.message ?? run.stderr);

  const { before, after, scanThreads, scannedFiles, findings } = JSON.parse(run.stdout);
  assert.equal(scanThreads, 1, 'only one worker is needed for a single batch');
  assert.equal(scannedFiles, 2);
  assert.equal(after, before);
  const capped = runScan('1');
  assert.equal(capped.status, 0, capped.error?.message ?? capped.stderr);
  const sequential = JSON.parse(capped.stdout);
  assert.equal(sequential.scanThreads, 0);
  assert.equal(sequential.scannedFiles, scannedFiles);
  assert.ok(findings.some((finding: { ruleId: string }) => finding.ruleId === 'large-module'));
  assert.deepEqual(sequential.findings, findings);

  const empty = runScan('');
  assert.equal(empty.status, 0, empty.error?.message ?? empty.stderr);
  const defaultFromEmpty = JSON.parse(empty.stdout);
  assert.equal(defaultFromEmpty.scanThreads, scanThreads);
  assert.equal(defaultFromEmpty.scannedFiles, scannedFiles);
  assert.deepEqual(defaultFromEmpty.findings, findings);

  const rejected = runScan('0');
  assert.equal(rejected.status, 1);
  assert.match(rejected.stderr, /LOADWISE_MAINT_WORKERS must be a positive integer/);
});
