package secexposure

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestAnNgxPrefixPatternThatIsNotALiteralIsUnknown(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/app/angular.json": `{"projects":{"shop":{"root":"","architect":{"build":{"options":{"ngxEnv":{"prefix":"NG_APP_[A-Z]+"}}}}}}}`,
		"/app/src/main.ts":  "",
	}, true)
	if got := NgxEnvPrefixMatch(fileSystem, "/app/src/main.ts", "NG_APP_SESSION_SECRET"); got != PrefixMatchUnknown {
		t.Errorf("match = %q", got)
	}
}
