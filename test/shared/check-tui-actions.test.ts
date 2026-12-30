import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { EventEmitter } from 'node:events';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import { PassThrough } from 'node:stream';
import test, { type TestContext } from 'node:test';
import { setImmediate } from 'node:timers/promises';
import { parseCheckArgs, type ParsedCheckOptions } from '../../lib/shared/check-args.js';
import { requireSafeTuiFixes } from '../../lib/shared/fix/fix-scan.js';
import { runCheckTui } from '../../lib/shared/tui/check-tui.js';
import { buildFixArgs, readFixResult } from '../../lib/shared/tui/fixes.js';

function finding(id: string, message: string, safety = 'safe') {
  const file = 'src/app.ts';
  return {
    id,
    file,
    line: 1,
    ruleId: 'example',
    message,
    fix: { safety, changes: [{ file, line: 1, before: 'before', after: 'after' }] },
  };
}

function terminal(context: TestContext) {
  const stdin = Object.assign(new PassThrough(), {
    isTTY: true,
    isRaw: false,
    setRawMode(raw: boolean) {
      this.isRaw = raw;
    },
  });
  const frames: string[] = [];
  const stdout = Object.assign(new EventEmitter(), {
    isTTY: true,
    columns: 180,
    rows: 30,
    write: (frame: string) => {
      frames.push(frame);
      return true;
    },
  });
  const commands: string[][] = [];
  const safeOnlyFlags: (string | undefined)[] = [];
  const kill = context.mock.fn();
  const spawn = context.mock.method(
    childProcess,
    'spawn',
    (command: string, args: string[], options?: childProcess.SpawnOptions) => {
      const child = Object.assign(new EventEmitter(), {
        stdin: new PassThrough(),
        stdout: new EventEmitter(),
        stderr: new EventEmitter(),
        exitCode: null,
        signalCode: null,
        unref() {},
        kill,
      });
      if (command.endsWith('taskkill.exe')) {
        kill();
        queueMicrotask(() => child.emit('close', 0));
      } else {
        commands.push(args.slice(1));
        safeOnlyFlags.push(options?.env?.LOADWISE_TUI_SAFE_ONLY);
      }
      return child;
    },
  );
  context.mock.getter(process, 'stdin', () => stdin);
  context.mock.getter(process, 'stdout', () => stdout);
  context.mock.getter(process, 'stderr', () => ({ write: () => true }));
  syncBuiltinESMExports();
  const key = (str: string, name = str, ctrl = false) => stdin.emit('keypress', str, { name, ctrl });
  context.after(() => {
    key('', 'c', true);
    for (const call of spawn.mock.calls) call.result?.emit('close', null);
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  const lastChild = () => {
    const child = spawn.mock.calls.at(-1)?.result;
    assert.ok(child);
    return child;
  };
  const respond = async (report: unknown, code = 0) => {
    const child = lastChild();
    assert.ok(child.stdout);
    child.stdout.emit('data', Buffer.from(JSON.stringify(report)));
    child.emit('close', code);
    await setImmediate();
  };
  const start = (scope: Partial<ParsedCheckOptions['values']> = {}, args = ['--tui']) => {
    const options = parseCheckArgs(['--tui']);
    Object.assign(options.values, scope);
    return runCheckTui(args, options);
  };
  return { commands, frames, key, kill, lastChild, respond, safeOnlyFlags, start, stdin, stdout };
}

test('TUI bulk fixes only safe matches in the filtered group and tracks partial success', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  const findings = [
    finding('a', 'match'),
    finding('b', 'match'),
    finding('c', 'excluded'),
    finding('d', 'match', 'unsafe'),
    { ...finding('e', 'match'), file: 'other.ts' },
  ];
  await view.respond({ performance: { findings } });
  view.key('2');
  view.key('/');
  view.key('match');
  view.key('', 'return');
  view.key('F');
  assert.deepEqual(view.commands[1], ['perf', '-p', process.cwd(), '--fix', '--only', 'a,b', '--json']);
  await view.respond({ applied: ['a'], failed: [{ id: 'b', reason: 'stale' }] }, 2);
  assert.match(view.frames.at(-1) ?? '', /Applied 1 safe fix \(1 failed\)/);
  view.key('F');
  assert.deepEqual(view.commands[2], ['perf', '-p', process.cwd(), '--fix', '--only', 'b', '--json']);
  await view.respond({ applied: ['b'] });
  view.key('q');
  assert.equal(await exit, 0);
});

test('TUI preserves workspace, config and Git scope and requires the viewed unsafe finding', async (context) => {
  const view = terminal(context);
  const exit = view.start({
    workspace: ['first', '-second'],
    config: 'config.json',
    uncommitted: true,
    'changed-since': 'HEAD',
  });
  await view.respond({
    performance: { findings: [finding('abc', 'safe')] },
    reliability: { findings: [finding('abc', 'review', 'unsafe')] },
  });
  view.key('3');
  view.key('j');
  view.key('f');
  assert.equal(view.commands.length, 1);
  view.key('y');
  assert.deepEqual(view.commands[1], [
    'fix',
    process.cwd(),
    '--only',
    'rel',
    '--id',
    'abc',
    '--json',
    '--config',
    'config.json',
    '--workspace',
    'first',
    '--workspace=-second',
    '--uncommitted',
  ]);
  await view.respond({ applied: [{ id: 'abc' }] });
  view.key('k');
  view.key('f');
  assert.ok(view.commands[2].includes('perf'));
  assert.deepEqual(view.safeOnlyFlags, [undefined, undefined, '1']);
  await view.respond({ applied: [] });
  assert.match(view.frames.at(-1) ?? '', /failed/i);
  view.key('q');
  assert.equal(await exit, 0);
});

test('TUI never applies a hidden safe fix from a query or help overlay', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  const findings = [finding('a', 'hidden'), finding('b', 'visible', 'unsafe')];
  await view.respond({ performance: { findings } });
  view.key('?');
  view.key('F');
  assert.equal(view.commands.length, 1);
  view.key('?');
  view.key('/');
  view.key('visible🏠');
  view.key('', 'backspace');
  view.key('', 'return');
  view.key('F');
  assert.equal(view.commands.length, 1);
  assert.match(view.frames.at(-1) ?? '', /No safe fixes/);
  view.key('q');
  assert.equal(await exit, 0);
});

