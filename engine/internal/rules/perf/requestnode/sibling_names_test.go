package requestnode

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// test/shared/analysis/sibling-configs.test.ts: a sibling file read as text yields the caller names of its source.
func TestSiblingFileCallerNames(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.ts": "export {};"}, func(options *core.CompilerOptions) {
		options.ConfigFilePath = "/project/tsconfig.json"
	})
	project.Engine.FS = vfstest.FromMap(map[string]string{
		"/project/.git/HEAD":             "",
		"/project/sibling/tsconfig.json": `{"files":["caller.ts"]}`,
		"/project/sibling/caller.ts":     "\ufefffirst();\r\nsecond?.(1);\nthird<string>(\"x\");\n",
	}, true)
	sourceFile := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, sourceFile, "perf")
	entries := siblingConfigs(context, sourceFile.AsNode())
	if len(entries) != 1 || len(entries[0].Files) != 1 {
		t.Fatalf("%+v", entries)
	}
	if got := entries[0].Files[0].Names.Values(); !slices.Equal(got, []string{"first", "second", "third"}) {
		t.Errorf("caller names %q", got)
	}
}
