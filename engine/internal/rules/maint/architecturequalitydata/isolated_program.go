package architecturequalitydata

import (
	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// IsolatedChecker shares the scan's lazy single-file program across the hygiene and modern syntax checks.
// Standalone calls (including unit tests) have no engine program.
func IsolatedChecker(fileSystem vfs.FS, source *ast.SourceFile) func() *checker.Checker {
	scan := &rule.Scan{}
	if program := rule.ProgramOfFS(fileSystem); program != nil && program.Scan != nil {
		scan = program.Scan
	}
	return func() *checker.Checker {
		fileName := source.FileName()
		if !tspath.IsRootedDiskPath(fileName) || tspath.NormalizePath(fileName) != fileName {
			return nil
		}
		return scanservice.IsolatedChecker(scan, source)
	}
}
