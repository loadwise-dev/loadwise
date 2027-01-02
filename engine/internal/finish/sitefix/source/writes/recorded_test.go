package writes

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestRecordedFixes(t *testing.T) {
	registry := func(string) sitefix.Registry { return Builders() }
	calls := sourcetest.Recorded(t, filepath.Join("testdata", "recorded"))
	// The historical comment assumed a particular query plan. Only its
	// wording changed. Keep the generated queries and review flags exact.
	const oldComment = "The counts are read only for the rows\n  // on the page, not computed over the whole related table."
	const newComment = "Restrict the relation counts to\n  // parent IDs on this page."
	for _, call := range calls {
		for _, finding := range call.After {
			if finding.Str("ruleId") != "prisma-relation-count-in-list" {
				continue
			}
			changes, _ := finding.Object("fix").Array("changes")
			first := changes[0].(*jsv.Object)
			first.Set("after", strings.Replace(first.Str("after"), oldComment, newComment, 1))
		}
	}
	sourcetest.Run(t, calls, registry).Report(t)
}

func TestCorpusFixes(t *testing.T) {
	calls := sourcetest.Corpus(t)
	if calls == nil {
		t.Skip("set LOADWISE_FINISH_GOLDEN to the recordings folder")
	}
	sourcetest.Run(t, calls, func(string) sitefix.Registry { return Builders() }).Report(t)
}
