package frontendseo

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestUnclosedTomlArrayIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { parseSimpleToml("a = " + jsretest.Hostile("[\n")) })
}

func TestDeeplyNestedTomlArrayIsSkipped(t *testing.T) {
	jsretest.FinishesSoon(t, func() {
		parseSimpleToml("a = " + strings.Repeat("[", 500_000) + strings.Repeat("]", 500_000))
	})
}
