package formats

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func testEntriesForReadable() []Entry {
	f1 := jsv.NewObject(
		jsv.Member{Key: "ruleId", Value: "missing-index"},
		jsv.Member{Key: "id", Value: "abc123"},
		jsv.Member{Key: "level", Value: "warn"},
		jsv.Member{Key: "file", Value: "src/db.ts"},
		jsv.Member{Key: "line", Value: float64(12)},
		jsv.Member{Key: "message", Value: "Add an index\non user_id"},
	)
	f2 := jsv.NewObject(
		jsv.Member{Key: "ruleId", Value: "missing-index"},
		jsv.Member{Key: "id", Value: "def456"},
		jsv.Member{Key: "level", Value: "warn"},
		jsv.Member{Key: "file", Value: "src/orders.ts"},
		jsv.Member{Key: "line", Value: float64(44)},
		jsv.Member{Key: "message", Value: "Add an index on user_id"},
	)
	f3 := jsv.NewObject(
		jsv.Member{Key: "ruleId", Value: "sql-injection"},
		jsv.Member{Key: "id", Value: "sec999"},
		jsv.Member{Key: "level", Value: "error"},
		jsv.Member{Key: "file", Value: "src/api.ts"},
		jsv.Member{Key: "line", Value: float64(7)},
		jsv.Member{Key: "message", Value: "Unsafe SQL <script>alert(1)</script> & more"},
		jsv.Member{Key: "fix", Value: jsv.NewObject(
			jsv.Member{Key: "changes", Value: []any{jsv.NewObject(
				jsv.Member{Key: "file", Value: "src/api.ts"},
				jsv.Member{Key: "line", Value: float64(7)},
				jsv.Member{Key: "before", Value: "db.query(raw)"},
				jsv.Member{Key: "after", Value: "db.query(safe)"},
			)}},
			jsv.Member{Key: "note", Value: "Use parameterized queries."},
		)},
	)
	return []Entry{
		{
			Pillar: "performance",
			Root:   "/repo",
			Report: jsv.NewObject(jsv.Member{Key: "findings", Value: []any{f1, f2}}),
		},
		{
			Pillar: "security",
			Root:   "/repo",
			Report: jsv.NewObject(jsv.Member{Key: "findings", Value: []any{f3}}),
		},
	}
}

func TestFormatCompact(t *testing.T) {
	host := Host{FS: osFS{}, Cwd: "/repo", Windows: false}
	out, err := Render("compact", testEntriesForReadable(), host)
	if err != nil {
		t.Fatalf("Render(compact) failed: %v", err)
	}
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "ERROR    security/sql-injection #sec999  src/api.ts:7  ") {
		t.Fatalf("expected error sorted first, got %q", lines[0])
	}
	if !strings.Contains(out, "WARNING  performance/missing-index #abc123  src/db.ts:12  Add an index on user_id") {
		t.Fatalf("expected collapsed single-line message with #id, got:\n%s", out)
	}
	if !strings.HasSuffix(out, "3 findings (1 error, 2 warning). 2 of 2 selected checkers ran.") {
		t.Fatalf("unexpected summary line:\n%s", out)
	}
}

func TestFormatGrouped(t *testing.T) {
	host := Host{FS: osFS{}, Cwd: "/repo", Windows: false}
	out, err := Render("grouped", testEntriesForReadable(), host)
	if err != nil {
		t.Fatalf("Render(grouped) failed: %v", err)
	}
	if !strings.Contains(out, "security/sql-injection (error, 1 finding)") {
		t.Fatalf("expected security group header, got:\n%s", out)
	}
	if !strings.Contains(out, "performance/missing-index (warning, 2 findings)") {
		t.Fatalf("expected performance group header, got:\n%s", out)
	}
	if !strings.Contains(out, "    - src/db.ts:12 (#abc123)") || !strings.Contains(out, "    - src/orders.ts:44 (#def456)") {
		t.Fatalf("expected grouped locations with #ids, got:\n%s", out)
	}
	if !strings.HasSuffix(out, "3 findings across 2 rules (1 error, 2 warning). 2 of 2 selected checkers ran.") {
		t.Fatalf("unexpected grouped summary:\n%s", out)
	}
}

func TestFormatHTMLInteractiveAndEscaped(t *testing.T) {
	host := Host{FS: osFS{}, Cwd: "/repo", Windows: false}
	out, err := Render("html", testEntriesForReadable(), host)
	if err != nil {
		t.Fatalf("Render(html) failed: %v", err)
	}
	if strings.Contains(out, "<script>alert(1)</script>") {
		t.Fatalf("raw script tag leaked into HTML output")
	}
	if !strings.Contains(out, `\u003cscript\u003ealert(1)\u003c/script\u003e`) {
		t.Fatalf("expected escaped script tag inside JSON payload")
	}
	if !strings.Contains(out, "<noscript>") || !strings.Contains(out, `id="loadwise-data"`) {
		t.Fatalf("expected interactive payload and noscript fallback")
	}
	if !strings.Contains(out, `vscode://file/`) {
		t.Fatalf("expected vscode://file/ jump link in HTML payload")
	}
	if !strings.Contains(out, `- db.query(raw)\n+ db.query(safe)`) {
		t.Fatalf("expected fix diff preview in HTML payload, got:\n%s", out)
	}
	if strings.Contains(out, "innerHTML") {
		t.Fatalf("HTML report must not use innerHTML")
	}
}

func TestHTMLLinksMatchJavaScriptPathEncoding(t *testing.T) {
	for _, test := range []struct {
		windows    bool
		path, want string
	}{
		{false, `/repo/back\slash/é +@#5.ts`, "vscode://file/repo/back%5Cslash/%C3%A9%20%2B%40%235.ts:3:8"},
		{true, `C:\repo\é +@#5.ts`, "vscode://file/C:/repo/%C3%A9%20%2B%40%235.ts:3:8"},
	} {
		renderer := newRenderer(Host{Windows: test.windows})
		if got := renderer.vscodeFileURI(test.path, "3", "8"); got != test.want {
			t.Errorf("link for %q = %q, want %q", test.path, got, test.want)
		}
	}
}
