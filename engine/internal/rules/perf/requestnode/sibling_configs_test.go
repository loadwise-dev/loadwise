package requestnode

import (
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type siblingTestFS struct {
	vfs.FS
	scan *rule.Scan
}

func (fileSystem *siblingTestFS) LoadwiseScan() *rule.Scan {
	return fileSystem.scan
}

func siblingTestContext(files map[string]string) *rule.Context {
	scan := &rule.Scan{CurrentDirectory: "/repo"}
	fs := &siblingTestFS{FS: vfstest.FromMap(files, true), scan: scan}
	scan.FS = fs
	options := &core.CompilerOptions{NoLib: core.TSTrue}
	host := compiler.NewCompilerHost(scan.CurrentDirectory, fs, "/lib", nil, nil)
	commandLine := tsoptions.NewParsedCommandLine(options, nil, tspath.ComparePathsOptions{
		UseCaseSensitiveFileNames: true, CurrentDirectory: scan.CurrentDirectory,
	})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: commandLine, Host: host, SingleThreaded: core.TSTrue})
	return &rule.Context{Scan: scan, Program: &rule.Program{TS: program, Scan: scan, FS: fs, Options: options}}
}

func TestSiblingConfigDiscovery(t *testing.T) {
	context := siblingTestContext(map[string]string{
		"/repo/.git/tsconfig.json":           "",
		"/repo/tsconfig.json":                "",
		"/repo/a/jsconfig.json":              "",
		"/repo/z/tsconfig.json":              "",
		"/repo/z/jsconfig.json":              "",
		"/repo/z/nested/tsconfig.json":       "",
		"/repo/node_modules/a/tsconfig.json": "",
		"/repo/dist/tsconfig.json":           "",
		"/repo/tmp/jsconfig.json":            "",
		"/repo/a/tsconfig.build.json":        "",
	})
	got := discoverSiblingConfigPaths(context, "/repo", fileKey(context, "tsconfig.json"))
	want := []string{"/repo/z/jsconfig.json", "/repo/z/tsconfig.json", "/repo/z/nested/tsconfig.json", "/repo/a/jsconfig.json"}
	if !slices.Equal(got, want) {
		t.Fatalf("discovery order = %v, want %v", got, want)
	}
}

func TestSiblingConfigRoots(t *testing.T) {
	context := siblingTestContext(map[string]string{
		"/package.json":              `{"workspaces":[]}`,
		"/repo/package.json":         `{"workspaces":{}}`,
		"/repo/pkg/package.json":     `{"workspaces":0}`,
		"/repo/pkg/sub/package.json": "invalid",
		"/repo/pkg/other/.git":       "gitdir: elsewhere",
	})
	if !hasWorkspaceMarker(context.FS(), "/repo") || hasWorkspaceMarker(context.FS(), "/repo/pkg") || hasWorkspaceMarker(context.FS(), "/repo/pkg/sub") {
		t.Fatal("unexpected workspace truthiness")
	}
	if root := findRepoRoot(context, "pkg/sub"); root != "/" {
		t.Fatalf("expected outermost workspace, got %q", root)
	}
	if root := findRepoRoot(context, "pkg/other/src"); root != "/repo/pkg/other" {
		t.Fatalf("expected Git boundary, got %q", root)
	}
	context.Program.Options.ConfigFilePath = "./pkg/../tsconfig.json"
	if dir := findConfigDir(context, nil); dir != "/repo" {
		t.Fatalf("config directory = %q", dir)
	}
}

func TestSiblingFileKey(t *testing.T) {
	context := siblingTestContext(nil)
	if fileKey(context, "/repo/A/../B") != fileKey(context, "B") {
		t.Fatal("absolute and relative spellings must compare equal")
	}
	first, second := "project-k", "project-K"
	if resolvePath(context, first) == resolvePath(context, second) {
		t.Fatal("inventory keys must retain distinct spellings")
	}
	if (fileKey(context, first) == fileKey(context, second)) != (runtime.GOOS == "windows") {
		t.Fatal("ownership must fold case on Windows only")
	}
}

