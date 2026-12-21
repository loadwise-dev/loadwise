package maint

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnosticwriter"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/locale"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// isolated-program.ts: the file is checked alone against the standard library, imports left unresolved. The library
// files are parsed once per process.

const isolatedLibrary = "lib.es2022.d.ts"

type libraryEntry struct {
	once sync.Once
	file *ast.SourceFile
}

var libraries sync.Map // file name -> *libraryEntry

func isolatedOptions() *core.CompilerOptions {
	return &core.CompilerOptions{
		NoResolve: core.TSTrue,
		AllowJs:   core.TSTrue,
		NoEmit:    core.TSTrue,
		Strict:    core.TSTrue,
		Target:    core.ScriptTargetES2022,
		Lib:       []string{isolatedLibrary},
		Jsx:       core.JsxEmitPreserve,
		Types:     []string{},
		Checkers:  new(1),
	}
}

// isolatedProgram is programFor: a program whose only root is the file, sharing its syntax tree.
type isolatedProgram struct {
	program *compiler.Program
	checker *checker.Checker
}

type singleFileFS struct {
	fileName      string
	text          string
	caseSensitive bool
}

var _ vfs.FS = singleFileFS{}

func (f singleFileFS) matches(path string) bool {
	if f.caseSensitive {
		return path == f.fileName
	}
	return strings.EqualFold(path, f.fileName)
}

func (f singleFileFS) UseCaseSensitiveFileNames() bool          { return f.caseSensitive }
func (f singleFileFS) FileExists(path string) bool              { return f.matches(path) }
func (f singleFileFS) ReadFile(path string) (string, bool)      { if f.matches(path) { return f.text, true }; return "", false }
func (f singleFileFS) WriteFile(string, string) error           { return vfs.ErrPermission }
func (f singleFileFS) AppendFile(string, string) error          { return vfs.ErrPermission }
func (f singleFileFS) Remove(string) error                      { return vfs.ErrPermission }
func (f singleFileFS) Chtimes(string, time.Time, time.Time) error { return vfs.ErrPermission }
func (f singleFileFS) DirectoryExists(string) bool              { return false }
func (f singleFileFS) GetAccessibleEntries(string) vfs.Entries  { return vfs.Entries{} }
func (f singleFileFS) Stat(string) vfs.FileInfo                 { return nil }
func (f singleFileFS) WalkDir(string, vfs.WalkDirFunc) error    { return nil }
func (f singleFileFS) Realpath(path string) string              { return path }

func programFor(source *ast.SourceFile) *isolatedProgram {
	fileName := source.FileName()
	if !tspath.IsRootedDiskPath(fileName) || tspath.NormalizePath(fileName) != fileName {
		return nil
	}
	directory := tspath.GetDirectoryPath(fileName)
	caseSensitive := tspath.ToPath(fileName, directory, true) == source.Path()
	host := &isolatedHost{
		file:      source,
		directory: directory,
		fs:        bundled.WrapFS(singleFileFS{fileName: fileName, text: source.Text(), caseSensitive: caseSensitive}),
	}
	commandLine := tsoptions.NewParsedCommandLine(isolatedOptions(), []string{fileName}, tspath.ComparePathsOptions{
		UseCaseSensitiveFileNames: caseSensitive,
		CurrentDirectory:          directory,
	})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: commandLine, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, _ := program.GetTypeChecker(context.Background())
	return &isolatedProgram{program: program, checker: typeChecker}
}

type isolatedHost struct {
	file      *ast.SourceFile
	directory string
	fs        vfs.FS
}

var _ compiler.CompilerHost = (*isolatedHost)(nil)

func (h *isolatedHost) FS() vfs.FS                             { return h.fs }
func (h *isolatedHost) DefaultLibraryPath() string             { return bundled.LibPath() }
func (h *isolatedHost) GetCurrentDirectory() string            { return h.directory }
func (h *isolatedHost) Trace(_ *diagnostics.Message, _ ...any) {}

func (h *isolatedHost) GetSourceFile(options ast.SourceFileParseOptions) *ast.SourceFile {
	if options.FileName == h.file.FileName() {
		return h.file
	}
	return h.library(options)
}

// library is a bundled library file, parsed once per process: the hosts' file systems hold no other file the
// program does not already have.
func (h *isolatedHost) library(options ast.SourceFileParseOptions) *ast.SourceFile {
	loaded, _ := libraries.LoadOrStore(options.FileName, &libraryEntry{})
	entry := loaded.(*libraryEntry)
	entry.once.Do(func() {
		text, ok := h.fs.ReadFile(options.FileName)
		if !ok {
			return
		}
		entry.file = parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(options.FileName))
	})
	return entry.file
}

func (h *isolatedHost) GetResolvedProjectReference(string, tspath.Path) *tsoptions.ParsedCommandLine {
	return nil
}

// programHost serves several of the scan's syntax trees, and the bundled library files.
type programHost struct {
	files     map[string]*ast.SourceFile
	directory string
	fs        vfs.FS
}

var _ compiler.CompilerHost = (*programHost)(nil)

func (h *programHost) FS() vfs.FS                             { return h.fs }
func (h *programHost) DefaultLibraryPath() string             { return bundled.LibPath() }
func (h *programHost) GetCurrentDirectory() string            { return h.directory }
func (h *programHost) Trace(_ *diagnostics.Message, _ ...any) {}

func (h *programHost) GetSourceFile(options ast.SourceFileParseOptions) *ast.SourceFile {
	if file := h.files[options.FileName]; file != nil {
		return file
	}
	return (&isolatedHost{directory: h.directory, fs: h.fs}).library(options)
}

func (h *programHost) GetResolvedProjectReference(string, tspath.Path) *tsoptions.ParsedCommandLine {
	return nil
}

// isolatedState is originalProgram and originalTypeErrors of one file.
type isolatedState struct {
	once    sync.Once
	program *isolatedProgram
	errors  map[string]int
}

func (r *run) originalProgram(source *ast.SourceFile) *isolatedProgram {
	state := r.fileState(source)
	state.isolated.once.Do(func() { state.isolated.program = programFor(source) })
	return state.isolated.program
}

func (r *run) originalChecker(source *ast.SourceFile) *checker.Checker {
	if program := r.originalProgram(source); program != nil {
		return program.checker
	}
	return nil
}

// typeErrors are the file's type errors as `code:message` counts, so a rewrite that adds one shows up wherever it
// sits.
func typeErrors(source *ast.SourceFile, program *isolatedProgram) map[string]int {
	counts := map[string]int{}
	for _, diagnostic := range program.program.GetSemanticDiagnostics(context.Background(), source) {
		key := strconv.Itoa(int(diagnostic.Code())) + ":" +
			diagnosticwriter.FlattenDiagnosticMessage(diagnosticwriter.WrapASTDiagnostic(diagnostic), "\n", locale.Default)
		counts[key]++
	}
	return counts
}

// typeChecksAsBefore: the rewritten text has no type error the original lacks.
func (r *run) typeChecksAsBefore(file *sitefix.File, rewritten string) bool {
	program := r.originalProgram(file.Source)
	if program == nil {
		return false
	}
	state := r.fileState(file.Source)
	if state.isolated.errors == nil {
		state.isolated.errors = typeErrors(file.Source, program)
	}
	rewrittenSource := sitefix.Parse(file.Absolute, rewritten, file.ScriptKind)
	rewrittenProgram := programFor(rewrittenSource)
	if rewrittenProgram == nil {
		return false
	}
	for key, count := range typeErrors(rewrittenSource, rewrittenProgram) {
		if count > state.isolated.errors[key] {
			return false
		}
	}
	return true
}
