// The PowerShell that finds and stops what a killed process left running (Windows only), and the Git-root rule it enforces.
import path from 'node:path';

// Each round stops the descendants it found, then looks again for children they started in the meantime.
const maxCleanupRounds = 5;
const inventorySettleMs = 100;
const gitLauncherDirectories = new Set(['cmd', 'bin']);
// Recent Git for Windows x64 builds install into ucrt64 instead of mingw64.
const gitPlatformDirectories = new Set(['mingw64', 'mingw32', 'ucrt64', 'clangarm64']);
const processQueryLimitedInformation = '0x1000';
// Long-path aware Windows allows paths of up to 32,767 characters.
const imagePathCapacity = 32_767;

// Win32_Process leaves ExecutablePath empty until a new process has run its loader. MSYS2 creates its children
// suspended, so a child whose parent is stopped before resuming it never gets one; the kernel still knows its image.
// The P/Invoke declarations are emitted at run time because Add-Type would start a compiler.
const imagePathLookup = [
  "$builder = [AppDomain]::CurrentDomain.DefineDynamicAssembly([Reflection.AssemblyName]'LoadwiseCleanup', 'Run').DefineDynamicModule('LoadwiseCleanup').DefineType('LoadwiseCleanup', 'Public, Class')",
  "$builder.DefinePInvokeMethod('OpenProcess', 'kernel32.dll', 'Public, Static, PinvokeImpl', 'Standard', [IntPtr], [Type[]]@([UInt32], [bool], [UInt32]), 'Winapi', 'Unicode').SetImplementationFlags('PreserveSig')",
  "$builder.DefinePInvokeMethod('CloseHandle', 'kernel32.dll', 'Public, Static, PinvokeImpl', 'Standard', [bool], [Type[]]@([IntPtr]), 'Winapi', 'Unicode').SetImplementationFlags('PreserveSig')",
  "$builder.DefinePInvokeMethod('QueryFullProcessImageNameW', 'kernel32.dll', 'Public, Static, PinvokeImpl', 'Standard', [bool], [Type[]]@([IntPtr], [UInt32], [Text.StringBuilder], [UInt32].MakeByRefType()), 'Winapi', 'Unicode').SetImplementationFlags('PreserveSig')",
  '$native = $builder.CreateType()',
  'function ImagePath($process) {',
  '  if ($process.ExecutablePath) { return $process.ExecutablePath }',
  `  $handle = $native::OpenProcess(${processQueryLimitedInformation}, $false, [UInt32]$process.ProcessId)`,
  '  if ($handle -eq [IntPtr]::Zero) { return $null }',
  '  try {',
  `    $name = [Text.StringBuilder]::new(${imagePathCapacity}); [UInt32]$size = $name.Capacity`,
  '    if ($native::QueryFullProcessImageNameW($handle, 0, $name, [ref]$size)) { return $name.ToString() }',
  '  } finally { $null = $native::CloseHandle($handle) }',
  '}',
];

function normalizeForComparison(filePath: string): string {
  return path.win32.normalize(filePath).replace(/\\$/, '').toLowerCase();
}

/**
 * Node has already killed the process `leaderPid`, so `taskkill /t` can no longer walk its tree. Windows
 * keeps each child's parent id, so find the descendants that way and stop them. A parent id can outlive its
 * process and be reused, so a process only counts as a child when it was created after its parent and before its
 * parent's life ended: `endedAt` for the leader, the moment a round stopped it for any other process. Only processes created after `startedAt`
 * are considered at all. Before stopping a process its creation time is checked again, so an id reused since
 * the snapshot is left alone.
 *
 * Time windows cannot rule out a reused process id, so a hard rule backs them: only a process whose executable
 * lies inside `gitRoot` (the Git installation that was run) is ever considered or stopped.
 */
