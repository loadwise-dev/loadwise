package source

import (
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestCollectionsRecordedFixes(t *testing.T) {
	registry := func(string) sitefix.Registry { return Builders() }
	sourcetest.Run(t, sourcetest.Recorded(t, filepath.Join("testdata", "recorded")), registry).Report(t)
}
