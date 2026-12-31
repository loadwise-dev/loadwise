package sitefix

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// A fix can comment in several files; a conflict at any of them drops its comments.
func TestConflictAtEachCommentedFile(t *testing.T) {
	const note = "// Loadwise test-multi: review both"
	for name, sample := range map[string]struct {
		other Change
		keeps bool
	}{
		"first file":              {Change{File: "a.ts", Line: 1, Before: "const a = 1;", After: "const z = 1;"}, false},
		"second file":             {Change{File: "b.ts", Line: 2, Before: "const b2 = 2;", After: "const z2 = 2;"}, false},
		"another row of a target": {Change{File: "b.ts", Line: 1, Before: "const b1 = 1;", After: "const z1 = 1;"}, true},
	} {
		changes := []any{
			Change{File: "a.ts", Line: 1, Before: "const a = 1;", After: note + "\nconst x = 1;"}.Object(),
			Change{File: "b.ts", Line: 2, Before: "const b2 = 2;", After: note + "\nconst y2 = 2;"}.Object(),
		}
		fix := jsv.NewObject(jsv.Member{Key: "comment", Value: note}, jsv.Member{Key: "changes", Value: changes})
		finding := func(rule string, fix *jsv.Object) *jsv.Object {
			return jsv.NewObject(jsv.Member{Key: "ruleId", Value: rule}, jsv.Member{Key: "fix", Value: fix})
		}
		commented := finding("test-multi", fix)
		other := finding("test-other", jsv.NewObject(jsv.Member{Key: "changes", Value: []any{sample.other.Object()}}))
		comments := NewComments()
		comments.Remember(fix, "a.ts", 0)
		comments.Remember(fix, "b.ts", 1)
		comments.DropConflicting([]*jsv.Object{other, commented})
		for _, change := range changeObjects(commented.Object("fix")) {
			if strings.Contains(change.Str("after"), note) != sample.keeps {
				t.Errorf("%s: %q", name, change.Str("after"))
			}
		}
	}
}
