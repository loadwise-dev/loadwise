package quality_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// test/maintainability/cli/changed-lines.test.ts: a changed production tsconfig is checked for strictness, an
// unchanged one is not.
func TestStrictnessIsCheckedForTheFilesItIsGiven(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/project/package.json":  `{}`,
		"/project/index.ts":      "export const value = 1;\n",
		"/project/tsconfig.json": `{ "compilerOptions": { "strict": false } }`,
	}, true)
	changed := quality.CheckTsconfigStrictness(fileSystem, "/project", []string{"tsconfig.json", "index.ts"})
	if len(changed) != 1 || changed[0].RuleID() != "tsconfig-strict-disabled" {
		t.Errorf("changed config: %+v", changed)
	}
	if unchanged := quality.CheckTsconfigStrictness(fileSystem, "/project", []string{"index.ts"}); len(unchanged) != 0 {
		t.Errorf("unchanged config: %+v", unchanged)
	}
}
