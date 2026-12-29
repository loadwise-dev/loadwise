package jskit

import (
	"encoding/json"
	"testing"
)

func TestJSONStringifyOutOfRangeNumber(t *testing.T) {
	for _, tc := range []struct {
		input json.Number
		want  string
	}{
		{json.Number("1e400"), "null"},
		{json.Number("-1e400"), "null"},
		{json.Number("1e-400"), "0"},
	} {
		if got := JSONStringify(tc.input); got != tc.want {
			t.Errorf("JSONStringify(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