test('TUI aborts an active rescan and restores terminal state exactly once', async (context) => {
  const view = terminal(context);
  const signalListeners = process.listenerCount('SIGINT');
  const exit = view.start({}, ['--tui', '--', '--tui']);
  await view.respond({ performance: { findings: [] } });
  assert.deepEqual(view.commands[0], ['check', '--json', '--', '--tui']);
  assert.equal(view.stdin.isRaw, true);
  view.key('r');
  const child = view.lastChild();
  if (process.platform === 'win32') Object.assign(child, { pid: Number.MAX_SAFE_INTEGER });
  view.key('', 'c', true);
  assert.equal(await exit, 130);
  assert.equal(view.kill.mock.callCount(), 1);
  assert.equal(view.stdin.isRaw, false);
  assert.equal(view.stdin.listenerCount('keypress'), 0);
  assert.equal(view.stdout.listenerCount('resize'), 0);
  const frameCount = view.frames.length;
  child.emit('exit', null);
  child.emit('close', null);
  await setImmediate();
  assert.equal(process.listenerCount('SIGINT'), signalListeners);
  assert.equal(view.frames.length, frameCount);
});

test('TUI restores a previously raw terminal on disconnect', async (context) => {
  const view = terminal(context);
  view.stdin.isRaw = true;
  const exit = view.start();
  await view.respond({ performance: { findings: [] } }, 1);
  view.stdin.emit('end');
  assert.equal(await exit, 1);
  assert.equal(view.stdin.isRaw, true);
  assert.equal(view.stdin.listenerCount('close'), 0);
  assert.equal(view.stdout.listenerCount('resize'), 0);
  assert.equal(view.frames.at(-1), '\x1b[?25h\x1b[?1049l');
});

