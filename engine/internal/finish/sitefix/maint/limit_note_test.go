package maint

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestFilesOverTheFixLimitAreNamed(t *testing.T) {
	findingsIn := func(file, ruleID string, count int) []*jsv.Object {
		findings := make([]*jsv.Object, count)
		for index := range findings {
			findings[index] = jsv.NewObject(jsv.Member{Key: "ruleId", Value: ruleID}, jsv.Member{Key: "file", Value: file},
				jsv.Member{Key: "line", Value: 1.0}, jsv.Member{Key: "column", Value: 1.0})
		}
		return findings
	}
	findings := append(findingsIn("full.ts", "var-declaration", sitefix.MaxFixesPerFile),
		findingsIn("over.ts", "var-declaration", sitefix.MaxFixesPerFile+2)...)
	findings = append(findings, findingsIn("unfixable.ts", "no-such-rule", sitefix.MaxFixesPerFile+2)...)
	warnings := Attach(findings, stubLoader{}, Options{Project: stubProject{root: "/repo"}})
	if warnings != sitefix.LimitNote("over.ts") {
		t.Errorf("warnings %q", warnings)
	}
	want := "Note: over.ts has more than 500 findings with a possible automatic fix, the limit per run. Apply these fixes, then run again for the rest.\n"
	if note := sitefix.LimitNote("over.ts"); note != want || strings.Count(note, "\n") != 1 {
		t.Errorf("note %q", note)
	}
}
