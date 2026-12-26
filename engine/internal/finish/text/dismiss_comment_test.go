package text

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
)

func TestChangedLinesSuggestACommentThatWorksThere(t *testing.T) {
	places := map[string]reviewcomment.Place{"src/children.tsx": reviewcomment.Children, "src/page.vue": reviewcomment.Markup}
	placeOf := func(finding *jsv.Object) reviewcomment.Place { return places[finding.Str("file")] }
	for file, want := range map[string]string{
		"src/children.tsx":  "  dismiss: {/* loadwise-reviewed sample-rule -- <reason> */}\n",
		"src/page.vue":      "  dismiss: <!-- loadwise-reviewed sample-rule -- <reason> -->\n",
		"src/statement.tsx": "  dismiss: // loadwise-reviewed sample-rule -- <reason>\n",
	} {
		report := func() *jsv.Object {
			finding := jsv.NewObject(jsv.Member{Key: "file", Value: file}, jsv.Member{Key: "line", Value: 3.0},
				jsv.Member{Key: "ruleId", Value: "sample-rule"}, jsv.Member{Key: "id", Value: "a1"})
			return jsv.NewObject(jsv.Member{Key: "findings", Value: []any{finding}})
		}
		options := SourceOptions{Format: "text", ChangedLines: true, ReviewPlace: placeOf}
		source, signals := SourcePillarOutput(report(), options)
		security, _ := SecurityOutput(report(), options)
		maint, _ := MaintOutput(report(), MaintOptions{Format: "text", ChangedLines: true, ReviewPlace: placeOf})
		outputs := []string{source, security}
		if places[file] != reviewcomment.Markup { // The maintainability checks do not read templates.
			outputs = append(outputs, maint)
		}
		for _, output := range outputs {
			if !strings.Contains(output, want) {
				t.Errorf("%s: want %q in\n%s", file, want, output)
			}
		}
		if (len(signals.ReviewPlaces) == 1) != (places[file] != reviewcomment.Statement) {
			t.Errorf("%s: signals %+v", file, signals)
		}
	}
}
