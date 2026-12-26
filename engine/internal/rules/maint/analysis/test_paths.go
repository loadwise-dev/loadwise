package analysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// TestPaths shares sharedmisc.TestPathKindInProject answers between the goroutines of one scan, so the scan owner
// reuses what its workers found. Every file system passed to Kind must show the same project snapshot. A nil
// TestPaths asks the file system every time.
type TestPaths struct {
	kinds rule.Memo[testPathQuery, sharedmisc.TestPathKind]
	roots sharedmisc.TestPathRoots
}

type testPathQuery struct {
	file     string
	relative string
}

// Kind is sharedmisc.TestPathKindInProject(fileSystem, file, func(string) string { return relative }).
func (paths *TestPaths) Kind(fileSystem vfs.FS, file string, relative string) sharedmisc.TestPathKind {
	if paths == nil {
		return sharedmisc.TestPathKindInProject(fileSystem, file, func(string) string { return relative })
	}
	return paths.kinds.Get(testPathQuery{file: file, relative: relative}, func() sharedmisc.TestPathKind {
		return paths.roots.Kind(fileSystem, file, relative)
	})
}

// TestProbe is where a per-file check asks whether a file is test code. A nil Paths asks the file system every time.
type TestProbe struct {
	FileSystem vfs.FS
	Paths      *TestPaths
}
