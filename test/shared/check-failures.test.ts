import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';

import {
  allowedHeapMegabytes,
  childHeapFlags,
  isHeapExhaustion,
  recommendedHeapMegabytes,
  userSetHeapLimit,
} from '../../lib/shared/system/heap-limit.js';
import { formatGithub } from '../../lib/shared/formats/github.js';
import { runCheck } from '../../lib/shared/check.js';
import { selectPillars } from '../../lib/shared/reporting/pillars.js';
import { runners } from '../../lib/shared/reporting/pillar-runners.js';
import { formatSarif } from '../../lib/shared/formats/sarif.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';

import type { ReportEntry } from '../../lib/shared/types/report-formats.js';
import { isolatedPillarOutput } from '../../lib/performance/cli/scan-outcome.js';
import { sharedSecurityInputs } from '../../lib/performance/cli/shared-security-inputs.js';
import { tempProject } from './temp-project.js';
import { withReviewFirstOptIn } from './show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const bytesPerGigabyte = 1024 ** 3;
const tinyHeapOption = '--max-old-space-size=8';
const findingSource =
  'export function check(keys: string[], raw: string) { const ids: string[] = JSON.parse(raw); return keys.map(key => ids.includes(key)); }';

function project(context: TestContext, files: FileMap) {
  return optedInProject(context, files, { isolate: false, prefix: 'loadwise-check-failures-' });
}

function quietProject(context: TestContext) {
  return project(context, { 'a.ts': 'export const a = 1;\n', 'tsconfig.json': '{"include":["*.ts"]}' });
}

