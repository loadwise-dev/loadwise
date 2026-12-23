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

// isolatedLibrary is the one library file the isolated program loads (`lib: ['lib.es2022.d.ts']`); the files it
// references come with it.
const isolatedLibrary = "lib.es2022.d.ts"

type libraryEntry struct {
	once sync.Once
	file *ast.SourceFile
}

// IsolatedChecker returns a lazy checker for one file-analysis task. Workers
// may share a syntax tree and libraries, but each needs its own mutable checker.
// The task's checks call this closure sequentially.
func IsolatedChecker(scan *rule.Scan, file *ast.SourceFile) func() *checker.Checker {
	var isolated *checker.Checker
	return func() *checker.Checker {
		if isolated == nil {
			fileName := file.FileName()
			if !tspath.IsRootedDiskPath(fileName) || tspath.NormalizePath(fileName) != fileName {
				return nil
			}
			program := Of(scan).isolatedProgram(file)
			isolated, _ = program.GetTypeChecker(context.Background())
		}
		return isolated
	}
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
