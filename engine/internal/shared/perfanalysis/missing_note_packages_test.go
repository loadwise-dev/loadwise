package perfanalysis

import (
	"strings"
	"testing"
)

// The note says how the checks of a package that is not installed still run: from model definitions, from client
// construction, or (mysql2) only the source checks.
func TestMissingPackageNotesNameWhatStillRuns(t *testing.T) {
	for _, format := range []func(string) string{formatMissingPackagesNote, formatUninstalledDependencyNote} {
		for packageName, phrases := range map[string][]string{
			"sequelize":   {"reduced precision from model definitions in the source"},
			"drizzle-orm": {"reduced precision from model definitions in the source"},
			"ioredis":     {"reduced precision from client construction in the source"},
			"redis":       {"reduced precision from client construction in the source"},
			"kysely":      {"reduced precision from client construction in the source"},
			"mysql2":      {"type-based checks need `npm install` and were skipped", "source checks still run"},
		} {
			note := format(packageName)
			for _, phrase := range phrases {
				if !strings.Contains(note, phrase) {
					t.Errorf("%s: %q does not say %q", packageName, note, phrase)
				}
			}
		}
	}
}
