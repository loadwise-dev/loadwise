import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { once } from 'node:events';
import fs from 'node:fs';
import test from 'node:test';
import path from 'node:path';
import { killOrphanedDescendants } from '../../../lib/shared/system/windows-orphans.js';
import { buildCleanupScript, gitRootFromExecutable } from '../../../lib/shared/system/windows-orphans-script.js';
import { tempDirectory } from '../temp-project.js';

const nodeRoot = path.dirname(process.execPath);
const skip = process.platform === 'win32' ? false : 'Windows only';
const treeStartupMs = 3000;
const fixturePollMs = 50;
const fixtureReadyTimeoutMs = 10_000;
const fixtureCleanupTimeoutMs = 20_000;
const settleMs = 1500;
const bystanderAgeMs = 60_000;
const leaderLifetimeMs = 30_000;

function assertCleanupCompleted(cleanup: ReturnType<typeof killOrphanedDescendants>) {
  const stages = cleanup.stdout?.match(/^(?:startup|ready|inventory|stopping) \d+ms$/gm) ?? [];
  const reason = cleanup.error?.message ?? `Cleanup exited with signal ${cleanup.signal}.`;
  assert.equal(cleanup.status, 0, `${reason} (${stages.join(', ') || 'no startup marker'})`);
}

// Every process in a test tree carries the marker in its command line, so survivors can be found and removed
// without touching anything else.
function markedProcessIds(marker: string): number[] {
  const query = `Get-CimInstance Win32_Process -Filter "CommandLine LIKE '%${marker}%'" -Property ProcessId | Where-Object { $_.ProcessId -ne $PID } | ForEach-Object { $_.ProcessId }`;
  const listing = spawnSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', query], {
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(listing.status, 0, listing.error?.message ?? listing.stderr);
  return listing.stdout.split(/\s+/).filter(Boolean).map(Number);
}

function stopMarked(marker: string): void {
  for (const id of markedProcessIds(marker)) {
    try {
      process.kill(id);
    } catch {
      // Already gone.
    }
  }
}

const pause = (milliseconds: number) => new Promise((resolve) => setTimeout(resolve, milliseconds));

async function waitForNoMarkedProcesses(marker: string): Promise<number[]> {
  const deadline = Date.now() + fixtureCleanupTimeoutMs;
  let remaining = markedProcessIds(marker);
  while (remaining.length > 0 && Date.now() < deadline) {
    await pause(fixturePollMs);
    remaining = markedProcessIds(marker);
  }
  return remaining;
}

function idleScript(marker: string, ready?: string): string {
  const signal = ready
    ? `const fs = require('node:fs');
      fs.writeFileSync(${JSON.stringify(ready + '.tmp')}, String(process.pid));
      fs.renameSync(${JSON.stringify(ready + '.tmp')}, ${JSON.stringify(ready)});`
    : '';
  return `/* ${marker} */ ${signal} setInterval(() => {}, 1000);`;
}

// A leader that starts the given child scripts, then is killed like Node kills a timed-out `git.exe` wrapper.
async function orphanTree(
  marker: string,
  childScripts: string[],
  ready: readonly string[] = [],
): Promise<{ leaderPid: number; startedAt: Date; endedAt: Date }> {
  const startedAt = new Date();
  // Detached children leave the job object libuv gives the leader, which would otherwise stop them with it.
  const leaderScript = `/* ${marker} */ const { spawn } = require('node:child_process');
    for (const script of ${JSON.stringify(childScripts)}) spawn(process.execPath, ['-e', script], { stdio: 'ignore', windowsHide: true, detached: true });
    setInterval(() => {}, 1000);`;
  const leader = spawn(process.execPath, ['-e', leaderScript], { stdio: 'ignore', windowsHide: true });
  const exited = once(leader, 'exit');
  if (ready.length) {
    const deadline = Date.now() + fixtureReadyTimeoutMs;
    while (ready.some((file) => !fs.existsSync(file)) && Date.now() < deadline) await pause(fixturePollMs);
    assert.ok(
      ready.every((file) => fs.existsSync(file)),
      'The fixture children must start before the leader is stopped.',
    );
  } else {
    await pause(treeStartupMs);
  }
  assert.ok(leader.kill(), 'The fixture leader must still be running.');
  await exited;
  return { leaderPid: Number(leader.pid), startedAt, endedAt: new Date() };
}

