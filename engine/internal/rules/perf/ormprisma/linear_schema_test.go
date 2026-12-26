package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestUnclosedSchemaBracketIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { logicalLines(jsretest.Hostile("[\n")) })
}