test('TUI cancels the pending fix when a resize hides the confirmation', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  await view.respond({ performance: { findings: [finding('a', 'review', 'unsafe'), finding('b', 'safe')] } });
  view.key('f');
  assert.match(view.frames.at(-1) ?? '', /press y/i);
  view.stdout.columns = 10;
  view.stdout.emit('resize');
  view.key('y');
  view.key('F');
  assert.equal(view.commands.length, 1);
  view.stdout.columns = 180;
  view.stdout.emit('resize');
  assert.doesNotMatch(view.frames.at(-1) ?? '', /press y/i);
  view.key('q');
  assert.equal(await exit, 0);
});

test('TUI scrolls help independently of the selected finding and resets when reopened', async (context) => {
  const view = terminal(context);
  view.stdout.rows = 8;
  const exit = view.start();
  await view.respond({ performance: { findings: [finding('a', 'first'), finding('b', 'second')] } });
  const frame = () => view.frames.at(-1) ?? '';
  view.key('?');
  assert.match(frame(), /Shortcuts 1–5\//);
  view.key('j');
  assert.match(frame(), /Shortcuts 2–6\//);
  view.key('', 'pagedown');
  assert.match(frame(), /Shortcuts 7–11\//);
  view.key('', 'pageup');
  view.key('', 'up');
  assert.match(frame(), /Shortcuts 1–5\//);
  view.key('', 'end');
  assert.match(frame(), /Shortcuts \d+–(\d+)\/\1\b/);
  view.key('', 'home');
  assert.match(frame(), /Shortcuts 1–5\//);
  view.key('', 'down');
  view.key('k');
  assert.match(frame(), /Shortcuts 1–5\//);
  view.key('G');
  view.key('f');
  assert.equal(view.commands.length, 1);
  view.key('', 'escape');
  view.key('?');
  assert.match(frame(), /Shortcuts 1–5\//);
  view.key('q');
  assert.equal(await exit, 0);
});

test('TUI reuses a source preview until a new scan replaces the report', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  const file = import.meta.filename;
  const reads = context.mock.method(fs, 'readFileSync');
  const count = () => reads.mock.calls.filter((call) => call.arguments[0] === file).length;
  const report = { performance: { findings: [{ ...finding('a', 'first'), file, fix: undefined }] } };
  await view.respond(report);
  assert.equal(count(), 1);
  view.stdout.columns--;
  view.stdout.emit('resize');
  assert.equal(count(), 1);
  view.key('r');
  await view.respond(report);
  view.key('j');
  view.key('l');
  assert.equal(count(), 2);
  view.key('q');
  assert.equal(await exit, 0);
});

test('TUI coalesces slow output and never fixes a selection waiting for repaint', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  await view.respond({ performance: { findings: [finding('a', 'first'), finding('b', 'second')] } });
  const initial = view.frames.length;
  view.stdout.emit('resize');
  assert.equal(view.frames.length, initial);
  context.mock.method(view.stdout, 'write', (frame: string) => {
    view.frames.push(frame);
    return false;
  });
  view.stdout.columns--;
  view.stdout.emit('resize');
  view.key('j');
  view.key('f');
  view.key('F');
  assert.equal(view.commands.length, 1);
  assert.equal(view.frames.length, initial + 1);
  assert.equal(view.stdout.listenerCount('drain'), 1);
  view.stdout.emit('drain');
  assert.equal(view.frames.length, initial + 2);
  view.key('q');
  assert.equal(await exit, 0);
  assert.equal(view.stdout.listenerCount('drain'), 0);
});

test('redirected TUI output falls back to grouped text before the end-of-options marker', async (context) => {
  const view = terminal(context);
  view.stdout.isTTY = false;
  const exit = view.start({}, ['--tui', '--', '--tui']);
  assert.deepEqual(view.commands[0], ['check', '--format', 'grouped', '--', '--tui']);
  view.lastChild().emit('close', 1);
  assert.equal(await exit, 1);
  assert.equal(view.stdin.isRaw, false);
});

test('TUI reports a failed editor launch without overwriting a later action', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  const target = { ...finding('a', 'edit'), file: import.meta.filename };
  await view.respond({ performance: { findings: [target] } });
  view.key('o');
  view.lastChild().emit('error', new Error('Launcher missing'));
  await setImmediate();
  assert.match(view.frames.at(-1) ?? '', /Could not open/);
  view.key('o');
  const launcher = view.lastChild();
  view.key('/');
  const previous = view.frames.at(-1);
  launcher.emit('close', 0);
  await setImmediate();
  assert.equal(view.frames.at(-1), previous);
  view.key('', 'escape');
  view.key('q');
  assert.equal(await exit, 0);
});

test('TUI handles closed clipboard pipes and only starts one fallback per failure', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  await view.respond({ performance: { findings: [finding('a', 'copy')] } });
  view.key('y');
  const clipboard = view.lastChild();
  assert.ok(clipboard.stdin);
  clipboard.stdin.emit('error', new Error('Broken pipe'));
  clipboard.emit('close', 1);
  await setImmediate();
  if (process.platform !== 'win32' && process.platform !== 'darwin') {
    assert.equal(view.commands.length, 3);
    view.lastChild().emit('close', 1);
    await setImmediate();
  }
  assert.match(view.frames.at(-1) ?? '', /Could not copy/);
  view.key('q');
  assert.equal(await exit, 0);
});

test('TUI exits alternate screen if raw-mode setup fails', async (context) => {
  const view = terminal(context);
  view.stdin.setRawMode = (raw) => {
    if (raw) throw new Error('TTY disconnected');
  };
  const failed = assert.rejects(view.start(), /TTY disconnected/);
  await view.respond({ performance: { findings: [] } });
  await failed;
  assert.equal(view.frames.at(-1), '\x1b[?25h\x1b[?1049l');
});

test('TUI follows the selected finding after earlier rows disappear on rescan', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  const findings = Array.from({ length: 120 }, (_, index) => ({
    ...finding(String(index), 'item ' + index),
    line: index + 1,
  }));
  await view.respond({ performance: { findings } });
  view.key('3');
  view.key('G');
  view.key('k');
  view.key('r');
  await view.respond({ performance: { findings: findings.slice(35) } });
  assert.match(view.frames.at(-1) ?? '', /84\/85/);
  view.key('f');
  assert.ok(view.commands[2].includes('118'));
  await view.respond({ applied: ['118'] });
  view.key('q');
  await exit;
});

test('TUI pauses single and bulk fixes after an incomplete initial scan', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  await view.respond({ performance: { findings: [finding('a', 'partial')] } }, 2);
  for (const key of ['f', 'F']) {
    view.key(key);
    assert.equal(view.commands.length, 1);
    assert.match(view.frames.at(-1) ?? '', /Fixes paused/);
  }
  view.key('q');
  assert.equal(await exit, 2);
});

test('TUI treats an unsuccessful scan and rescan as incomplete even without coverage notes', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  const empty = { performance: { findings: [] } };
  await view.respond(empty, 2);
  assert.match(view.frames.at(-1) ?? '', /Check coverage/);
  view.key('r');
  await view.respond(empty);
  assert.match(view.frames.at(-1) ?? '', /project is clean/);
  view.key('r');
  await view.respond(empty, 2);
  assert.match(view.frames.at(-1) ?? '', /Check coverage/);
  view.key('q');
  assert.equal(await exit, 2);
});

