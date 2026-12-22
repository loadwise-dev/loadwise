package maintanalysis

import (
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

func TestIdentifierIndexOfKeepsDistinctRunsInOrder(t *testing.T) {
	got := IdentifierIndexOf("foo.bar(foo, $x_1, \u00e9t\u00e9) // \U0001F600 bar")
	want := "foo\nbar\n$x_1\n\u00e9t\u00e9\n\U0001F600"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if IdentifierIndexOf("... ,,") != "" {
		t.Fatal("a text without identifier characters has an empty index")
	}
}

func TestCanUseIndex(t *testing.T) {
	for name, want := range map[string]bool{"abc": true, "a-b": false, "": false, "$a": true, "a.b": false} {
		if canUseIndex(name) != want {
			t.Fatalf("canUseIndex(%q) != %v", name, want)
		}
	}
}

// fileReaders is the pattern of lib/maintainability that hasFileReader answers.
var fileReaders = jsre.MustCompile(`\b(?:readFile(?:Sync)?|readdir(?:Sync)?|existsSync|createReadStream|sendFile|static)\b`, "")

func TestHasFileReaderAgreesWithPattern(t *testing.T) {
	alphabet := []string{"readFile", "readdir", "Sync", "existsSync", "createReadStream", "sendFile", "static",
		"ReadFile", "x", "S", "_", "1", "$", ".", "(", " ", "é", "\u212a", "\u017f", "\xff", "\n"}
	random := rand.New(rand.NewPCG(5, 6))
	for range 40000 {
		var text strings.Builder
		for range random.IntN(6) {
			text.WriteString(alphabet[random.IntN(len(alphabet))])
		}
		input := text.String()
		if got, want := hasFileReader(input), fileReaders.Test(input); got != want {
			t.Fatalf("hasFileReader(%q) = %v, the pattern says %v", input, got, want)
		}
	}
}

func TestRuntimeDirectories(t *testing.T) {
	if RuntimeDirectories("const x = './data/files/a/'").Len() != 0 {
		t.Fatal("no file reader means no directories")
	}
	text := "readFileSync('./data/static/codefixes/' + key); app.use(express.static(path.join(__dirname, '..', 'public')));" +
		" static('..')"
	got := RuntimeDirectories(text).Values()
	want := []string{"data/static/codefixes", "public"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestIsInside(t *testing.T) {
	cases := []struct {
		file, directory string
		want            bool
	}{
		{"public/a.js", "public", true},
		{"src/public/a.js", "public", true},
		{"src/publicity/a.js", "public", false},
		{"public", "public", false},
	}
	for _, c := range cases {
		if IsInside(c.file, c.directory) != c.want {
			t.Fatalf("IsInside(%q, %q) != %v", c.file, c.directory, c.want)
		}
	}
}

func TestVendoredPaths(t *testing.T) {
	cases := map[string]bool{
		"src/Docs/readme.ts":      true,
		"a\\fixtures\\b.ts":       true,
		"src/a.input.ts":          true,
		"src/a.output.mjs":        true,
		"src/third_party/x.js":    true,
		"src/documents/x.js":      false,
		"src/examples/x.js":       true,
		"src/x.input.d.ts":        false,
		"src/.github/workflow.js": true,
	}
	for file, want := range cases {
		if IsVendoredOrSamplePath(file) != want {
			t.Fatalf("IsVendoredOrSamplePath(%q) != %v", file, want)
		}
	}
	if !IsVendoredSourcePath("a/Vendor/b.js") || IsVendoredSourcePath("a/vendored/b.js") {
		t.Fatal("IsVendoredSourcePath")
	}
}

func TestDirectiveCovers(t *testing.T) {
	rules := []string{"no-console"}
	cases := map[string]bool{
		"":                              true,
		" no-console ":                  true,
		" no-console, other -- why":     true,
		" other":                        false,
		" -- no-console":                true,
		", ,":                           true,
		" other, another -- no-console": false,
	}
	for ruleList, want := range cases {
		if directiveCovers(ruleList, rules) != want {
			t.Fatalf("directiveCovers(%q) != %v", ruleList, want)
		}
	}
}

func TestFirstDotSegment(t *testing.T) {
	if firstDotSegment("h.createElement") != "h" || firstDotSegment("h") != "h" {
		t.Fatal("firstDotSegment")
	}
}

// The comment scan is skipped where no comment can start, so compare with the compiler's scan of every position.
func TestMayStartCommentsKeepsEveryPositionTheScannerAnswers(test *testing.T) {
	for _, text := range []string{
		"#!/usr/bin/env node\n// head\ncall();",
		"call(); // tail\n\t/* block */ other(); /* open",
		"a(\u00a0// no-break space\nb);\u2028// line separator\nc(\ufeff/* byte order mark */ d);",
		"a = b / c; e = /re/; f\r\n\v\f // after blanks\n",
		"   ",
	} {
		for position := range len(text) + 1 {
			found := false
			for range scanner.GetLeadingCommentRanges(nil, text, position) {
				found = true
			}
			for range scanner.GetTrailingCommentRanges(nil, text, position) {
				found = true
			}
			if found && !mayStartComments(text, position) {
				test.Errorf("%q: the comment at %d is skipped", text, position)
			}
		}
	}
}
