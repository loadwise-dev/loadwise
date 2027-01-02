package editorserver

import (
	"path/filepath"
	"testing"
)

func TestActionWithoutDataKeepsUncontestedPublishedLineAfterShift(t *testing.T) {
	root := t.TempDir()
	const file = "orders.ts"
	const saved = "one();\ntwo();\nthree();\n"
	writeFiles(t, root, map[string]string{file: saved})
	filename := filepath.Join(root, file)
	original := documentOf(filename, saved, 1, false)
	entries := publish(t, root, showing(original), reportAt(file, 1, 1, "repeated"), reportAt(file, 3, 1, "repeated"))
	if len(entries) != 2 {
		t.Fatalf("got %d diagnostics, want two", len(entries))
	}
	selectPublished := func(index int, text string, dirty bool) []*publishedFinding {
		document := documentOf(filename, text, 2, dirty)
		published := entries[index].diagnostic
		reported := clientDiagnostic{Range: published.Range, Source: published.Source, Code: published.Code, Message: published.Message}
		return findingsForAction(entries, published.Range, []clientDiagnostic{reported}, openBuffer(root, document), root)
	}
	const header = "// header\n// details\n"
	selected := selectPublished(0, header+header+saved, true)
	if len(selected) != 1 || selected[0].anchor != entries[0].anchor {
		t.Fatal("lost the original published diagnostic after both occurrences moved away")
	}
	for _, dirty := range []bool{true, false} {
		if len(selectPublished(1, header+saved, dirty)) != 0 {
			t.Errorf("accepted the second diagnostic after the first moved onto its line (dirty=%v)", dirty)
		}
	}
}

func TestActionWithoutDataUsesRangePublishedForDirtyBuffer(t *testing.T) {
	root := t.TempDir()
	const file = "orders.ts"
	const saved = `"😀"; foo();
bar();`
	writeFiles(t, root, map[string]string{file: saved})
	document := documentOf(filepath.Join(root, file), "  "+saved, 1, true)
	entries := publish(t, root, showing(document), reportAt(file, 1, 7, "repeated"), reportAt(file, 2, 1, "repeated"))
	if len(entries) != 2 {
		t.Fatalf("got %d diagnostics, want two", len(entries))
	}
	published := entries[0].diagnostic
	expected := textRange{position{0, 8}, position{0, 11}}
	if published.Range != expected {
		t.Fatalf("got adjusted range %v, want %v", published.Range, expected)
	}
	reported := clientDiagnostic{Range: expected, Source: published.Source, Code: published.Code, Message: published.Message}
	selected := findingsForAction(entries, expected, []clientDiagnostic{reported}, openBuffer(root, document), root)
	if len(selected) != 1 || selected[0].anchor != entries[0].anchor {
		t.Fatal("lost the newly published action for the indented first line")
	}
}

func TestActionWithoutDataDistinguishesUnchangedUTF16Ranges(t *testing.T) {
	root := t.TempDir()
	const calls = `"😀"; foo(); foo();`
	const saved = calls + "\nend();"
	const file = "orders.ts"
	writeFiles(t, root, map[string]string{file: saved})
	filename := filepath.Join(root, file)
	original := documentOf(filename, saved, 1, false)
	entries := publish(t, root, showing(original), reportAt(file, 1, 7, "repeated"), reportAt(file, 1, 14, "repeated"))
	if len(entries) != 2 {
		t.Fatalf("got %d diagnostics, want two", len(entries))
	}
	for index, start := range []int{6, 13} {
		expected := textRange{position{0, start}, position{0, start + 3}}
		published := entries[index].diagnostic
		if published.Range != expected {
			t.Fatalf("got UTF-16 range %v, want %v", published.Range, expected)
		}
		selectAt := func(text string, reported textRange, dirty bool) []*publishedFinding {
			document := documentOf(filename, text, 2, dirty)
			request := clientDiagnostic{Range: reported, Source: published.Source, Code: published.Code, Message: published.Message}
			cursor := textRange{reported.Start, reported.Start}
			return findingsForAction(entries, cursor, []clientDiagnostic{request}, openBuffer(root, document), root)
		}
		selected := selectAt(calls+"\nchanged();", expected, true)
		if len(selected) != 1 || selected[0].anchor != entries[index].anchor {
			t.Errorf("unrelated edit lost or redirected the occurrence at %v", expected)
		}
		shifted := textRange{position{1, start}, position{1, start + 3}}
		if len(selectAt("// header\n"+saved, shifted, true)) != 0 || len(selectAt("// header\n"+saved, expected, false)) != 0 {
			t.Errorf("accepted a shifted or stale diagnostic at %v", expected)
		}
		if len(selectAt(calls+"\n"+saved, expected, true)) != 0 || len(selectAt("  "+saved, expected, true)) != 0 {
			t.Errorf("accepted an ambiguous duplicate or changed indentation at %v", expected)
		}
	}
}