test('TUI retains the previous report after an invalid rescan and returns an error', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  await view.respond({ performance: { findings: [finding('a', 'kept finding')] } });
  view.key('r');
  await view.respond({});
  assert.match(view.frames.at(-1) ?? '', /Rescan failed/);
  assert.match(view.frames.at(-1) ?? '', /kept finding/);
  view.key('q');
  assert.equal(await exit, 2);
});

test('TUI blocks single and bulk fixes until a failed rescan is replaced', async (context) => {
  const view = terminal(context);
  const exit = view.start();
  const report = { performance: { findings: [finding('a', 'first')] } };
  await view.respond(report);
  view.key('r');
  await view.respond({});
  view.key('f');
  view.key('F');
  assert.equal(view.commands.length, 2);
  assert.match(view.frames.at(-1) ?? '', /Fixes paused/);
  view.key('r');
  await view.respond(report);
  view.key('F');
  assert.equal(view.commands.length, 4);
  assert.equal(view.safeOnlyFlags[3], '1');
  await view.respond({ applied: ['a'] });
  view.key('q');
  assert.equal(await exit, 0);
});

test('TUI keeps all-findings and scope arguments on both fix paths', () => {
  const options = parseCheckArgs(['--tui', '--include-contextual']);
  options.values.config = '-project.json';
  const command = () => buildFixArgs('perf', ['a', 'b'], options);
  assert.deepEqual(command(), [
    'perf',
    '-p',
    options.directory,
    '--fix',
    '--only',
    'a,b',
    '--json',
    '--loadwise-config=-project.json',
    '--include-contextual',
  ]);
  const scoped = [
    'fix',
    options.directory,
    '--only',
    'perf',
    '--id',
    'a,b',
    '--json',
    '--config=-project.json',
    '--include-contextual',
  ];
  options.values.staged = true;
  assert.deepEqual(command(), [...scoped, '--staged']);
  options.values.staged = false;
  options.values['changed-since'] = 'main';
  assert.deepEqual(command(), [...scoped, '--changed-since', 'main']);
});

