package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/wrapvfs"
)

func TestCheckTsconfigGuardedSkipsOnlyUnreadableConfigs(test *testing.T) {
	const failure = "unexpected filesystem failure"
	files := vfstest.FromMap(map[string]string{"/repo/tsconfig.json": "{}"}, true)
	context := &scanContext{
		root:    "/repo",
		configs: map[string]*configSource{},
		fileSystem: wrapvfs.Wrap(files, wrapvfs.Replacements{
			ReadFile: func(string) (string, bool) { return "", false },
		}),
	}
	if findings := checkTsconfigGuarded(context, "tsconfig.json"); len(findings) != 0 {
		test.Fatalf("unreadable config returned %d findings", len(findings))
	}
	context.fileSystem = wrapvfs.Wrap(files, wrapvfs.Replacements{
		ReadFile: func(string) (string, bool) { panic(failure) },
	})
	defer func() {
		if recovered := recover(); recovered != failure {
			test.Fatalf("recovered %v, want original filesystem panic", recovered)
		}
	}()
	checkTsconfigGuarded(context, "tsconfig.json")
}
