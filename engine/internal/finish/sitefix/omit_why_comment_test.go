package sitefix

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestABuilderThatAsksForNoExplanatoryCommentGetsNone(t *testing.T) {
	const rule = "array-repeated-membership"
	const source = "export const limit = 1;\n"
	for _, omit := range []bool{false, true} {
		finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: rule}, jsv.Member{Key: "message", Value: "Fixture"},
			jsv.Member{Key: "file", Value: "pick.ts"}, jsv.Member{Key: "line", Value: float64(1)}, jsv.Member{Key: "column", Value: float64(14)})
		registry := Registry{rule: func(Input) *Result {
			start := strings.Index(source, "1")
			return &Result{Edits: []Edit{{Start: start, End: start + 1, NewText: "2"}}, OmitWhyComment: omit}
		}}
		if stderr := AttachSource([]*jsv.Object{finding}, loadedFiles{"pick.ts": source}, registry, Options{}); stderr != "" {
			t.Fatal(stderr)
		}
		var after strings.Builder
		for _, change := range changeObjects(finding.Get("fix").(*jsv.Object)) {
			after.WriteString(change.Get("after").(string) + "\n")
		}
		if commented := strings.Contains(after.String(), "Loadwise"); commented == omit {
			t.Errorf("omit %v: %q", omit, after.String())
		}
		if !strings.Contains(after.String(), "export const limit = 2;") {
			t.Errorf("omit %v: edit missing in %q", omit, after.String())
		}
	}
}
