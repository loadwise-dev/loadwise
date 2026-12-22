package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

// test/shared/analysis/execution-context.test.ts: object entry maps and testDir are paths a config names.
func TestConfigFilePathsReadEntryMapsAndTestDirectory(t *testing.T) {
	project := testprogram.New(t, map[string]string{"vite.config.ts": `export default {
  testDir: './e2e',
  entry: { main: 'src/main.ts', worker: 'src/worker.ts' },
};`})
	got := configFilePaths(project.File(t, "vite.config.ts"))
	if !slices.Equal(got, []string{"./e2e", "src/main.ts", "src/worker.ts"}) {
		t.Errorf("%q", got)
	}
}
