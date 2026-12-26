package analysismodule

import (
	"fmt"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type preparationFS struct {
	vfs.FS
	program *rule.Program
}

func (files *preparationFS) LoadwiseProgram() *rule.Program { return files.program }
func (files *preparationFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }

func TestParallelFileAnalysisPreservesResultsAndResolverOrder(test *testing.T) {
	files := []string{"first.ts", "second.ts", "bad.ts", "use.ts", "last.ts", "skip.test.ts"}
	sources := map[string]string{
		"/repo/package.json": "{}",
		"/repo/first.ts":     "export function first<T>(value: T) { return value as unknown as T }",
		"/repo/second.ts":    "export function second<T>(value: T) { return value as unknown as string }",
		"/repo/bad.ts":       "import './first'; const broken = ;",
		"/repo/use.ts":       "import { first } from './first'; console.log(first(1));",
		"/repo/last.ts":      "export const last = 1;\nconsole.log(last);",
		"/repo/skip.test.ts": "test.only('example', () => {})",
	}
	run := func(limit int) ([]model.SourceAnalysis, []string) {
		scan := &rule.Scan{CurrentDirectory: "/repo"}
		newFS := func() vfs.FS {
			owner := &preparationFS{FS: vfstest.FromMap(sources, true)}
			owner.program = &rule.Program{Scan: scan, FS: owner}
			return owner
		}
		scan.FS = newFS()
		var resolved, policyFiles []string
		created := 0
		host := ScanHost{WorkerLimit: limit, NewWorkerFS: func() vfs.FS {
			created++
			return newFS()
		}}
		host.CreateResolver = func(root string, files, declarations []string) model.ModuleResolver {
			resolver := maintinputs.CreateResolver(scan.FS, root, files, declarations, nil)
			optionsFor := resolver.OptionsFor
			resolver.OptionsFor = func(filename string) *core.CompilerOptions {
				resolved = append(resolved, filename)
				return optionsFor(filename)
			}
			return resolver
		}
		options := scanAnalysisOptions{limitsFor: func(file string) model.AnalysisLimits {
			policyFiles = append(policyFiles, file)
			limits := model.AnalysisLimits{SizeLimits: model.SizeLimits{LargeModuleLines: 100}}
			if file == "last.ts" {
				limits.LargeModuleLines = 1
			}
			return limits
		}}
		options.IndexIdentifiers = true
		options.DeclarativeRules = []model.DeclarativeImportRule{{Module: "./first", RuleID: "project-import", Message: "Use the public entry point."}}
		results := analyzeFiles(scan.FS, host, "/repo", files, options)
		if !slices.Equal(policyFiles, files) {
			test.Fatalf("limits looked up for %v, want %v", policyFiles, files)
		}
		expected := min(limit, runtime.GOMAXPROCS(0), len(files))
		if expected < 2 {
			expected = 0
		}
		expected = min(expected*preparedSourcesPerWorker, len(files))
		if created != expected {
			test.Fatalf("created %d worker programs for limit %d, want %d", created, limit, expected)
		}
		return results, resolved
	}
	serial, order := run(0)
	if len(order) == 0 || serial[2].Unparsable == nil || len(serial[3].Analyzed.Findings) == 0 || len(serial[3].Analyzed.Edges) == 0 {
		test.Fatal("fixture must exercise resolution, syntax failure, policy findings and dependency edges")
	}
	for _, limit := range []int{1, 2, 9} {
		results, resolved := run(limit)
		if !slices.Equal(order, resolved) {
			test.Errorf("resolver order for limit %d = %v, want %v", limit, resolved, order)
		}
		for index, file := range files {
			if !reflect.DeepEqual(serial[index], results[index]) {
				test.Errorf("analysis of %s differs for limit %d", file, limit)
			}
		}
	}
}

type failingPreparationFS struct {
	vfs.FS
	index   int
	started *atomic.Int32
}

func (files *failingPreparationFS) LoadwiseProgram() *rule.Program {
	files.started.Add(1)
	panic(workerConfigFailure(strconv.Itoa(files.index)))
}

func TestParallelPreparationJoinsWorkersAndRethrowsInOrder(test *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		test.Skip("parallel preparation requires two CPUs")
	}
	preparedFirst := 2 * preparedSourcesPerWorker
	var files []string
	sources := map[string]string{}
	for index := range preparedFirst + 3 {
		file := fmt.Sprintf("file%d.ts", index)
		files = append(files, file)
		sources["/repo/"+file] = fmt.Sprintf("export const value%d = %d", index, index)
	}
	owner := vfstest.FromMap(sources, true)
	var started atomic.Int32
	created := 0
	host := ScanHost{
		WorkerLimit:    2,
		CreateResolver: func(string, []string, []string) model.ModuleResolver { return model.ModuleResolver{} },
		NewWorkerFS: func() vfs.FS {
			created++
			return &failingPreparationFS{FS: owner, index: created, started: &started}
		},
	}
	var prepared []string
	options := scanAnalysisOptions{limitsFor: func(file string) model.AnalysisLimits {
		prepared = append(prepared, file)
		return model.AnalysisLimits{}
	}}
	defer func() {
		if failure := recover(); failure != workerConfigFailure("1") {
			test.Errorf("first worker failure = %v, want 1", failure)
		}
		if int(started.Load()) != preparedFirst || !slices.Equal(prepared, files[:preparedFirst]) {
			test.Errorf("started %d workers for %v, want only the first %d files", started.Load(), prepared, preparedFirst)
		}
	}()
	analyzeFiles(owner, host, "/repo", files, options)
}

