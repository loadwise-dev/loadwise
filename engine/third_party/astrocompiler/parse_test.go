package astrocompiler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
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

// Joining the printed children to their parent one by one once used gigabytes on a page of many elements.
func TestManyElementsPrintInTime(t *testing.T) {
	jsretest.FinishesSoon(t, func() {
		if _, err := ParseDocument("a.astro", strings.Repeat("<a>x</a>", 40_000)); err != nil {
			t.Error(err)
		}
	})
}
