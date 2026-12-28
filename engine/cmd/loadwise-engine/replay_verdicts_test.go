package main

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// saveVerdict writes the fixture's one review verdict, which hides the long parameter list of src/app.js, where
// `loadwise agent` keeps the verdicts of a project.
func saveVerdict(fixture *replayFixture, evidence string) string {
	fixture.t.Helper()
	project, err := filepath.EvalSymlinks(fixture.project)
	if err != nil {
		fixture.t.Fatal(err)
	}
	firstLine, _, _ := strings.Cut(fixture.read("src/app.js"), "\n")
	lineHash := sha1.Sum([]byte(strings.Join(strings.Fields(firstLine), " ")))
	root := sha256.Sum256([]byte(project))
	history := filepath.Join(fixture.base, "local", "loadwise", "review-history", hex.EncodeToString(root[:])+".agent")
	if err := os.MkdirAll(history, 0o700); err != nil {
		fixture.t.Fatal(err)
	}
	receipt := filepath.Join(history, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json")
	content := fmt.Sprintf(`{"outcomes":[{"id":"f1","checker":"maint","ruleId":"long-parameter-list","rootFile":"src/app.js",`+
		`"line":1,"lineHash":"%s","status":"intentional","evidence":"%s"}]}`, hex.EncodeToString(lineHash[:])[:12], evidence)
	if err := os.WriteFile(receipt, []byte(content), 0o600); err != nil {
		fixture.t.Fatal(err)
	}
	return receipt
}

func TestCheckFollowsTheReviewVerdictsAsTheyChange(t *testing.T) {
	fixture := newReplayFixture(t)
	fixture.commit()
	if shown := fixture.settled("--json"); !strings.Contains(shown.stdout, "long-parameter-list") {
		t.Fatalf("the fixture has no finding to hide:\n%s", shown.output())
	}
	receipt := saveVerdict(fixture, "bounded")
	hidden := fixture.mustScan("--json")
	if !strings.Contains(hidden.stderr, "hidden by earlier review verdicts") {
		t.Fatalf("the verdict hides nothing:\n%s", hidden.output())
	}
	fixture.settled("--json")
	if replayed := fixture.mustReplay("--json"); replayed.stderr != hidden.stderr {
		t.Errorf("the replay prints %q, the check %q", replayed.stderr, hidden.stderr)
	}
	// The same size and modification time, another reason.
	fixture.keepTimes(receipt, strings.Replace(fixture.read(receipt), "bounded", "limited", 1))
	fixture.mustScan("--json")
	fixture.settled("--json")
	fixture.remove(receipt)
	if shown := fixture.mustScan("--json"); strings.Contains(shown.stderr, "review verdicts") {
		t.Errorf("a revoked verdict still hides:\n%s", shown.output())
	}
}