test('killOrphanedDescendants stops the descendants of a process that is already gone', { skip }, async (context) => {
  const marker = `loadwise-orphans-${randomUUID()}`;
  context.after(() => stopMarked(marker));
  const root = tempDirectory(context, 'loadwise-orphan-ready-');
  const ready = [path.join(root, 'first'), path.join(root, 'second')];
  const { leaderPid, startedAt, endedAt } = await orphanTree(
    marker,
    ready.map((file) => idleScript(marker, file)),
    ready,
  );
  const pids = ready.map((file) => Number(fs.readFileSync(file, 'utf8')));
  assert.deepEqual(new Set(markedProcessIds(marker)), new Set(pids));
  const cleanup = killOrphanedDescendants(leaderPid, startedAt, endedAt, nodeRoot);
  assertCleanupCompleted(cleanup);
  assert.deepEqual(await waitForNoMarkedProcesses(marker), []);
});

test('the cleanup script also stops a child started after its first inventory', { skip }, async (context) => {
  const marker = `loadwise-orphans-${randomUUID()}`;
  context.after(() => stopMarked(marker));
  const root = tempDirectory(context, 'loadwise-orphan-inventory-');
  const spawnerReady = path.join(root, 'spawner-ready');
  const trigger = path.join(root, 'spawn-child');
  const childReady = path.join(root, 'child-ready');
  const lateChild = idleScript(marker, childReady);
  const spawner = `/* ${marker} */ const fs = require('node:fs');
    const { spawn } = require('node:child_process');
    const timer = setInterval(() => {
      if (!fs.existsSync(${JSON.stringify(trigger)})) return;
      clearInterval(timer);
      spawn(process.execPath, ['-e', ${JSON.stringify(lateChild)}], { stdio: 'ignore', windowsHide: true, detached: true });
    }, ${fixturePollMs});
    fs.writeFileSync(${JSON.stringify(spawnerReady)}, '');
    setInterval(() => {}, 1000);`;
  const { leaderPid, startedAt, endedAt } = await orphanTree(marker, [spawner], [spawnerReady]);
  const script = buildCleanupScript(leaderPid, startedAt, endedAt, nodeRoot);
  const quote = (value: string) => `'${value.replaceAll("'", "''")}'`;
  // The spawner must produce a running child after the inventory but before it is stopped.
  // Killing it during process creation can leave a process whose executable path Windows cannot verify.
  const rendezvous = [
    '  if ($round -eq 0) {',
    `    [IO.File]::WriteAllText(${quote(trigger)}, '')`,
    `    $deadline = (Get-Date).AddMilliseconds(${fixtureReadyTimeoutMs})`,
    `    while (!(Test-Path -LiteralPath ${quote(childReady)})) {`,
    "      if ((Get-Date) -ge $deadline) { throw 'The fixture child did not start.' }",
    `      Start-Sleep -Milliseconds ${fixturePollMs}`,
    '    }',
    '  }',
  ].join('\n');
  const withRendezvous = script.replace('  $found = @()', `${rendezvous}\n  $found = @()`);
  assert.notEqual(withRendezvous, script);
  const cleanup = spawnSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', withRendezvous], {
    encoding: 'utf8',
    timeout: fixtureCleanupTimeoutMs,
    windowsHide: true,
  });
  assert.equal(cleanup.status, 0, cleanup.error?.message ?? cleanup.stderr);
  assert.ok(Number(fs.readFileSync(childReady, 'utf8')) > 0);
  assert.deepEqual(await waitForNoMarkedProcesses(marker), []);
});