function buildCleanupScript(leaderPid: number, startedAt: Date, endedAt: Date, gitRoot: string): string {
  if (!Number.isSafeInteger(leaderPid) || leaderPid <= 0) throw new RangeError('Expected a positive process ID.');
  const rootPrefix = `${normalizeForComparison(gitRoot)}\\`;
  return [
    `$root = '${rootPrefix.replaceAll(/['\u2018-\u201b]/g, '$&$&')}'`,
    // Only fixed stage names and elapsed times go to the private pipe. Never emit process details.
    '$clock = [Diagnostics.Stopwatch]::StartNew()',
    'function Stage($name) { [Console]::Out.WriteLine("$name $($clock.ElapsedMilliseconds)ms") }',
    "Stage 'startup'",
    `$leader = ${leaderPid}; $endedAt = [datetime]'${endedAt.toISOString()}'`,
    `$known = @{ $leader = [datetime]'${startedAt.toISOString()}' }; $ended = @{ $leader = $endedAt }`,
    ...imagePathLookup,
    // Avoid module discovery on the timeout path, including for suspended children without a path.
    "$query = [wmisearcher]'SELECT ProcessId,ParentProcessId,CreationDate,ExecutablePath FROM Win32_Process'",
    "Stage 'ready'",
    '$quietRound = $false',
    `for ($round = 0; $round -lt ${maxCleanupRounds}; $round++) {`,
    '  $all = @(foreach ($entry in $query.Get()) {',
    '    if (!$entry.CreationDate) { continue }',
    '    $created = [System.Management.ManagementDateTimeConverter]::ToDateTime($entry.CreationDate)',
    '    if ($created -lt $known[$leader]) { continue }',
    '    $executable = ImagePath $entry',
    "    if (!$executable -or !$executable.Replace('/', '\\').ToLowerInvariant().StartsWith($root)) { continue }",
    '    [pscustomobject]@{ ProcessId = $entry.ProcessId; ParentProcessId = $entry.ParentProcessId; CreationDate = $created }',
    '  })',
    "  Stage 'inventory'",
    '  $found = @()',
    '  do {',
    '    $added = $false',
    '    foreach ($process in $all) {',
    '      $id = [int]$process.ProcessId',
    '      if ($known.ContainsKey($id)) { continue }',
    '      $parentCreated = $known[[int]$process.ParentProcessId]',
    '      if ($null -eq $parentCreated -or $process.CreationDate -lt $parentCreated) { continue }',
    '      $parentEnded = $ended[[int]$process.ParentProcessId]',
    '      if ($null -ne $parentEnded -and $process.CreationDate -ge $parentEnded) { continue }',
    '      $known[$id] = $process.CreationDate; $found += $process; $added = $true',
    '    }',
    '  } while ($added)',
    // A new process may take another snapshot to appear with an executable path.
    '  if ($found.Count -eq 0) {',
    '    if ($round -eq 0 -or $quietRound) { break }',
    '    $quietRound = $true',
    `    [Threading.Thread]::Sleep(${inventorySettleMs})`,
    '    continue',
    '  }',
    '  $quietRound = $false',
    "  Stage 'stopping'",
    '  foreach ($process in $found) {',
    '    $live = $null',
    '    try {',
    '      $live = [Diagnostics.Process]::GetProcessById($process.ProcessId)',
    '      if ([math]::Abs(($live.StartTime - $process.CreationDate).TotalSeconds) -lt 1) {',
    '        $live.Kill()',
    '        $live.WaitForExit()',
    '      }',
    '    } catch { } finally { if ($live) { $live.Dispose() } }',
    '    $ended[[int]$process.ProcessId] = [datetime]::Now',
    '  }',
    '}',
  ].join('\n');
}

/** `C:\Program Files\Git\cmd\git.exe` (or `bin\`, `mingw64\bin\`, `ucrt64\bin\`) gives `C:\Program Files\Git`; undefined for an unknown layout. */
function gitRootFromExecutable(gitExecutable: string): string | undefined {
  let directory = path.win32.dirname(path.win32.normalize(gitExecutable));
  if (!gitLauncherDirectories.has(path.win32.basename(directory).toLowerCase())) return undefined;
  directory = path.win32.dirname(directory);
  if (gitPlatformDirectories.has(path.win32.basename(directory).toLowerCase()))
    directory = path.win32.dirname(directory);
  return path.win32.parse(directory).root === directory ? undefined : directory;
}

export { buildCleanupScript, gitRootFromExecutable };
