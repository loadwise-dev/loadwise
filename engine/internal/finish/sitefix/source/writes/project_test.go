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
