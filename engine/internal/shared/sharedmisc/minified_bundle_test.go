package sharedmisc

import (
	"strings"
	"testing"
)

func TestIsMinifiedBundle(t *testing.T) {
	short := "const a = 1;\nconst b = 2;\n"
	for file, want := range map[string]bool{
		"public/js/build/app.js":     true,
		"public/js/build/vendor.js":  true,
		"public/js/dist/all.js":      true,
		"public/vendor/pkg/app.js":   true,
		"static/bundles/main.js":     true,
		"wwwroot\\lib\\dist\\x.js":   true,
		"web/app.min.js":             true,
		"src/build/index.js":         false,
		"public/js/app.js":           false,
		"src/public-api/dist.js":     false,
		"tools/distribution/main.js": false,
	} {
		if got := IsMinifiedBundle(file, short); got != want {
			t.Errorf("IsMinifiedBundle(%q) = %v, want %v", file, got, want)
		}
	}
	line := strings.Repeat("f();", minifiedBundleLineBytes/4)
	if IsMinifiedBundle("src/a.js", line+"\n"+line) {
		t.Error("lines at the threshold are not a bundle")
	}
	if !IsMinifiedBundle("src/a.js", "// banner\n"+line+"b") || !IsMinifiedBundle("src/a.js", short+line+"}\n"+short) {
		t.Error("a long line of statements is a bundle")
	}
	// Invalid characters or one long expression are not a build's output.
	if IsMinifiedBundle("src/a.ts", strings.Repeat("\x00", 1<<16)) || IsMinifiedBundle("src/a.js", "x = a"+strings.Repeat(".b", minifiedBundleLineBytes)) {
		t.Error("a long line without statements is not a bundle")
	}
}
