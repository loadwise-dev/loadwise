package requestnode

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestBindingUsesReleasesPendingIdentifiers(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"first.ts":  "export const options = {}; consume(options);",
		"second.ts": "export const other = {}; consume(other);",
	})
	first := project.File(t, "first.ts")
	second := project.File(t, "second.ts")
	tables := newTestBindingTables()
	usesByPosition(tables, first, "missing", project.Checker)
	usesByPosition(tables, second, "other", project.Checker)
	usesByPosition(tables, first, "missing", project.Checker)
	if len(tables.pending) != 2 || len(tables.identifierNames) != 0 {
		t.Fatal("cached misses and other files must not trigger indexing")
	}
	found := usesByPosition(tables, first, "options", project.Checker)
	if len(found) != 1 || len(tables.pending) != 1 || len(tables.pending[second]) == 0 {
		t.Fatal("only the indexed file should release its identifier list")
	}
}
