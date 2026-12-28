package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// A base leaves strictness to the configs that extend it only when the scan checks those configs.
func TestBaseLeavesStrictnessOnlyToScannedConfigs(t *testing.T) {
	const base, child = "tsconfig.base.json", "app/tsconfig.json"
	for _, sample := range []struct {
		name             string
		files, inventory []string
		want             int
	}{
		{"extended by a scanned config", []string{base}, []string{base, child}, 0},
		{"extended by an ignored config", []string{base}, []string{base}, 1},
	} {
		t.Run(sample.name, func(t *testing.T) {
			files := &listingFS{FS: vfstest.FromMap(map[string]string{
				"/repo/.git/HEAD":    "",
				"/repo/package.json": `{"devDependencies":{"typescript":"5.9.2"}}`,
				"/repo/" + base:      `{"compilerOptions":{"target":"es2022"}}`,
				"/repo/" + child:     `{"extends":"../tsconfig.base.json","include":["src"]}`,
			}, true)}
			if got := CheckTsconfigStrictnessOf(files, "/repo", sample.files, sample.inventory); len(got) != sample.want {
				t.Errorf("got %d findings, want %d", len(got), sample.want)
			}
			if len(files.listed) > 0 {
				t.Errorf("listed %q instead of using the inventory", files.listed)
			}
		})
	}
}
