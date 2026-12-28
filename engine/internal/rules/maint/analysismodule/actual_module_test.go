package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestActualModulesThatTestsLoad(t *testing.T) {
	for text, want := range map[string][]string{
		"const { fetchRows } = await vi.importActual('./rows')":            {"fetchRows"},
		"const { fetchRows, total } = jest.requireActual('./rows')":        {"fetchRows", "total"},
		"jest.mock('./rows', () => ({ ...jest.requireActual('./rows') }))": nil,
		"const { fetchRows } = other.requireActual('./rows')":              nil,
	} {
		files := []string{"rows.ts", "rows.test.ts"}
		fs := vfstest.FromMap(map[string]string{"/repo/rows.ts": "export const fetchRows = 1, total = 2", "/repo/rows.test.ts": text}, true)
		usage := collectModuleUsage(createSourceFile("/repo/rows.test.ts", text), "rows.test.ts", maintinputs.CreateResolver(fs, "/repo", files, nil, nil))
		var got []string
		for _, imported := range usage.Imports {
			got = append(got, imported.Names.Names...)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: names = %v", text, got)
		}
	}
}
