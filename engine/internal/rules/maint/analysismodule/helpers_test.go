package analysismodule

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func TestPlatformUNCPaths(t *testing.T) {
	if got := platformJoin("/", "src/../app.ts"); got != "/app.ts" {
		t.Errorf("ordinary root mistaken for a share: %q", got)
	}
	if got := platformResolve("/", "src/../app.ts"); got != "/app.ts" {
		t.Errorf("ordinary root resolution: %q", got)
	}
	const share = "//wsl.localhost/Distro/"
	if got := platformJoin(`\\wsl.localhost\Distro\project`, "src/app.ts"); got != share+"project/src/app.ts" {
		t.Errorf("source path = %q", got)
	}
	if got := platformResolve(share+"project", "../../file.ts"); got != share+"file.ts" {
		t.Errorf("resolution escaped the share: %q", got)
	}
	if got := platformDirname(share); got != share {
		t.Errorf("share parent = %q", got)
	}
}

func TestManifestFor(test *testing.T) {
	variant, ok := manifestFor("exercises/a/sum_12_correct.ts")
	if !ok || variant.directory != "exercises/a" || variant.manifest != "exercises/a/sum.info.yml" || variant.id != 12 {
		test.Errorf("manifestFor = %+v %v", variant, ok)
	}
	for _, file := range []string{"sum_0.ts", "sum_1000.ts", "sum.ts", "sum_1_wrong.ts", "sum_1.d.ts"} {
		if _, ok := manifestFor(file); ok {
			test.Errorf("%s is not a variant file", file)
		}
	}
	variant, ok = manifestFor("a_b-c_7.mjs")
	if !ok || variant.directory != "." || variant.manifest != "a_b-c.info.yml" || variant.id != 7 {
		test.Errorf("a file at the root keeps '.' as its directory: %+v %v", variant, ok)
	}
}

func TestWithoutBundlerQuery(test *testing.T) {
	cases := map[string]string{
		"./worker.js?worker":    "./worker.js",
		"../a/b?url&inline":     "../a/b",
		"@/lib/x?raw":           "@/lib/x",
		"#internal/y?z":         "#internal/y",
		"pkg/file?query":        "pkg/file?query",
		"./plain.js":            "./plain.js",
		"./multi\nline?worker":  "./multi\nline",
		"./only-question-mark?": "./only-question-mark",
	}
	for specifier, want := range cases {
		if got := withoutBundlerQuery(specifier); got != want {
			test.Errorf("withoutBundlerQuery(%q) = %q, want %q", specifier, got, want)
		}
	}
}

func TestCompilerProjectSelectors(test *testing.T) {
	got := compilerProjectSelectors(`tsc -p tsconfig.build.json && tsc --project="src/tsconfig.json" ; tsc.cmd -p 'a b/tsconfig.json'`)
	want := []string{"tsconfig.build.json", "src/tsconfig.json", "a b/tsconfig.json"}
	if !reflect.DeepEqual(got, want) {
		test.Errorf("selectors = %v, want %v", got, want)
	}
	if got := compilerProjectSelectors("tsc -p"); !reflect.DeepEqual(got, []string{""}) {
		test.Errorf("a -p without a value is one empty selector: %v", got)
	}
	if got := compilerProjectSelectors("echo tsc"); len(got) != 0 {
		test.Errorf("tsc without a selector yields none: %v", got)
	}
}

func TestLocalProjectPath(test *testing.T) {
	cases := []struct {
		manifest string
		selector string
		want     string
		ok       bool
	}{
		{"packages/a/package.json", "tsconfig.json", "packages/a/tsconfig.json", true},
		{"package.json", "./src/tsconfig.json", "src/tsconfig.json", true},
		{"packages/a/package.json", "..\\b\\tsconfig.json", "packages/b/tsconfig.json", true},
		{"package.json", "../outside/tsconfig.json", "", false},
		{"package.json", "C:\\x\\tsconfig.json", "", false},
		{"package.json", "/abs/tsconfig.json", "", false},
		{"package.json", "$HOME/tsconfig.json", "", false},
		{"package.json", "", "", false},
	}
	for _, testCase := range cases {
		got, ok := localProjectPath(testCase.manifest, testCase.selector)
		if got != testCase.want || ok != testCase.ok {
			test.Errorf("localProjectPath(%q, %q) = %q %v, want %q %v", testCase.manifest, testCase.selector, got, ok, testCase.want, testCase.ok)
		}
	}
}

