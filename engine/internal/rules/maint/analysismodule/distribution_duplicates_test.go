package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDistributionDuplicatesRequireSourceMap(t *testing.T) {
	const file = "client/dist-modules/view.js"
	const original = "client/modules/view.js"
	const code = "render();\n//# sourceMappingURL=view.js.map"
	const mapping = `{"version":3,"file":"view.js","mappings":"AAAA","sources":["../modules/view.js"]}`
	for _, test := range []struct {
		text, metadata string
		sources        []string
		want           bool
	}{
		{code, mapping, []string{original}, true},
		{code + "\nrender();", mapping, []string{original}, false},
		{code, strings.Replace(mapping, "../modules", "../other", 1), []string{original}, false},
		{code, "", []string{original}, false},
		{code, mapping, []string{"app/view.js"}, false},
		{code, mapping, []string{original, "app/view.js"}, false},
	} {
		files := vfstest.FromMap(map[string]string{
			"/app/client/tsconfig.json": `{"compilerOptions":{"outDir":"dist-modules"}}`,
			"/app/" + file:              test.text,
			"/app/" + file + ".map":     test.metadata,
		}, true)
		index := analysis.CreateDuplicateIndexOn(files)
		body := &model.ExtractedImplementations{Implementations: []model.Implementation{{Key: "shared", Line: 1, Column: 1}}}
		index.AddExtracted(file, body)
		for _, other := range test.sources {
			index.AddExtracted(other, body)
		}
		findings := distributionDuplicates(files, "/app", index.Findings())
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != test.want {
			t.Errorf("%v %s: want contextual %v", test.sources, test.metadata, test.want)
		}
	}
}
