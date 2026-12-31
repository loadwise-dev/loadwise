package sitefix

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestApplyEditsKeepsInsertionOrderAtOneOffset(t *testing.T) {
	got := ApplyEdits("abc", []Edit{{Start: 1, End: 1, NewText: "X"}, {Start: 1, End: 1, NewText: "Y"}, {Start: 2, End: 3}})
	if got != "aXYb" {
		t.Fatalf("ApplyEdits = %q, want %q", got, "aXYb")
	}
}

func TestComponentScriptsRefuseWholeFileBuilders(t *testing.T) {
	const ruleID = "component-script-test"
	for _, file := range []string{"View.vue", "View.svelte"} {
		files := loadedFiles{file: "<script lang='ts'>\nconst count = 1;\n</script>\n<div/>"}
		var calls int
		builders := Registry{ruleID: func(Input) *Result {
			calls++
			return nil
		}}
		for _, line := range []float64{2, 4} {
			finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: ruleID}, jsv.Member{Key: "file", Value: file},
				jsv.Member{Key: "line", Value: line}, jsv.Member{Key: "column", Value: 1.0})
			BuildFix(finding, files, builders, false, nil)
			if line == 2 && calls != 0 {
				t.Fatalf("%s: script reached a whole-file builder", file)
			}
		}
		if calls != 1 {
			t.Fatalf("%s: markup should still reach the builder", file)
		}
	}
}

func TestOffsetAtCountsUTF16Columns(t *testing.T) {
	file := NewFile("a.html", "/a.html", "x\n\U0001F389é<b>\n", nil)
	// Line 2: the emoji is two UTF-16 units and é one, so column 4 is the `<`.
	if offset := OffsetAt(file, 2, 4); file.Text[offset] != '<' {
		t.Fatalf("OffsetAt(2, 4) = %d (%q), want the offset of <", offset, file.Text[offset:])
	}
	// A column past the end of the text keeps counting.
	if offset, want := OffsetAt(file, 3, 3), len(file.Text)+2; offset != want {
		t.Fatalf("OffsetAt(3, 3) = %d, want %d", offset, want)
	}
}

func TestHunksCoverTheEditedLine(t *testing.T) {
	file := NewFile("a.ts", "/a.ts", "const a = 1;\nconst b = 2;\nconst c = 3;\n", nil)
	at := strings.Index(file.Text, "2")
	changes := Hunks(file, HunkEdits([]Edit{{Start: at, End: at + 1, NewText: "20"}}), 3)
	if len(changes) != 1 {
		t.Fatalf("got %d hunks, want 1", len(changes))
	}
	change := changes[0]
	if change.Line != 2 || !strings.Contains(change.Before, "const b = 2;") || !strings.Contains(change.After, "const b = 20;") {
		t.Fatalf("unexpected hunk %+v", change)
	}
}

func TestWrapWordsBreaksAtTheWidth(t *testing.T) {
	lines := WrapWords("one two three four", 9)
	if strings.Join(lines, "|") != "one two|three|four" {
		t.Fatalf("WrapWords = %q", lines)
	}
}

func TestNewFixKeyOrderAndSafetyTier(t *testing.T) {
	fix := NewFix([]Change{{File: "a.ts", Line: 1, Before: "a", After: "b"}}, &Result{Note: "n", RequiresReview: true})
	if got := strings.Join(fix.Keys(), ","); got != "changes,note,requiresReview" {
		t.Fatalf("fix keys = %s", got)
	}
	var unsafeRule string
	for ruleID := range Data().UnsafeFixReasons {
		unsafeRule = ruleID
		break
	}
	if unsafeRule == "" {
		t.Skip("no unsafe rules in the generated tables")
	}
	safe := NewFix(nil, &Result{})
	ApplySafetyTier(unsafeRule, safe)
	if safe.Get("safety") != "unsafe" || !jsv.Truthy(safe.Get("requiresReview")) {
		t.Fatalf("unsafe tier not applied: %s", jsv.MustStringify(safe, 0))
	}
}

func TestPrisma8FindingsSkipLegacyBuilders(t *testing.T) {
	const ruleID = "prisma-query-in-loop"
	const file = "queries.ts"
	files := loadedFiles{file: "const rows = load();\n"}
	registry := Registry{ruleID: func(Input) *Result {
		return &Result{Edits: []Edit{{Start: 13, End: 17, NewText: "batch"}}}
	}}
	for _, version := range []int{0, 7, 8} {
		finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: ruleID}, jsv.Member{Key: "file", Value: file},
			jsv.Member{Key: "line", Value: 1.0}, jsv.Member{Key: "column", Value: 14.0})
		if version != 0 {
			finding.Set("prismaVersion", float64(version))
		}
		if stderr := AttachSource([]*jsv.Object{finding}, files, registry, Options{NoComments: true}); stderr != "" {
			t.Fatal(stderr)
		}
		if offered := finding.Object("fix") != nil; offered != (version != 8) {
			t.Errorf("Prisma version %d: offered fix = %v", version, offered)
		}
	}
}

func TestHunksWriteInsertedRowsWithTheFilesLineEnding(t *testing.T) {
	text := "import a from 'a';\r\nuse(a);\r\n"
	end := len("import a from 'a';")
	changes := Hunks(NewFile("a.ts", "/a.ts", text, nil), HunkEdits([]Edit{
		{Start: end, End: end, NewText: "\nimport b from 'b';\r\nimport c from 'c';"},
	}), 1)

	want := "import a from 'a';\r\nimport b from 'b';\r\nimport c from 'c';"
	if len(changes) != 1 || changes[0].After != want {
		t.Errorf("changes %+v, want after %q", changes, want)
	}
}
