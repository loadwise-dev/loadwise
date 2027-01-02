package analysismodule

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// withProgram gives the file system the program the analyzers ask it for.
func (files *preparationFS) withProgram() vfs.FS {
	files.program = &rule.Program{Scan: &rule.Scan{CurrentDirectory: "/repo", FS: files}, FS: files}
	return files
}

// broken.ts is the only file that imports used.ts, so a scan that loses it must not call used.ts unreferenced.
var oneBrokenFile = map[string]string{
	"/repo/package.json":  `{"name":"app","private":true,"main":"src/main.ts"}`,
	"/repo/src/main.ts":   "import './broken';\nexport const loose = (value: any) => value as unknown as string;\n",
	"/repo/src/broken.ts": "import { used } from './used';\nused();\n",
	"/repo/src/used.ts":   "export function used() {}\n",
}

const brokenFile = "src/broken.ts"

func scanOneBroken(test *testing.T, workers int, host ScanHost) model.SourceScan {
	test.Helper()
	return scanSourceFixture(test, oneBrokenFile, workers, host)
}

func scanSourceFixture(test *testing.T, inputs map[string]string, workers int, host ScanHost) model.SourceScan {
	test.Helper()
	newFS := func() vfs.FS {
		owner := &preparationFS{FS: vfstest.FromMap(inputs, true)}
		return owner.withProgram()
	}
	files := newFS()
	host.WorkerLimit, host.NewWorkerFS, host.WithoutGit = workers, newFS, true
	host.NoteOnce, host.NoteFlowSkips = func(string, string) {}, func([]model.SkippedFile) {}
	host.LanguageOf = func(string) (string, bool) { return "", false }
	if host.CreateResolver == nil {
		host.CreateResolver = func(root string, sources, declarations []string) model.ModuleResolver {
			return maintinputs.CreateResolver(files, root, sources, declarations, nil)
		}
	}
	result, err := Scan(files, host, "/repo", model.MaintainabilityPolicy{}, model.ScanOptions{})
	if err != nil {
		test.Fatal(err)
	}
	return result
}

func checkContained(test *testing.T, result model.SourceScan) {
	test.Helper()
	want := []model.SkippedFile{{File: brokenFile, Reason: "Internal error: injected fault"}}
	if !slices.Equal(result.SkippedFiles, want) || len(result.Defects) != 1 || !strings.Contains(result.Defects[0], "injected fault") {
		test.Errorf("skipped %v, defects %d", result.SkippedFiles, len(result.Defects))
	}
	rules := map[string]bool{}
	for _, finding := range result.Findings {
		rules[finding.RuleID()] = true
	}
	if len(rules) == 0 {
		test.Error("the findings of the other files are gone")
	}
}

func TestAFaultInOneFileLeavesTheOthersReported(test *testing.T) {
	for _, workers := range []int{1, 2} {
		if workers > 1 && runtime.GOMAXPROCS(0) < 2 {
			continue
		}
		parse := func(fileName, text string) *ast.SourceFile {
			if strings.HasSuffix(fileName, brokenFile) {
				panic("injected fault")
			}
			return nil
		}
		result := scanOneBroken(test, workers, ScanHost{ParseFile: parse})
		checkContained(test, result)
		for _, finding := range result.Findings {
			if finding.RuleID() == "unreferenced-file" || finding.RuleID() == "unused-export" {
				test.Errorf("%s is claimed without knowing what %s imports", finding.RuleID(), brokenFile)
			}
		}
		if !slices.Contains(result.SkippedRules, "unreferenced-file") {
			test.Errorf("skipped rules %v", result.SkippedRules)
		}
	}
}

// A fault while the facts of a parsed file are turned into findings, on the owner or on its worker.
func TestAFaultFinishingOneFileLeavesTheOthersReported(test *testing.T) {
	failing := func(resolver model.ModuleResolver) model.ModuleResolver {
		optionsFor := resolver.OptionsFor
		resolver.OptionsFor = func(name string) *core.CompilerOptions {
			if strings.HasSuffix(name, brokenFile) {
				panic("injected fault")
			}
			return optionsFor(name)
		}
		return resolver
	}
	shared := vfstest.FromMap(oneBrokenFile, true)
	create := func(root string, sources, declarations []string) model.ModuleResolver {
		return failing(maintinputs.CreateResolver((&preparationFS{FS: shared}).withProgram(), root, sources, declarations, nil))
	}
	checkContained(test, scanOneBroken(test, 1, ScanHost{CreateResolver: create}))
	if runtime.GOMAXPROCS(0) >= 2 {
		bind := func(root string, sources []string) (model.ModuleResolver, func(string) model.ModuleResolver) {
			resolver, forFile := maintinputs.CreateFileResolver((&preparationFS{FS: shared}).withProgram(), root, sources, nil)
			return resolver, func(file string) model.ModuleResolver { return failing(forFile(file)) }
		}
		checkContained(test, scanOneBroken(test, 2, ScanHost{CreateResolver: create, CreateFileResolver: bind}))
	}
	checkContained(test, scanOneBroken(test, 1, ScanHost{CreateResolver: create, ChangedFiles: []string{brokenFile, "src/main.ts"}}))
}
