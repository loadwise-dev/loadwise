// Every user's perf, rel, sec and a11y run goes through the re-spawned child on a machine with enough memory, while
// the runner's heap cap keeps the rest of the suite on the in-process path. These tests run that child on every
// platform and check what reaches the user: the exit code and the JSON on stdout.
import { isolatedCliEnvironment } from './test-environment.js';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { pathToFileURL } from 'node:url';
import { shouldRespawnWithLargerHeap } from '../../lib/shared/system/heap-limit.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { withoutHeapCap } from './heap-cap.js';
import { tempDirectory } from './temp-project.js';
import { showUnprovenRulesInChildren } from './show-review-first.js';

const bin = path.join(packageRoot, 'dist/bin/loadwise.js');
const respawnLogVariable = 'LOADWISE_TEST_RESPAWN_LOG';
// Loaded into the CLI and its re-spawned child through NODE_OPTIONS; only the child carries the re-spawn marker.
const respawnProbe = `import fs from 'node:fs';
if (process.env.LOADWISE_HEAP_RESPAWNED === '1') {
  if ('DATABASE_URL' in process.env || 'PROD_DATABASE_URL' in process.env) throw new Error('Database variables reached a respawned checker');
  fs.appendFileSync(process.env.${respawnLogVariable}, 'respawned\\n');
}
`;
const commandTimeoutMs = 300_000;
const exitWithFindings = 1;
const exitWithUsageError = 2;

// The findings exit code needs the rules that are hidden by default.
showUnprovenRulesInChildren();
const uncappedEnv = withoutHeapCap(process.env);
// A machine whose default heap is already as large as the recommended one never re-spawns.
const skip = shouldRespawnWithLargerHeap(uncappedEnv) ? false : 'this machine runs the checkers without re-spawning';

// The Go engine runs a checker itself, so no Node child is re-spawned for it.
const checkerRespawns = 0;

function runRespawned(context: TestContext, args: readonly string[]) {
  const directory = tempDirectory(context, 'loadwise-heap-respawn-');
  const probe = path.join(directory, 'respawn-probe.mjs');
  const log = path.join(directory, 'respawn.log');
  fs.writeFileSync(probe, respawnProbe);
  const nodeOptions = [uncappedEnv.NODE_OPTIONS, `--import=${pathToFileURL(probe).href}`].filter(Boolean).join(' ');
  const result = spawnSync(process.execPath, [bin, ...args], {
    cwd: packageRoot,
    encoding: 'utf8',
    windowsHide: true,
    timeout: commandTimeoutMs,
    env: {
      ...isolatedCliEnvironment(directory, uncappedEnv),
      DATABASE_URL: 'fixture',
      PROD_DATABASE_URL: 'fixture',
      NODE_OPTIONS: nodeOptions,
      [respawnLogVariable]: log,
    },
  });
  assert.ifError(result.error);
  const respawns = fs.existsSync(log) ? fs.readFileSync(log, 'utf8').split('\n').filter(Boolean).length : 0;
  return { ...result, respawns };
}

test('a re-spawned perf run keeps the findings exit code and its JSON output', { skip }, (context) => {
  const result = runRespawned(context, ['perf', 'examples/slow.ts', '--json']);
  assert.equal(result.respawns, checkerRespawns);
  assert.equal(result.status, exitWithFindings, result.stderr);
  const report: { findings?: unknown[] } = JSON.parse(result.stdout);
  assert.ok(Array.isArray(report.findings) && report.findings.length > 0);
});

test('checker help and version requests run without re-spawning', { skip }, (context) => {
  for (const args of [
    ['perf', '--help'],
    ['rel', '-h'],
    ['sec', 'deps', '--help'],
  ]) {
    const result = runRespawned(context, args);
    assert.equal(result.respawns, 0, args.join(' '));
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /^Usage:/, args.join(' '));
  }
  const version = runRespawned(context, ['maint', '--version']);
  assert.equal(version.respawns, 0);
  assert.equal(version.status, exitWithUsageError, version.stderr);
});

test('evidence subcommands diagnose invalid arguments without a larger-heap restart', { skip }, (context) => {
  for (const command of ['plan', 'traces']) {
    const result = runRespawned(context, ['perf', command, '--no-such-flag']);
    assert.equal(result.respawns, 0, command);
    assert.equal(result.status, exitWithUsageError, result.stderr);
  }
});

test('a re-spawned perf run keeps the usage error exit code', { skip }, (context) => {
  const result = runRespawned(context, ['perf', '--no-such-flag']);
  assert.equal(result.respawns, checkerRespawns);
  assert.equal(result.status, exitWithUsageError, result.stderr);
});
