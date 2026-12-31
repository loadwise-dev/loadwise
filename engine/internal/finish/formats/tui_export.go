package formats

import "github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"

// What the terminal browser (internal/tui) shares with the report formats.

// FindingLevel is findingLevel of formats/finding-location.ts: "error", "warning" or "note".
func FindingLevel(pillar string, finding *jsv.Object) string {
	return (&renderer{tables: loadTables()}).findingLevel(pillar, finding)
}

// FormatFixDiff is formatFixDiff of formats/fix-diff.ts.
func FormatFixDiff(fix *jsv.Object) string { return formatFixDiff(fix) }