func TestSiblingConfigListings(t *testing.T) {
	context := siblingTestContext(map[string]string{
		"/repo/jsconfig.json":             `{"files":["types.d.mts","types.d.CTS","node_modules/pkg/index.js"],}`,
		"/repo/bad/tsconfig.json":         `{"files":[`,
		"/repo/types.d.mts":               "",
		"/repo/types.d.CTS":               "",
		"/repo/node_modules/pkg/index.js": "",
	})
	listings := siblingConfigListings(context, "/repo")
	if len(listings) != 1 {
		t.Fatalf("expected one readable config, got %d", len(listings))
	}
	listing := listings[0]
	if listing.options.AllowJs != core.TSTrue || len(listing.fileNames) != 3 || len(listing.candidates) != 0 {
		t.Fatalf("jsconfig defaults, roots or filters differ: %+v", listing)
	}
}

func TestSiblingFileRecordAndProgram(t *testing.T) {
	const fileName = "/repo/caller.ts"
	context := siblingTestContext(map[string]string{fileName: "\ufefffirst();\r\nsecond?.(1);\nthird<string>('x');"})
	if readSiblingFileRecord(context, "/repo/missing.ts") != nil {
		t.Fatal("unreadable file should be ignored")
	}
	record := readSiblingFileRecord(context, fileName)
	if record == nil || !slices.Equal(record.Names.Values(), []string{"first", "second", "third"}) {
		t.Fatalf("unexpected caller record: %+v", record)
	}
	if readSiblingFileRecord(context, fileName) != record {
		t.Fatal("the same scan should reuse its text inventory")
	}
	entry := SiblingConfigEntry{
		ConfigPath: "/repo/tsconfig.json",
		Options:    &core.CompilerOptions{NoLib: core.TSTrue},
		FileNames:  []string{fileName},
	}
	first := siblingProgramFor(context, entry)
	entry.ConfigPath = "/repo/pkg/../tsconfig.json"
	if first.GetSourceFile(fileName) == nil || siblingProgramFor(context, entry) != first {
		t.Fatal("expected a single lazy program keyed by resolved config path")
	}
}

func TestSingleProgramCallerNamesSkipInventory(t *testing.T) {
	scan := &rule.Scan{CurrentDirectory: "/app", ProgramCount: 1}
	names := projectCallerNames(&rule.Context{Scan: scan}, graphFile("first(); first();"))
	if !slices.Equal(names.Values(), []string{"first"}) {
		t.Fatalf("caller names = %v", names.Values())
	}
	var empty rule.Memo[siblingRecordKey, *siblingFileRecord]
	inventory := siblingRecords.InScan(scan, func() *rule.Memo[siblingRecordKey, *siblingFileRecord] { return &empty })
	if inventory != &empty {
		t.Fatal("a single program retained a shared caller inventory")
	}
}

func TestCallerNamesSharedAcrossProgramsAndSeparatedByText(t *testing.T) {
	const fileName = "/repo/caller.ts"
	const original = "first(); first();"
	const overlay = "second();"
	inputs := []string{original, original, overlay}
	scan := &rule.Scan{CurrentDirectory: "/repo", ProgramCount: len(inputs)}
	var inventory rule.Memo[siblingRecordKey, *siblingFileRecord]
	siblingRecords.InScan(scan, func() *rule.Memo[siblingRecordKey, *siblingFileRecord] { return &inventory })
	records := make([]*siblingFileRecord, len(inputs))
	var workers sync.WaitGroup
	for index, text := range inputs {
		context := siblingTestContext(map[string]string{fileName: text})
		context.Scan, context.Program.Scan = scan, scan
		context.Program.TS = siblingProgramFor(context, SiblingConfigEntry{
			ConfigPath: "/repo/tsconfig.json", Options: context.Program.Options, FileNames: []string{fileName},
		})
		workers.Go(func() {
			groups := indexCallerFiles(context)
			record := inventory.Get(siblingRecordKey{path: fileName, text: text}, func() *siblingFileRecord { return nil })
			if record == nil || readSiblingFileRecord(context, fileName) != record || record.Text != text || record.Names.Len() != 1 {
				t.Errorf("unexpected record for %q: %+v", text, record)
				return
			}
			records[index] = record
			group := groups[record.Names.Values()[0]]
			if len(groups) != 1 || len(group.sources) != 1 || group.sources[0] != context.Program.TS.GetSourceFile(fileName) {
				t.Errorf("caller index did not retain this program's source for %q", text)
			}
		})
	}
	workers.Wait()
	if records[0] != records[1] || records[0] == records[2] {
		t.Fatal("only matching paths and source text should share a caller record")
	}
}
