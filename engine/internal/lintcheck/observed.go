package lintcheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// This file is the second file system gate, the one replayed results stand on: internal/replay reuses a stored check
// only while everything recorded by internal/observed is unchanged, so a read or a child process that bypasses that
// package could let a stale result be replayed. Unlike the first gate it looks at the files of every operating system,
// because a stored result is replayed by the binary of each.

// unrecordedUses are the functions that read the disk or start a process, by import path.
var unrecordedUses = map[string][]string{
	"os": {"ReadFile", "Open", "OpenFile", "ReadDir", "Stat", "Lstat", "Readlink", "DirFS", "OpenRoot", "OpenInRoot",
		"CopyFS", "StartProcess", "Chdir"},
	"io/ioutil":     {"ReadFile", "ReadDir"},
	"path/filepath": {"EvalSymlinks", "Walk", "WalkDir", "Glob"},
	"os/exec":       {"Command", "CommandContext", "LookPath", processType},
	"net": {"Dial", "DialTimeout", "DialIP", "DialTCP", "DialUDP", "DialUnix", "Dialer", "Listen", "ListenPacket",
		"ListenConfig", "LookupHost", "LookupIP", "LookupAddr", "LookupCNAME", "LookupTXT", "Resolver", "Interfaces",
		"InterfaceAddrs"},
	"syscall":                      systemCalls,
	"golang.org/x/sys/unix":        systemCalls,
	"golang.org/x/sys/windows":     systemCalls,
	compilerPackage + "vfs/osvfs":  {"FS"},
	compilerPackage + "nativepath": {"Realpath", "IsSymlinkOrReparsePoint"},
	// The recorder's own way around itself, for a cache that records each answer it gives.
	ModulePath + "/internal/observed": {"UnrecordedFS"},
	// This constructor returns a raw command. Its caller must record the answer.
	ModulePath + "/internal/shared/system": {"GitInventoryCommand"},
}

var systemCalls = []string{"Open", "Openat", "CreateFile", "Stat", "Lstat", "Fstatat", "Access", "Readlink",
	"ReadDirent", "Getdents", "FindFirstFile", "GetFileAttributes", "GetFileAttributesEx", "StartProcess", "ForkExec",
	"CreateProcess", "Statfs"}

// processType is the type in os/exec that starts a process once its fields are filled in, with no call the gate
// watches. Only a pointer to it may be named: a pointer cannot make one.
const processType = "Cmd"

// unrecordedImports are the packages whose every use reads what no record can hold, by import path.
var unrecordedImports = map[string]string{
	"net/http":                          "the network",
	"os/user":                           "the user database",
	"golang.org/x/sys/windows/registry": "the Windows registry",
}

// compilerPackage starts the import paths of the compiler's packages, matched as a suffix of an import path.
const compilerPackage = "/internal/tsgo/"

// compilerFolder is where the compiler's files lie, as the gate names files.
const compilerFolder = "internal/tsgo/"

// unrecordedOutput is what prints past a check's result. A replayed result holds only what the result carries and
// what observed.Stderr recorded, so the engine's packages print through those.
var unrecordedOutput = map[string][]string{
	"os":  {"Stdout", "Stderr"},
	"fmt": {"Print", "Printf", "Println"},
}

// clockReads are the functions of package time that read the clock.
var clockReads = []string{"Now", "Since", "Until"}

// clockFreeFolders are where findings are decided and the report's text is made. A replayed result was made at
// another time, so nothing there may read the clock unless its allowlist entry says why the output cannot depend
// on it. What slips through all the same is shown for at most the age replay.maxAge allows.
var clockFreeFolders = []string{"internal/rules/", "internal/finish/", "internal/shared/"}

const (
	clockReason      = "a replayed result was made at another time; keep the clock out of findings and report text, or add an allowlist entry saying why the output cannot depend on it"
	outputReason     = "return the text with the check's result or print it with observed.Stderr, or add an allowlist entry saying why a replay loses nothing"
	unrecordedReason = "go through internal/observed, or add an allowlist entry saying why a replay cannot go stale"
	dotImportReason  = "a dot import hides the uses the gate looks for"
	importReason     = "a replayed result cannot depend on it; keep such a check out of the store with observed.Taint and add an allowlist entry saying so"
	moduleReason     = "look at what it reads from the disk, then add it to reviewedModules"
)

// compilerModule is the module of the compiler. Its import paths lie below the engine's, and it reads the disk
// only through the file system the engine hands it; a newer compiler that read a file by itself would bypass the
// record, so its linked packages pass the same gate.
const compilerModule = ModulePath + "/internal/tsgo"

