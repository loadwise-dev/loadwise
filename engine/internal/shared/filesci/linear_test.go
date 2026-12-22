package filesci

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestWithoutStringsIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { withoutStrings(jsretest.Hostile("'\\")) })
}

func TestParseJsonValueOnOneLineIsLinear(t *testing.T) {
	text := `["é",` + strings.Repeat(`"x",`, 200000) + `"last"]`
	var items []*JsonValue
	jsretest.FinishesSoon(t, func() { items = ItemsOf(ParseJsonValue("/a.json", text)) })
	if last := items[len(items)-1]; last.Line != 1 || last.Column != 800006 {
		t.Fatalf("last string at %d:%d", last.Line, last.Column)
	}
}
