package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestReadAttributesIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { readAttributes(jsretest.Hostile("@a ")) })
}
