package rule

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The lookups below give a function that receives only what its TypeScript original receives (a program, a checker
// or a file system) the place where its module-level WeakMap or scan-scoped variable lives: Key.InProgram and
// Key.InScan. They keep ported signatures free of an extra context parameter.

var (
	programsByCompilerProgram sync.Map // *compiler.Program -> *Program
	programsByChecker         sync.Map // *checker.Checker -> *Program
)

// Track makes ProgramOf and ProgramOfChecker find the program. The engine calls it when it has built a program and
// calls the returned function when the program's analysis is over, which lets the program be collected.
func (p *Program) Track() (untrack func()) {
	programsByCompilerProgram.Store(p.TS, p)
	if p.Checker != nil {
		programsByChecker.Store(p.Checker, p)
	}
	return func() {
		programsByCompilerProgram.Delete(p.TS)
		if p.Checker != nil {
			programsByChecker.Delete(p.Checker)
		}
	}
}

// ProgramOf is the program the engine is analysing for a compiler program, for state the TypeScript engine keys by
// program (`WeakMap<Program, ...>`). It panics for a program the engine did not build: such state would be lost.
func ProgramOf(program *compiler.Program) *Program {
	if known, ok := programsByCompilerProgram.Load(program); ok {
		return known.(*Program)
	}
	panic("rule.ProgramOf: the engine is not analysing this program")
}

// ProgramOfChecker is ProgramOf for state the TypeScript engine keys by type checker.
func ProgramOfChecker(typeChecker *checker.Checker) *Program {
	if known, ok := programsByChecker.Load(typeChecker); ok {
		return known.(*Program)
	}
	panic("rule.ProgramOfChecker: the engine is not analysing a program with this checker")
}

// scanFileSystem is what the engine's file systems implement: the ones in Scan.FS, Program.FS and Context.FS().
type scanFileSystem interface {
	LoadwiseScan() *Scan
}

// ScanOf is the scan a file system of the engine belongs to, for state the TypeScript engine keeps in a module-level
// variable for the length of a scan, and for process.cwd() (Scan.CurrentDirectory). It panics for any other file
// system.
func ScanOf(fileSystem vfs.FS) *Scan {
	if carrier, ok := fileSystem.(scanFileSystem); ok {
		if scan := carrier.LoadwiseScan(); scan != nil {
			return scan
		}
	}
	panic("rule.ScanOf: not a file system of the engine's scan")
}

// repositoryMarker is what findRepositoryRoot looks for: a `.git` folder, or the file a worktree has in its place.
const repositoryMarker = ".git"

// FindRepositoryRoot is findRepositoryRoot(start, fallback) of lib/shared/formats/finding-location.ts: the nearest
// folder at or above start that holds `.git`, else the fallback. Pass start again where the TypeScript caller leaves
// the fallback out.
func FindRepositoryRoot(fileSystem vfs.FS, start string, fallback string) string {
	currentDirectory := ScanOf(fileSystem).CurrentDirectory
	for directory := tspath.ResolvePath(currentDirectory, start); ; directory = tspath.GetDirectoryPath(directory) {
		marker := tspath.CombinePaths(directory, repositoryMarker)
		if fileSystem.DirectoryExists(marker) || fileSystem.FileExists(marker) {
			return directory
		}
		if tspath.GetDirectoryPath(directory) == directory {
			return tspath.ResolvePath(currentDirectory, fallback)
		}
	}
}

// IsDefaultLibrary is program.isSourceFileDefaultLibrary(sourceFile) for code that holds the checker but not the
// program, as isDefaultLibrary(checker, sourceFile) of the TypeScript engine does.
func IsDefaultLibrary(typeChecker *checker.Checker, file *ast.SourceFile) bool {
	return ProgramOfChecker(typeChecker).TS.IsSourceFileDefaultLibrary(file.Path())
}

// programFileSystem is what a job's file system implements: Program.FS and the Context.FS() of a file in a program.
type programFileSystem interface {
	LoadwiseProgram() *Program
}

// ProgramOfFS is the program whose analysis reads through the file system, or nil for the scan's own file system
// (Scan.FS). A function that receives only a vfs.FS prints a note with it: ProgramOfFS(fileSystem).Note(line).
func ProgramOfFS(fileSystem vfs.FS) *Program {
	if carrier, ok := fileSystem.(programFileSystem); ok {
		return carrier.LoadwiseProgram()
	}
	return nil
}

// rawFileSystem is implemented by the engine's file systems.
type rawFileSystem interface {
	ReadFileBytes(path string) ([]byte, bool)
}

// ReadFileBytes is fs.readFileSync(path): the bytes as they are on disk. vfs.FS.ReadFile drops a byte order mark and
// decodes UTF-16, so code that counts bytes or reads a mark itself (readBoundedSourceBytes) reads with this. The read
// is recorded like any other.
func ReadFileBytes(fileSystem vfs.FS, path string) ([]byte, bool) {
	if raw, ok := fileSystem.(rawFileSystem); ok {
		return raw.ReadFileBytes(path)
	}
	text, ok := fileSystem.ReadFile(path)
	return []byte(text), ok
}
