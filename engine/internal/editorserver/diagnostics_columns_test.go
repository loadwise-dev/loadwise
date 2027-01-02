package editorserver

// test/editor/diagnostic-columns.test.ts

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// diagnosticsOf publishes the reported findings of one checker against the given documents.
func diagnosticsOf(root, source, severity string, documentFor func(string) *editorDocument, raw ...map[string]any) []*publishedFinding {
	findings := make([]*finding, len(raw))
	for index, reported := range raw {
		findings[index] = &finding{raw: reported}
	}
	made := &publisher{root: root, source: source, logError: func(string) {},
		isDismissed: func(dismissalEntry) bool { return false }, severityFor: func(string) string { return severity },
		documentFor:      documentFor,
		savedDocumentFor: func(filename string) *editorDocument { return readDiskDocument(filename, maxEditorDocumentBytes) },
		uriFor:           fileURI}
	return made.build(findings)
}

func only(document *editorDocument) func(string) *editorDocument {
	return func(string) *editorDocument { return document }
}

func reportedAt(file string, line, column int, ruleID, message string) map[string]any {
	return map[string]any{"file": file, "line": float64(line), "column": float64(column), "ruleId": ruleID, "message": message}
}

func TestRemovingIndentKeepsBothDiagnosticsAndTheirIdentities(t *testing.T) {
	server, _, folder := fixture(t, map[string]string{
		"orders.ts":  "        a();b();",
		"related.cs": "/*😀*/ b();",
	})
	first := reportedAt("orders.ts", 1, 9, "await-in-loop", "Sequential await.")
	second := reportedAt("orders.ts", 1, 13, "await-in-loop", "Sequential await.")
	// C# counts the emoji as one code point. The editor counts it as two UTF-16 units.
	first["related"] = []any{map[string]any{"file": "related.cs", "line": 1.0, "column": 7.0}}
	folder.session.reportList = []*checkerReport{report(perfSource, first, second)}
	server.republish(folder)
	saved := server.entriesFor(fileURI(filepath.Join(folder.root, "orders.ts")))
	open := showUnsaved(server, folder, "orders.ts", "a();b();", 2)
	showUnsaved(server, folder, "related.cs", "\t/*😀*/ b();", 2)
	server.republish(folder)
	live := server.entriesFor(open.uri)
	if len(saved) != 2 || len(live) != 2 {
		t.Fatalf("expected two distinct findings, got %d saved and %d live", len(saved), len(live))
	}
	for index, start := range []int{0, 4} {
		entry := live[index]
		if got := entry.diagnostic.Range.Start.Character; got != start {
			t.Errorf("finding %d starts at %d, want %d", index, got, start)
		}
		if entry.diagnostic.Data != saved[index].diagnostic.Data || entry.anchor.dismissal.key() != saved[index].anchor.dismissal.key() {
			t.Errorf("finding %d changed identity after reindentation", index)
		}
	}
	related := live[0].diagnostic.RelatedInformation
	if related == nil || len(*related) != 1 || (*related)[0].Location.Range.Start.Character != 8 {
		t.Errorf("related location did not follow the tab and emoji: %+v", related)
	}
}

func TestFallbackRangeSpansTheWholeSupplementaryCharacter(t *testing.T) {
	root := t.TempDir()
	document := newDocument(filepath.Join(root, "example.ts"), "a\U0001F600b", "", nil, false)
	for _, column := range []int{2, 3} {
		entries := diagnosticsOf(root, perfSource, "default", only(document), reportedAt("example.ts", 1, column, "test", "Example"))
		if len(entries) != 1 || entries[0].diagnostic.Range != (textRange{position{0, 1}, position{0, 3}}) {
			t.Error(column, entries)
		}
	}
}

func TestClosedEditorFilesKeepTheirLanguage(t *testing.T) {
	for name, language := range map[string]string{"site.astro": "astro", "site.htm": "html", "config.yaml": "yaml",
		"config.yml": "yaml", "Dockerfile": "dockerfile", "Dockerfile.dev": "dockerfile", "dev.dockerfile": "dockerfile"} {
		if got := newDocument(name, "", "", nil, false).languageID; got != language {
			t.Error(name, got)
		}
	}
}

