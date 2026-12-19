// Go counterpart of originalProgram in lib/maintainability/site-fixes/isolated-program.ts, which stays in Node: the
// file checked alone, so imports stay unresolved and only the syntax-level bindings of the checker are used.
// TODO(F-scan-program): the scan should hand over the checker it already built for the file instead.
package architecturequalitydata

import (
	"context"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/tsoptions"
	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/internal/vfs/vfstest"
)

// isolatedHost serves the parsed file itself, as the TS host does.
type isolatedHost struct {
	compiler.CompilerHost
	sourceFile *ast.SourceFile
}

func (host isolatedHost) GetSourceFile(options ast.SourceFileParseOptions) *ast.SourceFile {
	if options.FileName == host.sourceFile.FileName() {
		return host.sourceFile
	}
	return host.CompilerHost.GetSourceFile(options)
}

// isolatedProgramChecker returns the checker of a program holding only sourceFile, with the function that releases it;
// nil when the file name is not an absolute path (no program can hold it).
func isolatedProgramChecker(sourceFile *ast.SourceFile) (*checker.Checker, func()) {
	fileName := sourceFile.FileName()
	if !tspath.IsRootedDiskPath(fileName) || tspath.NormalizePath(fileName) != fileName {
		return nil, func() {}
	}
	directory := tspath.GetDirectoryPath(fileName)
	fileSystem := vfstest.FromMap(map[string]string{fileName: sourceFile.Text()}, true)
	host := isolatedHost{
		CompilerHost: compiler.NewCompilerHost(directory, fileSystem, "/lib", nil, nil),
		sourceFile:   sourceFile,
	}
	options := &core.CompilerOptions{
		NoResolve: core.TSTrue,
		AllowJs:   core.TSTrue,
		NoEmit:    core.TSTrue,
		NoLib:     core.TSTrue,
		Strict:    core.TSTrue,
	}
	config := tsoptions.NewParsedCommandLine(options, []string{fileName}, tspath.ComparePathsOptions{
		UseCaseSensitiveFileNames: true,
		CurrentDirectory:          directory,
	})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host, SingleThreaded: core.TSTrue})
	return program.GetTypeChecker(context.Background())
}
