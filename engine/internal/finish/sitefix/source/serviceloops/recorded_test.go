package serviceloops

import (
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestRecordedFixes(t *testing.T) {
	registry := func(string) sitefix.Registry { return Builders() }
	sourcetest.Run(t, sourcetest.Recorded(t, filepath.Join("testdata", "recorded")), registry).Report(t)
}

// The cases of testdata/cases/cases.mjs, recorded by queryloops/testdata/record-cases.mjs.
func TestRecordedCases(t *testing.T) {
	registry := func(string) sitefix.Registry { return Builders() }
	sourcetest.Run(t, sourcetest.Recorded(t, filepath.Join("testdata", "cases")), registry).Report(t)
}

func TestCorpusFixes(t *testing.T) {
	calls := sourcetest.Corpus(t)
	if calls == nil {
		t.Skip("set LOADWISE_FINISH_GOLDEN to the recordings folder")
	}
	sourcetest.Run(t, calls, func(string) sitefix.Registry { return Builders() }).Report(t)
}
