package perfanalysis

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// test/performance/go-config-directory.test.ts: JavaScript left out of a program uses the exclusions its config
// inherits, also for a file TypeScript drops beside a same-stem sibling.
func TestLeftOutJavaScriptUsesTheInheritedExclusions(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/project/app/tsconfig.json":       `{"extends":"../base.json","include":["src/**/*.ts"]}`,
		"/project/base.json":               `{"exclude":["app/generated/**/*"]}`,
		"/project/app/src/view.ts":         "",
		"/project/app/src/view.js":         "",
		"/project/app/src/action.mjs":      "",
		"/project/app/generated/ignore.js": "",
	}, true)
	excluded := excludedBy(fileSystem, "/project/app/tsconfig.json")
	for file, want := range map[string]bool{
		"/project/app/src/view.js": false, "/project/app/src/action.mjs": false, "/project/app/generated/ignore.js": true,
	} {
		if excluded(file) != want {
			t.Errorf("%s: excluded %v", file, !want)
		}
	}
}
