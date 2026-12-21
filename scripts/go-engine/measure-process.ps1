# Runs one program with this process's standard streams and writes its wall time and peak working set to -Report.
# Windows has no `/usr/bin/time`. The kernel keeps the peak of an exited process while a handle to it is open, so this
# reads it once after the exit instead of polling.
param([string]$Report, [string]$Executable, [string]$Arguments)
$ErrorActionPreference = 'Stop'

Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class ProcessMemory {
  [StructLayout(LayoutKind.Sequential)]
  public struct Counters {
    public uint cb, PageFaultCount;
    public UIntPtr PeakWorkingSetSize, WorkingSetSize, QuotaPeakPagedPoolUsage, QuotaPagedPoolUsage,
      QuotaPeakNonPagedPoolUsage, QuotaNonPagedPoolUsage, PagefileUsage, PeakPagefileUsage;
  }
  [DllImport("psapi.dll", SetLastError = true)]
  public static extern bool GetProcessMemoryInfo(IntPtr process, out Counters counters, uint size);
}
'@

$startInfo = New-Object System.Diagnostics.ProcessStartInfo($Executable, $Arguments)
$startInfo.UseShellExecute = $false
$startInfo.WorkingDirectory = (Get-Location).ProviderPath
$process = [System.Diagnostics.Process]::Start($startInfo)
$handle = $process.Handle
$process.WaitForExit()

$counters = New-Object ProcessMemory+Counters
$size = [System.Runtime.InteropServices.Marshal]::SizeOf($counters)
if (-not [ProcessMemory]::GetProcessMemoryInfo($handle, [ref]$counters, $size)) { throw 'GetProcessMemoryInfo failed' }
$measured = @{
  wallSeconds = ($process.ExitTime - $process.StartTime).TotalSeconds
  peakBytes   = $counters.PeakWorkingSetSize.ToUInt64()
}
[System.IO.File]::WriteAllText($Report, ($measured | ConvertTo-Json -Compress))
exit $process.ExitCode
