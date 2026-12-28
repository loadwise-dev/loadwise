package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDocusaurusReadsMarkdownAsMDX(t *testing.T) {
	for config, used := range map[string]bool{"site/docusaurus.config.ts": true, "docusaurus.config.js": true, "other/docusaurus.config.js": false, "site/vite.config.ts": false} {
		files := projectFiles{jsFiles: []string{config, "site/guide/steps.tsx"}, inventory: []string{config, "site/guide/steps.tsx", "site/guide/intro.md"}}
		fs := vfstest.FromMap(map[string]string{
			"/repo/" + config:            "export default {}",
			"/repo/site/guide/steps.tsx": "export const First = 1",
			"/repo/site/guide/intro.md":  "---\ntitle: Intro\n---\n\nimport { First } from \"./steps.tsx\";\n\n<First />\n",
		}, true)
		project := scannedProject{root: "/repo", fileSystem: fs, host: ScanHost{CreateResolver: func(root string, js, components []string) model.ModuleResolver {
			return maintinputs.CreateResolver(fs, root, js, components, nil)
		}}}
		got := readComponentImports(project, files)
		if imported := len(got.usages) == 1 && len(got.usages[0].Imports) == 1; imported != used {
			t.Errorf("%s: usages = %+v", config, got.usages)
		}
	}
}
