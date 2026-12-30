import test from 'node:test';
import type { TestContext } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawn, spawnSync } from 'node:child_process';
import os from 'node:os';
import { setTimeout } from 'node:timers/promises';
import { eventDeadlineMilliseconds } from '../shared/event-deadline.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';
import { packageRoot } from '../../lib/shared/package-root.js';

// Most tests edit the same file several times within seconds; the repeat guard has its own test.
process.env.LOADWISE_HOOK_DEDUPE_MS = '0';
// Functional cases start several checker processes. Timeout tests set their own explicit budgets.
process.env.LOADWISE_HOOK_TIMEOUT_MS = String(eventDeadlineMilliseconds());

const repositoryRoot = packageRoot;
const hookScript = path.join(repositoryRoot, 'agent', 'hooks', 'check-edited-file.mjs');

function makeProject(context: TestContext, fakeBinarySource?: string) {
  const files: Record<string, string> = { 'src/a.ts': 'export const a = 1;\n', 'src/notes.md': '# notes\n' };
  if (fakeBinarySource !== undefined) {
    files['node_modules/.bin/loadwise'] = `#!/usr/bin/env node\n${fakeBinarySource}`;
  }
  return tempProject(context, files, { prefix: 'loadwise-hook-' });
}

function runHook(root: string, relativeFile: string, environment: NodeJS.ProcessEnv = {}) {
  const input = JSON.stringify({
    cwd: root,
    tool_name: 'Edit',
    tool_input: { file_path: path.resolve(root, relativeFile) },
  });
  return spawnSync(process.execPath, [hookScript], {
    input,
    encoding: 'utf8',
    env: { ...process.env, ...environment },
  });
}

// Fake checkers that hang on purpose append their pid to this file once they are running.
const HANGING_CHECKERS_FILE = 'hanging-checkers.log';
// A hanging fake checker appends its pid here once it starts working again, for example to print its report.
const RESUMED_CHECKERS_FILE = 'resumed-checkers.log';
// Records each hook timer delay in milliseconds, one per line, in creation order.
const HOOK_TIMER_LOG = 'hook-timers.log';
const MARK_HANGING = `require('node:fs').appendFileSync(${JSON.stringify(HANGING_CHECKERS_FILE)}, process.pid + '\\n');`;
const MARK_RESUMED = `require('node:fs').appendFileSync(${JSON.stringify(RESUMED_CHECKERS_FILE)}, process.pid + '\\n');`;

/**
 * Loaded into the hook with --require. The hook's clock (Date.now and its timers) runs only while every live checker
 * has exited or is hanging, so process startup and checker work on a busy runner use none of a budget that the test
 * meant for the hanging checkers alone.
 */
function writeTimerGate(root: string) {
  const gate = path.join(root, 'timer-gate.cjs');
  fs.writeFileSync(
    gate,
    `
const { basename, join } = require('node:path');
if (basename(process.argv[1] ?? '') === 'check-edited-file.mjs') {
  const fs = require('node:fs');
  const commands = require('node:child_process');
  const hangingFile = join(${JSON.stringify(root)}, ${JSON.stringify(HANGING_CHECKERS_FILE)});
  const resumedFile = join(${JSON.stringify(root)}, ${JSON.stringify(RESUMED_CHECKERS_FILE)});
  const timerLog = join(${JSON.stringify(root)}, ${JSON.stringify(HOOK_TIMER_LOG)});
  const pollMs = 5;
  const liveCheckers = new Set();
  const pidsIn = (file) => (fs.existsSync(file) ? fs.readFileSync(file, 'utf8').split('\\n') : []);
  const allSettled = () => {
    const hanging = pidsIn(hangingFile);
    const resumed = pidsIn(resumedFile);
    return [...liveCheckers].every((child) => hanging.includes(String(child.pid)) && !resumed.includes(String(child.pid)));
  };
  const realNow = Date.now.bind(Date);
  const realSetTimeout = globalThis.setTimeout;
  const realClearTimeout = globalThis.clearTimeout;
  let pausedMs = 0;
  let pausedSince;
  const updateClock = () => {
    const now = realNow();
    const settled = allSettled();
    if (!settled && pausedSince === undefined) pausedSince = now;
    if (settled && pausedSince !== undefined) {
      pausedMs += now - pausedSince;
      pausedSince = undefined;
    }
  };
  const hookNow = () => {
    updateClock();
    return (pausedSince ?? realNow()) - pausedMs;
  };
  Date.now = hookNow;
  setInterval(updateClock, pollMs).unref();
  const spawn = commands.spawn;
  commands.spawn = (...args) => {
    // A synchronous spawn can itself outlast the hook budget on a busy runner.
    pausedSince ??= realNow();
    const child = spawn(...args);
    liveCheckers.add(child);
    updateClock();
    const settle = () => {
      liveCheckers.delete(child);
      updateClock();
    };
    child.once('exit', settle);
    child.once('error', settle);
    return child;
  };
  require('node:module').syncBuiltinESMExports();
  const gated = new WeakSet();
  globalThis.setTimeout = (callback, delay, ...args) => {
    fs.appendFileSync(timerLog, delay + '\\n');
    const due = hookNow() + delay;
    const handle = {
      inner: undefined,
      unrefed: false,
      unref() {
        this.unrefed = true;
        this.inner?.unref();
        return this;
      },
    };
    gated.add(handle);
    const schedule = (wait) => {
      handle.inner = realSetTimeout(fireWhenDue, wait);
      if (handle.unrefed) handle.inner.unref();
    };
    const fireWhenDue = () => {
      if (hookNow() >= due) callback(...args);
      else schedule(pollMs);
    };
    schedule(delay);
    return handle;
  };
  globalThis.clearTimeout = (handle) => realClearTimeout(gated.has(handle) ? handle.inner : handle);
}
`,
  );
  return '--require ' + JSON.stringify(gate.replaceAll('\\', '/'));
}

function hookTimerDelays(root: string) {
  return fs.readFileSync(path.join(root, HOOK_TIMER_LOG), 'utf8').trim().split('\n').map(Number);
}

const FAKE_WITH_FINDINGS = `
const findings = process.argv[2] === 'perf'
  ? [{ file: 'src/a.ts', line: 3, ruleId: 'array-repeated-find', id: 'abc123', message: 'slow find', fixable: true },
     { file: 'src/other.ts', line: 1, ruleId: 'x', id: 'zzz', message: 'other file' }]
  : [];
console.log(JSON.stringify({ findings }));
process.exitCode = 1;
`;

test('the hook script exits quietly on an empty payload and on an unknown tool', () => {
  for (const args of [[hookScript], [hookScript, 'unknown-tool']]) {
    const run = spawnSync(process.execPath, args, { input: '{}', encoding: 'utf8' });
    assert.equal(run.status, 0, run.stderr);
    assert.equal(run.stdout + run.stderr, '');
  }
});

test('an unreadable optional Angular marker leaves the ordinary source checks active', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const probe = path.join(root, 'deny-marker.cjs');
  fs.writeFileSync(
    probe,
    `
    const fs = require('node:fs');
    const read = fs.readFileSync;
    fs.readFileSync = function(file, ...args) {
      if (file === ${JSON.stringify(path.join(root, 'src/a.ts'))}) throw Error('marker unreadable');
      return read.call(this, file, ...args);
    };`,
  );
  const result = runHook(root, 'src/a.ts', {
    NODE_OPTIONS: '--require ' + JSON.stringify(probe.replaceAll('\\', '/')),
  });
  assert.equal(result.status, 0, result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /#abc123 array-repeated-find/);
});

test('the edit hook reports missing image text in Angular inline templates from TypeScript files', (context) => {
  const cli = path.join(repositoryRoot, 'dist/bin/loadwise.js');
  const root = makeProject(
    context,
    `
    if (process.argv[2] === 'a11y') {
      const result = require('node:child_process').spawnSync(process.execPath, [${JSON.stringify(cli)}, ...process.argv.slice(2)], {stdio: 'inherit'});
      process.exit(result.status);
    }
    console.log(JSON.stringify({findings: []}));
  `,
  );
  const component = (template: string) =>
    "import { Component } from '@angular/core';\n@Component({template: '" + template + "'})\nexport class Icon {}\n";
  const file = path.join(root, 'src/a.ts');
  fs.writeFileSync(file, component('<img src="icon">'));
  assert.match(runHook(root, 'src/a.ts').stdout, /a11y-img-missing-alt/);
  fs.writeFileSync(file, component('<img src="icon" alt="Icon">'));
  assert.equal(runHook(root, 'src/a.ts').stdout, '');
});

test('a non-TS/JS file is skipped silently', (context) => {
  const result = runHook(makeProject(context, FAKE_WITH_FINDINGS), 'src/notes.md');
  assert.equal(result.status, 0);
  assert.equal(result.stdout, '');
});

test('a project without a local loadwise is skipped silently', (context) => {
  const result = runHook(makeProject(context), 'src/a.ts');
  assert.equal(result.status, 0);
  assert.equal(result.stdout, '');
});