// A leader that starts one marked child suspended, as MSYS2 does before it resumes a forked or spawned process, and
// then waits. Until the child runs, Windows reports no ExecutablePath for it; if its creator dies first, it never runs.
function suspendedChildLeader(marker: string, ready: string): string {
  const quote = (value: string) => `'${value.replaceAll("'", "''")}'`;
  const childCommand = `"${process.execPath}" -e "/* ${marker} */ setInterval(() => {}, 1000)"`;
  return [
    "$type = [AppDomain]::CurrentDomain.DefineDynamicAssembly([Reflection.AssemblyName]'Fixture', 'Run').DefineDynamicModule('Fixture').DefineType('Fixture', 'Public, Class')",
    "$type.DefinePInvokeMethod('CreateProcessW', 'kernel32.dll', 'Public, Static, PinvokeImpl', 'Standard', [bool], [Type[]]@([string], [Text.StringBuilder], [IntPtr], [IntPtr], [bool], [UInt32], [IntPtr], [string], [byte[]], [byte[]]), 'Winapi', 'Unicode').SetImplementationFlags('PreserveSig')",
    '$native = $type.CreateType()',
    // STARTUPINFOW is 104 bytes on 64-bit Windows and 68 on 32-bit; its first field is its own size.
    '$startup = New-Object byte[] $(if ([IntPtr]::Size -eq 8) { 104 } else { 68 })',
    '[BitConverter]::GetBytes([int]$startup.Length).CopyTo($startup, 0)',
    '$information = New-Object byte[] (4 * [IntPtr]::Size)',
    `$command = New-Object Text.StringBuilder ${quote(childCommand)}`,
    '$createSuspendedNoWindow = 0x08000004',
    `if (!$native::CreateProcessW(${quote(process.execPath)}, $command, [IntPtr]::Zero, [IntPtr]::Zero, $false, $createSuspendedNoWindow, [IntPtr]::Zero, [NullString]::Value, $startup, $information)) { exit 1 }`,
    `[IO.File]::WriteAllText(${quote(ready)}, [string][BitConverter]::ToInt32($information, 2 * [IntPtr]::Size))`,
    'while ($true) { Start-Sleep -Seconds 1 }',
  ].join('\n');
}

test('killOrphanedDescendants stops a child that its stopped parent never resumed', { skip }, async (context) => {
  const marker = `loadwise-orphans-${randomUUID()}`;
  context.after(() => stopMarked(marker));
  const root = tempDirectory(context, 'loadwise-orphan-suspended-');
  const ready = path.join(root, 'child');
  const script = path.join(root, `${marker}.ps1`);
  fs.writeFileSync(script, suspendedChildLeader(marker, ready));
  const startedAt = new Date();
  const leader = spawn('powershell.exe', ['-NoProfile', '-NonInteractive', '-File', script], {
    stdio: 'ignore',
    windowsHide: true,
  });
  const exited = once(leader, 'exit');
  const deadline = Date.now() + fixtureReadyTimeoutMs;
  while (!fs.existsSync(ready) && Date.now() < deadline) await pause(fixturePollMs);
  assert.ok(fs.existsSync(ready), 'The fixture leader must start its suspended child.');
  const child = Number(fs.readFileSync(ready, 'utf8'));
  assert.ok(leader.kill(), 'The fixture leader must still be running.');
  await exited;
  const endedAt = new Date();
  assert.deepEqual(markedProcessIds(marker), [child]);
  const cleanup = killOrphanedDescendants(Number(leader.pid), startedAt, endedAt, nodeRoot);
  assertCleanupCompleted(cleanup);
  assert.deepEqual(markedProcessIds(marker), []);
});

