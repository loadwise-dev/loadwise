package filesci

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestWithoutStringsIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { withoutStrings(jsretest.Hostile("'\\")) })
}
