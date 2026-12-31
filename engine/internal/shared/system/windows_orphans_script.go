// The PowerShell script of the orphan cleanup. Kept in step with lib/shared/system/windows-orphans-script.ts, which the
// Node Git runner uses.
package system

import (
	"fmt"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// The PowerShell that finds and stops what a killed process left running (Windows only), and the Git-root rule it enforces.

// Each round stops the descendants it found, then looks again for children they started in the meantime.
const maxCleanupRounds = 5
const inventorySettleMs = 100

var gitLauncherDirectories = map[string]bool{"cmd": true, "bin": true}

// Recent Git for Windows x64 builds install into ucrt64 instead of mingw64.
var gitPlatformDirectories = map[string]bool{"mingw64": true, "mingw32": true, "ucrt64": true, "clangarm64": true}

const processQueryLimitedInformation = "0x1000"

// Long-path aware Windows allows paths of up to 32,767 characters.
const imagePathCapacity = 32767

// Win32_Process leaves ExecutablePath empty until a new process has run its loader. MSYS2 creates its children
// suspended, so a child whose parent is stopped before resuming it never gets one; the kernel still knows its image.
// The P/Invoke declarations are emitted at run time because Add-Type would start a compiler.
var imagePathLookup = []string{
	`$builder = [AppDomain]::CurrentDomain.DefineDynamicAssembly([Reflection.AssemblyName]'LoadwiseCleanup', 'Run').DefineDynamicModule('LoadwiseCleanup').DefineType('LoadwiseCleanup', 'Public, Class')`,
	`$builder.DefinePInvokeMethod('OpenProcess', 'kernel32.dll', 'Public, Static, PinvokeImpl', 'Standard', [IntPtr], [Type[]]@([UInt32], [bool], [UInt32]), 'Winapi', 'Unicode').SetImplementationFlags('PreserveSig')`,
	`$builder.DefinePInvokeMethod('CloseHandle', 'kernel32.dll', 'Public, Static, PinvokeImpl', 'Standard', [bool], [Type[]]@([IntPtr]), 'Winapi', 'Unicode').SetImplementationFlags('PreserveSig')`,
	`$builder.DefinePInvokeMethod('QueryFullProcessImageNameW', 'kernel32.dll', 'Public, Static, PinvokeImpl', 'Standard', [bool], [Type[]]@([IntPtr], [UInt32], [Text.StringBuilder], [UInt32].MakeByRefType()), 'Winapi', 'Unicode').SetImplementationFlags('PreserveSig')`,
	`$native = $builder.CreateType()`,
	`function ImagePath($process) {`,
	`  if ($process.ExecutablePath) { return $process.ExecutablePath }`,
	fmt.Sprintf(`  $handle = $native::OpenProcess(%s, $false, [UInt32]$process.ProcessId)`, processQueryLimitedInformation),
	`  if ($handle -eq [IntPtr]::Zero) { return $null }`,
	`  try {`,
	fmt.Sprintf(`    $name = New-Object Text.StringBuilder %d; [UInt32]$size = $name.Capacity`, imagePathCapacity),
	`    if ($native::QueryFullProcessImageNameW($handle, 0, $name, [ref]$size)) { return $name.ToString() }`,
	`  } finally { $null = $native::CloseHandle($handle) }`,
	`}`,
}

// isoString is Date.prototype.toISOString.
func isoString(moment time.Time) string {
	return moment.UTC().Format("2006-01-02T15:04:05.000Z")
}

// normalizeForComparison is `path.win32.normalize(filePath).replace(/\\$/, ”).toLowerCase()`.
func normalizeForComparison(filePath string) string {
	normalized := win32Normalize(filePath)
	return jskit.ToLowerCase(strings.TrimSuffix(normalized, `\`))
}

// doubleQuotes escapes a PowerShell single-quoted string: `.replaceAll(/['\u2018-\u201b]/g, '$&$&')`.
func doubleQuotes(text string) string {
	var doubled strings.Builder
	for _, character := range text {
		doubled.WriteRune(character)
		if character == '\'' || character >= '\u2018' && character <= '\u201b' {
			doubled.WriteRune(character)
		}
	}
	return doubled.String()
}

// BuildCleanupScript: Node has already killed the process `leaderPid`, so `taskkill /t` can no longer walk its tree.
// Windows keeps each child's parent id, so find the descendants that way and stop them. A parent id can outlive its
// process and be reused, so a process only counts as a child when it was created after its parent and before its
// parent's life ended: `endedAt` for the leader, the moment a round stopped it for any other process. Only processes
// created after `startedAt` are considered at all. Before stopping a process its creation time is checked again, so
// an id reused since the snapshot is left alone.
//
// Time windows cannot rule out a reused process id, so a hard rule backs them: only a process whose executable
// lies inside `gitRoot` (the Git installation that was run) is ever considered or stopped.
func BuildCleanupScript(leaderPid int, startedAt time.Time, endedAt time.Time, gitRoot string) string {
	rootPrefix := normalizeForComparison(gitRoot) + `\`
	lines := []string{
		fmt.Sprintf(`$root = '%s'`, doubleQuotes(rootPrefix)),
		fmt.Sprintf(`$leader = %d; $endedAt = [datetime]'%s'`, leaderPid, isoString(endedAt)),
		fmt.Sprintf(`$known = @{ $leader = [datetime]'%s' }; $ended = @{ $leader = $endedAt }`, isoString(startedAt)),
	}
	lines = append(lines, imagePathLookup...)
	lines = append(lines,
		`$quietRound = $false`,
		fmt.Sprintf(`for ($round = 0; $round -lt %d; $round++) {`, maxCleanupRounds),
		`  $all = @(Get-CimInstance Win32_Process -Property ProcessId,ParentProcessId,CreationDate,ExecutablePath | Where-Object { $_.CreationDate -ge $known[$leader] -and ($executable = ImagePath $_) -and $executable.Replace('/', '\').ToLowerInvariant().StartsWith($root) })`,
		`  $found = @()`,
		`  do {`,
		`    $added = $false`,
		`    foreach ($process in $all) {`,
		`      $id = [int]$process.ProcessId`,
		`      if ($known.ContainsKey($id)) { continue }`,
		`      $parentCreated = $known[[int]$process.ParentProcessId]`,
		`      if ($null -eq $parentCreated -or $process.CreationDate -lt $parentCreated) { continue }`,
		`      $parentEnded = $ended[[int]$process.ParentProcessId]`,
		`      if ($null -ne $parentEnded -and $process.CreationDate -ge $parentEnded) { continue }`,
		`      $known[$id] = $process.CreationDate; $found += $process; $added = $true`,
		`    }`,
		`  } while ($added)`,
		// A new process may take another snapshot to appear with an executable path.
		`  if ($found.Count -eq 0) {`,
		`    if ($round -eq 0 -or $quietRound) { break }`,
		`    $quietRound = $true`,
		fmt.Sprintf(`    Start-Sleep -Milliseconds %d`, inventorySettleMs),
		`    continue`,
		`  }`,
		`  $quietRound = $false`,
		`  foreach ($process in $found) {`,
		`    $live = Get-Process -Id $process.ProcessId -ErrorAction SilentlyContinue`,
		`    if ($live -and [math]::Abs(($live.StartTime - $process.CreationDate).TotalSeconds) -lt 1) {`,
		`      try {`,
		`        Stop-Process -InputObject $live -Force -ErrorAction Stop`,
		`        $live.WaitForExit()`,
		`      } catch { }`,
		`    }`,
		`    $ended[[int]$process.ProcessId] = Get-Date`,
		`  }`,
		`}`,
	)
	return strings.Join(lines, "\n")
}

// GitRootFromExecutable: `C:\Program Files\Git\cmd\git.exe` (or `bin\`, `mingw64\bin\`, `ucrt64\bin\`) gives
// `C:\Program Files\Git`; ok is false (`undefined`) for an unknown layout.
func GitRootFromExecutable(gitExecutable string) (string, bool) {
	directory := win32Dirname(win32Normalize(gitExecutable))
	if !gitLauncherDirectories[jskit.ToLowerCase(win32Basename(directory))] {
		return "", false
	}
	directory = win32Dirname(directory)
	if gitPlatformDirectories[jskit.ToLowerCase(win32Basename(directory))] {
		directory = win32Dirname(directory)
	}
	if win32Root(directory) == directory {
		return "", false
	}
	return directory, true
}

func isWin32Separator(character byte) bool {
	return character == '\\' || character == '/'
}

func isDriveLetter(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// win32Root is path.win32.parse(filePath).root: a drive and its separator, a UNC share, or a lone separator.
func win32Root(filePath string) string {
	if len(filePath) >= 2 && isDriveLetter(filePath[0]) && filePath[1] == ':' {
		if len(filePath) >= 3 && isWin32Separator(filePath[2]) {
			return filePath[:3]
		}
		return filePath[:2]
	}
	if len(filePath) >= 5 && isWin32Separator(filePath[0]) && isWin32Separator(filePath[1]) && !isWin32Separator(filePath[2]) {
		serverEnd := strings.IndexAny(filePath[2:], `\/`)
		if serverEnd > 0 {
			shareStart := 2 + serverEnd + 1
			shareLength := strings.IndexAny(filePath[shareStart:], `\/`)
			if shareLength < 0 {
				return filePath
			}
			if shareLength > 0 {
				return filePath[:shareStart+shareLength+1]
			}
		}
	}
	if len(filePath) > 0 && isWin32Separator(filePath[0]) {
		return filePath[:1]
	}
	return ""
}

// win32Normalize is path.win32.normalize.
func win32Normalize(filePath string) string {
	if filePath == "" {
		return "."
	}
	root := win32Root(filePath)
	rest := filePath[len(root):]
	rooted := len(root) > 0 && isWin32Separator(root[len(root)-1])
	var segments []string
	for _, segment := range strings.FieldsFunc(rest, func(character rune) bool { return character == '\\' || character == '/' }) {
		switch {
		case segment == ".":
		case segment == "..":
			if len(segments) > 0 && segments[len(segments)-1] != ".." {
				segments = segments[:len(segments)-1]
			} else if !rooted {
				segments = append(segments, "..")
			}
		default:
			segments = append(segments, segment)
		}
	}
	tail := strings.Join(segments, `\`)
	if tail == "" && !rooted {
		tail = "."
	}
	if tail != "" && isWin32Separator(filePath[len(filePath)-1]) {
		tail += `\`
	}
	return strings.ReplaceAll(root, "/", `\`) + tail
}

// win32Dirname is path.win32.dirname of a normalized path.
func win32Dirname(filePath string) string {
	root := win32Root(filePath)
	end := len(filePath)
	for end > len(root) && isWin32Separator(filePath[end-1]) {
		end--
	}
	index := strings.LastIndexAny(filePath[:end], `\/`)
	if index < len(root) {
		if root != "" {
			return root
		}
		return "."
	}
	return filePath[:index]
}

// win32Basename is path.win32.basename.
func win32Basename(filePath string) string {
	root := win32Root(filePath)
	end := len(filePath)
	for end > len(root) && isWin32Separator(filePath[end-1]) {
		end--
	}
	start := strings.LastIndexAny(filePath[:end], `\/`) + 1
	if start < len(root) {
		start = len(root)
	}
	return filePath[start:end]
}
