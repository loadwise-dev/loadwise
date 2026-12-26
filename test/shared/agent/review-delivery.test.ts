import assert from 'node:assert/strict';
import { reviewFirstOptInConfig } from '../show-review-first.js';
import { execFile } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { packagePath } from '../../../lib/shared/package-root.js';
import { tempDirectory } from '../temp-project.js';
import { safeCollections } from '../fix/safe-collections.js';

interface CliRun {
  status: number | string;
  stdout: string;
  stderr: string;
}

interface HandoffEvent {
  format: unknown;
  report: unknown;
}

interface PendingReviews {
  files: string[];
}

const bin = packagePath('dist/bin/loadwise.js');
// Only stops a hung CLI. A run takes about 4 s on an idle Windows machine but over 45 s with every core busy, because
// each one loads hundreds of modules in two Node processes; 30 s cut off healthy runs under load.
const cliHangTimeoutMs = 120_000;
const slowSource = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');

function terminalFixture(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-delivery-');
  const state = path.join(root, 'state');
  fs.mkdirSync(state, { mode: 0o700 });
  const env = Object.fromEntries(
    Object.entries(process.env).filter(([name]) =>
      /^(?:path|systemroot|windir|pathext|comspec|home|userprofile|tmp|temp|tmpdir|lang|lc_all)$/i.test(name),
    ),
  );
  Object.assign(env, { LOCALAPPDATA: state, XDG_STATE_HOME: state, XDG_RUNTIME_DIR: state });

  function project(name: string, source: string) {
    const directory = path.join(root, name);
    fs.mkdirSync(directory);
    fs.writeFileSync(path.join(directory, 'package.json'), '{}');
    fs.writeFileSync(path.join(directory, 'tsconfig.json'), '{"files":["entry.ts"]}');
    fs.writeFileSync(path.join(directory, 'entry.ts'), source);
    // `fix` has no --include-contextual option, so the review-first rules in the sample are shown by config.
    fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
    return directory;
  }

  async function run(
    cwd: string,
    args: readonly string[],
    status: number,
    signals: Record<string, string> = {},
  ): Promise<CliRun> {
    const result = await new Promise<CliRun>((resolve) => {
      execFile(
        process.execPath,
        [bin, ...args],
        {
          cwd,
          env: { ...env, ...signals },
          encoding: 'utf8',
          windowsHide: true,
          timeout: cliHangTimeoutMs,
        },
        (error, stdout, stderr) =>
          resolve({ status: error ? (error.code ?? error.signal ?? error.message) : 0, stdout, stderr }),
      );
    });
    assert.equal(result.status, status, result.stderr || result.stdout);
    return result;
  }

  return { project, run };
}

test('a check returns findings directly to its caller and keeps explicit report saving optional', async (context) => {
  const { project, run } = terminalFixture(context);
  const directory = project('consumer', slowSource);
  const args = ['check', '--only', 'perf', '--json'];
  const manual = await run(directory, args, 1);
  const agent = await run(directory, args, 1, { LOADWISE_AGENT: '1' });
  assert.deepEqual(JSON.parse(agent.stdout), JSON.parse(manual.stdout));
  assert.ok(JSON.parse(agent.stdout).performance.findings.length);
  assert.deepEqual(JSON.parse((await run(directory, ['agent', 'pending'], 0)).stdout).files, []);
  assert.equal(fs.readFileSync(path.join(directory, 'entry.ts'), 'utf8'), slowSource);
});

const handoffHeading = 'If you need to hand this run to an agent, paste this message:';

function parseHandoff(stderr: string): { file: string; event: HandoffEvent } {
  const lines = stderr.split(/\r?\n/);
  const heading = lines.indexOf(handoffHeading);
  assert.notEqual(heading, -1, stderr);
  const prompt = lines[heading + 1];
  assert.ok(prompt);
  assert.match(prompt, /^Review this Loadwise run without editing files\./);
  assert.match(prompt, /Never repeat a fix/i);
  const quoted = prompt.match(/"(?:[^"\\]|\\.)*report\.json"/)?.[0];
  assert.ok(quoted, prompt);
  const file: string = JSON.parse(quoted);
  assert.ok(path.isAbsolute(file));
  const id = path.basename(path.dirname(file));
  assert.match(prompt, /loadwise_read_report/);
  assert.match(prompt, /pass each nextOffset as offset until nextOffset is null/);
  assert.ok(prompt.replace(quoted, '').includes(id), prompt);
  return { file, event: JSON.parse(fs.readFileSync(file, 'utf8')) };
}

