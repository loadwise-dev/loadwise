package analysismodule

import (
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type panicOnProgramFS struct {
	vfs.FS
	failure any
}

func workerConfigFailure(name string) maintinputs.ConfigError {
	return maintinputs.ConfigError{Filename: name, Message: "invalid"}
}

func (files *panicOnProgramFS) LoadwiseProgram() *rule.Program {
	panic(files.failure)
}

func TestParallelEarlyReadBeatsLimitsPanic(test *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		test.Skip("parallel preparation requires two CPUs")
	}
	files := []string{"first.ts", "second.ts", "third.ts"}
	owner := vfstest.FromMap(map[string]string{
		"/repo/first.ts":  "export const first = 1",
		"/repo/second.ts": "export const second = 2",
		"/repo/third.ts":  "export const third = 3",
	}, true)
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
	options := scanAnalysisOptions{limitsFor: func(file string) model.AnalysisLimits {
		if file == "second.ts" {
			panic("limits-second")
		}
		return model.AnalysisLimits{}
	}}
	defer func() {
		if failure := recover(); failure != workerConfigFailure("1") {
			test.Errorf("failure = %v, want 1 from first.ts", failure)
		}
	}()
	analyzeFiles(owner, host, "/repo", files, options)
}

func TestParallelNextReadBeatsLaterLimitsPanic(test *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		test.Skip("parallel preparation requires two CPUs")
	}
	files := []string{"first.ts", "second.ts", "third.ts"}
	owner := vfstest.FromMap(map[string]string{
		"/repo/first.ts":  "export const first = 1",
		"/repo/second.ts": "export const second = 2",
		"/repo/third.ts":  "export const third = 3",
	}, true)
	created := 0
	host := ScanHost{
		WorkerLimit:    2,
		CreateResolver: func(string, []string, []string) model.ModuleResolver { return model.ModuleResolver{} },
		NewWorkerFS: func() vfs.FS {
			created++
			if created == 2 {
				return &panicOnProgramFS{FS: owner, failure: workerConfigFailure("second-read")}
			}
			return owner
		},
	}
	options := scanAnalysisOptions{limitsFor: func(file string) model.AnalysisLimits {
		if file == "third.ts" {
			panic("limits-third")
		}
		return model.AnalysisLimits{}
	}}
	defer func() {
		if failure := recover(); failure != workerConfigFailure("second-read") {
			test.Errorf("failure = %v, want second-read from second.ts", failure)
		}
	}()
	analyzeFiles(owner, host, "/repo", files, options)
}

func TestParallelPendingFinishBeatsLaterLimitsPanic(test *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		test.Skip("parallel preparation requires two CPUs")
	}
	files := []string{"first.ts", "second.ts", "third.ts"}
	sources := map[string]string{
		"/repo/package.json": "{}",
		"/repo/first.ts":     "import './second'; export const first = 1;",
		"/repo/second.ts":    "export const second = 2;",
		"/repo/third.ts":     "export const third = 3;",
	}
	scan := &rule.Scan{CurrentDirectory: "/repo"}
	newFS := func() vfs.FS {
		owner := &preparationFS{FS: vfstest.FromMap(sources, true)}
		owner.program = &rule.Program{Scan: scan, FS: owner}
		return owner
	}
	scan.FS = newFS()
	host := ScanHost{
		WorkerLimit: 2,
		NewWorkerFS: newFS,
		CreateFileResolver: func(root string, files []string) (model.ModuleResolver, func(string) model.ModuleResolver) {
			shared, bind := maintinputs.CreateFileResolver(scan.FS, root, files, nil)
			return shared, func(filename string) model.ModuleResolver {
				resolver := bind(filename)
				optionsFor := resolver.OptionsFor
				resolver.OptionsFor = func(name string) *core.CompilerOptions {
					if filename == "/repo/first.ts" {
						panic(workerConfigFailure("finish-first"))
					}
					return optionsFor(name)
				}
				return resolver
			}
		},
	}
	options := scanAnalysisOptions{limitsFor: func(file string) model.AnalysisLimits {
		if file == "third.ts" {
			panic("limits-third")
		}
		return model.AnalysisLimits{}
	}}
	defer func() {
		if failure := recover(); failure != workerConfigFailure("finish-first") {
			test.Errorf("failure = %v, want finish-first from first.ts", failure)
		}
	}()
	analyzeFiles(scan.FS, host, "/repo", files, options)
}
