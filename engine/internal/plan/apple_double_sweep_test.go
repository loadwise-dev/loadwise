package plan

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSweepsLeaveOutAppleDoubleCompanions(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{"._b.js": "\x00\x05\x16\x07\x00\x02\x00\x00", "._source.js": "const one = 1;\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listing := []string{"._b.js", "._source.js"}
	got := withoutAppleDouble(func(string) []string { return listing })(root)
	if !slices.Equal(got, []string{"._source.js"}) || listing[0] != "._b.js" {
		t.Errorf("swept %v from %v", got, listing)
	}
}

func TestPerformanceLeavesOutAppleDoubleCompanions(t *testing.T) {
	checkPerformanceInputs(t, map[string]string{
		"tsconfig.json":      `{"compilerOptions":{"allowJs":true},"include":["src"]}`,
		"src/main.ts":        "",
		"server/extra.ts":    "",
		"server/._extra.ts":  "\x00\x05\x16\x07\x00\x02\x00\x00",
		"server/._helper.js": "",
	}, map[string]string{"main.ts": ".", "extra.ts": "", "._helper.js": ""})
}
