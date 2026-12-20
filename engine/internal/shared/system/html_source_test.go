package system

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// The cases mirror test/accessibility/html-source.test.ts.
func TestCompactHTMLDataBlocks(t *testing.T) {
	image := strings.Repeat("A", 1100)
	cases := []struct {
		name  string
		input string
		want  string
		ok    bool
	}{
		{"a JSON block ending its line",
			"<p>a</p>\n<script type=\"application/json\" id=\"d\">{\"k\":\"v\"}</script>\n<img src=\"x.png\">\n",
			"<p>a</p>\n<script type=\"application/json\" id=\"d\"></script>\n<img src=\"x.png\">\n", true},
		{"a JSON-LD block with markup after it keeps its last line",
			"<script type='application/ld+json'>\n{\"a\":1,\n\"b\":2}</script><img src=\"y.png\">\n",
			"<script type='application/ld+json'>\n\n\"b\":2}</script><img src=\"y.png\">\n", true},
		{"a type with parameters and any case",
			"<SCRIPT TYPE=\" Application/JSON; charset=utf-8\">[1]</SCRIPT >\n",
			"<SCRIPT TYPE=\" Application/JSON; charset=utf-8\"></SCRIPT >\n", true},
		{"an executable script, even one holding a data block in a string",
			"<script>let a = \"<script type=application/json>x</script>\";</script>\n", "", false},
		{"a commented-out block", "<!-- <script type=\"application/json\">x</script> -->\n", "", false},
		{"a long data URI ending its line",
			"<img alt=\"\"\n  src=\"data:image/png;base64," + image + "\" >\n",
			"<img alt=\"\"\n  src=\"data:image/png;base64,\" >\n", true},
		{"a long data URI followed by another attribute",
			"<img src=\"data:image/png;base64," + image + "\" alt=\"\">\n", "", false},
		{"a short data URI",
			"<img alt=\"\"\n  src=\"data:image/png;base64," + strings.Repeat("A", 100) + "\">\n", "", false},
		{"an unterminated attribute", "<script type=\"application/json>{}</script>\n", "", false},
	}
	for _, testCase := range cases {
		got := CompactHTMLDataBlocks([]byte(testCase.input), len(testCase.input), MaxComponentSourceBytes)
		if (got != nil) != testCase.ok || string(got) != testCase.want {
			t.Errorf("%s: got %q (%v), want %q (%v)", testCase.name, got, got != nil, testCase.want, testCase.ok)
		}
	}
	over := "<script type=\"application/json\">{}</script>\n" + strings.Repeat("<p>x</p>", 10)
	if got := CompactHTMLDataBlocks([]byte(over), len(over), 40); got != nil {
		t.Errorf("a result over the limit is refused: %q", got)
	}
}

func TestReadHTMLSource(t *testing.T) {
	html := "<img src=\"a.png\">\n<script type=\"application/json\">" + strings.Repeat("a", MaxComponentSourceBytes) +
		"</script>\n<img src=\"b.png\">\n"
	code := "<script>var x = \"" + strings.Repeat("c", MaxComponentSourceBytes) + "\";</script>\n"
	fileSystem := vfstest.FromMap(map[string]any{
		testRoot + "/proj/data.html": &fstest.MapFile{Data: []byte(html)},
		testRoot + "/proj/code.html": &fstest.MapFile{Data: []byte(code)},
	}, true)
	text, err := ReadHTMLSource(fileSystem, testRoot+"/proj/data.html")
	if want := "<img src=\"a.png\">\n<script type=\"application/json\"></script>\n<img src=\"b.png\">\n"; err != nil || text != want {
		t.Errorf("data island: %q %v", text, err)
	}
	_, err = ReadHTMLSource(fileSystem, testRoot+"/proj/code.html")
	if rangeError, ok := err.(*RangeError); !ok || rangeError.Message != "HTML source exceeds the 1 MiB size limit" {
		t.Errorf("executable script: %v", err)
	}
}
