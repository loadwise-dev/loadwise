package astrocompiler

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	astro "github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/loc"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/printer"
	astrotypes "github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/t"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/transform"
	"golang.org/x/net/html/atom"
)

func TestParseDocument(t *testing.T) {
	src := "---\nconst title = 'Hello';\n---\n<html><body><img src=\"/a.png\" /><h1>{title}</h1><script>console.log(1)</script></body></html>\n"
	raw, err := ParseDocument("src/pages/index.astro", src)
	if err != nil {
		t.Fatalf("ParseDocument failed: %v", err)
	}
	var doc struct {
		AST struct {
			Type     string `json:"type"`
			Children []any  `json:"children"`
		} `json:"ast"`
		Diagnostics []any `json:"diagnostics"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid JSON: %v\nraw=%s", err, raw)
	}
	if doc.AST.Type != "root" || len(doc.AST.Children) == 0 {
		t.Fatalf("unexpected AST: type=%q children=%d", doc.AST.Type, len(doc.AST.Children))
	}
	if doc.Diagnostics == nil {
		t.Fatalf("diagnostics must be an array, not null")
	}
}

func TestParseDocumentGlobalStyleIsSilent(t *testing.T) {
	capture, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer capture.Close()
	original := os.Stdout
	os.Stdout = capture
	defer func() { os.Stdout = original }()
	raw, err := ParseDocument("style.astro", "<style global>p { color: red }</style>")
	if err != nil || !json.Valid(raw) {
		t.Fatalf("global style parse failed: %v", err)
	}
	// ParseDocument currently skips ExtractStyles. Exercise the transformer
	// directly too, so a future extraction pass cannot pollute the protocol.
	style := &astro.Node{DataAtom: atom.Style, Attr: []astro.Attribute{{Type: astro.EmptyAttribute, Key: "global"}}}
	if transform.ScopeStyle([]*astro.Node{style}, transform.TransformOptions{}) {
		t.Fatal("unexpected scoping of a global style")
	}
	info, err := capture.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("Astro wrote %d bytes to stdout", info.Size())
	}
}

func TestParseDocumentControlCharacters(t *testing.T) {
	raw, err := ParseDocument("control.astro", "<p>before\b\x1fafter</p>")
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) || !strings.Contains(string(raw), `before\b\u001fafter`) {
		t.Errorf("control characters were not preserved in %s", raw)
	}
}

func TestAstroJSONStrings(t *testing.T) {
	var value strings.Builder
	for character := rune(0); character < 32; character++ {
		value.WriteRune(character)
	}
	value.WriteString("é😃\n\"\\")
	node := printer.ASTNode{Type: "attribute", Name: "title", Raw: value.String(), Value: value.String()}
	var got printer.ASTNode
	if err := json.Unmarshal([]byte(node.String()), &got); err != nil {
		t.Fatal(err)
	}
	if got.Value != node.Value || got.Raw != node.Raw {
		t.Errorf("control characters changed: %+v", got)
	}
}

func TestAstroAttributeRawBounds(t *testing.T) {
	for _, sample := range []struct {
		source, value string
		start         int
		wantRaw       string
	}{
		{`"ok"`, "ok", 1, `"ok"`},
		{`=ok`, "ok", 1, "ok"},
		{`"ok"`, "ok", 0, ""},
		{`"ok`, "ok", 1, ""},
		{`"ok"`, "ok", 8, ""},
	} {
		attribute := astro.Attribute{Type: astro.QuotedAttribute, Key: "title", Val: sample.value, ValLoc: loc.Loc{Start: sample.start}}
		node := &astro.Node{Type: astro.ElementNode, Data: "p", Attr: []astro.Attribute{attribute}}
		result := printer.PrintToJSON(sample.source, node, astrotypes.ParseOptions{})
		var got printer.ASTNode
		if err := json.Unmarshal(result.Output, &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Attributes) != 1 || got.Attributes[0].Raw != sample.wantRaw || got.Attributes[0].Value != sample.value {
			t.Errorf("source %q offset %d: got %+v", sample.source, sample.start, got.Attributes)
		}
	}
}

// Joining the printed children to their parent one by one once used gigabytes on a page of many elements.
func TestManyElementsPrintInTime(t *testing.T) {
	jsretest.FinishesSoon(t, func() {
		if _, err := ParseDocument("a.astro", strings.Repeat("<a>x</a>", 40_000)); err != nil {
			t.Error(err)
		}
	})
}
