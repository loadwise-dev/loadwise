package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFolderHandedToALoader(t *testing.T) {
	app := "import { initialize } from 'express-openapi';\ninitialize({ paths: path.resolve(__dirname, 'paths'), routesIndexFileRegExp: /index$/ });"
	project := scannedProject{root: "/project", fileSystem: vfstest.FromMap(map[string]string{"/project/api/app.ts": app, "/project/cli/go.mod": "module example.com/cli"}, true)}
	for _, sample := range []struct {
		file   string
		hidden bool
	}{
		{"api/paths/user/index.ts", true},
		{"api/models/user.ts", false},
		{"cli/testdata/plugin/thresholds.ts", true},
		{"web/testdata/plugin/thresholds.ts", false},
	} {
		finding := rule.NewFinding(sample.file, 1, 1, "unreferenced-file", "")
		explainHandedFolders(project, []string{"api/app.ts", sample.file}, []*rule.Finding{finding})
		if reason := finding.String("contextualReason"); (reason != "") != sample.hidden {
			t.Errorf("%s: reason = %q, want hidden = %v", sample.file, reason, sample.hidden)
		}
	}
}
