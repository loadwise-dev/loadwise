package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestSuppressionsExplainedForTheFile(t *testing.T) {
	const directive = "\nexport function commit() {\n  // @ts-ignore\n  return process.env.COMMIT;\n}\n"
	for _, sample := range []struct {
		name, code string
		findings   int
	}{
		{"header block", "// Node types are left out on purpose, so there are quite a few\n// @ts-ignore statements in this file.\n" + directive, 0},
		{"header without a cause", "// There are quite a few\n// @ts-ignore statements in this file.\n" + directive, 1},
		{"cause without the directives", "// Node types are left out on purpose.\n" + directive, 1},
		{"cause apart from the mention", "// The ts-ignore comments in this file.\n\nconst a = 1;\n// Kept because of users.\n" + directive, 1},
		{"wrapped mention", "// Node types are missing on purpose, hence the @ts-expect-error comments throughout\n// this file.\n" + directive, 0},
		{"note about its neighbours", "// The two @ts-ignore comments below are needed because the package has no declarations.\n\n" + directive, 1},
		{"plan to remove them", "// TODO: remove the @ts-ignore comments in this file since version 5 has declarations.\n" + directive, 1},
		{"rule against them", "// Do not add @ts-ignore comments in this file because they hide errors.\n" + directive, 1},
		{"what the module does to them", "// Drops @ts-ignore comments from the output, because declarations never need them.\n" + directive, 1},
		{"disabled until later", "// TODO: we disable TS here until the refactor.\n// @ts-nocheck\n" + "export const a = 1;\n", 1},
		{"disabled since a version", "// We disable TS here since v2.\n// @ts-nocheck\n" + "export const a = 1;\n", 1},
		{"disabled for a stated cause", "// TODO: we disable TS here since the API changed.\n// @ts-nocheck\n" + "export const a = 1;\n", 0},
		{"disabled without a cause", "// TODO: we disable TS here.\n// @ts-nocheck\n" + "export const a = 1;\n", 1},
	} {
		const path = "/repo/src/platform.ts"
		got := CheckTypeSafetyHygiene(vfstest.FromMap(map[string]string{path: sample.code}, true), parseTypeScript(sample.code, path), "src/platform.ts")
		if len(got) != sample.findings {
			t.Errorf("%s: got %d findings, want %d", sample.name, len(got), sample.findings)
		}
	}
}
