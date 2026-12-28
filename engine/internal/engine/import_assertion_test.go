package engine

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestImportAssertionsAreNotSyntaxFailures(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	const assertion = "import items from './items.json' assert { type: 'json' };\n"
	for _, test := range []struct {
		name, text string
		want       []int32
	}{
		{"/project/import.js", assertion, []int32{}},
		{"/project/module.mjs", assertion, []int32{}},
		{"/project/types.ts", assertion, []int32{}},
		{"/project/export.js", "export { default } from './items.json' assert { type: 'json' };\n", []int32{}},
		{"/project/star.js", "export * from './items.js' assert { type: 'json' };\n", []int32{}},
		{"/project/dynamic.js", "const items = import('./items.json', { assert: { type: 'json' } });\n", []int32{}},
		{"/project/broken.js", assertion + "const broken = ;\n", []int32{1109}},
		{"/project/clause.js", "import items from './items.json' assert { type: };\n", []int32{1109}},
	} {
		engineCodes, analyzerCodes := remainingCodes(fileSystem, test.name, test.text)
		for _, codes := range [][]int32{engineCodes, analyzerCodes} {
			if !slices.Equal(codes, test.want) {
				t.Errorf("%s: %v, want %v", test.name, codes, test.want)
			}
		}
	}
}
