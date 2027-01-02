package nodepath

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// testdata/node-path.json.gz holds node:path's answers for every sample and sample pair, both flavors.
type recordedFlavor struct {
	Cwd    string `json:"cwd"`
	Single []struct {
		Path       string `json:"path"`
		Normalize  string `json:"normalize"`
		Resolve    string `json:"resolve"`
		Dirname    string `json:"dirname"`
		Basename   string `json:"basename"`
		Extname    string `json:"extname"`
		IsAbsolute bool   `json:"isAbsolute"`
	} `json:"single"`
	Pairs []struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Relative string `json:"relative"`
		Resolve  string `json:"resolve"`
		Join     string `json:"join"`
	} `json:"pairs"`
}

func TestMatchesNodePath(t *testing.T) {
	file, err := os.Open("testdata/node-path.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]recordedFlavor
	if err := json.NewDecoder(reader).Decode(&recorded); err != nil {
		t.Fatal(err)
	}
	for name, flavor := range map[string]Flavor{"win32": Win32, "posix": Posix} {
		cases := recorded[name]
		if len(cases.Single) == 0 || len(cases.Pairs) == 0 {
			t.Fatalf("%s: no recorded cases", name)
		}
		check := func(operation, input, got, want string) {
			t.Helper()
			if got != want {
				t.Errorf("%s.%s(%s) = %q, node gives %q", name, operation, input, got, want)
			}
		}
		for _, sample := range cases.Single {
			input := strconvQuote(sample.Path)
			check("normalize", input, flavor.Normalize(sample.Path), sample.Normalize)
			check("resolve", input, flavor.Resolve(cases.Cwd, sample.Path), sample.Resolve)
			check("dirname", input, flavor.Dirname(sample.Path), sample.Dirname)
			check("basename", input, flavor.Basename(sample.Path), sample.Basename)
			check("extname", input, flavor.Extname(sample.Path), sample.Extname)
			if flavor.IsAbsolute(sample.Path) != sample.IsAbsolute {
				t.Errorf("%s.isAbsolute(%s) = %v", name, input, !sample.IsAbsolute)
			}
		}
		for _, pair := range cases.Pairs {
			input := strconvQuote(pair.From) + ", " + strconvQuote(pair.To)
			check("relative", input, flavor.Relative(cases.Cwd, pair.From, pair.To), pair.Relative)
			check("resolve", input, flavor.Resolve(cases.Cwd, pair.From, pair.To), pair.Resolve)
			check("join", input, flavor.Join(pair.From, pair.To), pair.Join)
		}
	}
}

func TestWin32ResolveWithoutWorkingDirectory(t *testing.T) {
	// With no working directory, a rooted path has no drive to inherit.
	for _, sample := range []struct {
		base, file, want string
	}{
		{"/src", "../lib", `\lib`},
		{"src", "index.ts", `src\index.ts`},
		{"", "", "."},
	} {
		if got := Win32.Resolve("", sample.base, sample.file); got != sample.want {
			t.Errorf("resolve(%q, %q) = %q, want %q", sample.base, sample.file, got, sample.want)
		}
	}
}

func TestNormalizeDeepParentTraversal(t *testing.T) {
	const depth = 512
	traversal := strings.Repeat("src/α/./", depth) + strings.Repeat("../../", depth) + "../main.ts"
	for _, flavor := range []Flavor{Posix, Win32} {
		if got, want := flavor.Normalize(traversal), ".."+flavor.Sep()+"main.ts"; got != want {
			t.Errorf("relative traversal = %q, want %q", got, want)
		}
		if got, want := flavor.Normalize("/"+traversal), flavor.Sep()+"main.ts"; got != want {
			t.Errorf("rooted traversal = %q, want %q", got, want)
		}
	}
}

func strconvQuote(text string) string {
	quoted, _ := json.Marshal(text)
	return string(quoted)
}
