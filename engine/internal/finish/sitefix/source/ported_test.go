package source

import (
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

// TestPortedFixTests replays testdata/ported: every project and finding the TypeScript fix tests gave the builders,
// with the fixes the TypeScript attachSiteFixes attached to them. It runs every builder at once, as a scan does.
func TestPortedFixTests(t *testing.T) {
	registry := func(cwd string) sitefix.Registry { return BuildersWith(diskOptions(cwd)) }
	sourcetest.Run(t, sourcetest.Recorded(t, filepath.Join("testdata", "ported")), registry).Report(t)
}
