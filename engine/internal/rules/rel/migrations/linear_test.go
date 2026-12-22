package migrations

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestSQLReadersAreLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { isOnlineIndex(jsretest.Hostile("[ ")) })
	jsretest.FinishesSoon(t, func() {
		text := jsretest.Hostile("a b ")
		source, input := newSourceText(text), jsre.NewInput(text)
		for from := 0; from < 20000; from += 4 {
			findName(source, input, "a", from)
		}
	})
}
