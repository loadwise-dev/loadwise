package formats

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestIncompleteReasonOfAReportThatLeftOutScripts(t *testing.T) {
	r := &renderer{tables: &formatTables{IncompleteReasonText: map[string]string{"no-source-config": "no config was found"}}}
	coverage := jsv.NewObject(jsv.Member{Key: "status", Value: "incomplete"}, jsv.Member{Key: "reason", Value: "no-source-config"})
	for want, report := range map[string]*jsv.Object{
		"Checker report unavailable: no config was found.":                           nil,
		"Some JavaScript or TypeScript files were not checked: no config was found.": jsv.NewObject(),
	} {
		if got := r.incompleteReason(Entry{Report: report, Coverage: coverage}); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
