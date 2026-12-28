package requestsql

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestEndOfWithClauseIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { endOfWithClause("with " + jsretest.Hostile("a as (b), ")) })
}
