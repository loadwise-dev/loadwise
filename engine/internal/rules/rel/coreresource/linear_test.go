package coreresource

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestSQLReadersAreLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { singleStatement(jsretest.Hostile("/*/ "), true) })
	jsretest.FinishesSoon(t, func() { singleStatement(jsretest.Hostile("'a' "), true) })
	jsretest.FinishesSoon(t, func() { normalizeStatement(jsretest.Hostile("/* ")) })
}
