package scanservice

import (
	"context"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// isolatedLibrary is the one library file the isolated program loads (`lib: ['lib.es2022.d.ts']` of
// lib/maintainability/site-fixes/isolated-program.ts); the files it references come with it.
const isolatedLibrary = "lib.es2022.d.ts"

type isolatedEntry struct {
	once    sync.Once
	checker *checker.Checker
}

type libraryEntry struct {
	once sync.Once
	file *ast.SourceFile
}

// IsolatedChecker is originalProgram(sourceFile).getTypeChecker() of isolated-program.ts: the file checked alone
// against the standard library, imports left unresolved. The program shares the file's syntax tree, so nodes of the
// file are the checker's own, and is built once per file. The caller owns the checker as it owns the file: one
// goroutine at a time.
func IsolatedChecker(scan *rule.Scan, file *ast.SourceFile) *checker.Checker {
	services := Of(scan)
	loaded, _ := services.isolated.LoadOrStore(file, &isolatedEntry{})
	entry := loaded.(*isolatedEntry)
	entry.once.Do(func() {
		program := services.isolatedProgram(file)
		// The checker stays with the file for the rest of the scan, so it is never released to the program's pool.
		entry.checker, _ = program.GetTypeChecker(context.Background())
	})
	return entry.checker
}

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
		// One checker, as the isolated program of the TypeScript engine has.
		Checkers: new(1),
	}
}

func (s *Services) isolatedProgram(file *ast.SourceFile) *compiler.Program {
	fileName := file.FileName()
	currentDirectory := tspath.GetDirectoryPath(fileName)
	// The program keys the file's metadata by the path it computes for the root, and the checker looks it up by
	// file.Path(), which the scan's program computed: on a case-insensitive file system that path is lower-cased.
	useCaseSensitiveFileNames := tspath.ToPath(fileName, currentDirectory, true) == file.Path()
	host := &isolatedHost{
		services:         s,
		file:             file,
		currentDirectory: currentDirectory,
		fs:               bundled.WrapFS(vfstest.FromMap(map[string]string{fileName: file.Text()}, useCaseSensitiveFileNames)),
	}
	commandLine := tsoptions.NewParsedCommandLine(isolatedOptions(), []string{fileName}, tspath.ComparePathsOptions{
		UseCaseSensitiveFileNames: useCaseSensitiveFileNames,
		CurrentDirectory:          host.currentDirectory,
	})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: commandLine, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	return program
}

// isolatedHost serves the file itself and the bundled library, which the scan parses once.
type isolatedHost struct {
	services         *Services
	file             *ast.SourceFile
	currentDirectory string
	fs               vfs.FS
}

var _ compiler.CompilerHost = (*isolatedHost)(nil)

func (h *isolatedHost) FS() vfs.FS                             { return h.fs }
func (h *isolatedHost) DefaultLibraryPath() string             { return bundled.LibPath() }
func (h *isolatedHost) GetCurrentDirectory() string            { return h.currentDirectory }
func (h *isolatedHost) Trace(_ *diagnostics.Message, _ ...any) {}

func (h *isolatedHost) GetSourceFile(options ast.SourceFileParseOptions) *ast.SourceFile {
	if options.FileName == h.file.FileName() {
		return h.file
	}
	loaded, _ := h.services.libraries.LoadOrStore(options.FileName, &libraryEntry{})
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