function git(root: string, ...args: string[]) {
  const run = spawnSync('git', args, { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(run.status, 0, run.stderr);
}

// --changed-since requires a Git repository before any checker starts.
function committedQuietProject(context: TestContext) {
  const root = quietProject(context);
  git(root, 'init', '-q');
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'initial');
  return root;
}

function skippedFileProject(context: TestContext) {
  return project(context, {
    'flag.ts': findingSource,
    'broken.ts': 'export const broken = ;',
    'tsconfig.json': '{"compilerOptions":{"target":"ES2022","strict":true},"files":["flag.ts","broken.ts"]}',
  });
}

function loadwise(root: string, args: readonly string[], env: NodeJS.ProcessEnv = {}) {
  const run = spawnSync(process.execPath, [cli, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1', ...env },
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

test('check coverage handles negative crashes and successful silent baseline writes', async (context) => {
  const [checker] = selectPillars({ only: 'maint' });
  let code = -1073741819;
  context.mock.method(runners, checker.name, async () => ({ code, stdout: '', stderr: '' }));
  const output = context.mock.method(console, 'log', () => {});
  context.mock.method(process.stderr, 'write', () => true);
  const coverage: string[] = [];
  const record = (status: string) => coverage.push(status);
  const args = [optedInProject(context), '--only', 'maint', '--json'];
  assert.equal(await runCheck(args, undefined, undefined, record), 2);
  assert.deepEqual(JSON.parse(output.mock.calls[0].arguments[0])._coverage, {
    maintainability: { status: 'incomplete', exitCode: 2 },
  });
  code = 0;
  assert.equal(await runCheck([...args, '--write-baseline'], undefined, undefined, record), 0);
  assert.deepEqual(JSON.parse(output.mock.calls[1].arguments[0]), { maintainability: null });
  assert.deepEqual(coverage, ['incomplete', 'complete']);
});

test('heap limit is a bounded fraction of memory and never below the default', () => {
  assert.equal(recommendedHeapMegabytes(64 * bytesPerGigabyte, 4144), 16384);
  assert.equal(recommendedHeapMegabytes(2 * bytesPerGigabyte, 4144), 4144);
  assert.equal(recommendedHeapMegabytes(16 * bytesPerGigabyte, 2048), Math.floor(16 * 1024 * 0.6));
  assert.equal(recommendedHeapMegabytes(4 * bytesPerGigabyte, 8192), 8192);
});

test('a heap limit the user set is never replaced', () => {
  assert.equal(userSetHeapLimit('--max-old-space-size=2048', []), true);
  assert.equal(userSetHeapLimit('--max_old_space_size=2048', []), true);
  assert.equal(userSetHeapLimit('', ['--max-old-space-size=2048']), true);
  assert.equal(userSetHeapLimit('--trace-warnings', []), false);
  assert.deepEqual(childHeapFlags('--max-old-space-size=2048', []), []);
  assert.deepEqual(childHeapFlags('', ['--max-old-space-size=3000']), ['--max-old-space-size=3000']);
  assert.match(childHeapFlags('', [])[0], /^--max-old-space-size=\d+$/);
  assert.equal(allowedHeapMegabytes([], '--max-old-space-size=2048'), 2048);
  assert.equal(allowedHeapMegabytes(['--max-old-space-size=9000'], ''), 9000);
});

test('heap exhaustion needs an abnormal death and the V8 message', () => {
  const dump = 'FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory';
  assert.equal(isHeapExhaustion({ code: 134, signal: null, stderr: dump }), true);
  assert.equal(isHeapExhaustion({ code: null, signal: 'SIGABRT', stderr: dump }), true);
  assert.equal(isHeapExhaustion({ code: 2, signal: null, stderr: dump }), false);
  assert.equal(isHeapExhaustion({ code: 134, signal: null, stderr: 'other crash' }), false);
});

// The parent must not run under the tiny heap, so the launcher sets NODE_OPTIONS only after it has
// started and the checker children it spawns inherit it.
const launcher = `process.env.NODE_OPTIONS = ${JSON.stringify(tinyHeapOption)}; process.argv.splice(1, 0, ${JSON.stringify(cli)}); import(${JSON.stringify(pathToFileURL(cli).href)});`;

function checkWithTinyHeap(root: string, args: readonly string[]) {
  const run = spawnSync(process.execPath, ['-e', launcher, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

const sourceFinding = { ruleId: 'source', message: 'Source finding' };
const contractFinding = { ruleId: 'contract', message: 'Contract finding' };

function runConcurrentCheck(context: TestContext, contractStdout: string, contractCode: number) {
  const mockLauncher = `
    import childProcess from 'node:child_process';
    import { EventEmitter } from 'node:events';
    import { syncBuiltinESMExports } from 'node:module';
    import { PassThrough } from 'node:stream';

    let contractStarted = false;
    childProcess.spawn = (_command, args) => {
      const child = new EventEmitter();
      child.stdout = new PassThrough();
      child.stderr = new PassThrough();
      const isContract = args.includes('contracts');
      if (isContract) contractStarted = true;
      const complete = () => {
        const report = (findings) => ({ code: 0, stdout: JSON.stringify({ scannedFiles: 1, findings }) });
        const source = { performance: report([]), reliability: report([${JSON.stringify(sourceFinding)}]) };
        child.stdout.end(isContract ? ${JSON.stringify(contractStdout)} : JSON.stringify(source));
        child.stderr.end(isContract ? 'contract finished\\n' : 'source observed contract start: ' + contractStarted + '\\n');
        child.emit('close', isContract ? ${contractCode} : 0, null);
      };
      if (isContract) queueMicrotask(complete);
      else setImmediate(complete);
      return child;
    };
    syncBuiltinESMExports();
    process.argv.splice(1, 0, ${JSON.stringify(cli)});
    await import(${JSON.stringify(pathToFileURL(cli).href)});
  `;
  return spawnSync(
    process.execPath,
    ['--input-type=module', '-e', mockLauncher, 'check', '--only', 'perf,rel', '--changed-since', 'HEAD', '--json'],
    {
      cwd: committedQuietProject(context),
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
    },
  );
}

test('changed-since starts the contract child before the shared source report finishes', (context) => {
  const run = runConcurrentCheck(context, JSON.stringify({ findings: [contractFinding] }), 1);
  assert.equal(run.status, 1, run.stderr);
  assert.equal(run.stderr, 'source observed contract start: true\ncontract finished\n');
  assert.deepEqual(JSON.parse(run.stdout).reliability, {
    scannedFiles: 1,
    findings: [sourceFinding, contractFinding],
  });
});

test('invalid contract output preserves a completed source report', (context) => {
  const run = runConcurrentCheck(context, '{"findings":[', 2);
  assert.equal(run.status, 2, run.stderr);
  assert.equal(run.stderr, 'source observed contract start: true\ncontract finished\n');
  assert.deepEqual(JSON.parse(run.stdout).reliability, {
    scannedFiles: 1,
    findings: [sourceFinding],
  });
});

test('a checker that fails in the shared pass reports incomplete and keeps the others', async (context) => {
  const errors = context.mock.method(console, 'error', () => {});
  const unexpected: unknown[] = [];
  const bug = new TypeError('Cannot read properties of undefined');
  const secondBug = new RangeError('Offset is outside the buffer bounds');
  const outputs = await Promise.all([
    isolatedPillarOutput('performance', async () => ({ code: 1, stdout: 'kept\n', findingCount: 1 }), unexpected),
    isolatedPillarOutput(
      'security',
      async () => {
        throw new Error('ENOENT: no such file \u001b[2J');
      },
      unexpected,
    ),
    isolatedPillarOutput(
      'accessibility',
      async () => {
        throw bug;
      },
      unexpected,
    ),
    isolatedPillarOutput(
      'reliability',
      async () => {
        throw secondBug;
      },
      unexpected,
    ),
  ]);
  assert.deepEqual(outputs, [
    { code: 1, stdout: 'kept\n', findingCount: 1 },
    { code: 2, stdout: '' },
    { code: 2, stdout: '' },
    { code: 2, stdout: '' },
  ]);
  // Every failure gets a line naming its checker; bugs are also kept for the CLI's crash reporting with their stacks.
  const lines = errors.mock.calls.map((call) => String(call.arguments[0]));
  assert.equal(lines.length, 3);
  assert.match(lines[0], /^The security checker failed: ENOENT: no such file /);
  assert.ok(!lines[0].includes('\u001b'));
  assert.equal(lines[1], 'The accessibility checker failed: Cannot read properties of undefined');
  assert.equal(lines[2], 'The reliability checker failed: Offset is outside the buffer bounds');
  assert.deepEqual(unexpected, [bug, secondBug]);
});

test('a failed security file scan in the shared pass is kept for the security report alone', async (context) => {
  const missing = path.join(quietProject(context), 'missing');
  const values = { project: missing, workspace: [], ignore: [], online: false, projectDirectory: missing };
  const inputs = await sharedSecurityInputs(values, [], undefined, undefined);
  assert.equal(inputs.files, undefined);
  assert.match(String(inputs.filesError), /ENOENT/);
});

function runWithEnvelope(
  context: TestContext,
  envelope: unknown,
  code: number,
  cache?: { directory: string; root: string },
) {
  const mockLauncher = `
    import childProcess from 'node:child_process';
    import { EventEmitter } from 'node:events';
    import { syncBuiltinESMExports } from 'node:module';
    import { PassThrough } from 'node:stream';

    childProcess.spawn = () => {
      const child = new EventEmitter();
      child.stdout = new PassThrough();
      child.stderr = new PassThrough();
      setImmediate(() => {
        child.stdout.end(${JSON.stringify(JSON.stringify(envelope))});
        child.stderr.end('The security checker failed: boom\\n');
        child.emit('close', ${code}, null);
      });
      return child;
    };
    syncBuiltinESMExports();
    process.argv.splice(1, 0, ${JSON.stringify(cli)});
    await import(${JSON.stringify(pathToFileURL(cli).href)});
  `;
  return spawnSync(
    process.execPath,
    ['--input-type=module', '-e', mockLauncher, 'check', '--only', 'perf,sec', '--json'],
    {
      cwd: cache?.directory ?? quietProject(context),
      encoding: 'utf8',
      env: {
        ...process.env,
        LOADWISE_AGENT: '0',
        LOADWISE_NO_CACHE: cache ? '0' : '1',
        ...(cache && { LOADWISE_SCAN_CACHE_ROOT: cache.root, LOADWISE_SCAN_CACHE_DEBUG: '1' }),
      },
    },
  );
}

test('check treats a malformed shared response as incomplete even with exit 1', (context) => {
  const run = runWithEnvelope(context, {}, 1);
  assert.equal(run.status, 2, run.stderr);
  assert.deepEqual(JSON.parse(run.stdout)._coverage, {
    performance: { status: 'incomplete', exitCode: 2 },
    security: { status: 'incomplete', exitCode: 2 },
  });
});

test('an invalid checker report fails the scan and preserves the other reports', (context) => {
  const clean = { findings: [] };
  const run = runWithEnvelope(
    context,
    {
      performance: { code: 0, stdout: JSON.stringify(clean) },
      security: { code: 0, stdout: '{}' },
    },
    0,
  );
  assert.equal(run.status, 2, run.stderr);
  assert.deepEqual(JSON.parse(run.stdout), {
    performance: clean,
    security: null,
    _coverage: { security: { status: 'incomplete', exitCode: 2 } },
  });
  assert.match(run.stderr, /Security checker produced unreadable output/);
});

test('a malformed shared response is retried before the complete response is cached', (context) => {
  const cache = { directory: quietProject(context), root: project(context, {}) };
  const init = spawnSync('git', ['init', '-q'], { cwd: cache.directory, encoding: 'utf8' });
  assert.equal(init.status, 0, init.stderr);
  const first = runWithEnvelope(context, {}, 1, cache);
  assert.equal(first.status, 2, first.stderr);
  const clean = { code: 0, stdout: JSON.stringify({ scannedFiles: 1, findings: [] }) };
  const partial = runWithEnvelope(context, { performance: clean, security: { code: 2, stdout: '' } }, 1, cache);
  assert.equal(partial.status, 2, partial.stderr);
  assert.deepEqual(JSON.parse(partial.stdout).performance, JSON.parse(clean.stdout));
  const retry = runWithEnvelope(context, { performance: clean, security: clean }, 0, cache);
  assert.equal(retry.status, 0, retry.stderr);
  const replay = runWithEnvelope(context, {}, 1, cache);
  assert.equal(replay.status, 0, replay.stderr);
  assert.match(replay.stderr, /scan cache hit for perf/);
});

test('check keeps the finished reports of a shared child whose other checker failed', (context) => {
  const run = runWithEnvelope(
    context,
    {
      performance: { code: 1, stdout: JSON.stringify({ scannedFiles: 1, findings: [sourceFinding] }) },
      security: { code: 2, stdout: '' },
    },
    2,
  );
  assert.equal(run.status, 2, run.stderr);
  const report = JSON.parse(run.stdout);
  assert.deepEqual(report.performance, { scannedFiles: 1, findings: [sourceFinding] });
  assert.equal(report.security, null);
  assert.deepEqual(report._coverage, { security: { status: 'incomplete', exitCode: 2 } });
  assert.match(run.stderr, /The security checker failed: boom/);
});

// Replaces the checker child with one whose diagnostics hold terminal control characters.
const controlStderrLauncher = `
  import childProcess from 'node:child_process';
  import { EventEmitter } from 'node:events';
  import { syncBuiltinESMExports } from 'node:module';
  import { PassThrough } from 'node:stream';

  childProcess.spawn = () => {
    const child = new EventEmitter();
    child.stdout = new PassThrough();
    child.stderr = new PassThrough();
    setImmediate(() => {
      child.stdout.end(JSON.stringify({ scannedFiles: 1, findings: [] }));
      child.stderr.end('Skipped a\\u001b[2J.ts\\n::warning::kept\\n');
      child.emit('close', 0, null);
    });
    return child;
  };
  syncBuiltinESMExports();
  process.argv.splice(1, 0, ${JSON.stringify(cli)});
  await import(${JSON.stringify(pathToFileURL(cli).href)});
`;

test('checker diagnostics reach the terminal without control characters in structured modes', (context) => {
  const root = quietProject(context);
  for (const args of [
    ['check', '--only', 'perf', '--json'],
    ['check', '--only', 'perf', '--format', 'sarif'],
    ['check', '--only', 'perf', '--format', 'github'],
    ['fix', '--handoff', 'performance'],
  ]) {
    const run = spawnSync(process.execPath, ['--input-type=module', '-e', controlStderrLauncher, ...args], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
    });
    assert.equal(run.status, 0, run.stderr);
    assert.equal(run.stderr, 'Skipped a\uFFFD[2J.ts\n::warning::kept\n', args.join(' '));
  }
});

test('the checkers note shows a config file name without control characters', (context) => {
  const config = 'loadwise\u007f.json';
  const root = project(context, {
    'a.ts': 'export const a = 1;\n',
    'tsconfig.json': '{"include":["*.ts"]}',
    [config]: '{"checkers":["perf"]}',
  });
  const run = loadwise(root, ['check', '--config', config, '--json']);
  assert.equal(run.code, 0, run.stderr);
  assert.match(run.stderr, /Note: "checkers" in .*loadwise\uFFFD\.json lists perf but not rel/);
  assert.ok(!run.stderr.includes('\u007f'), run.stderr);
});

test('--fix on check points to the fix command', (context) => {
  for (const args of [['--fix'], ['check', '--fix']]) {
    const run = loadwise(quietProject(context), args);
    assert.equal(run.code, 2);
    assert.doesNotMatch(run.stderr, /Unexpected Loadwise error/);
    assert.match(run.stderr, /Run `loadwise fix` to preview automatic edits or `loadwise fix --apply` to apply them/);
  }
});

test('a child that runs out of memory gives one clear line and exit 2, never a pass', (context) => {
  const run = checkWithTinyHeap(quietProject(context), ['check', '--only', 'perf', '--json']);
  assert.equal(run.code, 2, run.stderr);
  assert.equal(JSON.parse(run.stdout).performance, null);
  assert.match(run.stderr, /performance checker ran out of memory \(allowed 8 MB\)/);
  assert.match(run.stderr, /NODE_OPTIONS=--max-old-space-size=/);
  assert.doesNotMatch(run.stderr, /Mark-Compact|Native stack/);
  assert.match(run.stderr, /Performance checker produced no result/);
});

test('a crashed child is named in text and JSON output', (context) => {
  const root = quietProject(context);
  const text = checkWithTinyHeap(root, ['check', '--only', 'perf,sec']);
  assert.equal(text.code, 2);
  assert.match(text.stdout, /== Performance ==\nNo result: the performance checker failed/);
  assert.match(text.stdout, /== Security ==\nNo result: the security checker failed/);
  const json = checkWithTinyHeap(root, ['check', '--only', 'perf,sec', '--json']);
  assert.equal(json.code, 2);
  assert.deepEqual(JSON.parse(json.stdout), {
    performance: null,
    security: null,
    _coverage: {
      performance: { status: 'incomplete', exitCode: 2 },
      security: { status: 'incomplete', exitCode: 2 },
    },
  });
  assert.match(json.stderr, /Performance checker produced no result/);
  assert.match(json.stderr, /Security checker produced no result/);
});

test('findings and skippedFiles survive a child that exits 2 for skipped files', (context) => {
  const root = skippedFileProject(context);
  const json = loadwise(root, ['check', '--only', 'perf,sec', '--json']);
  assert.equal(json.code, 2, json.stderr);
  const { performance, security, _coverage } = JSON.parse(json.stdout);
  assert.deepEqual(_coverage, {
    performance: { status: 'incomplete', exitCode: 2 },
    security: { status: 'incomplete', exitCode: 2 },
  });
  assert.ok(performance.findings.length >= 1);
  assert.equal(performance.skippedFiles.length, 1);
  assert.equal(performance.skippedFiles[0].file.endsWith('broken.ts'), true);
  assert.equal(security.skippedFiles.length, 1);
  assert.match(json.stderr, /broken\.ts/);
  const text = loadwise(root, ['check', '--only', 'perf,sec']);
  assert.equal(text.code, 2);
  assert.match(text.stdout, /flag\.ts/);
  assert.doesNotMatch(text.stdout, /No result/);
  assert.doesNotMatch(text.stdout, /Preview automatic fixes/);
});

test('sarif and github formats keep findings and list skipped files', (context) => {
  const root = skippedFileProject(context);
  const sarifRun = loadwise(root, ['check', '--only', 'perf', '--format', 'sarif']);
  assert.equal(sarifRun.code, 2, sarifRun.stderr);
  const [performanceRun] = JSON.parse(sarifRun.stdout).runs;
  assert.ok(performanceRun.results.length >= 1);
  assert.equal(performanceRun.invocations[0].executionSuccessful, false);
  const notifications = performanceRun.invocations[0].toolExecutionNotifications;
  assert.match(notifications[0].message.text, /broken\.ts/);
  assert.equal(notifications.at(-1).message.text, 'Incomplete checker run (exit 2).');
  const github = loadwise(root, ['check', '--only', 'perf', '--format', 'github']);
  assert.equal(github.code, 2);
  assert.match(github.stdout, /::(warning|error|notice) file=flag\.ts/);
  assert.match(github.stdout, /::warning file=broken\.ts,title=skipped-file::/);
});

test('format helpers add skipped files only when a report has them', () => {
  const entry: ReportEntry = { pillar: 'performance', root: '.', repositoryDirectory: '.', report: { findings: [] } };
  assert.equal(formatGithub([entry]), '');
  assert.equal(JSON.parse(formatSarif([entry])).runs[0].invocations, undefined);
});
