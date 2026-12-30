package requestnode

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type scopedPathFS struct {
	vfs.FS
	program *rule.Program
	scan    *rule.Scan
	probes  int
}

func (files *scopedPathFS) LoadwiseProgram() *rule.Program { return files.program }
func (files *scopedPathFS) LoadwiseScan() *rule.Scan       { return files.scan }
func (files *scopedPathFS) FileExists(path string) bool {
	files.probes++
	return files.FS.FileExists(path)
}

func TestScopedPathRecordsMarkerReadsOncePerProgram(t *testing.T) {
	files := &scopedPathFS{
		FS:      vfstest.FromMap(map[string]string{"/app/..src/package.json": "{}"}, true),
		program: &rule.Program{},
		scan:    &rule.Scan{CurrentDirectory: "/app"},
	}
	const file = "/app/..src/index.ts"
	if relative := RootRelativePath(files, file); relative != "..src/index.ts" {
		t.Fatalf("relative path %q", relative)
	}
	probes := files.probes
	if TestRelativePath(files, file) != "..src/index.ts" || files.probes != probes {
		t.Fatal("repeated marker walk in the same program")
	}
	files.program = &rule.Program{}
	RootRelativePath(files, file)
	if files.probes == probes {
		t.Fatal("marker reads were not recorded by the next program")
	}
}

func processEntrySource(source string) *ast.SourceFile {
	const path = "/tool.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: path}, source, core.ScriptKindTS)
}

func TestPrivateProcessEntriesStayWithSource(t *testing.T) {
	entry := processEntrySource("function run() {} if (require.main === module) run();")
	shared := processEntrySource("function run() {} if (require.main === module) run(); export {run};")
	context := &rule.Context{File: entry}
	if PrivateProcessEntries(context, shared).Len() != 0 {
		t.Fatal("exported handler classified as a private process entry")
	}
	entries := PrivateProcessEntries(context, entry)
	if !entries.Has("run") || PrivateProcessEntries(context, entry) != entries {
		t.Fatal("expected the private entry to be indexed once for this file")
	}
	if PrivateProcessEntries(context, shared).Len() != 0 {
		t.Fatal("the current file's entry leaked into another source")
	}
}

func BenchmarkPrivateProcessEntries(b *testing.B) {
	const calls = 64
	source := processEntrySource("async function run() {" + strings.Repeat("readFileSync(path);", calls) +
		"} if (require.main === module) run();")
	for _, cache := range []bool{false, true} {
		name := "rebuild"
		if cache {
			name = "per-file"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				context := &rule.Context{File: source}
				for range calls {
					var private bool
					if cache {
						private = PrivateProcessEntries(context, source).Has("run")
					} else {
						private = collectPrivateProcessEntries(source).Has("run")
					}
					if !private {
						b.Fatal("private process entry missing")
					}
				}
			}
		})
	}
}
