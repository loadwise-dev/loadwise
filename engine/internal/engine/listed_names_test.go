package engine

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestImportedFileKeepsItsListedName(t *testing.T) {
	const listed = "/project/ExecutionRuntime/index.ts"
	for _, test := range []struct {
		name          string
		caseSensitive bool
		inputs        []string
		want          string
	}{
		{"listed file", false, []string{"/project/main.ts", listed}, listed},
		{"file outside the listing", false, []string{"/project/main.ts"}, "/project/executionRuntime/index.ts"},
		{"two planned spellings", false, []string{listed, "/project/EXECUTIONRUNTIME/index.ts"}, "/project/executionRuntime/index.ts"},
		{"case-sensitive disk", true, []string{listed}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			fileSystem := newScanFS(bundled.WrapFS(vfstest.FromMap(map[string]string{
				"/project/main.ts": `import "./executionRuntime";`,
				listed:             "export const value = 1;",
			}, test.caseSensitive)))
			job := protocol.Job{Roots: []string{"/project/main.ts"}, Inputs: test.inputs}
			run := &scanRun{
				scan:    &rule.Scan{CurrentDirectory: "/project", FS: fileSystem},
				fs:      fileSystem,
				libPath: bundled.LibPath(),
				parses:  &sharedParses{},
				listed:  listedNamesOf([]protocol.Job{job}, "/project", test.caseSensitive),
			}
			loaded, err := run.load(&job)
			if err != nil {
				t.Fatal(err)
			}
			defer loaded.release()
			file := loaded.program.TS.GetSourceFile("/project/executionRuntime/index.ts")
			if test.want == "" {
				if file != nil {
					t.Fatalf("a case-sensitive disk has no file under the import's spelling, got %s", file.FileName())
				}
				return
			}
			if file == nil || file.FileName() != test.want {
				t.Fatalf("got %v, want the file named %s", file, test.want)
			}
		})
	}
}
