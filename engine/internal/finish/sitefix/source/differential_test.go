package source

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

// TestDifferentialSourceFixes compares the ported builders with the JavaScript ones on synthetic findings at every token
// start of the fixtures in testdata/differential, for rules the recorded scans never exercise (generate.mjs records the
// JavaScript side).
func TestDifferentialSourceFixes(t *testing.T) {
	folder, err := filepath.Abs(filepath.Join("testdata", "differential"))
	if err != nil {
		t.Fatal(err)
	}
	bytes, err := os.ReadFile(filepath.Join(folder, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsv.Parse(string(bytes))
	if err != nil {
		t.Fatal(err)
	}
	type tally struct{ findings, fixes, mismatched int }
	tallies := map[string]*tally{}
	var order []string
	for _, item := range parsed.([]any) {
		recorded := item.(*jsv.Object)
		file, ruleID := recorded.Str("file"), recorded.Str("ruleId")
		fixes := recorded.Get("fixes").(*jsv.Object)
		positions := recorded.Get("positions").([]any)
		findings := make([]*jsv.Object, len(positions))
		for index, position := range positions {
			at := position.([]any)
			finding := jsv.NewObject()
			finding.Set("ruleId", ruleID)
			finding.Set("file", file)
			finding.Set("line", at[0])
			finding.Set("column", at[1])
			if ruleID == "a11y-media-autoplay" {
				finding.Set("contextualReason", controlledAutoplayReview)
			}
			findings[index] = finding
		}
		registry := BuildersWith(diskOptions(folder))
		if stderr := sitefix.AttachSource(findings, sourcetest.NewDiskLoader(folder), registry, sitefix.Options{}); stderr != "" {
			t.Errorf("%s %s: stderr %q", ruleID, file, stderr)
		}
		current := tallies[ruleID]
		if current == nil {
			current = &tally{}
			tallies[ruleID] = current
			order = append(order, ruleID)
		}
		for index, finding := range findings {
			current.findings++
			want := fixes.Get(strconv.Itoa(index))
			if !jsv.IsUndefined(want) {
				current.fixes++
			}
			if got, expected := stringify(finding.Get("fix")), stringify(want); got != expected {
				current.mismatched++
				if current.mismatched <= 3 {
					t.Errorf("%s %s:%v:%v\n got: %s\nwant: %s", ruleID, file, finding.Get("line"), finding.Get("column"),
						got, expected)
				}
			}
		}
	}
	for _, ruleID := range order {
		current := tallies[ruleID]
		t.Logf("%-30s findings %5d  JavaScript fixes %3d  mismatched %d", ruleID, current.findings, current.fixes,
			current.mismatched)
	}
}