// Every worker keeps its look-ahead however many workers there are: with fewer prepared sources each, most of twenty
// workers waited behind one large file.
func TestManyWorkersKeepTheirLookAhead(test *testing.T) {
	const workers = 12
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(workers))
	var files []string
	sources := map[string]string{}
	for index := range workers*preparedSourcesPerWorker + 1 {
		file := fmt.Sprintf("file%d.ts", index)
		files = append(files, file)
		sources["/repo/"+file] = fmt.Sprintf("export const value%d = %d", index, index)
	}
	owner := vfstest.FromMap(sources, true)
	created := 0
	host := ScanHost{
		WorkerLimit:    workers,
		CreateResolver: func(string, []string, []string) model.ModuleResolver { return model.ModuleResolver{} },
		NewWorkerFS: func() vfs.FS {
			created++
			return owner
		},
	}
	results := analyzeFiles(owner, host, "/repo", files, scanAnalysisOptions{})
	if created != workers*preparedSourcesPerWorker {
		test.Errorf("prepared sources for %d files at once, want %d", created, workers*preparedSourcesPerWorker)
	}
	for index, result := range results {
		if result.Failed != nil || result.Unparsable != nil {
			test.Fatalf("%s was not analysed: %+v", files[index], result)
		}
	}
}

func TestParallelReadsPreserveEncodingAndIndex(test *testing.T) {
	files := []string{"one.ts", "two.ts", "three.ts"}
	for _, encoded := range []string{
		"\xef\xbb\xbf// café", "// \xff", "\xff\xfe/\x00/\x00x\x00", "\xfe\xff\x00/\x00/\x00x",
	} {
		newFS := func() vfs.FS {
			raw := []byte(encoded)
			sources := map[string]any{}
			for _, file := range files {
				sources["/repo/"+file] = &fstest.MapFile{Data: raw}
			}
			return sourceBytesFS{FS: vfstest.FromMap(sources, true), raw: raw}
		}
		host := ScanHost{
			NewWorkerFS:    newFS,
			CreateResolver: func(string, []string, []string) model.ModuleResolver { return model.ModuleResolver{} },
		}
		options := scanAnalysisOptions{}
		options.IndexIdentifiers = true
		serial := analyzeFiles(newFS(), host, "/repo", files, options)
		host.WorkerLimit = 2
		parallel := analyzeFiles(newFS(), host, "/repo", files, options)
		if !reflect.DeepEqual(serial, parallel) {
			test.Errorf("worker reads or identifier index differ for %x", encoded)
		}
	}
}

func TestParallelLimitPreservesCacheAndUnreadableFileHandling(test *testing.T) {
	files := []string{"first.ts", "second.ts"}
	owner := vfstest.FromMap(map[string]string{
		"/repo/first.ts":  "export const first = 1",
		"/repo/second.ts": "export const second = 2",
	}, true)
	host := ScanHost{
		WorkerLimit: 2,
		NewWorkerFS: func() vfs.FS { panic("unexpected worker") },
		CreateResolver: func(root string, files, declarations []string) model.ModuleResolver {
			return maintinputs.CreateResolver(owner, root, files, declarations, nil)
		},
	}
	environment := "test"
	options := scanAnalysisOptions{}
	options.CacheEnvironment = &environment
	cold := analyzeFiles(owner, host, "/repo", files, options)
	cached := map[string]*model.CachedFileFacts{}
	for index, result := range cold {
		if result.Analyzed.FreshFacts == nil {
			test.Fatalf("missing facts for %s", files[index])
		}
		cached[files[index]] = result.Analyzed.FreshFacts
		result.Analyzed.FreshFacts = nil
	}
	options.cachedFactsFor = func(file string) *model.CachedFileFacts { return cached[file] }
	warm := analyzeFiles(owner, host, "/repo", files, options)
	if !reflect.DeepEqual(cold, warm) {
		test.Fatal("cached analysis differs from fresh analysis")
	}
	host.NewWorkerFS = func() vfs.FS {
		return vfstest.FromMap(map[string]string{"/repo/first.ts": "export const first = 1"}, true)
	}
	results := analyzeFiles(owner, host, "/repo", []string{"first.ts", "gone.ts", "also-gone.ts"}, scanAnalysisOptions{})
	if results[0].Analyzed == nil {
		test.Fatal("lost first file")
	}
	for _, result := range results[1:] {
		if result.Failed == nil || !result.Failed.Unreadable {
			test.Errorf("expected skipped read, got %v", result)
		}
	}
}