// reviewedModules are the other modules the binary links. None reads a file a check's result depends on: wazero
// keeps compiled code in a cache of its own, cpuid and x/sys ask the processor what it can do.
var reviewedModules = []string{
	"github.com/dlclark/regexp2",
	"github.com/go-json-experiment/json",
	"github.com/iancoleman/strcase",
	"github.com/klauspost/cpuid/v2",
	"github.com/tdewolff/parse/v2",
	"github.com/tetratelabs/wazero",
	"github.com/zeebo/xxh3",
	"golang.org/x/net",
	"golang.org/x/sync",
	"golang.org/x/sys",
	"golang.org/x/text",
}

// RecordedDependencies lists the packages the second gate scans, the engine's and the compiler's, and the linked
// modules that are neither of those nor in reviewedModules.
func RecordedDependencies(goBinary string, moduleDirectory string) (packages []Package, unreviewed []string, err error) {
	linked, err := linkedPackages(goBinary, moduleDirectory)
	if err != nil {
		return nil, nil, err
	}
	for _, pkg := range linked {
		switch {
		case pkg.module == ModulePath || pkg.module == compilerModule:
			packages = append(packages, pkg.Package)
		case !slices.Contains(reviewedModules, pkg.module) && !slices.Contains(unreviewed, pkg.module):
			unreviewed = append(unreviewed, pkg.module)
		}
	}
	return packages, unreviewed, nil
}

// recordingPackages are exempt with their subpackages: the recorder, the store that checks its records, and the gates.
var recordingPackages = []string{"internal/observed", "internal/replay", "internal/lintcheck"}

// Allowance permits uses that cannot make a replayed result stale.
type Allowance struct {
	// Path is a file, or a folder for every file below it, relative to the module root with forward slashes.
	Path string
	// Symbol is the used function, such as os.OpenFile; empty in a folder entry, which permits every symbol.
	Symbol string
	Reason string
}

func (allowance Allowance) covers(violation Violation) bool {
	if allowance.Symbol == "" {
		return strings.HasPrefix(violation.File, allowance.Path+"/")
	}
	return violation.File == allowance.Path && violation.Symbol == allowance.Symbol
}

// Why the entries that several files share are safe.
const (
	poolSizingReason = "reads the machine's memory only to size worker pools and the garbage collector; the output does not depend on it"
	astGrepReason    = "ast-grep is started through (*scan).start and waited through finish (observed.go), which record its configuration and failed runs; its input files are recorded where they are chosen or read"
	budgetReason     = "starts the time budget of ast-grep on oversized Go files; a run that exceeds it is recorded by observeDeadline, which keeps the check from being stored"
	editorReason     = "part of notifyEditor, an effect recorded by observed.Did at its top and repeated on a replay"
	dependencyReason = "Scan calls observed.Taint first, so a check that looked dependencies up is never stored"
	generatorReason  = "a generator behind //go:build ignore, which no binary holds"
)