test('killOrphanedDescendants leaves a process that only shares the leader id alone', { skip }, async (context) => {
  const marker = `loadwise-orphans-${randomUUID()}`;
  context.after(() => stopMarked(marker));
  // This test process plays a leader whose life ended before the bystander began: the bystander's parent id
  // matches it, but it was created after the leader was gone, so it cannot be its child.
  const bystander = spawn(process.execPath, ['-e', idleScript(marker)], { stdio: 'ignore', windowsHide: true });
  await pause(treeStartupMs);
  const startedAt = new Date(Date.now() - bystanderAgeMs);
  const endedAt = new Date(Date.now() - leaderLifetimeMs);
  killOrphanedDescendants(process.pid, startedAt, endedAt, nodeRoot);
  await pause(settleMs);
  assert.deepEqual(markedProcessIds(marker), [Number(bystander.pid)]);
});

test('the cleanup script requires a positive integer process ID', () => {
  for (const invalid of [0, -1, 1.5, Number.NaN, Number.MAX_SAFE_INTEGER + 1]) {
    assert.throws(() => buildCleanupScript(invalid, new Date(0), new Date(1000), 'C:\\Git'), RangeError);
  }
});

test('the cleanup script doubles every PowerShell single quote in the Git path', () => {
  for (const quote of "'\u2018\u2019\u201a\u201b") {
    const script = buildCleanupScript(42, new Date(0), new Date(1000), `C:\\team${quote}s Git`);
    assert.equal(script.split('\n')[0], `$root = 'c:\\team${quote}${quote}s git\\'`);
  }
});

test('the cleanup script rejects children created after any parent was stopped', () => {
  const script = buildCleanupScript(42, new Date(0), new Date(1000), 'C:\\Git');
  // A stopped process keeps its entry so genuine children stay findable, but records when it was stopped.
  assert.match(script, /\$ended = @\{ \$leader = \$endedAt \}/);
  assert.match(
    script,
    /Stop-Process -InputObject \$live[^\n]*\n\s*\$live\.WaitForExit\(\)[\s\S]*?\$ended\[\[int\]\$process\.ProcessId\] = Get-Date/,
  );
  assert.match(script, /\$parentEnded = \$ended\[\[int\]\$process\.ParentProcessId\]/);
  assert.match(script, /\$process\.CreationDate -ge \$parentEnded\) \{ continue \}/);
});

test(
  'killOrphanedDescendants never stops a process whose executable is outside the given Git root',
  { skip },
  async (context) => {
    const marker = `loadwise-orphans-${randomUUID()}`;
    context.after(() => stopMarked(marker));
    const { leaderPid, startedAt, endedAt } = await orphanTree(marker, [idleScript(marker)]);
    const children = markedProcessIds(marker);
    assert.equal(children.length, 1);
    killOrphanedDescendants(leaderPid, startedAt, endedAt, path.join(nodeRoot, 'not-the-git-root'));
    await pause(settleMs);
    assert.deepEqual(markedProcessIds(marker), children);
  },
);

test('the cleanup script only selects executables under the normalised Git root, case-insensitively', () => {
  const script = buildCleanupScript(42, new Date(0), new Date(1000), 'C:\\Program Files\\Git\\');
  assert.match(script, /\$root = 'c:\\program files\\git\\'/);
  assert.ok(script.includes('    $executable = ImagePath $entry'));
  assert.ok(
    script.includes(
      "if (!$executable -or !$executable.Replace('/', '\\').ToLowerInvariant().StartsWith($root)) { continue }",
    ),
  );
});

test('gitRootFromExecutable maps the git launchers to the installation root and rejects unknown layouts', () => {
  const root = 'C:\\Program Files\\Git';
  assert.equal(gitRootFromExecutable(`${root}\\cmd\\git.exe`), root);
  assert.equal(gitRootFromExecutable(`${root}\\bin\\git.exe`), root);
  assert.equal(gitRootFromExecutable(`${root}\\mingw64\\bin\\git.exe`), root);
  assert.equal(gitRootFromExecutable(`${root}\\ucrt64\\bin\\git.exe`), root);
  assert.equal(gitRootFromExecutable('C:\\tools\\git.exe'), undefined);
  assert.equal(gitRootFromExecutable('C:\\bin\\git.exe'), undefined);
});
