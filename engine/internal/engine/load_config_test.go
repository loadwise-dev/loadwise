package engine

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPlannedConfigTraversal(t *testing.T) {
	const (
		config = "/project/tsconfig.json"
		first  = "/project/src/first.ts"
		later  = "/project/src/later"
		second = later + "/second.ts"
	)
	cases := []struct {
		name        string
		text        string
		roots       []string
		shortens    bool
		diagnostics bool
		ignoreCase  bool
	}{
		{"extends", `{"extends":"./base.json","compilerOptions":{"strict":"yes"}}`, []string{first}, true, true, false},
		{"explicit files", `{"files":["src/first.ts"],"include":["src/**/*.ts"],"references":[{"path":"./lib"}]}`, []string{first}, true, false, false},
		{"excluded first root", `{"include":["src/**/*.ts"],"exclude":["src/first.ts"]}`, []string{first}, false, false, false},
		{"no matches", `{"include":["src/**/*.tsx"]}`, []string{first}, false, true, false},
		{"empty roots", `{"include":["src/**/*.ts"]}`, nil, false, false, false},
		{"case insensitive", `{"include":["src/**/*.ts"]}`, []string{"/project/SRC/first.ts"}, true, false, true},
		{"case sensitive", `{"include":["src/**/*.ts"]}`, []string{"/project/SRC/first.ts"}, false, false, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			files := map[string]string{
				config:               testCase.text,
				"/project/base.json": `{"compilerOptions":{"strict":true},"include":["src/**/*.ts"]}`,
				first:                "export const first = 1",
				second:               "export const second = 2",
			}
			parse := func(omitInputs bool) (*tsoptions.ParsedCommandLine, *jobFS) {
				shared := newScanFS(vfstest.FromMap(files, !testCase.ignoreCase))
				shared.omitInputs = omitInputs
				host := &programHost{fs: newJobFS(shared, nil), currentDirectory: "/project"}
				job := &protocol.Job{Config: config, Roots: slices.Clone(testCase.roots)}
				parsed, err := parseProgramConfig(host, job)
				if err != nil {
					t.Fatal(err)
				}
				return parsed, host.fs
			}
			ordinary, tracked := parse(false)
			planned, untracked := parse(true)
			if !reflect.DeepEqual(ordinary.ParsedConfig, planned.ParsedConfig) {
				t.Fatal("compiler settings changed when input tracking was disabled")
			}
			if !slices.Equal(planned.ParsedConfig.FileNames, testCase.roots) || planned.ParsedConfig.ProjectReferences != nil {
				t.Fatal("the program must use only the planner's roots")
			}
			diagnostics := func(parsed *tsoptions.ParsedCommandLine) []string {
				var messages []string
				for _, diagnostic := range parsed.GetConfigFileParsingDiagnostics() {
					messages = append(messages, fmt.Sprintf("%d %s", diagnostic.Code(), flattenedMessage(diagnostic)))
				}
				return messages
			}
			want, got := diagnostics(ordinary), diagnostics(planned)
			if (len(want) > 0) != testCase.diagnostics || !slices.Equal(want, got) {
				t.Fatalf("diagnostics with tracking = %v, without tracking = %v", want, got)
			}
			if _, listed := tracked.listed[later]; !listed {
				t.Fatal("tracked config lost a directory dependency")
			}
			if _, listed := untracked.listings.Load(later); listed == testCase.shortens {
				t.Fatalf("untracked config listed the later directory = %t", listed)
			}
			if !untracked.FileExists(second) || !slices.Contains(untracked.GetAccessibleEntries("/project/src").Directories, "later") {
				t.Fatal("the shorter traversal leaked into module resolution")
			}
		})
	}
}