// allowedUnrecorded is the gate's allowlist. An entry that matches no use fails the gate.
var allowedUnrecorded = []Allowance{
	{"third_party/astrocompiler/lib/esbuild/logger/logger.go", "os.Stderr", "only the unused terminal logger and summary printer write to stderr. Astro supplies its own Log with a silent AddMsg callback"},
	{"cmd/loadwise-engine/check.go", "os.OpenFile", "appendTimings only appends to the file LOADWISE_CHECK_TIMINGS names, which is not part of the output"},
	{"cmd/loadwise-engine/exit_windows.go", "os.Chdir", "leaves the scanned folder after the result is printed and stored, so nothing a check reads or reports comes after it"},
	{"internal/machine/memory_linux.go", "os.ReadFile", poolSizingReason},
	{"internal/machine/memory_linux.go", "os.DirFS", poolSizingReason},
	{"internal/checkrun/check_editor.go", "os.Stat", editorReason},
	{"internal/checkrun/check_editor.go", "os.Lstat", editorReason},
	{"internal/checkrun/check_editor.go", "os.ReadDir", editorReason},
	{"internal/checkrun/check_os_windows.go", "syscall.CreateFile", "linkCount records the path with observed.Path"},
	{"internal/checkrun/open_html.go", "exec.Command", "opens the generated HTML report temp file in the user's browser and reads no scan input"},
	{"internal/privatedir", "", "looks at who owns and who can write the folders of the engine's own caches (stored results, compiled code); a check prints the same with a cache and without"},
	{"internal/plan/files/directories.go", "os.Open", "readEntries reads a listing once for users that depend on it to different degrees; Read, Sorted, Known, RegularFile and PlainEntry record what each hands out, and a failed read is recorded with observed.Opened"},
	{"internal/plan/files/fsinfo_windows.go", "syscall.CreateFile", "openForQuery records the path and outcome with observed.Looked"},
	{"internal/engine/fs.go", "observed.UnrecordedFS", "the session answers existence probes from listings it reads once, and records each probe with its answer (observed.File, observed.Directory, observed.Found)"},
	{"internal/plan/files/git.go", "system.GitInventoryCommand", "spawnGit is called only by the recording runGit and its replay runner (observed.go); explainFailure taints the record before its own question"},
	{"internal/rules/maint/polyglot/compatibility.go", "exec.CommandContext", astGrepReason},
	{"internal/rules/maint/polyglot/large_go.go", "exec.CommandContext", astGrepReason},
	{"internal/rules/maint/polyglot/polyglot.go", "exec.CommandContext", astGrepReason},
	{"internal/rules/maint/polyglot/large_go.go", "time.Now", budgetReason},
	{"internal/rules/maint/polyglot/polyglot.go", "time.Now", budgetReason},
	{"internal/shared/system/git_config.go", "exec.Command", "GitInventoryCommand only prepares the command. The gate checks its callers separately"},
	{"internal/shared/system/git.go", "exec.CommandContext", "runGit runs the config probes and query together. RunGitNarrowed records the answer and its replay runner repeats runGit (git_observed.go)"},
	{"internal/shared/system/git.go", "nativepath.Realpath", "GitExecutable resolves PATH entries and records misses and lookups through observed.Looked"},
	{"internal/shared/system/git_windows.go", "exec.CommandContext", "the PowerShell cleanup after a git run that ended in an error; such an answer keeps the check from being stored"},
	{"internal/shared/system/git.go", "time.Now", "when a git run started, used only by that cleanup to tell the processes the run left behind"},
	{"internal/shared/system/git_windows.go", "time.Now", "when a git run ended, used only by that cleanup"},
	{"internal/secfiles/open_unix.go", "os.OpenFile", "openNoFollow opens with O_NOFOLLOW|O_NONBLOCK; its callers in scan.go record the path and outcome with observed.Opened"},
	{"internal/secfiles/open_windows.go", "windows.CreateFile", "openNoFollow opens with FILE_FLAG_OPEN_REPARSE_POINT; its callers in scan.go record the path and outcome with observed.Opened"},
	{"internal/shared/system/fixwrite", "", "writes fixes and baselines, which only run under options that are never stored"},
	{"internal/editorsetup", "", "loadwise editor commands are never stored or replayed"},
	{"internal/agentinit", "", "loadwise agent commands are never stored or replayed"},
	{"internal/edithook", "", "the edit hook is never stored or replayed; its checks are separate engine processes"},
	{"internal/editorserver", "", "the language server stores no result; its checks are separate engine processes"},
	{"internal/fix", "", "loadwise fix is never stored or replayed; its scans are separate engine processes"},
	{"internal/depscan/osv.go", "net/http", dependencyReason},
	{"internal/depscan/transport.go", "net/http", dependencyReason},
	{"internal/depscan/transport.go", "net.Dialer", dependencyReason},
	{"internal/checkrun/editor_hint.go", "os.Stderr", "the hint is worked out again for a replayed result"},
	{"internal/crashreport/crashreport.go", "net/http", "sends the opt-in crash report, which changes nothing a check reads or reports"},
	{"internal/watch", "", "reruns checks in child processes and stores no result"},
	{"internal/tsgo/fswatch", "", "only watching commands use it, and they store no result"},
	{"internal/tui", "", "the terminal browser is interactive and stores no answer; its scans are separate engine processes"},
	{"internal/rules/maint/polyglot/runner_export.go", "exec.CommandContext", astGrepReason},
	{"internal/fixhistory", "", "review history of the fix and agent commands, which are not scans and store no answer"},
	{"internal/agentcmd", "", "agent commands read review history and saved reports and are not scans, so no answer is stored"},
	{"internal/tsgo/vfs/osvfs", "", "the compiler's disk, which the engine and the compiler's other packages reach only through observed.FS and, for a cache that records each answer it gives, observed.UnrecordedFS"},
	{"internal/tsgo/nativepath", "", "the system calls behind observed.Realpath, observed.IsSymlinkOrReparsePoint and the compiler's disk"},
	{"internal/tsgo/bundled/noembed.go", "osvfs.FS", "compiled only with the noembed tag, which the engine is never built with"},
	{"internal/tsgo/bundled/generate.go", "os.ReadFile", generatorReason},
	{"internal/tsgo/diagnostics/generate.go", "filepath.Glob", generatorReason},
	{"internal/tsgo/diagnostics/generate.go", "os.Open", generatorReason},
}

