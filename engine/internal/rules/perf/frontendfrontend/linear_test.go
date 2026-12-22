package frontendfrontend

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestQuotedTextIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() {
		quotedText.ReplaceClosable(jsretest.Hostile("'\\"), func(*jsre.Match) string { return "" }, quotedTextRules...)
	})
}
