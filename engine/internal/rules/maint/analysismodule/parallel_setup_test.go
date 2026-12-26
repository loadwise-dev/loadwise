package analysismodule

import (
	"runtime"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestWorkerSetupFailureRespectsEarlierRead(test *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		test.Skip("needs two workers")
	}
	owner := vfstest.FromMap(map[string]string{"/repo/first.ts": "export const first = 1"}, true)
	created := 0
	host := ScanHost{
		WorkerLimit:    2,
		CreateResolver: func(string, []string, []string) model.ModuleResolver { return model.ModuleResolver{} },
		NewWorkerFS: func() vfs.FS {
			created++
			if created == 2 {
				panic("second setup")
			}
			return &panicOnProgramFS{FS: owner, failure: workerConfigFailure("first read")}
		},
	}
	defer func() {
		if failure := recover(); failure != workerConfigFailure("first read") {
			test.Fatalf("failure = %v, want first read", failure)
		}
	}()
	analyzeFiles(owner, host, "/repo", []string{"first.ts", "second.ts"}, scanAnalysisOptions{})
}

func TestUnparsableSourceSkipsEagerBinding(test *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		test.Skip("needs two workers")
	}
	owner := vfstest.FromMap(map[string]string{
		"/repo/valid.ts":   "export const ok = true;",
		"/repo/invalid.ts": "export const bad = ;",
	}, true)
	host := ScanHost{
		WorkerLimit: 2,
		NewWorkerFS: func() vfs.FS { return owner },
		CreateFileResolver: func(string, []string) (model.ModuleResolver, func(string) model.ModuleResolver) {
			return model.ModuleResolver{}, func(name string) model.ModuleResolver {
				if name == "/repo/invalid.ts" {
					panic("unexpected settings probe for a file without imports")
				}
				return model.ModuleResolver{}
			}
		},
	}
	results := analyzeFiles(owner, host, "/repo", []string{"valid.ts", "invalid.ts"}, scanAnalysisOptions{})
	if results[0].Analyzed == nil || results[1].Unparsable == nil {
		test.Fatal("unexpected parse results")
	}
}
