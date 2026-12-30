package writes

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

// applied is the text after the edits; edits at one offset keep their order.
func applied(text string, edits []sitefix.Edit) string {
	sorted := slices.Clone(edits)
	slices.SortStableFunc(sorted, func(left, right sitefix.Edit) int { return left.Start - right.Start })
	var result strings.Builder
	position := 0
	for _, edit := range sorted {
		result.WriteString(text[position:edit.Start] + edit.NewText)
		position = edit.End
	}
	return result.String() + text[position:]
}

func wantText(t *testing.T, text string, fix *sitefix.Result, want string) {
	t.Helper()
	if fix == nil {
		t.Fatal("no fix was built")
	}
	if got := applied(text, fix.Edits); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestHelperImportPreservesUnicodeAndCRLFInRenderedHunk(t *testing.T) {
	const lastImport = "\uFEFFimport café from './café'; // 记录 🧾"
	const inserted = "import { " + helperName + " } from './helper';"
	const tail = "\r\ncafé();"
	text := lastImport + tail
	file := sitefix.NewFile("a.ts", "/a.ts", text, nil)
	edits := []sitefix.Edit{importEdit(file.Source, text, "./helper")}
	hunks := sitefix.Hunks(file, sitefix.HunkEdits(edits), 0)
	if len(hunks) != 1 || hunks[0].Before != lastImport || hunks[0].After != lastImport+"\r\n"+inserted {
		t.Fatalf("unexpected helper import hunk: %+v", hunks)
	}
	if got := sitefix.ApplyEdits(text, edits); got != hunks[0].After+tail {
		t.Errorf("applied text differs from the preview: %q", got)
	}
}

func TestHelperImportGoesBelowThePreamble(t *testing.T) {
	line := "import { " + helperName + " } from './helper';\n"
	for preamble, want := range map[string]string{
		"#!/usr/bin/env node\n": "#!/usr/bin/env node\n" + line + "\n",
		"\uFEFF":                "\uFEFF" + line + "\n",
		"'use client';\n":       "'use client';\n" + line + "\n",
	} {
		text := preamble + "run();\n"
		file := sitefix.NewFile("a.ts", "/a.ts", text, nil)
		edit := importEdit(file.Source, text, "./helper")
		if got := applied(text, []sitefix.Edit{edit}); got != want+"run();\n" {
			t.Errorf("%q: got %q", preamble, got)
		}
	}
}
