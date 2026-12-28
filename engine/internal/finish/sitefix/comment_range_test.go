package sitefix

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestCommentOverlapUsesDistinctChanges(t *testing.T) {
	const note = "// why"
	finding := func(changes ...any) *jsv.Object {
		fix := jsv.NewObject(jsv.Member{Key: "comment", Value: note}, jsv.Member{Key: "changes", Value: changes})
		return jsv.NewObject(jsv.Member{Key: "fix", Value: fix})
	}
	original := Change{File: "a.ts", Line: 3, Before: "c", After: note + "\nC"}.Object()
	for name, other := range map[string]Change{
		"duplicate": {File: "a.ts", Line: 3, Before: "c", After: "C"},
		"previous":  {File: "a.ts", Line: 1, Before: "a\nb", After: "B"},
		"next":      {File: "a.ts", Line: 4, Before: "d", After: "D"},
		"different": {File: "b.ts", Line: 3, Before: "c", After: "Z"},
		"created":   {File: "a.ts", Line: 3, Before: "", After: "Z", Create: true},
		"overlap":   {File: "a.ts", Line: 2, Before: "b\nc", After: "Z"},
	} {
		comments := NewComments()
		current := finding(original, original)
		identical := finding(original)
		for _, item := range []*jsv.Object{current, identical} {
			comments.Remember(item.Object("fix"), "a.ts", 2)
		}
		comments.DropConflicting([]*jsv.Object{current, identical, finding(other.Object())})
		for _, item := range []*jsv.Object{current, identical} {
			got := changeObjects(item.Object("fix"))[0].Str("after")
			if (got == "C") != (name == "overlap") {
				t.Errorf("%s: unexpected comment handling %q", name, got)
			}
		}
	}
}