test('the default review hands off verifiable scoped scan and fix receipts without a live agent', async (context) => {
  const { project, run } = terminalFixture(context);
  const directory = project('consumer', safeCollections);
  const scan = await run(directory, ['--review', '--only', 'perf'], 1);
  const savedScan = parseHandoff(scan.stderr).event;
  assert.equal(savedScan.format, 'json');
  assert.deepEqual(savedScan.report, JSON.parse(scan.stdout));
  const fix = await run(directory, ['fix', 'performance', '--yes', '--json', '--review'], 0);
  assert.equal(JSON.parse(fix.stdout).applied.length, 3);
  assert.deepEqual(parseHandoff(fix.stderr).event.report, JSON.parse(fix.stdout));
  const check = await run(directory, ['check', '--only', 'perf', '--json'], 0);
  assert.ok(!check.stderr.includes(handoffHeading));
  assert.doesNotMatch(check.stderr, /Saved for this project/);
  const pending: PendingReviews = JSON.parse((await run(directory, ['agent', 'pending'], 0)).stdout);
  assert.equal(pending.files.length, 2);
  assert.deepEqual(
    pending.files.map((file) => JSON.parse(fs.readFileSync(file, 'utf8')).report),
    [JSON.parse(scan.stdout), JSON.parse(fix.stdout)],
  );
  const outcomesFile = 'outcomes.json';
  for (const [index, raw] of [scan, fix].entries()) {
    const outcomesPath = path.join(directory, outcomesFile);
    fs.writeFileSync(outcomesPath, JSON.stringify({ outcomes: [] }));
    const reportFile = 'terminal-report.json';
    fs.writeFileSync(path.join(directory, reportFile), raw.stdout);
    const verify = (file: string, status: number) =>
      run(directory, ['agent', 'verify', '--outcomes', outcomesFile, file], status);
    const missing = JSON.parse((await verify(reportFile, 1)).stdout);
    assert.ok(missing.missing.length > 0);
    assert.deepEqual(JSON.parse((await verify(pending.files[index], 1)).stdout), missing);
    fs.writeFileSync(
      outcomesPath,
      JSON.stringify({
        outcomes: missing.missing.map(({ checker, id }: { checker: string; id: string }) => ({
          checker,
          id,
          status: 'verified',
          evidence: 'Matched the saved finding against the terminal report.',
        })),
      }),
    );
    const complete = JSON.parse((await verify(pending.files[index], 0)).stdout);
    assert.deepEqual(complete, JSON.parse((await verify(reportFile, 0)).stdout));
  }
});

test('review keeps explicit rendered output and saves structured findings', async (context) => {
  const { project, run } = terminalFixture(context);
  const directory = project('formatted', slowSource);
  const result = await run(directory, ['check', '--review', '--only', 'perf', '--format', 'markdown'], 1);
  assert.match(result.stdout, /array-repeated-membership/);
  assert.match(result.stdout, /^#/m);
  const event = parseHandoff(result.stderr).event;
  assert.equal(event.format, 'json');
  assert.ok(event.report && typeof event.report === 'object' && 'performance' in event.report);
  const { performance } = event.report;
  assert.ok(performance && typeof performance === 'object' && 'findings' in performance);
  assert.ok(Array.isArray(performance.findings) && performance.findings.length > 0);

  const text = await run(directory, ['check', '--review', '--format', 'text'], 2);
  assert.match(text.stderr, /--review cannot be combined with --format text/);
  assert.equal(text.stdout, '');
  const pending: PendingReviews = JSON.parse((await run(directory, ['agent', 'pending'], 0)).stdout);
  assert.equal(pending.files.length, 1);
});

test('a storage failure keeps the applied-fix report and explains how to share the original edits', async (context) => {
  const { project, run } = terminalFixture(context);
  const directory = project('no-storage', safeCollections);
  const env = {
    LOCALAPPDATA: directory,
    XDG_STATE_HOME: directory,
    TMPDIR: directory,
    TEMP: directory,
    TMP: directory,
  };
  const fix = await run(directory, ['fix', 'performance', '--yes', '--json', '--review'], 0, env);
  assert.equal(JSON.parse(fix.stdout).applied.length, 3);
  assert.match(fix.stderr, /could not save a private handoff/i);
  assert.match(fix.stderr, /fix has already run/);
  assert.ok(!fix.stderr.includes(handoffHeading));
});

test('a temporary handoff offers the exact file when the MCP inbox cannot store it', async (context) => {
  const { project, run } = terminalFixture(context);
  const directory = project('fallback', slowSource);
  const state = path.join(path.dirname(directory), 'state');
  fs.writeFileSync(path.join(state, 'loadwise'), 'occupied');
  const scan = await run(directory, ['check', '--only', 'perf', '--json', '--review'], 1, { TMPDIR: state });
  assert.ok(scan.stderr.includes(handoffHeading));
  const prompt = scan.stderr.split(/\r?\n/).find((line) => line.startsWith('Review this Loadwise run'));
  assert.ok(prompt);
  assert.match(prompt, /Never repeat a fix/);
  assert.doesNotMatch(prompt, /loadwise_read_report/);
  const quoted = prompt.match(/"(?:[^"\\]|\\.)*report\.json"/)?.[0];
  assert.ok(quoted);
  const file: string = JSON.parse(quoted);
  assert.deepEqual(JSON.parse(fs.readFileSync(file, 'utf8')).report, JSON.parse(scan.stdout));
});