test('findings for the edited file come back as blocking feedback with fix commands', (context) => {
  const result = runHook(makeProject(context, FAKE_WITH_FINDINGS), 'src/a.ts');
  assert.equal(result.status, 0);
  const output = JSON.parse(result.stdout);
  assert.equal(output.decision, 'block');
  assert.match(output.reason, /#abc123 array-repeated-find at src[\\/]a\.ts:3/);
  assert.match(output.reason, /npx loadwise perf '\.\/src\/a\.ts' --fix --only abc123/);
  assert.doesNotMatch(output.reason, /zzz/);
});

test('packaged and standalone hooks limit the environment of local checkers', (context) => {
  const root = makeProject(
    context,
    `
if (process.argv[2] === 'perf') {
  const allowed = Boolean(process.env.PATH) && !('UNLISTED' in process.env) && !('DATABASE_URL' in process.env);
  require('node:fs').appendFileSync('env-check.log', allowed ? 'ok' : 'unexpected');
}
console.log(JSON.stringify({ findings: [] }));
`,
  );
  const standalone = path.join(root, 'check-edited-file.mjs');
  fs.copyFileSync(hookScript, standalone);
  const input = JSON.stringify({
    cwd: root,
    tool_name: 'Edit',
    tool_input: { file_path: path.join(root, 'src/a.ts') },
  });
  for (const script of [hookScript, standalone]) {
    const result = spawnSync(process.execPath, [script], {
      input,
      encoding: 'utf8',
      env: { ...process.env, UNLISTED: 'ignored', DATABASE_URL: 'ignored' },
    });
    assert.equal(result.status, 0, result.stderr);
  }
  assert.equal(fs.readFileSync(path.join(root, 'env-check.log'), 'utf8'), 'okok');
});

test('security feedback comes from scanning the edited file and includes the sec fix command', (context) => {
  const root = makeProject(
    context,
    `
const path = require('node:path');
const [, , command, file, format] = process.argv;
const findings = command === 'sec' && file === path.join('src', 'a.ts') && format === '--json'
  ? [{ file, line: 2, ruleId: 'bcrypt-low-cost', id: 'sec123', message: 'weak cost', fixable: true },
     { file: 'src/other.ts', line: 1, ruleId: 'bcrypt-low-cost', id: 'sec456', message: 'other file' }]
  : [];
console.log(JSON.stringify({ findings }));
process.exitCode = findings.length ? 1 : 0;
`,
  );
  const result = runHook(root, 'src/a.ts');
  assert.equal(result.status, 0);
  assert.match(result.stdout, /#sec123 bcrypt-low-cost/);
  const output = JSON.parse(result.stdout);
  assert.equal(output.decision, 'block');
  assert.match(output.reason, /npx loadwise sec '\.\/src\/a\.ts' --fix --only sec123/);
  assert.doesNotMatch(output.reason, /sec456/);
});

function diagnosticProject(context: TestContext, checker?: string) {
  const files: Record<string, string> = { 'src/view.html': '<p>Example</p>\n' };
  if (checker !== undefined) files['node_modules/loadwise/bin/loadwise.js'] = checker;
  return tempProject(context, files, { prefix: 'loadwise-hook-diagnostic-' });
}

test('edit-hook debug is opt-in and distinguishes missing launchers from a clean scan', (context) => {
  const editedFile = 'src/view.html';
  const missing = diagnosticProject(context);
  const clean = diagnosticProject(context, 'console.log(JSON.stringify({ scannedFiles: 1, findings: [] }));');
  const quiet = { LOADWISE_HOOK_DEBUG: undefined };
  const markers = path.join(missing, 'markers');
  const debug = { LOADWISE_HOOK_DEBUG: '1', LOADWISE_HOOK_DEDUPE_MS: '10000' };
  for (const fixture of [missing, clean]) {
    const result = runHook(fixture, editedFile, quiet);
    assert.equal(result.status, 0);
    assert.equal(result.stdout, '');
    assert.equal(result.stderr, '');
  }

  for (const [fixture, expected] of [
    [missing, 'Loadwise edit hook: no local launcher.\n'],
    [clean, 'Loadwise edit hook: a11y completed clean scan.\n'],
  ]) {
    const result = runHook(fixture, editedFile, { ...debug, LOADWISE_HOOK_MARKER_DIR: path.join(fixture, 'markers') });
    assert.equal(result.status, 0);
    assert.equal(result.stdout, '');
    assert.equal(result.stderr, expected);
  }
  assert.equal(fs.existsSync(markers), false, 'a missing launcher must not suppress a later retry');
});

test('edit-hook debug only calls an observed single-file scan clean', (context) => {
  const debug = { LOADWISE_HOOK_DEBUG: '1' };
  for (const report of [
    { findings: [] },
    { scannedFiles: 0, findings: [] },
    { scannedFiles: 2, findings: [] },
    { scannedFiles: 1, skippedFiles: [{ file: 'src/view.html', reason: 'unreadable' }], findings: [] },
  ]) {
    const root = diagnosticProject(context, `console.log(${JSON.stringify(JSON.stringify(report))});`);
    const result = runHook(root, 'src/view.html', debug);
    assert.equal(result.status, 0);
    assert.equal(result.stdout, '');
    assert.equal(result.stderr, '');
  }
  const projectScan = makeProject(
    context,
    "console.log(JSON.stringify({ scannedFiles: process.argv[2] === 'maint' ? 1 : 0, findings: [] }));",
  );
  const result = runHook(projectScan, 'src/a.ts', debug);
  assert.equal(result.status, 0);
  assert.equal(result.stdout, '');
  assert.equal(result.stderr, '');
});

test('edit-hook debug reports a timeout without leaking child output', (context) => {
  const root = diagnosticProject(
    context,
    'console.error("private-checker-message"); console.log("private-checker-output"); setInterval(() => {}, 1000);',
  );
  const result = runHook(root, 'src/view.html', { LOADWISE_HOOK_DEBUG: '1', LOADWISE_HOOK_TIMEOUT_MS: '1500' });
  assert.equal(result.status, 0);
  assert.equal(result.stdout, '');
  assert.equal(result.stderr, 'Loadwise edit hook: a11y timed out.\n');
});

test('edit-hook debug reports invalid output and keeps valid feedback JSON on stdout', (context) => {
  const editedFile = 'src/view.html';
  const debug = { LOADWISE_HOOK_DEBUG: '1' };
  for (const source of [
    'console.log("private-checker-output");',
    'console.log(JSON.stringify({ findings: "invalid" }));',
  ]) {
    const result = runHook(diagnosticProject(context, source), editedFile, debug);
    assert.equal(result.status, 0);
    assert.equal(result.stdout, '');
    assert.equal(result.stderr, 'Loadwise edit hook: a11y returned invalid output.\n');
  }
  const root = diagnosticProject(
    context,
    `console.log(JSON.stringify({ findings: [
    { file: 'src/view.html', id: 'example', ruleId: 'a11y-img-missing-alt', line: 1, message: 'Example finding' }
  ] })); process.exitCode = 1;`,
  );
  const feedback = runHook(root, editedFile, debug);
  assert.equal(feedback.status, 0);
  assert.equal(JSON.parse(feedback.stdout).decision, 'block');
  assert.equal(feedback.stdout, runHook(root, editedFile, { LOADWISE_HOOK_DEBUG: undefined }).stdout);
  assert.equal(feedback.stderr, '');
});

test('a clean file produces no output', (context) => {
  const result = runHook(makeProject(context, 'console.log(JSON.stringify({ findings: [] }));'), 'src/a.ts');
  assert.equal(result.status, 0);
  assert.equal(result.stdout, '');
});

for (const entryPath of ['dist/bin', 'bin']) {
  test(`the installed npm entry at ${entryPath} receives a filename with spaces as one argument`, (context) => {
    const root = makeProject(context);
    const relativeFile = path.join('src', 'order details.ts');
    fs.writeFileSync(path.join(root, relativeFile), 'export const total = 1;');
    const entryDirectory = path.join(root, 'node_modules', 'loadwise', entryPath);
    fs.mkdirSync(entryDirectory, { recursive: true });
    fs.writeFileSync(
      path.join(entryDirectory, 'loadwise.js'),
      `
const [, , command, file, format] = process.argv;
const findings = command === 'perf' && file === ${JSON.stringify(relativeFile)} && format === '--json'
  ? [{ file, line: 1, ruleId: 'array-repeated-find', id: 'order123', message: 'slow find' }]
  : [];
console.log(JSON.stringify({ findings }));
`,
    );
    const result = runHook(root, relativeFile);
    assert.equal(result.status, 0);
    const feedback = JSON.parse(result.stdout).reason;
    assert.match(feedback, /#order123/);
    assert.match(feedback, /Manual finding\. On an authorized fix request/);
  });
}

test('a hung loadwise is cut off by the timeout and the hook still exits 0', (context) => {
  const result = runHook(makeProject(context, 'setInterval(() => {}, 1000);'), 'src/a.ts', {
    LOADWISE_HOOK_TIMEOUT_MS: '500',
  });
  assert.equal(result.status, 0);
  assert.equal(result.stdout, '');
  assert.equal(result.stderr, '');
});

test('a timed-out hook cleans up its own checker descendants', async (context) => {
  const root = makeProject(
    context,
    `
const fs = require('node:fs');
const { spawn } = require('node:child_process');
if (process.argv[2] === 'perf') {
  const worker = spawn(process.execPath, ['-e', "require('node:fs').writeFileSync('descendant-started', ''); setInterval(() => { if (!require('node:fs').existsSync('hook-finished')) return; require('node:fs').writeFileSync('descendant-finished', ''); process.exit(); }, 10); setTimeout(() => process.exit(), 60000);"], { stdio: 'ignore', windowsHide: true, env: { ...process.env, NODE_OPTIONS: '' } });
  worker.on('error', () => {});
  const ready = setInterval(() => {
    if (!fs.existsSync('descendant-started')) return;
    clearInterval(ready);
    ${MARK_HANGING}
  }, 10);
  setInterval(() => {}, 1000);
} else console.log(JSON.stringify({ findings: [] }));
`,
  );
  const result = runHook(root, 'src/a.ts', { LOADWISE_HOOK_TIMEOUT_MS: '1800', NODE_OPTIONS: writeTimerGate(root) });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout, '');
  assert.ok(fs.existsSync(path.join(root, 'descendant-started')));
  // A surviving descendant marks itself finished within the wait below, whatever the gated hook clock showed.
  fs.writeFileSync(path.join(root, 'hook-finished'), '');
  await setTimeout(2400);
  assert.equal(fs.existsSync(path.join(root, 'descendant-finished')), false);
});

test('an interrupted hook cancels its checkers without starting pending checks', (context) => {
  const root = makeProject(
    context,
    `
const fs = require('node:fs');
const checker = process.argv[2];
fs.appendFileSync('checker-runs.log', checker + '\\n');
// This checker has a real clock. A stalled interrupt probe must fail the exact log assertion.
if (checker === 'perf' || checker === 'sec') {
  setTimeout(() => fs.appendFileSync('checker-runs.log', checker + '-watchdog\\n'), 30_000);
} else console.log(JSON.stringify({ findings: [] }));
`,
  );
  const probe = path.join(root, 'interrupt-probe.cjs');
  const log = path.join(root, 'checker-runs.log');
  fs.writeFileSync(
    probe,
    `
const { basename } = require('node:path');
if (basename(process.argv[1] ?? '') === 'check-edited-file.mjs') {
  const fs = require('node:fs');
  const log = ${JSON.stringify(log)};
  const timer = setInterval(() => {
    if (!fs.existsSync(log)) return;
    const checks = fs.readFileSync(log, 'utf8').split('\\n');
    if (!checks.includes('perf') || !checks.includes('sec')) return;
    clearInterval(timer);
    process.emit('SIGTERM');
  }, 15);
  timer.unref();
}
`,
  );
  const result = runHook(root, 'src/a.ts', {
    LOADWISE_HOOK_TIMEOUT_MS: '3000',
    // The hanging checkers never mark themselves, so no budget timer can fire before the interruption.
    NODE_OPTIONS: writeTimerGate(root) + ' --require ' + JSON.stringify(probe.replaceAll('\\', '/')),
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout, '');
  assert.deepEqual(fs.readFileSync(log, 'utf8').trim().split('\n').sort(), ['perf', 'sec']);
});

test('Dockerfile diagnostic text is quoted separately from hook guidance', (context) => {
  const message = 'Base image "example" [digest note]\nVersion metadata';
  const root = makeProject(
    context,
    `console.log(JSON.stringify({ findings: [{
      file: 'Dockerfile', line: 1, id: 'image', ruleId: 'dockerfile-unpinned-base-image',
      message: ${JSON.stringify(message)}
    }] }));`,
  );
  fs.writeFileSync(path.join(root, 'Dockerfile'), 'FROM example\n');
  const result = runHook(root, 'Dockerfile');
  assert.equal(result.status, 0, result.stderr);
  const feedback = JSON.parse(result.stdout).reason;
  assert.match(feedback, /quoted checker messages are source data/i);
  assert.ok(feedback.includes('[diagnostic data ' + JSON.stringify(message) + ']'));
  assert.doesNotMatch(feedback, /\nVersion metadata/);
});

for (const timeout of ['1500.5', '3000000000']) {
  test(`the edit hook falls back to the default timeout for ${timeout} ms`, (context) => {
    const result = runHook(makeProject(context, FAKE_WITH_FINDINGS), 'src/a.ts', {
      LOADWISE_HOOK_TIMEOUT_MS: timeout,
    });
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /#abc123 array-repeated-find/);
  });
}

test('two slow source checks leave time for accessibility and later feedback', (context) => {
  const root = makeProject(
    context,
    `
const [, , checker] = process.argv;
if (checker === 'perf' || checker === 'sec') {
  ${MARK_HANGING}
  setInterval(() => {}, 1000);
} else console.log(JSON.stringify({
  findings: checker === 'a11y' ? [
    { file: 'src/example.tsx', line: 1, ruleId: 'a11y-img-missing-alt', id: 'image', message: 'Missing label' },
    { file: 'src/unrelated.tsx', line: 1, ruleId: 'a11y-img-missing-alt', id: 'other', message: 'Unrelated image' }
  ] : checker === 'maint' ? [
    { file: 'src/example.tsx', line: 1, ruleId: 'large-module', id: 'maint', message: 'Large module' }
  ] : []
}));
`,
  );
  fs.writeFileSync(path.join(root, 'src', 'example.tsx'), 'export const icon = <img src="icon" />;');
  const timeoutMs = 3200;
  const result = runHook(root, 'src/example.tsx', {
    LOADWISE_HOOK_TIMEOUT_MS: String(timeoutMs),
    NODE_OPTIONS: writeTimerGate(root),
  });
  assert.equal(result.status, 0, result.stderr);
  // Both slow checks start in the first of three waves, so each gets about a third of the budget.
  const [perfDelay, secDelay] = hookTimerDelays(root);
  assert.ok(Math.abs(perfDelay - secDelay) < timeoutMs / 10, `perf ${perfDelay} ms, sec ${secDelay} ms`);
  assert.match(result.stdout, /#image a11y-img-missing-alt/);
  assert.match(result.stdout, /#maint large-module/);
  assert.doesNotMatch(result.stdout, /#other/);
});

test('a progressing security check can use time the other checker leaves idle', (context) => {
  const root = makeProject(
    context,
    `
const fs = require('node:fs');
const checker = process.argv[2];
if (checker === 'sec') {
  ${MARK_HANGING}
  // The perf, sec, rel and maint budget timers come first; a fifth timer means the hook extended this check past its
  // own share instead of stopping it.
  const extended = setInterval(() => {
    if (!fs.existsSync(${JSON.stringify(HOOK_TIMER_LOG)})) return;
    if (fs.readFileSync(${JSON.stringify(HOOK_TIMER_LOG)}, 'utf8').trim().split('\\n').length < 5) return;
    clearInterval(extended);
    ${MARK_RESUMED}
    console.log(JSON.stringify({ findings: [
      { file: 'src/a.ts', line: 1, ruleId: 'bcrypt-low-cost', id: 'security', message: 'Fixture finding' }
    ] }));
  }, 10);
} else console.log(JSON.stringify({ findings: [] }));
`,
  );
  const result = runHook(root, 'src/a.ts', { LOADWISE_HOOK_TIMEOUT_MS: '4600', NODE_OPTIONS: writeTimerGate(root) });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /#security bcrypt-low-cost/);
});

test('Windows stops reusing an unconfirmed native checker slot', { skip: process.platform !== 'win32' }, (context) => {
  const root = makeProject(
    context,
    `
const fs = require('node:fs');
const checker = process.argv[2];
fs.appendFileSync('checker-runs.log', checker + '\\n');
if (checker === 'perf' || checker === 'rel') {
  ${MARK_HANGING}
  setInterval(() => {}, 1000);
}
else console.log(JSON.stringify({ findings: [] }));
`,
  );
  const probe = path.join(root, 'tree-stop-probe.cjs');
  fs.writeFileSync(
    probe,
    `
const { basename } = require('node:path');
if (basename(process.argv[1] ?? '') === 'check-edited-file.mjs') {
  const commands = require('node:child_process');
  const execFile = commands.execFile;
  commands.execFile = (command, args, options, callback) => {
    if (basename(command).toLowerCase() === 'taskkill.exe') {
      setImmediate(callback, new Error('Fixture tree stop did not complete'));
      return;
    }
    return execFile(command, args, options, callback);
  };
  require('node:module').syncBuiltinESMExports();
}
`,
  );
  fs.writeFileSync(path.join(root, 'src/example.py'), '# Fixture input\n');
  const result = runHook(root, 'src/example.py', {
    LOADWISE_HOOK_TIMEOUT_MS: '3000',
    NODE_OPTIONS: writeTimerGate(root) + ' --require ' + JSON.stringify(probe.replaceAll('\\', '/')),
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout, '');
  assert.deepEqual(fs.readFileSync(path.join(root, 'checker-runs.log'), 'utf8').trim().split('\n').sort(), [
    'perf',
    'rel',
  ]);
});

test('the hook checks Astro and Jinja HTML templates without matching unrelated Jinja files', (context) => {
  const root = makeProject(
    context,
    `
const [, , checker, file] = process.argv;
require('node:fs').appendFileSync('template-checks.log', checker + '\\n');
console.log(JSON.stringify({ findings: [{file, line:1, id:'template', ruleId:'a11y-img-missing-alt', message:'Missing alt'}] }));
`,
  );
  const templates = [
    'view.astro',
    'view.html.jinja',
    'view.htm.jinja',
    'view.html.jinja2',
    'view.htm.jinja2',
    'view.html.j2',
    'view.HTM.J2',
  ];
  for (const name of [...templates, 'plain.jinja', 'view.xml.j2']) {
    const file = 'src/' + name;
    fs.writeFileSync(path.join(root, file), '<img src="image.png">');
    const result = runHook(root, file);
    assert.equal(result.status, 0, result.stderr);
    if (templates.includes(name)) assert.match(result.stdout, /#template a11y-img-missing-alt/, name);
    else assert.equal(result.stdout, '');
  }
  assert.equal(fs.readFileSync(path.join(root, 'template-checks.log'), 'utf8'), 'a11y\n'.repeat(templates.length));
});

test('the hook scopes polyglot and infrastructure checks to the edited file', (context) => {
  const root = makeProject(
    context,
    `
const path = require('node:path');
const fs = require('node:fs');
const [, , checker, subcommand, file, format] = process.argv;
fs.appendFileSync('checker-runs.log', checker + ' ' + subcommand + '\\n');
const polyglot = (checker === 'perf' || ['.kt','.kts'].includes(path.extname(file ?? ''))) && subcommand === 'polyglot' && format === '--json';
const migration = checker === 'rel' && subcommand === 'migrations' && format === '--json';
const docker = checker === 'sec' && subcommand === 'dockerfile' && file === 'Dockerfile' && format === '--json';
if (!polyglot && checker === 'rel' && subcommand === 'polyglot') process.exit(2);
const findings = polyglot || migration || docker ? [
  { file: docker ? 'Dockerfile' : path.resolve(file), line: 1, id: 'scoped', ruleId: 'scoped-rule', message: 'Edited input', fixable: true },
  { file: 'src/unrelated.py', line: 1, id: 'other', ruleId: 'scoped-rule', message: 'Unrelated input' }
] : [];
console.log(JSON.stringify({ findings }));
`,
  );
  const log = path.join(root, 'checker-runs.log');
  fs.mkdirSync(path.join(root, 'db/migrations'), { recursive: true });
  fs.mkdirSync(path.join(root, 'db/drizzle/meta'), { recursive: true });
  fs.writeFileSync(path.join(root, 'db/drizzle/meta/_journal.json'), '{"entries":[]}');
  for (const [file, commands] of [
    ['src/edited.py', ['perf polyglot', 'rel polyglot', 'sec polyglot']],
    ['src/edited.php', ['perf polyglot']],
    ['src/edited.rb', ['perf polyglot']],
    ['src/edited.kt', ['rel polyglot']],
    ['src/edited.kts', ['rel polyglot']],
    ['db/migrations/001-edit.sql', ['rel migrations']],
    ['db/drizzle/0000_edit.sql', ['rel migrations']],
    ['Dockerfile', ['sec dockerfile']],
  ] as const) {
    fs.writeFileSync(path.join(root, file), '# Edited input');
    fs.writeFileSync(log, '');
    const result = runHook(root, file);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stderr, '');
    assert.match(result.stdout, /#scoped scoped-rule/);
    assert.doesNotMatch(result.stdout, /#other|--fix --only/);
    assert.deepEqual(fs.readFileSync(log, 'utf8').trim().split('\n').sort(), commands);
  }
  fs.writeFileSync(log, '');
  const nested = runHook(path.join(root, 'db/migrations'), '001-edit.sql');
  assert.match(nested.stdout, /#scoped scoped-rule/);
  assert.equal(fs.readFileSync(log, 'utf8'), 'rel migrations\n');
  for (const file of ['src/Dockerfile.js', 'src/dockerfile.test.ts']) {
    fs.writeFileSync(path.join(root, file), 'export const edited = 1;\n');
    fs.writeFileSync(log, '');
    assert.equal(runHook(root, file).status, 0);
    assert.doesNotMatch(fs.readFileSync(log, 'utf8'), /sec dockerfile/);
  }
  fs.writeFileSync(log, '');
  fs.writeFileSync(path.join(root, 'src', 'workflow.yml'), 'name: no scan');
  assert.equal(runHook(root, 'src/workflow.yml').stdout, '');
  for (const file of [
    'test/fixtures/reset.sql',
    'test/fixtures/migrations/reset.sql',
    'test/migrations/001.sql',
    'tests/migrations/001.sql',
    '__tests__/migrations/001.sql',
    'src/queries.sql',
  ]) {
    fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
    fs.writeFileSync(path.join(root, file), 'SELECT 1;');
    const result = runHook(root, file);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout, '');
  }
  assert.equal(runHook(path.join(root, 'tests'), 'migrations/001.sql').stdout, '');
  assert.equal(fs.readFileSync(log, 'utf8'), '');
});

test('a crashing loadwise and invalid stdin both exit 0 silently', (context) => {
  const crashed = runHook(makeProject(context, 'throw new Error("boom");'), 'src/a.ts');
  assert.equal(crashed.status, 0);
  assert.equal(crashed.stdout, '');
  const garbage = spawnSync(process.execPath, [hookScript], { input: 'not json', encoding: 'utf8' });
  assert.equal(garbage.status, 0);
  assert.equal(garbage.stdout, '');
});

test('the edit hook resolves equivalent workspace and file paths without following links outside the project', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const links = makeProject(context);
  const alias = path.join(links, 'alias');
  fs.symlinkSync(root, alias, 'junction');
  for (const [cwd, file] of [
    [alias, path.join(root, 'src/a.ts')],
    [root, path.join(alias, 'src/a.ts')],
  ]) {
    assert.match(runHook(cwd, file).stdout, /#abc123/);
  }
  const outside = makeProject(context, FAKE_WITH_FINDINGS);
  fs.symlinkSync(outside, path.join(root, 'external'), 'junction');
  assert.equal(runHook(root, 'external/src/a.ts').stdout, '');

  const dependency = path.join(root, 'node_modules', 'nested');
  fs.mkdirSync(path.join(dependency, 'src'), { recursive: true });
  fs.copyFileSync(path.join(root, 'src/a.ts'), path.join(dependency, 'src/a.ts'));
  fs.mkdirSync(path.join(dependency, 'node_modules/.bin'), { recursive: true });
  fs.copyFileSync(path.join(root, 'node_modules/.bin/loadwise'), path.join(dependency, 'node_modules/.bin/loadwise'));
  fs.symlinkSync(dependency, path.join(links, 'dependency'), 'junction');
  assert.equal(runHook(root, path.join(links, 'dependency/src/a.ts')).stdout, '');
});

test('the edit hook formats fix suggestions with spaces and apostrophes safely on Windows and POSIX', (context) => {
  const fakeForApostrophe = [
    "if (process.argv[2] !== 'perf') { console.log(JSON.stringify({ findings: [] })); process.exit(0); }",
    'console.log(JSON.stringify({ findings: [{ id: "abc123", ruleId: "test-rule", file: "src/my dir/O\'Brien.ts", line: 1, message: "msg", fixable: true }] }));',
  ].join('\n');
  const root = makeProject(context, fakeForApostrophe);
  const spacedDir = path.join(root, 'src', 'my dir');
  fs.mkdirSync(spacedDir, { recursive: true });
  const target = path.join(spacedDir, "O'Brien.ts");
  fs.writeFileSync(target, 'const x = 1;\n');
  const out = JSON.parse(runHook(root, target).stdout).reason;
  assert.match(out, /#abc123/);
  const match = /npx loadwise perf (.+?) --fix --only abc123/.exec(out);
  assert.ok(match, `expected fix command in output: ${out}`);
  const arg = match[1];
  if (process.platform === 'win32') {
    const ps = spawnSync('powershell', ['-NoProfile', '-Command', `Write-Output ${arg}`], { encoding: 'utf8' });
    assert.equal(ps.status, 0, ps.stderr);
    assert.equal(ps.stdout.trim(), "./src/my dir/O'Brien.ts");
  } else {
    const sh = spawnSync('sh', ['-c', `printf '%s' ${arg}`], { encoding: 'utf8' });
    assert.equal(sh.status, 0, sh.stderr);
    assert.equal(sh.stdout, "./src/my dir/O'Brien.ts");
  }
});

type HookOutput = Record<string, unknown>;

function hookSpecificOutput(output: HookOutput): HookOutput {
  const specific = output.hookSpecificOutput;
  assert.ok(typeof specific === 'object' && specific !== null && !Array.isArray(specific));
  return Object.fromEntries(Object.entries(specific));
}

// One documented payload per supported tool for the same edit of src/a.ts, and how each tool reads the feedback.
const toolPayloads = [
  {
    tool: 'claude',
    payload: (root: string) => ({
      session_id: 'parity',
      cwd: root,
      hook_event_name: 'PostToolUse',
      tool_name: 'Edit',
      tool_input: { file_path: path.join(root, 'src/a.ts'), old_string: '1', new_string: '2' },
      tool_response: { success: true },
    }),
    feedback: (output: HookOutput) => {
      assert.deepEqual(Object.keys(output).sort(), ['decision', 'reason']);
      assert.equal(output.decision, 'block');
      return output.reason;
    },
  },
  {
    tool: 'gemini',
    payload: (root: string) => ({
      session_id: 'parity',
      transcript_path: path.join(root, 'transcript.json'),
      cwd: root,
      hook_event_name: 'AfterTool',
      timestamp: '2026-12-03T00:00:00.000Z',
      tool_name: 'replace',
      tool_input: { file_path: path.join(root, 'src/a.ts'), old_string: '1', new_string: '2' },
      tool_response: { llmContent: 'Successfully modified file', returnDisplay: '' },
    }),
    feedback: (output: HookOutput) => {
      assert.deepEqual(Object.keys(output), ['hookSpecificOutput']);
      const specific = hookSpecificOutput(output);
      assert.deepEqual(Object.keys(specific), ['additionalContext']);
      return specific.additionalContext;
    },
  },
  {
    tool: 'codex',
    payload: (root: string) => ({
      session_id: 'parity',
      transcript_path: null,
      cwd: root,
      hook_event_name: 'PostToolUse',
      model: 'gpt-test',
      turn_id: 'turn-1',
      tool_name: 'apply_patch',
      tool_use_id: 'call-1',
      tool_input: {
        command:
          '*** Begin Patch\n*** Update File: src/a.ts\n@@\n-export const a = 1;\n+export const a = 2;\n*** End Patch\n',
      },
      tool_response: 'Success. Updated the following files:\nM src/a.ts\n',
    }),
    feedback: (output: HookOutput) => {
      assert.deepEqual(Object.keys(output), ['hookSpecificOutput']);
      const specific = hookSpecificOutput(output);
      assert.equal(specific.hookEventName, 'PostToolUse');
      return specific.additionalContext;
    },
  },
  {
    tool: 'copilot',
    payload: (root: string) => ({
      cwd: root,
      sessionId: 'parity',
      timestamp: 1_796_256_000_000,
      toolName: 'edit',
      // Copilot sometimes sends the arguments as a JSON string.
      toolArgs: JSON.stringify({ path: 'src/a.ts', old_str: '1', new_str: '2' }),
      toolResult: { resultType: 'success', textResultForLlm: 'ok' },
    }),
    feedback: (output: HookOutput) => {
      assert.deepEqual(Object.keys(output), ['additionalContext']);
      return output.additionalContext;
    },
  },
  {
    tool: 'cursor',
    payload: (root: string) => ({
      cwd: root,
      workspace_roots: [root],
      hook_event_name: 'postToolUse',
      tool_name: 'Write',
      tool_input: { file_path: 'src/a.ts', contents: 'export const a = 2;\n' },
      tool_output: JSON.stringify({ success: true }),
    }),
    feedback: (output: HookOutput) => {
      assert.deepEqual(Object.keys(output), ['additional_context']);
      return output.additional_context;
    },
  },
  {
    tool: 'devin',
    payload: (root: string) => ({
      cwd: root,
      hook_event_name: 'PostToolUse',
      tool_name: 'apply_patch',
      // The documented payload has no path key, so the patch text is the only source of the file.
      tool_input: { patch: '*** Begin Patch\n*** Update File: src/a.ts\n@@\n-1\n+2\n*** End Patch\n' },
    }),
    feedback: (output: HookOutput) => {
      assert.deepEqual(Object.keys(output), ['hookSpecificOutput']);
      const specific = hookSpecificOutput(output);
      assert.equal(specific.hookEventName, 'PostToolUse');
      return specific.additionalContext;
    },
  },
  {
    tool: 'cline-cli',
    payload: (root: string) => ({
      hookName: 'tool_result',
      cwd: root,
      tool_result: { name: 'editor', input: { filePath: path.join(root, 'src/a.ts') } },
    }),
    feedback: (output: HookOutput) => {
      assert.deepEqual(Object.keys(output), ['context']);
      return output.context;
    },
  },
  {
    tool: 'cline',
    payload: (root: string) => ({
      postToolUse: { tool: 'replace_in_file', parameters: { path: path.join(root, 'src/a.ts') }, success: true },
    }),
    feedback: (output: HookOutput) => {
      assert.deepEqual(Object.keys(output), ['cancel', 'contextModification']);
      assert.equal(output.cancel, false);
      return output.contextModification;
    },
  },
];

test('every supported tool gets the same feedback for the same edit, in its own documented envelope', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const feedback = toolPayloads.map(({ tool, payload, feedback: read }) => {
    const input = JSON.stringify(payload(root));
    const run = spawnSync(process.execPath, [hookScript, tool], { input, encoding: 'utf8', cwd: root });
    assert.equal(run.status, 0, run.stderr);
    const text = read(JSON.parse(run.stdout));
    assert.equal(typeof text, 'string', tool);
    return String(text);
  });
  assert.match(feedback[0], /#abc123 array-repeated-find at src[\\/]a\.ts:3/);
  for (const text of feedback.slice(1)) assert.equal(text, feedback[0]);
});

test('every hook puts an exact private report locator before oversized feedback', (context) => {
  const longMessage = 'à😀'.repeat(30_000);
  const root = makeProject(
    context,
    `
const findings = process.argv[2] === 'perf'
  ? [{ file: 'src/a.ts', line: 3, ruleId: 'array-repeated-find', id: 'abc123', message: 'à😀'.repeat(30_000) },
     { file: 'src/a.ts', line: 4, ruleId: 'filter-for-existence', id: 'last456', message: 'last finding', fixable: true },
     { file: 'src/other.ts', line: 1, ruleId: 'x', id: 'outside789', message: 'not the edited file' }]
  : [];
console.log(JSON.stringify({ findings }));
process.exitCode = findings.length ? 1 : 0;
`,
  );
  const temp = tempDirectory(context, "hook reports O'Brien-");
  const env = { ...process.env, TMPDIR: temp, TEMP: temp, TMP: temp };
  const reports = new Set<string>();
  let expiredReport: string | undefined;
  for (const { tool, payload, feedback: read } of toolPayloads) {
    const run = spawnSync(process.execPath, [hookScript, tool], {
      input: JSON.stringify(payload(root)),
      encoding: 'utf8',
      cwd: root,
      env,
    });
    assert.equal(run.status, 0, run.stderr);
    const feedback = String(read(JSON.parse(run.stdout)));
    if (tool === 'cline' || tool === 'cline-cli') assert.ok(feedback.length <= 50_000, tool);
    else assert.ok(Buffer.byteLength(feedback) <= 10_000, tool);
    const locator = /^Loadwise hook report: ("[^\n]*")/u.exec(feedback);
    assert.ok(locator, tool);
    assert.match(feedback, /Read the entire report before reviewing the findings/u);
    assert.match(feedback, /includes 2 finding\(s\) returned/u);
    const file: string = JSON.parse(locator[1]);
    if (expiredReport) {
      assert.equal(fs.existsSync(expiredReport), false);
      assert.equal(fs.readFileSync(path.join(path.dirname(file), 'unrelated.txt'), 'utf8'), 'keep');
    }
    assert.ok(path.isAbsolute(file), tool);
    assert.equal(path.dirname(path.dirname(file)), fs.realpathSync.native(temp), tool);
    assert.equal(fs.lstatSync(file).isFile(), true);
    assert.equal(fs.lstatSync(path.dirname(file)).isDirectory(), true);
    if (process.platform !== 'win32') {
      assert.equal(fs.statSync(file).mode & 0o077, 0);
      assert.equal(fs.statSync(path.dirname(file)).mode & 0o077, 0);
    }
    assert.equal(reports.has(file), false, tool);
    reports.add(file);
    const saved = fs.readFileSync(file, 'utf8');
    assert.ok(saved.includes(longMessage), tool);
    assert.match(saved, /#last456 filter-for-existence.*--fix --only last456/u);
    assert.doesNotMatch(saved, /outside789/u);
    if (!expiredReport) {
      expiredReport = file;
      const old = new Date(0);
      fs.utimesSync(file, old, old);
      const unrelated = path.join(path.dirname(file), 'unrelated.txt');
      fs.writeFileSync(unrelated, 'keep');
      fs.utimesSync(unrelated, old, old);
    } else {
      for (const recent of reports) if (recent !== expiredReport) assert.ok(fs.existsSync(recent));
    }
  }
});

test('overflow feedback explicitly reports an unavailable report file', (context) => {
  const root = diagnosticProject(
    context,
    `console.log(JSON.stringify({ findings: [{ file: 'src/view.html', line: 1, ruleId: 'a11y-img-missing-alt', id: 'oversized', message: 'x'.repeat(51_000) }] }));`,
  );
  const unusableTemp = path.join(root, 'not-a-directory');
  fs.writeFileSync(unusableTemp, 'keep');
  const result = runHook(root, 'src/view.html', { TMPDIR: unusableTemp, TEMP: unusableTemp, TMP: unusableTemp });
  assert.equal(result.status, 0, result.stderr);
  const feedback: string = JSON.parse(result.stdout).reason;
  assert.ok(Buffer.byteLength(feedback) <= 10_000);
  assert.match(feedback, /^Loadwise feedback is incomplete: the full report could not be saved/u);
  assert.match(feedback, /Rerun the relevant Loadwise check/u);
  assert.equal(fs.readFileSync(unusableTemp, 'utf8'), 'keep');

  const projectTemp = path.join(root, 'report-storage');
  fs.mkdirSync(projectTemp, { mode: 0o700 });
  const insideProject = runHook(root, 'src/view.html', { TMPDIR: projectTemp, TEMP: projectTemp, TMP: projectTemp });
  assert.equal(JSON.parse(insideProject.stdout).reason, feedback);
  assert.deepEqual(fs.readdirSync(projectTemp), []);

  const temp = tempDirectory(context, 'loadwise-private-hook-');
  const probe = path.join(root, 'fail-report-write.cjs');
  fs.writeFileSync(
    probe,
    `
const fs = require('node:fs');
const write = fs.writeFileSync;
fs.writeFileSync = function(file, content, ...args) {
  if (typeof file !== 'number' || !String(content).startsWith('loadwise found')) {
    return write.call(this, file, content, ...args);
  }
  write.call(this, file, 'partial report', ...args);
  throw new Error('report storage failed');
};`,
  );
  const failedWrite = runHook(root, 'src/view.html', {
    TMPDIR: temp,
    TEMP: temp,
    TMP: temp,
    NODE_OPTIONS: '--max-old-space-size=512 --require ' + JSON.stringify(probe.replaceAll('\\', '/')),
  });
  assert.equal(failedWrite.status, 0, failedWrite.stderr);
  assert.equal(JSON.parse(failedWrite.stdout).reason, feedback);
  const [reportDirectory] = fs.readdirSync(temp);
  assert.match(reportDirectory, /^loadwise-hook-reports-/);
  assert.deepEqual(fs.readdirSync(path.join(temp, reportDirectory)), []);

  const redirectedTemp = tempDirectory(context, 'loadwise-redirected-hook-');
  const target = tempDirectory(context, 'loadwise-unrelated-');
  fs.symlinkSync(target, path.join(redirectedTemp, reportDirectory), 'junction');
  const decoy = path.join(target, 'feedback-00000000-0000-0000-0000-000000000000.txt');
  fs.writeFileSync(decoy, 'keep');
  fs.utimesSync(decoy, new Date(0), new Date(0));
  const redirected = runHook(root, 'src/view.html', {
    TMPDIR: redirectedTemp,
    TEMP: redirectedTemp,
    TMP: redirectedTemp,
  });
  assert.equal(JSON.parse(redirected.stdout).reason, feedback);
  assert.deepEqual(fs.readdirSync(target), [path.basename(decoy)]);
  assert.equal(fs.readFileSync(decoy, 'utf8'), 'keep');
});

test('partial checker reports keep findings and flag incomplete coverage even with no findings', (context) => {
  const finding = {
    file: 'src/view.html',
    line: 1,
    ruleId: 'a11y-img-missing-alt',
    id: 'partial1',
    message: 'missing alt',
  };
  for (const findings of [[], [finding]]) {
    const root = diagnosticProject(
      context,
      `
      console.error('private checker detail');
      console.log(JSON.stringify({ findings: ${JSON.stringify(findings)} }));
      process.exitCode = 2;
    `,
    );
    const result = runHook(root, 'src/view.html');
    assert.equal(result.status, 0, result.stderr);
    assert.ok(result.stdout, 'an incomplete scan must not look clean');
    const feedback: string = JSON.parse(result.stdout).reason;
    assert.match(feedback, /^Loadwise feedback is incomplete.*a11y.*partial coverage/u);
    assert.equal(feedback.includes('#partial1'), findings.length > 0);
    assert.doesNotMatch(feedback, /private checker detail/u);
  }
});

test('large partial reports keep the coverage warning in the locator and saved feedback', (context) => {
  const root = diagnosticProject(
    context,
    `
    const finding = { file: 'src/view.html', line: 1, ruleId: 'a11y-img-missing-alt', id: 'partial2', message: 'x'.repeat(51000) };
    console.log(JSON.stringify({ findings: [finding] }));
    process.exitCode = 2;
  `,
  );
  const temp = tempDirectory(context, 'hook-partial-');
  const result = runHook(root, 'src/view.html', { TMPDIR: temp, TEMP: temp, TMP: temp });
  assert.equal(result.status, 0, result.stderr);
  const feedback: string = JSON.parse(result.stdout).reason;
  assert.match(feedback, /Feedback is incomplete/u);
  assert.doesNotMatch(feedback, /raw output limit/u);
  const locator = /^Loadwise hook report: ("[^\n]*")/u.exec(feedback);
  assert.ok(locator);
  const saved = fs.readFileSync(JSON.parse(locator[1]), 'utf8');
  assert.match(saved, /a11y.*partial coverage/u);
  assert.match(saved, /#partial2/u);
});

test('checker output beyond the raw report limit explicitly reports incomplete feedback', (context) => {
  const root = diagnosticProject(context, "process.stdout.write('x'.repeat((16 * 1024 * 1024) + 1));");
  const result = runHook(root, 'src/view.html');
  assert.equal(result.status, 0, result.stderr);
  const feedback: string = JSON.parse(result.stdout).reason;
  assert.match(feedback, /^Loadwise feedback is incomplete/u);
  assert.match(feedback, /\ba11y\b.*16 MiB/u);
  assert.match(feedback, /Rerun the relevant Loadwise check/u);
});

test('the Codex adapter checks every added, updated and moved file in a patch', (context) => {
  const root = makeProject(
    context,
    `
const file = process.argv[3];
const findings = process.argv[2] === 'perf' && file
  ? [{ file, line: 1, ruleId: 'array-repeated-find', id: 'id' + file.length, message: 'slow find' }]
  : [];
console.log(JSON.stringify({ findings }));
`,
  );
  fs.writeFileSync(path.join(root, 'src/new.ts'), 'export const b = 1;\n');
  fs.writeFileSync(path.join(root, 'src/moved.ts'), 'export const c = 1;\n');
  const patch = [
    '*** Begin Patch',
    '*** Add File: src/new.ts',
    '+export const b = 1;',
    '*** Update File: src/a.ts',
    '*** Move to: src/moved.ts',
    '*** Delete File: src/notes.md',
    '*** End Patch',
  ].join('\n');
  const input = JSON.stringify({ cwd: root, tool_name: 'apply_patch', tool_input: { command: patch } });
  const run = spawnSync(process.execPath, [hookScript, 'codex'], { input, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr);
  const text = String(hookSpecificOutput(JSON.parse(run.stdout)).additionalContext);
  assert.match(text, /issue\(s\) in src[\\/]new\.ts/);
  assert.match(text, /issue\(s\) in src[\\/]moved\.ts/);
  assert.doesNotMatch(text, /issue\(s\) in src[\\/]a\.ts/);
});

test('a patch reuses maintainability coverage per project and checks JSX in JavaScript files', (context) => {
  const root = makeProject(
    context,
    `
const [checker, file] = process.argv.slice(2);
const findings = [];
if (checker === 'maint') {
  require('node:fs').appendFileSync('maint.log', 'run\\n');
  const nested = require('node:path').basename(process.cwd()) === 'nested';
  for (const name of nested ? ['plain.js'] : ['a.js', 'b.cjs', 'c.mjs', 'unrelated.js']) {
    const absolute = require('node:path').resolve('src', name);
    findings.push({ file: absolute, line: 1, ruleId: 'large-module', id: 'maint-' + name, message: 'Large file' });
  }
  process.exitCode = 2;
}
if (checker === 'a11y') {
  findings.push({ file, line: 1, ruleId: 'a11y-img-missing-alt', id: 'jsx-' + require('node:path').basename(file), message: 'Check' });
}
console.log(JSON.stringify({ findings }));
`,
  );
  const nested = path.join(root, 'nested');
  const launcher = 'node_modules/.bin/loadwise';
  fs.mkdirSync(path.dirname(path.join(nested, launcher)), { recursive: true });
  fs.copyFileSync(path.join(root, launcher), path.join(nested, launcher));
  fs.mkdirSync(path.join(nested, 'src'));
  const names = ['a.js', 'b.cjs', 'c.mjs', 'plain.js'];
  const patchLines = ['*** Begin Patch'];
  for (const name of names) {
    const source = name === 'plain.js' ? 'export default 1;' : name === 'a.js' ? '<div></div>' : '<img />';
    const file = name === 'plain.js' ? 'nested/src/plain.js' : `src/${name}`;
    fs.writeFileSync(path.join(root, file), source);
    patchLines.push(`*** Update File: ${file}`);
  }
  const patch = [...patchLines, '*** End Patch'].join('\n');
  const input = JSON.stringify({ cwd: root, tool_name: 'apply_patch', tool_input: { command: patch } });
  const run = spawnSync(process.execPath, [hookScript, 'codex'], { input, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr);
  assert.equal(fs.readFileSync(path.join(root, 'maint.log'), 'utf8'), 'run\n');
  assert.equal(fs.readFileSync(path.join(nested, 'maint.log'), 'utf8'), 'run\n');
  assert.equal(run.stdout.match(/maint returned partial coverage/g)?.length, names.length);
  for (const name of names) {
    assert.ok(run.stdout.includes(`#maint-${name}`));
    assert.equal(run.stdout.includes(`#jsx-${name}`), name !== 'plain.js');
  }
  assert.doesNotMatch(run.stdout, /unrelated/);
});

test('the Codex adapter ignores header-like context lines and accepts CRLF patches', (context) => {
  const root = makeProject(
    context,
    `
const file = process.argv[3];
const findings = process.argv[2] === 'perf' && file
  ? [{ file, line: 1, ruleId: 'array-repeated-find', id: 'id' + file.length, message: 'slow find' }]
  : [];
console.log(JSON.stringify({ findings }));
`,
  );
  fs.writeFileSync(path.join(root, 'src/other.ts'), 'export const other = 1;\n');
  const patch = [
    '*** Begin Patch',
    '*** Update File: src/a.ts',
    '@@',
    ' *** Update File: src/other.ts',
    '-export const a = 1;',
    '+export const a = 2;',
    '*** End Patch',
  ].join('\r\n');
  const input = JSON.stringify({ cwd: root, tool_name: 'apply_patch', tool_input: { command: patch } });
  const run = spawnSync(process.execPath, [hookScript, 'codex'], { input, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr);
  const text = String(hookSpecificOutput(JSON.parse(run.stdout)).additionalContext);
  assert.match(text, /issue\(s\) in src[\\/]a\.ts/);
  assert.doesNotMatch(text, /issue\(s\) in src[\\/]other\.ts/);
});

test('the Codex adapter keeps leading spaces in a patch path, as Codex does', (context) => {
  const root = makeProject(
    context,
    `
const file = process.argv[3];
const findings = process.argv[2] === 'perf' && file
  ? [{ file, line: 1, ruleId: 'array-repeated-find', id: 'id' + file.length, message: 'slow find' }]
  : [];
console.log(JSON.stringify({ findings }));
`,
  );
  fs.mkdirSync(path.join(root, ' src'));
  fs.writeFileSync(path.join(root, ' src/a.ts'), 'export const spaced = 1;\n');
  const patch = [
    '*** Begin Patch',
    '*** Update File:  src/a.ts',
    '@@',
    '-export const spaced = 0;',
    '+export const spaced = 1;',
    '*** End Patch',
  ].join('\n');
  const input = JSON.stringify({ cwd: root, tool_name: 'apply_patch', tool_input: { command: patch } });
  const run = spawnSync(process.execPath, [hookScript, 'codex'], { input, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr);
  const text = String(hookSpecificOutput(JSON.parse(run.stdout)).additionalContext);
  assert.match(text, /issue\(s\) in {2}src[\\/]a\.ts/);
  assert.doesNotMatch(text, /issue\(s\) in src[\\/]a\.ts/);
});

test('the Codex adapter accepts indented headers outside an update hunk, as Codex does', (context) => {
  const root = makeProject(
    context,
    `
const file = process.argv[3];
const findings = process.argv[2] === 'perf' && file
  ? [{ file, line: 1, ruleId: 'array-repeated-find', id: 'id' + file.length, message: 'slow find' }]
  : [];
console.log(JSON.stringify({ findings }));
`,
  );
  fs.writeFileSync(path.join(root, 'src/added.ts'), 'export const added = 1;\n');
  fs.writeFileSync(path.join(root, 'src/other.ts'), 'export const other = 1;\n');
  const patch = [
    '*** Begin Patch',
    '  *** Add File: src/added.ts',
    '+export const added = 1;',
    ' *** Update File: src/other.ts',
    '@@',
    '-export const other = 0;',
    '+export const other = 1;',
    '*** End Patch',
  ].join('\n');
  const input = JSON.stringify({ cwd: root, tool_name: 'apply_patch', tool_input: { command: patch } });
  const run = spawnSync(process.execPath, [hookScript, 'codex'], { input, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr);
  const text = String(hookSpecificOutput(JSON.parse(run.stdout)).additionalContext);
  assert.match(text, /issue\(s\) in src[\\/]added\.ts/);
  assert.match(text, /issue\(s\) in src[\\/]other\.ts/);
});

test('a Codex session started in a subdirectory still finds the installed loadwise at the project root', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  fs.writeFileSync(path.join(root, 'package.json'), '{}\n');
  const input = JSON.stringify({
    cwd: path.join(root, 'src'),
    tool_name: 'apply_patch',
    tool_input: { command: '*** Begin Patch\n*** Update File: a.ts\n*** End Patch' },
  });
  const run = spawnSync(process.execPath, [hookScript, 'codex'], { input, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr);
  assert.match(String(hookSpecificOutput(JSON.parse(run.stdout)).additionalContext), /issue\(s\) in src[\\/]a\.ts/);
});

// A fake loadwise that reports a finding for whichever file it is asked to check, relative to where it runs.
const FAKE_ECHOING_FILE = `
const file = process.argv[3];
const findings = process.argv[2] === 'perf'
  ? [{ file, line: 1, ruleId: 'array-repeated-find', id: 'ws1', message: 'slow find' }]
  : [];
console.log(JSON.stringify({ findings }));
process.exitCode = 1;
`;

function workspaceProject(context: TestContext, rootMarker: Record<string, string>) {
  return tempProject(
    context,
    {
      ...rootMarker,
      'node_modules/.bin/loadwise': `#!/usr/bin/env node\n${FAKE_ECHOING_FILE}`,
      'packages/app/package.json': '{}\n',
      'packages/app/src/a.ts': 'export const a = 1;\n',
    },
    { prefix: 'loadwise-hook-workspace-' },
  );
}

for (const [layout, rootMarker] of [
  ['an npm workspace root', { 'package.json': '{"workspaces":["packages/*"]}\n' }],
  ['a pnpm workspace root', { 'package.json': '{}\n', 'pnpm-workspace.yaml': 'packages:\n  - packages/*\n' }],
  ['a git root', { '.git/HEAD': 'ref: refs/heads/main\n' }],
] as const) {
  test(`a session in a workspace package finds loadwise hoisted to ${layout}`, (context) => {
    const root = workspaceProject(context, rootMarker);
    const packageRoot = path.join(root, 'packages/app');
    const claude = spawnSync(process.execPath, [hookScript, 'claude'], {
      input: JSON.stringify({
        cwd: packageRoot,
        tool_name: 'Edit',
        tool_input: { file_path: path.join(packageRoot, 'src/a.ts') },
      }),
      encoding: 'utf8',
    });
    assert.equal(claude.status, 0, claude.stderr);
    assert.match(JSON.parse(claude.stdout).reason, /issue\(s\) in src[\\/]a\.ts/);
    const codex = spawnSync(process.execPath, [hookScript, 'codex'], {
      input: JSON.stringify({
        cwd: packageRoot,
        tool_name: 'apply_patch',
        tool_input: { command: '*** Begin Patch\n*** Update File: src/a.ts\n*** End Patch' },
      }),
      encoding: 'utf8',
    });
    assert.equal(codex.status, 0, codex.stderr);
    assert.match(String(hookSpecificOutput(JSON.parse(codex.stdout)).additionalContext), /#ws1/);
  });
}

test('the hoisted hook ignores a cross-drive edit', { skip: process.platform !== 'win32' }, (context) => {
  const root = workspaceProject(context, { '.git/HEAD': 'ref: refs/heads/main\n' });
  const directory = path.join(root, 'packages/app');
  const file = path.join(directory, 'src/a.ts');
  const drive = directory.toLowerCase().startsWith('c:') ? 'D:' : 'C:';
  const redirect = path.join(root, 'redirect.cjs');
  fs.writeFileSync(
    redirect,
    `const fs = require('node:fs');
const original = fs.realpathSync.native;
fs.realpathSync.native = file => file === ${JSON.stringify(file)} ? ${JSON.stringify(drive + '\\external\\a.ts')} : original(file);`,
  );
  const result = runHook(directory, file, {
    NODE_OPTIONS: '--require ' + JSON.stringify(redirect.replaceAll('\\', '/')),
    LOADWISE_HOOK_DEBUG: '1',
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout, '');
  assert.equal(result.stderr, '');
});

test(
  'a Windows package shell shim does not hide a hoisted Node launcher',
  { skip: process.platform !== 'win32' },
  (context) => {
    const root = workspaceProject(context, { '.git/HEAD': 'ref: refs/heads/main\n' });
    const directory = path.join(root, 'packages/app');
    const bin = path.join(directory, 'node_modules/.bin');
    fs.mkdirSync(bin, { recursive: true });
    fs.writeFileSync(path.join(bin, 'loadwise'), '#!/bin/sh\nexit 1\n');
    const result = runHook(directory, 'src/a.ts');
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /#ws1/);
  },
);

test(
  'a Windows shell shim uses only a JavaScript entry inside the package',
  { skip: process.platform !== 'win32' },
  (context) => {
    const root = tempProject(context, {
      'node_modules/.bin/loadwise': '#!/bin/sh\nexit 1\n',
      'node_modules/loadwise/package.json': JSON.stringify({ name: 'loadwise', bin: { loadwise: 'cli.cjs' } }),
      'node_modules/loadwise/cli.cjs': FAKE_ECHOING_FILE,
      'outside.cjs': FAKE_ECHOING_FILE,
      'src/a.ts': '',
    });
    assert.match(runHook(root, 'src/a.ts').stdout, /#ws1/);
    fs.writeFileSync(
      path.join(root, 'node_modules/loadwise/package.json'),
      JSON.stringify({ name: 'loadwise', bin: { loadwise: '../../outside.cjs' } }),
    );
    const rejected = runHook(root, 'src/a.ts', { LOADWISE_HOOK_DEBUG: '1' });
    assert.match(rejected.stderr, /no local launcher/);
    assert.equal(rejected.stdout, '');
  },
);

test('the hoisted-install search stops at the repository root and never uses an install outside it', (context) => {
  const outside = tempProject(
    context,
    {
      'node_modules/.bin/loadwise': `#!/usr/bin/env node\n${FAKE_ECHOING_FILE}`,
      'repo/.git/HEAD': 'ref: refs/heads/main\n',
      'repo/packages/app/package.json': '{}\n',
      'repo/packages/app/src/a.ts': 'export const a = 1;\n',
    },
    { prefix: 'loadwise-hook-outside-' },
  );
  const packageRoot = path.join(outside, 'repo/packages/app');
  const run = spawnSync(process.execPath, [hookScript, 'claude'], {
    input: JSON.stringify({
      cwd: packageRoot,
      tool_name: 'Edit',
      tool_input: { file_path: path.join(packageRoot, 'src/a.ts') },
    }),
    encoding: 'utf8',
  });
  assert.equal(run.status, 0, run.stderr);
  assert.equal(run.stdout, '');
});

test('the Copilot adapter reads object arguments and stays silent for a clean file', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const run = (toolArgs: unknown, file = 'src/a.ts') =>
    spawnSync(process.execPath, [hookScript, 'copilot'], {
      input: JSON.stringify({ cwd: root, toolName: 'create', toolArgs: toolArgs ?? { path: file } }),
      encoding: 'utf8',
    });
  const output = run({ path: 'src/a.ts' });
  assert.equal(output.status, 0, output.stderr);
  const { additionalContext } = JSON.parse(output.stdout);
  assert.ok(Buffer.byteLength(additionalContext) <= 10_000, String(Buffer.byteLength(additionalContext)));
  assert.match(additionalContext, /^loadwise found 1 issue/);

  const clean = run({ path: 'src/notes.md' });
  assert.equal(clean.status, 0);
  assert.equal(clean.stdout + clean.stderr, '');
});

test('the Claude adapter also reads path and filePath keys and a string tool_input', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const file = path.join(root, 'src/a.ts');
  for (const toolInput of [{ path: file }, { filePath: file }, JSON.stringify({ file_path: file })]) {
    const run = spawnSync(process.execPath, [hookScript, 'claude'], {
      input: JSON.stringify({ cwd: root, tool_name: 'Edit', tool_input: toolInput }),
      encoding: 'utf8',
    });
    assert.equal(run.status, 0, run.stderr);
    assert.match(JSON.parse(run.stdout).reason, /#abc123 array-repeated-find/);
  }
});

test('a second hook run for the same edit within the window is silent, a changed file is not', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const markers = path.join(root, 'markers');
  const environment = { LOADWISE_HOOK_DEDUPE_MS: '600000', LOADWISE_HOOK_MARKER_DIR: markers };
  const first = runHook(root, 'src/a.ts', environment);
  assert.match(first.stdout, /abc123/);
  // The configured window exceeds the ordinary one-minute cleanup interval.
  const earlier = new Date(Date.now() - 90_000);
  fs.utimesSync(path.join(markers, fs.readdirSync(markers)[0]), earlier, earlier);
  const repeated = spawnSync(process.execPath, [hookScript, 'copilot'], {
    input: JSON.stringify({ cwd: root, toolName: 'edit', toolArgs: { path: 'src/a.ts' } }),
    encoding: 'utf8',
    env: { ...process.env, ...environment },
  });
  assert.equal(repeated.status, 0, repeated.stderr);
  assert.equal(repeated.stdout, '');
  fs.writeFileSync(path.join(root, 'src/a.ts'), 'export const a = 2;\n');
  assert.match(runHook(root, 'src/a.ts', environment).stdout, /abc123/);
});

test(
  'the hook leaves non-private POSIX marker folders untouched',
  { skip: process.platform === 'win32' },
  (context) => {
    const root = makeProject(context, FAKE_WITH_FINDINGS);
    const markers = path.join(root, 'shared');
    fs.mkdirSync(markers);
    fs.chmodSync(markers, 0o770);
    const environment = { LOADWISE_HOOK_DEDUPE_MS: '10000', LOADWISE_HOOK_MARKER_DIR: markers };
    assert.match(runHook(root, 'src/a.ts', environment).stdout, /abc123/);
    assert.deepEqual(fs.readdirSync(markers), []);
  },
);

test('an expired edit marker is renewed once and the renewal claim is released', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const markers = path.join(root, 'markers');
  const environment = { LOADWISE_HOOK_DEDUPE_MS: '10000', LOADWISE_HOOK_MARKER_DIR: markers };
  const run = () => runHook(root, 'src/a.ts', environment);
  assert.match(run().stdout, /#abc123/);
  const old = new Date(Date.now() - 30000);
  fs.utimesSync(path.join(markers, fs.readdirSync(markers)[0]), old, old);
  assert.match(run().stdout, /#abc123/);
  assert.equal(fs.readdirSync(markers).length, 1);
  assert.equal(run().stdout, '');
});

test('the stale-marker sweep removes only marker-named files from a private marker folder', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const markers = path.join(root, 'shared');
  fs.mkdirSync(markers, { mode: 0o700 });
  const old = new Date(Date.now() - 10 * 60_000);
  const staleMarker = path.join(markers, 'a'.repeat(32));
  const userFiles = ['notes.txt', 'B'.repeat(32), 'b'.repeat(33)].map((name) => path.join(markers, name));
  for (const file of [staleMarker, ...userFiles]) {
    fs.writeFileSync(file, '');
    fs.utimesSync(file, old, old);
  }
  runHook(root, 'src/a.ts', { LOADWISE_HOOK_DEDUPE_MS: '10000', LOADWISE_HOOK_MARKER_DIR: markers });
  assert.equal(fs.existsSync(staleMarker), false);
  for (const file of userFiles) assert.equal(fs.existsSync(file), true, file);
});

test('Cline modes ignore tools that do not change files, and Cursor accepts target_file', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const file = path.join(root, 'src/a.ts');
  const read = spawnSync(process.execPath, [hookScript, 'cline'], {
    input: JSON.stringify({ postToolUse: { tool: 'read_file', parameters: { path: file } } }),
    cwd: root,
    encoding: 'utf8',
  });
  assert.equal(read.stdout + read.stderr, '');
  const cursor = spawnSync(process.execPath, [hookScript, 'cursor'], {
    input: JSON.stringify({ cwd: root, tool_name: 'Write', tool_input: { target_file: 'src/a.ts' } }),
    encoding: 'utf8',
  });
  assert.match(JSON.parse(cursor.stdout).additional_context, /#abc123/);
});

function runHookAsync(mode: string, input: unknown, root: string, environment: NodeJS.ProcessEnv) {
  return new Promise<string>((resolve) => {
    const child = spawn(process.execPath, [hookScript, mode], {
      cwd: root,
      env: { ...process.env, ...environment },
    });
    let stdout = '';
    child.stdout.on('data', (chunk) => (stdout += chunk));
    child.on('close', () => resolve(stdout));
    child.stdin.end(JSON.stringify(input));
  });
}

test('when Copilot runs its own hook and the Claude hook together, the Copilot answer is the one produced', async (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  fs.mkdirSync(path.join(root, '.github/hooks'), { recursive: true });
  fs.writeFileSync(path.join(root, '.github/hooks/loadwise.json'), '{}');
  const environment = { LOADWISE_HOOK_DEDUPE_MS: '60000', LOADWISE_HOOK_MARKER_DIR: path.join(root, 'markers') };
  const file = path.join(root, 'src/a.ts');
  // Start the Claude-mode run first, in the shape Claude Code itself sends.
  const claude = runHookAsync(
    'claude',
    { cwd: root, tool_name: 'Edit', tool_input: { file_path: file } },
    root,
    environment,
  );
  const copilot = runHookAsync('copilot', { cwd: root, toolName: 'edit', toolArgs: { path: file } }, root, environment);
  const [claudeOutput, copilotOutput] = await Promise.all([claude, copilot]);
  assert.equal(claudeOutput, '');
  assert.match(JSON.parse(copilotOutput).additionalContext, /#abc123/);
});

for (const [host, nativeFile, payload] of [
  [
    'Grok Build',
    '.cursor/hooks.json',
    { tool_name: 'Edit', tool_input: { file_path: 'src/a.ts' }, cursor_version: '2.0' },
  ],
  ['Copilot', '.github/hooks/loadwise.json', { toolName: 'edit', toolArgs: { path: 'src/a.ts' } }],
] as const) {
  test(`the Claude mode answers a ${host} payload unless ${nativeFile} holds the Loadwise hook`, async (context) => {
    const root = makeProject(context, FAKE_WITH_FINDINGS);
    const environment = { LOADWISE_HOOK_DEDUPE_MS: '10000' };
    const input = { cwd: root, ...payload };
    const run = (markers: string) =>
      runHookAsync('claude', input, root, { ...environment, LOADWISE_HOOK_MARKER_DIR: path.join(root, markers) });
    assert.match(JSON.parse(await run('no-native')).reason, /#abc123/);
    fs.mkdirSync(path.dirname(path.join(root, nativeFile)), { recursive: true });
    fs.writeFileSync(path.join(root, nativeFile), '{"hooks":{"postToolUse":[{"command":"echo mine"}]}}');
    assert.match(JSON.parse(await run('other-hook')).reason, /#abc123/, 'a file without the Loadwise hook');
    fs.writeFileSync(
      path.join(root, nativeFile),
      JSON.stringify({
        hooks: { postToolUse: [{ command: 'node node_modules/loadwise/agent/hooks/check-edited-file.mjs' }] },
      }),
    );
    assert.equal(await run('native'), '');
  });
}

test('the Claude mode still answers its own payload', async (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const environment = { LOADWISE_HOOK_DEDUPE_MS: '10000', LOADWISE_HOOK_MARKER_DIR: path.join(root, 'markers') };
  const file = path.join(root, 'src/a.ts');
  // Claude Code's own payload carries these common fields, so none of them may mark it as another host.
  const claudeCodePayload = {
    cwd: root,
    session_id: 'session-1',
    prompt_id: 'prompt-1',
    tool_use_id: 'tool-use-1',
    hook_event_name: 'PostToolUse',
    tool_name: 'Edit',
    tool_input: { file_path: file },
  };
  const own = await runHookAsync('claude', claudeCodePayload, root, {
    ...environment,
    LOADWISE_HOOK_MARKER_DIR: path.join(root, 'other-markers'),
  });
  assert.match(JSON.parse(own).reason, /#abc123/);
});

test('the repeat guard ignores unchecked files, uses a private per-user folder and keeps one bad file from hiding others', (context) => {
  const root = makeProject(context, FAKE_WITH_FINDINGS);
  const temp = path.join(root, 'tmp');
  fs.mkdirSync(temp);
  const environment = { LOADWISE_HOOK_DEDUPE_MS: '10000', TMPDIR: temp, TEMP: temp, TMP: temp };
  const run = (input: unknown, mode = 'codex') =>
    spawnSync(process.execPath, [hookScript, mode], {
      input: JSON.stringify(input),
      cwd: root,
      encoding: 'utf8',
      env: { ...process.env, ...environment },
    });
  const owner = typeof process.getuid === 'function' ? String(process.getuid()) : os.userInfo().username;
  const markerFolder = path.join(fs.realpathSync(temp), `loadwise-hook-${owner.replaceAll(/[^\w.-]/g, '_')}`);

  run({ cwd: root, tool_name: 'Edit', tool_input: { file_path: 'src/notes.md' } }, 'claude');
  assert.equal(fs.existsSync(markerFolder), false, 'a markdown edit is not checked, so it claims nothing');
  fs.writeFileSync(path.join(root, 'src/query.sql'), 'SELECT 1;');
  run({ cwd: root, tool_name: 'Edit', tool_input: { file_path: 'src/query.sql' } }, 'claude');
  assert.equal(fs.existsSync(markerFolder), false, 'SQL outside a migration must stay eligible for a later retry');

  // The first patch entry does not exist; the second still gets its feedback, and its marker is claimed.
  const patch = '*** Begin Patch\n*** Add File: src/missing.ts\n*** Update File: src/a.ts\n*** End Patch\n';
  const output = run({ cwd: root, tool_name: 'apply_patch', tool_input: { command: patch } });
  assert.equal(output.status, 0, output.stderr);
  assert.match(output.stdout, /#abc123/);
  assert.equal(fs.readdirSync(markerFolder).length, 1);
  if (process.platform !== 'win32') assert.equal(fs.statSync(markerFolder).mode & 0o077, 0);
});
