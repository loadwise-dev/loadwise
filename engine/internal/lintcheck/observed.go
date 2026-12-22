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
	"io/ioutil":                    {"ReadFile", "ReadDir"},
	"path/filepath":                {"EvalSymlinks", "Walk", "WalkDir", "Glob"},
	"os/exec":                      {"Command", "CommandContext", "LookPath"},
	"syscall":                      systemCalls,
	"golang.org/x/sys/unix":        systemCalls,
	"golang.org/x/sys/windows":     systemCalls,
	compilerPackage + "vfs/osvfs":  {"FS"},
	compilerPackage + "nativepath": {"Realpath", "IsSymlinkOrReparsePoint"},
	// The recorder's own way around itself, for a cache that records each answer it gives.
	ModulePath + "/internal/observed": {"UnrecordedFS"},
}

var systemCalls = []string{"Open", "Openat", "CreateFile", "Stat", "Lstat", "Fstatat", "Access", "Readlink",
	"ReadDirent", "Getdents", "FindFirstFile", "GetFileAttributes", "GetFileAttributesEx", "StartProcess", "ForkExec",
	"CreateProcess", "Statfs"}

// compilerPackage starts the import paths of the compiler's packages, matched as a suffix of an import path.
const compilerPackage = "/internal/tsgo/"

// unrecordedOutput is what prints past a check's result. A replayed result holds only what the result carries and
// what observed.Stderr recorded, so the engine's packages print through those.
var unrecordedOutput = map[string][]string{
	"os":  {"Stdout", "Stderr"},
	"fmt": {"Print", "Printf", "Println"},
}

const (
	outputReason     = "return the text with the check's result or print it with observed.Stderr, or add an allowlist entry saying why a replay loses nothing"
	unrecordedReason = "go through internal/observed, or add an allowlist entry saying why a replay cannot go stale"
	dotImportReason  = "a dot import hides the uses the gate looks for"
)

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
	editorReason     = "part of notifyEditor, an effect recorded by observed.Did at its top and repeated on a replay"
)

// allowedUnrecorded is the gate's allowlist. An entry that matches no use fails the gate.
var allowedUnrecorded = []Allowance{
	{"cmd/loadwise-engine/check.go", "os.OpenFile", "appendTimings only appends to the file LOADWISE_CHECK_TIMINGS names, which is not part of the output"},
	{"internal/machine/memory_linux.go", "os.ReadFile", poolSizingReason},
	{"internal/machine/memory_linux.go", "os.DirFS", poolSizingReason},
	{"internal/checkrun/claim.go", "os.OpenFile", "creates a claim file to write the baseline, under --write-baseline, which is never stored"},
	{"internal/checkrun/check_editor.go", "os.Stat", editorReason},
	{"internal/checkrun/check_editor.go", "os.Lstat", editorReason},
	{"internal/checkrun/check_editor.go", "os.ReadDir", editorReason},
	{"internal/checkrun/check_os_windows.go", "syscall.CreateFile", "linkCount records the path with observed.Path"},
	{"internal/checkrun/run.go", "os.Stderr", "debug timings before a check falls back to Node, which is never stored"},
	{"internal/shared/system/terminal_style.go", "os.Stdout", "only asks whether stdout is a terminal, which is part of the key"},
	{"internal/checkrun/online.go", "exec.Command", "the dependency helper; observed.Taint right before it keeps the check from being stored"},
	{"internal/plan/files/directories.go", "os.Open", "readEntries reads a listing once for users that depend on it to different degrees; Read, Sorted, Known, RegularFile and PlainEntry record what each hands out, and a failed read is recorded with observed.Opened"},
	{"internal/plan/files/fsinfo_windows.go", "syscall.CreateFile", "openForQuery records the path and outcome with observed.Looked"},
	{"internal/plan/files/git_other.go", "syscall.Access", "executableFile records the path and outcome with observed.Looked"},
	{"internal/engine/fs.go", "observed.UnrecordedFS", "the session answers existence probes from listings it reads once, and records each probe with its answer (observed.File, observed.Directory, observed.Found)"},
	{"internal/plan/files/git.go", "exec.Command", "spawnGit is called only by the recording runGit and its replay runner (observed.go); explainFailure taints the record before its own question"},
	{"internal/plan/lwconfig/checkargs.go", "exec.Command", "spawnGit, called only by the recording runGit and its replay runner (observed.go)"},
	{"internal/rules/maint/polyglot/compatibility.go", "exec.CommandContext", astGrepReason},
	{"internal/rules/maint/polyglot/large_go.go", "exec.CommandContext", astGrepReason},
	{"internal/rules/maint/polyglot/polyglot.go", "exec.CommandContext", astGrepReason},
	{"internal/shared/system/git.go", "exec.CommandContext", "spawnGit, reached only through runGit, whose callers are RunGit and its replay runner (git_observed.go)"},
	{"internal/shared/system/git_windows.go", "exec.CommandContext", "the PowerShell cleanup after a git run that ended in an error; such an answer keeps the check from being stored"},
	{"internal/shared/system/fixwrite", "", "writes fixes and baselines, which only run under options that are never stored"},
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
		if name == "." && watchedFunctions(importedPath) != nil {
			report(spec.Pos(), importedPath, dotImportReason)
		}
		imports[name] = importedPath
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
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
		// cmd owns the output of a check, replayed or not.
		if strings.HasPrefix(file, "internal/") && slices.Contains(unrecordedOutput[importedPath], selector.Sel.Name) {
			report(selector.Pos(), symbol, outputReason)
		}
		return true
	})
	return violations, nil
}

// watchedFunctions are the unrecorded functions of the imported package, nil when it has none.
func watchedFunctions(importedPath string) []string {
	if start := strings.Index(importedPath, compilerPackage); start >= 0 {
		return unrecordedUses[importedPath[start:]]
	}
	return unrecordedUses[importedPath]
}