func TestCSharpAliasesAgreeOnColumnsAfterASupplementaryCharacter(t *testing.T) {
	root := t.TempDir()
	text := "/*\U0001F600*/ risky();"
	units := jskit.Length(text[:strings.Index(text, "risky")])
	// C# columns count code points, one fewer than UTF-16 after the emoji.
	for _, each := range []struct {
		language, file string
		column         int
	}{{"cs", "example.cs", units - 1}, {"csharp", "example.cs", units - 1}, {"typescript", "example.ts", units}} {
		document := newDocument(filepath.Join(root, each.file), text, each.language, nil, false)
		entries := diagnosticsOf(root, perfSource, "default", only(document), reportedAt(each.file, 1, each.column+1, "test", "Example"))
		if len(entries) != 1 || entries[0].diagnostic.Range.Start.Character != units {
			t.Error(each.language, entries)
		}
	}
}

func TestWordRangesKeepEditorBoundaries(t *testing.T) {
	line := "const x = -12.34f + .5 + foo_bar(1.2.3) /*\U0001F600*/ 42"
	document := newDocument("example.ts", line, "", nil, false)
	at := func(part string, offset int) int { return jskit.Length(line[:strings.Index(line, part)]) + offset }
	textAt := func(character int) string {
		around, found := wordRangeAt(document, position{0, character})
		if !found {
			return ""
		}
		return sliceUnits(line, around.Start.Character, around.End.Character)
	}
	for _, each := range []struct {
		character int
		want      string
	}{{0, "const"}, {5, "const"}, {at("-12.34f", 0), "-12.34f"}, {at(".34f", 0), "-12.34f"}, {at(".5", 0), ".5"},
		{at("foo_bar", 0), "foo_bar"}, {at("1.2.3", 0), "1.2"}, {at(".3)", 0), "1.2"}, {at(".3)", 1), ".3"},
		{at("\U0001F600", 0), "\U0001F600"}, {at("42", 0), "42"}, {at("+", 0), ""}} {
		if got := textAt(each.character); got != each.want {
			t.Errorf("at %d: %q, want %q", each.character, got, each.want)
		}
	}
	for _, outside := range []int{-1, 1} {
		if _, found := wordRangeAt(document, position{outside, 0}); found {
			t.Error("line", outside)
		}
	}
	digits := newDocument("digits.ts", strings.Repeat("1", 50_000), "", nil, false)
	if around, found := wordRangeAt(digits, position{0, 100}); !found || around != (textRange{position{0, 0}, position{0, 50_000}}) {
		t.Error("long digits", around, found)
	}
	if _, found := wordRangeAt(digits, position{0, 50_001}); found {
		t.Error("past the end")
	}
}

func TestWordLookupMatchesFullLineTokens(t *testing.T) {
	fragments := []string{"12.3.4", "-.5f", "x2", "_name", "\U0001F600", "0x23.5"}
	separators := []string{"", " ", ".", "-", "/", "\t"}
	// This alphabet separates words with whitespace, dots, slashes and hyphens only.
	words := regexp.MustCompile(`-?\d*\.\d+\w*|[^\s./-]+`)
	for _, left := range fragments {
		for _, right := range fragments {
			for _, separator := range separators {
				text := left + separator + right
				document := newDocument("sample.ts", text, "", nil, false)
				matches := words.FindAllStringIndex(text, -1)
				for character := -1; character <= jskit.Length(text)+1; character++ {
					var want textRange
					wanted := false
					for _, match := range matches {
						start, end := jskit.Length(text[:match[0]]), jskit.Length(text[:match[1]])
						if start <= character && character <= end {
							want, wanted = textRange{position{0, start}, position{0, end}}, true
							break
						}
					}
					if got, found := wordRangeAt(document, position{0, character}); found != wanted || got != want {
						t.Fatalf("%q at %d: %v %v, want %v %v", text, character, got, found, want, wanted)
					}
				}
			}
		}
	}
}
