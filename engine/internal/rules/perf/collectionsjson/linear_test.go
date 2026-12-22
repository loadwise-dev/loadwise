package collectionsjson

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestSQLFromTableIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { sqlFromTable(jsretest.Hostile("from , é ")) })
}
