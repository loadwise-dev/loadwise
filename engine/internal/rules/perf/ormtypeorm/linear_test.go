package ormtypeorm

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestSQLReadersAreLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { withoutInnerQueries(jsretest.Hostile("from (a) "), true) })
	jsretest.FinishesSoon(t, func() { extractCtes("with "+jsretest.Hostile("a as (b), "), SqlDialectPostgres) })
}