test('TUI only marks requested, confirmed edits including duplicate changes in a checker batch', () => {
  const report = { applied: ['a', 'unrequested'], alreadyApplied: ['b', { id: 'c' }] };
  const ids = ['a', 'b', 'c', 'd'];
  assert.deepEqual([...readFixResult(JSON.stringify(report), ids).fixed], ['a', 'b', 'c']);
  assert.equal(readFixResult(JSON.stringify({ ...report, dryRun: true }), ids).fixed.size, 0);
  assert.equal(readFixResult('not JSON', ids).fixed.size, 0);
});

test('safe TUI requests reject the entire batch when a selected fix needs review on rescan', (context) => {
  const previous = process.env.LOADWISE_TUI_SAFE_ONLY;
  context.after(() => {
    if (previous === undefined) delete process.env.LOADWISE_TUI_SAFE_ONLY;
    else process.env.LOADWISE_TUI_SAFE_ONLY = previous;
  });
  const changes = finding('a', 'safe').fix.changes;
  const safe = { id: 'a', fix: { changes, safety: 'safe' as const } };
  const unsafe = { id: 'b', fix: { changes, safety: 'unsafe' as const } };
  delete process.env.LOADWISE_TUI_SAFE_ONLY;
  requireSafeTuiFixes([unsafe], ['b']);
  process.env.LOADWISE_TUI_SAFE_ONLY = '1';
  requireSafeTuiFixes([safe, unsafe], new Set(['a']));
  for (const fix of [
    unsafe.fix,
    { changes },
    { ...safe.fix, requiresReview: true },
    { ...safe.fix, requiresExplicitSelection: true },
  ]) {
    assert.throws(() => requireSafeTuiFixes([safe, { id: 'b', fix }], ['a', 'b']), /Rescan and review/);
  }
  assert.throws(() => requireSafeTuiFixes([safe], ['a', 'missing']), /Rescan and review/);
  assert.throws(() => requireSafeTuiFixes([safe, safe], ['a']), /Rescan and review/);
});