func TestBoundFileAnalysisMatchesSerialResolution(test *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		test.Skip("parallel analysis requires two CPUs")
	}
	files := []string{"src/lib.ts", "src/main.ts", "src/bad.ts", "index.d.jsx", "run.mjs", "run.ts", "outside.ts"}
	sources := map[string]string{
		"/repo/package.json":          `{"type":"module"}`,
		"/repo/src/tsconfig.json":     `{"files":[],"references":[{"path":"./tsconfig.app.json"}]}`,
		"/repo/src/tsconfig.app.json": `{"files":["main.ts","bad.ts"],"compilerOptions":{"paths":{"@lib":["./lib.ts"]}}}`,
		"/repo/tsconfig.json":         `{"extends":"@missing/tsconfig/base.json","compilerOptions":{"module":"nodenext","moduleResolution":"nodenext"}}`,
		"/repo/src/lib.ts":            "export const value = 1;",
		"/repo/src/main.ts":           "import { value } from '@lib'; console.log(value);",
		"/repo/src/bad.ts":            "import '@lib'; const bad = ;",
		"/repo/index.d.jsx":           "import './run.mjs';",
		"/repo/run.mjs":               "const run = () => 1; export { run };",
		"/repo/run.ts":                "export function run() { return 1 }",
		"/repo/outside.ts":            "import { run } from './run.js'; void run();",
	}
	run := func(limit int) ([]model.SourceAnalysis, []rule.Note) {
		scan := &rule.Scan{CurrentDirectory: "/repo"}
		newFS := func() vfs.FS {
			owner := &preparationFS{FS: vfstest.FromMap(sources, true)}
			owner.program = &rule.Program{Scan: scan, FS: owner}
			return owner
		}
		scan.FS = newFS()
		var boundFiles []string
		host := ScanHost{
			WorkerLimit: limit,
			NewWorkerFS: newFS,
			CreateResolver: func(root string, files, declarations []string) model.ModuleResolver {
				return maintinputs.CreateResolver(scan.FS, root, files, declarations, nil)
			},
			CreateFileResolver: func(root string, files []string) (model.ModuleResolver, func(string) model.ModuleResolver) {
				shared, bind := maintinputs.CreateFileResolver(scan.FS, root, files, nil)
				return shared, func(filename string) model.ModuleResolver {
					boundFiles = append(boundFiles, filename)
					return bind(filename)
				}
			},
		}
		results := analyzeFiles(scan.FS, host, "/repo", files, scanAnalysisOptions{})
		if limit > 1 {
			var expected []string
			for index, file := range files {
				if results[index].Unparsable == nil {
					expected = append(expected, "/repo/"+file)
				}
			}
			if !slices.Equal(boundFiles, expected) {
				test.Fatalf("settings bound for %v, want %v", boundFiles, expected)
			}
		}
		return results, rule.ProgramOfFS(scan.FS).TakeKeyedNotes()
	}
	serial, notes := run(1)
	if len(serial[1].Analyzed.Edges) == 0 || serial[2].Unparsable == nil || len(notes) == 0 {
		test.Fatal("fixture must exercise alias resolution, a parse failure and a missing base note")
	}
	for _, limit := range []int{2, 8} {
		parallel, parallelNotes := run(limit)
		if !reflect.DeepEqual(notes, parallelNotes) {
			test.Fatalf("notes changed from %v to %v", notes, parallelNotes)
		}
		for index, file := range files {
			if !reflect.DeepEqual(serial[index], parallel[index]) {
				test.Errorf("analysis changed for %s at limit %d", file, limit)
			}
		}
	}
}