func TestPosixHelpers(test *testing.T) {
	if got := nodepath.Posix.Normalize("a/b/../../.."); got != ".." {
		test.Errorf("posixNormalize = %q", got)
	}
	if got := nodepath.Posix.Normalize("./a//b/./c/"); got != "a/b/c/" {
		test.Errorf("posixNormalize keeps a trailing separator: %q", got)
	}
	if got := nodepath.Posix.Dirname("file.ts"); got != "." {
		test.Errorf("posixDirname of a bare name = %q", got)
	}
	if got := nodepath.Posix.Dirname("a/b/c.ts"); got != "a/b" {
		test.Errorf("posixDirname = %q", got)
	}
	if got := nodepath.Posix.Join("a/b", "../c", "d"); got != "a/c/d" {
		test.Errorf("posixJoin = %q", got)
	}
	if got := nodepath.Posix.Extname("a/.hidden"); got != "" {
		test.Errorf("a dotfile has no extension: %q", got)
	}
	if got := nodepath.Posix.Extname("a/b.tar.gz"); got != ".gz" {
		test.Errorf("posixExtname = %q", got)
	}
}

func TestManifestIDs(test *testing.T) {
	for _, example := range []struct {
		text string
		want map[int]bool
	}{
		{"fixes:\n  - id: 1\n    explanation: 'one'\n  - id: 2\n    explanation: two\n  - id: x\n    explanation: skipped\n", map[int]bool{1: true, 2: true}},
		{"fixes: [\n  &entry {id: 3, explanation: !!str 42},\n  {id: '4', explanation: skip},\n  {id: 5, explanation: true}\n]", map[int]bool{3: true}},
		{"fixes: [{id: 1.5, explanation: fraction}, {id: 9007199254740992, explanation: unsafe}]", map[int]bool{}},
		{"fixes: null", map[int]bool{}},
		{"[]", map[int]bool{}},
		{"a: *alias\n", nil},
		{"fixes: [&entry {id: 1, explanation: one}, *entry]", nil},
		{"a:\n\t- b\n", nil},
		{"fixes: []\n---\nfixes: []", nil},
	} {
		got, parsed := manifestIds(example.text)
		if parsed != (example.want != nil) || !reflect.DeepEqual(got, example.want) {
			test.Errorf("manifestIds(%q) = %v, %v; want %v, %v", example.text, got, parsed, example.want, example.want != nil)
		}
	}
}

func TestDecodeUTF8LossilyReplacesEachMaximalSubpart(test *testing.T) {
	cases := map[string]string{
		"plain":                 "plain",
		"a\xffb":                "a\uFFFDb",
		"\xff\xfe":              "\uFFFD\uFFFD",
		"\xe2\x82x":             "\uFFFDx",
		"\xe2\x82":              "\uFFFD",
		"\xf0\x9f\x98":          "\uFFFD",
		"\xed\xa0\x80":          "\uFFFD\uFFFD\uFFFD",
		"\xc0\x80":              "\uFFFD\uFFFD",
		"caf\xc3\xa9\x80":       "caf\u00e9\uFFFD",
		"\xf4\x90\x80\x80":      "\uFFFD\uFFFD\uFFFD\uFFFD",
		"\xe0\x80\x80":          "\uFFFD\uFFFD\uFFFD",
		"ok\xf0\x90\x80\x80end": "ok\U00010000end",
	}
	for input, expected := range cases {
		if got := system.DecodeUTF8([]byte(input)); got != expected {
			test.Errorf("DecodeUTF8(%q) = %q, want %q", input, got, expected)
		}
	}
}
