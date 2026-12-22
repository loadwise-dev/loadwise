package maintinputs

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestResolverEmptyPathCapture(t *testing.T) {
	const config = `{"compilerOptions":{"moduleResolution":"bundler","paths":{
        "@lib*":["./src*"],
        "@data*":["./src*","./backup.ts"],
        "use-*":["./src*"],
        "use-":["./exact.ts"],
        "prefix*post":["./src*"],
        "literal*":["./unusual*"],
        "@single*":["./fixed.ts"]
    }}}`
	entries := []string{"main.ts", "src/index.ts", "src/util.ts", "exact.ts", "backup.ts", "fixed.ts", "unusual*.ts"}
	files := map[string]string{"/repo/tsconfig.json": config}
	for _, name := range entries {
		files["/repo/"+name] = ""
	}
	resolver := CreateResolver(vfstest.FromMap(files, true), "/repo", entries, nil, nil)
	candidates := []struct{ specifier, want string }{
		{"@lib", ""},
		{"@lib/util", "src/util.ts"},
		{"@data", "backup.ts"},
		{"use-", "exact.ts"},
		{"prefixpost", ""},
		{"literal", "unusual*.ts"},
		{"@single", "fixed.ts"},
	}
	for _, test := range candidates {
		got, ok := resolver.Resolve(test.specifier, "/repo/main.ts", nil, nil)
		if got != test.want || ok != (test.want != "") {
			t.Errorf("resolve %q = %q, %v, want %q", test.specifier, got, ok, test.want)
		}
	}
	options := resolver.OptionsFor("/repo/main.ts")
	if options.Paths.Size() != 7 || options.Paths.GetOrZero("@lib") != nil || options.Paths.GetOrZero("@lib*")[0] != "./src*" {
		t.Fatal("normalization changed the compiler options exposed to rules")
	}
}

// Paired with 'TS path aliases keep empty captures, priority, literal stars and nonempty captures'
// in test/maintainability/cli/inputs.test.ts, which runs on a real file system where a literal
// 'unusual*.ts' cannot exist on Windows. Substitution decoys must not satisfy an empty capture.
func TestResolverEmptyCaptureIgnoresSubstitutionDecoys(t *testing.T) {
	const config = `{"compilerOptions":{"moduleResolution":"bundler","paths":{
        "@lib*":["./src*"],
        "@data*":["./src*","./backup.ts"],
        "use-*":["./src*"],
        "use-":["./exact.ts"],
        "prefix*post":["./src*"],
        "literal*":["./unusual*"],
        "@single*":["./fixed.ts"]
    }}}`
	entries := []string{"main.ts", "src/index.ts", "src/util.ts", "src.ts", "exact.ts", "backup.ts", "fixed.ts", "unusual.ts"}
	files := map[string]string{"/repo/tsconfig.json": config}
	for _, name := range entries {
		files["/repo/"+name] = ""
	}
	resolver := CreateResolver(vfstest.FromMap(files, true), "/repo", entries, nil, nil)
	candidates := []struct{ specifier, want string }{
		{"@lib", ""},
		{"prefixpost", ""},
		{"literal", ""},
		{"@single", "fixed.ts"},
		{"@data", "backup.ts"},
		{"use-", "exact.ts"},
		{"@lib/util", "src/util.ts"},
	}
	for _, test := range candidates {
		got, ok := resolver.Resolve(test.specifier, "/repo/main.ts", nil, nil)
		if got != test.want || ok != (test.want != "") {
			t.Errorf("resolve %q = %q, %v, want %q", test.specifier, got, ok, test.want)
		}
	}
}