func TestBoundFileAnalysisMatchesMalformedSourceConfigLookup(test *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		test.Skip("parallel analysis requires two CPUs")
	}
	// Even without recovered imports, collectModuleUsage consults the
	// tsconfig aliases of the malformed source.
	files := []string{"broken/input.ts", "later.ts"}
	run := func(limit int, config string) (results []model.SourceAnalysis, broken []tsconfig.BrokenConfig) {
		record := func(found tsconfig.BrokenConfig) { broken = append(broken, found) }
		newFS := func() vfs.FS {
			return vfstest.FromMap(map[string]string{
				"/repo/broken/input.ts":      "const broken = ;",
				"/repo/broken/tsconfig.json": config,
				"/repo/later.ts":             "export const next = 1;",
			}, true)
		}
		owner := newFS()
		host := ScanHost{
			WorkerLimit: limit,
			NewWorkerFS: newFS,
			CreateResolver: func(root string, files, declarations []string) model.ModuleResolver {
				return maintinputs.CreateResolver(owner, root, files, declarations, record)
			},
			CreateFileResolver: func(root string, files []string) (model.ModuleResolver, func(string) model.ModuleResolver) {
				return maintinputs.CreateFileResolver(owner, root, files, record)
			},
		}
		results = analyzeFiles(owner, host, "/repo", files, scanAnalysisOptions{})
		return results, broken
	}
	for _, config := range []string{"{}", "{ broken"} {
		serial, serialBroken := run(1, config)
		parallel, parallelBroken := run(2, config)
		if config == "{}" {
			if serialBroken != nil || serial[0].Unparsable == nil || serial[1].Analyzed == nil {
				test.Fatalf("fixture requires a recovered source and a later analysis, got %v", serialBroken)
			}
		} else if len(serialBroken) == 0 || serialBroken[0].File != filepath.FromSlash("/repo/broken/tsconfig.json") {
			test.Fatalf("serial lookup should report the broken file's config, got %v", serialBroken)
		}
		if !reflect.DeepEqual(serial, parallel) || !reflect.DeepEqual(serialBroken, parallelBroken) {
			test.Fatalf("configuration %q changed analysis or reports from %v to %v", config, serialBroken, parallelBroken)
		}
	}
}

func TestBoundFileAnalysisJoinsWorkersAndReportsFirstFailure(test *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		test.Skip("parallel analysis requires two CPUs")
	}
	finishFailure := workerConfigFailure("first source failed in finish")
	configFailure := maintinputs.ConfigError{Filename: "/repo/tsconfig.json", Message: "invalid"}
	for _, scenario := range []struct {
		name         string
		files        []string
		want         any
		wantFinished bool
	}{
		{"finish before later read", []string{"fail.ts", "missing.ts"}, finishFailure, true},
		{"finish before later config", []string{"fail.ts", "invalid.ts"}, finishFailure, true},
		{"finish in final slot", []string{"ok.ts", "fail.ts"}, finishFailure, true},
		{"read before config", []string{"missing.ts", "invalid.ts"}, configFailure, false},
		{"config before read", []string{"invalid.ts", "missing.ts"}, configFailure, false},
		{"read on recycled slot", []string{"ok.ts", "ok2.ts", "missing.ts", "invalid.ts"}, configFailure, false},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			newFS := func() vfs.FS {
				return vfstest.FromMap(map[string]string{
					"/repo/ok.ts":      "export const ok = true;",
					"/repo/ok2.ts":     "export const ok = true;",
					"/repo/fail.ts":    "export const fail = true;",
					"/repo/invalid.ts": "export const invalid = true;",
				}, true)
			}
			var finished atomic.Bool
			host := ScanHost{
				WorkerLimit: 2,
				NewWorkerFS: newFS,
				CreateFileResolver: func(string, []string) (model.ModuleResolver, func(string) model.ModuleResolver) {
					return model.ModuleResolver{}, func(filename string) model.ModuleResolver {
						switch filename {
						case "/repo/invalid.ts":
							panic(configFailure)
						case "/repo/fail.ts":
							return model.ModuleResolver{OptionsFor: func(string) *core.CompilerOptions {
								finished.Store(true)
								panic(finishFailure)
							}}
						default:
							return model.ModuleResolver{}
						}
					}
				},
			}
			defer func() {
				if failure := recover(); failure != scenario.want {
					test.Errorf("failure = %v, want %v", failure, scenario.want)
				}
				if finished.Load() != scenario.wantFinished {
					test.Errorf("finish called = %v, want %v", finished.Load(), scenario.wantFinished)
				}
			}()
			analyzeFiles(newFS(), host, "/repo", scenario.files, scanAnalysisOptions{})
		})
	}
}
