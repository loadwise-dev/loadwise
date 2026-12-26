package syncio

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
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

func TestPipelineFixKeepsCommentsBetweenStreams(t *testing.T) {
	plain := "import fs from 'fs';\nasync function copy() {\n  fs.createReadStream('a').pipe(fs.createWriteStream('b'));\n}\n"
	if fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.js": plain}).Build(t, "stream-pipe-unhandled-error", "a.js", "fs.createReadStream"); fix == nil {
		t.Fatal("no fix without a comment")
	}
	commented := strings.Replace(plain, ".pipe(", "\n    // keep\n    .pipe(", 1)
	if fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.js": commented}).Build(t, "stream-pipe-unhandled-error", "a.js", "fs.createReadStream"); fix != nil {
		t.Errorf("the fix would delete the comment: %+v", fix.Edits)
	}
}