// CheckRecorded scans every non-test source file of every package, whatever its build constraints. It returns the
// uses no allowance covers, sorted by file (relative to the module root) and line, and the allowances nothing used.
func CheckRecorded(packages []Package, allowances []Allowance) (violations []Violation, stale []Allowance, err error) {
	used := make([]bool, len(allowances))
	for _, pkg := range packages {
		folder := strings.TrimPrefix(pkg.ImportPath, ModulePath+"/")
		if isRecordingPackage(folder) {
			continue
		}
		found, scanFailure := scanFolder(pkg.Dir, folder)
		if scanFailure != nil {
			return nil, nil, scanFailure
		}
		for _, violation := range found {
			if !markAllowed(violation, allowances, used) {
				violations = append(violations, violation)
			}
		}
	}
	for index, allowance := range allowances {
		if !used[index] {
			stale = append(stale, allowance)
		}
	}
	sortViolations(violations)
	return violations, stale, nil
}

func isRecordingPackage(folder string) bool {
	for _, exempt := range recordingPackages {
		if folder == exempt || strings.HasPrefix(folder, exempt+"/") {
			return true
		}
	}
	return false
}

func markAllowed(violation Violation, allowances []Allowance, used []bool) bool {
	for index, allowance := range allowances {
		if allowance.covers(violation) {
			used[index] = true
			return true
		}
	}
	return false
}

// scanFolder lists the folder itself because go list's GoFiles holds only the files of the current operating system.
func scanFolder(directory string, folder string) ([]Violation, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	var violations []Violation
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			return nil, err
		}
		found, err := scanRecordedSource(path.Join(folder, name), source)
		if err != nil {
			return nil, err
		}
		violations = append(violations, found...)
	}
	return violations, nil
}

// scanRecordedSource finds the calls of and references to the unrecorded functions in one file.
func scanRecordedSource(file string, source []byte) ([]Violation, error) {
	fileSet := token.NewFileSet()
	parsed, err := parser.ParseFile(fileSet, file, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var violations []Violation
	report := func(position token.Pos, symbol string, reason string) {
		violations = append(violations, Violation{File: file, Line: fileSet.Position(position).Line, Symbol: symbol, Reason: reason})
	}
	imports := map[string]string{}
	for _, spec := range parsed.Imports {
		importedPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		name := path.Base(importedPath)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == "." && (watchedFunctions(importedPath) != nil || importedPath == "time" && clockFree(file)) {
			report(spec.Pos(), importedPath, dotImportReason)
		}
		if _, unrecorded := unrecordedImports[importedPath]; unrecorded {
			report(spec.Pos(), importedPath, unrecordedImports[importedPath]+": "+importReason)
		}
		imports[name] = importedPath
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		if pointer, ok := node.(*ast.StarExpr); ok && isProcessType(pointer.X, imports) {
			return false
		}
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		qualifier, ok := selector.X.(*ast.Ident)
		if !ok {
			return true
		}
		importedPath, imported := imports[qualifier.Name]
		if !imported {
			return true
		}
		symbol := path.Base(importedPath) + "." + selector.Sel.Name
		if slices.Contains(watchedFunctions(importedPath), selector.Sel.Name) {
			report(selector.Pos(), symbol, unrecordedReason)
		}
		if importedPath == "time" && slices.Contains(clockReads, selector.Sel.Name) && clockFree(file) {
			report(selector.Pos(), symbol, clockReason)
		}
		// cmd owns the output of a check, replayed or not. The compiler's packages are scanned for reads only.
		if !strings.HasPrefix(file, "cmd/") && !strings.HasPrefix(file, compilerFolder) &&
			slices.Contains(unrecordedOutput[importedPath], selector.Sel.Name) {
			report(selector.Pos(), symbol, outputReason)
		}
		return true
	})
	return violations, nil
}

// clockFree reports whether the file lies where nothing may read the clock.
func clockFree(file string) bool {
	return slices.ContainsFunc(clockFreeFolders, func(folder string) bool { return strings.HasPrefix(file, folder) })
}

// isProcessType reports whether an expression names the process type of os/exec.
func isProcessType(expression ast.Expr, imports map[string]string) bool {
	selector, ok := expression.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != processType {
		return false
	}
	qualifier, ok := selector.X.(*ast.Ident)
	return ok && imports[qualifier.Name] == "os/exec"
}

// watchedFunctions are the unrecorded functions of the imported package, nil when it has none.
func watchedFunctions(importedPath string) []string {
	if start := strings.Index(importedPath, compilerPackage); start >= 0 {
		return unrecordedUses[importedPath[start:]]
	}
	return unrecordedUses[importedPath]
}
