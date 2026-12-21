package fixkit

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestNameTaken(t *testing.T) {
	for _, test := range []struct {
		text, name string
		taken      bool
	}{
		{"const rows = 1;", "rows", true},
		{"const rowsById = 1;", "rows", false},
		{"const text = 'rows'; // rows", "rows", false},
		{`const r\u006fws = 1;`, "rows", true},
		{`const other = '\u006f';`, "rows", false},
	} {
		if taken := NameTaken(sitefix.Parse("/a.ts", test.text, core.ScriptKindTS), test.name); taken != test.taken {
			t.Errorf("%s: %s taken = %v, want %v", test.text, test.name, taken, test.taken)
		}
	}
}
