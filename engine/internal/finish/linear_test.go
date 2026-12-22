package finish

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestLineHashIsReused(t *testing.T) {
	lines := newLineReader(nil, map[string][]string{"a": {jsretest.Hostile("x")}})
	jsretest.FinishesSoon(t, func() {
		for range 100000 {
			lines.hash("rule", "a", "a", 0)
		}
	})
}
