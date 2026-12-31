package migrations

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestSQLReadersAreLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { isOnlineIndex(jsretest.Hostile("[ ")) })
	for _, script := range []string{
		"DROP TABLE " + jsretest.Hostile("a, "), "ALTER TABLE t DROP COLUMN " + jsretest.Hostile("é, "),
		"SELECT a " + jsretest.Hostile("INTO b "), jsretest.Hostile("ALTER TABLE t DROP "),
		"DROP TABLE " + jsretest.Hostile("[ "), "EXEC sp_rename '" + jsretest.Hostile("''"),
	} {
		jsretest.FinishesSoon(t, func() {
			if _, err := extractSQLText(script, "sqlserver", "a.sql"); err != nil {
				t.Error(err)
			}
		})
	}
	jsretest.FinishesSoon(t, func() {
		text := jsretest.Hostile("a b ")
		source, input := newSourceText(text), jsre.NewInput(text)
		for from := 0; from < 20000; from += 4 {
			findName(source, input, "a", from)
		}
	})
}
