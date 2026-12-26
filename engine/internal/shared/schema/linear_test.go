package schema

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestMigrationReadingIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { migrationEvents(jsretest.Hostile("alter table a add "), "a.sql") })
	jsretest.FinishesSoon(t, func() {
		migrationEvents("knex.schema.table('a', (t) => { "+jsretest.Hostile("dropColumn( ")+" })", "a.ts")
	})
	jsretest.FinishesSoon(t, func() { readKey("lower(x) " + jsretest.Hostile("a ")) })
}
