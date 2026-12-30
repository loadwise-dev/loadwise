package jskit

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestJSONStringifyRejectsIncompleteMarshalerOutput(t *testing.T) {
	for _, source := range []string{"[", "[1", "{", `{"x":1`, `{"x":1,]`, `{"x":[1}`} {
		t.Run(source, func(t *testing.T) {
			defer func() {
				message, ok := recover().(string)
				if !ok || !strings.HasPrefix(message, "jskit: invalid MarshalJSON output:") {
					t.Fatalf("expected invalid JSON panic, got %q", message)
				}
			}()
			JSONStringify(orderedMarshaler(source))
		})
	}
}

func TestJSONStringifyIntegerWidths(t *testing.T) {
	values := []any{int8(-1), int16(-2), int32(-3), int64(-1 << 63), uint(1), uint8(2), uint16(3), uint32(4), ^uint64(0)}
	if got := JSONStringify(values); got != "[-1,-2,-3,-9223372036854775808,1,2,3,4,18446744073709551615]" {
		t.Errorf("integers = %s", got)
	}
}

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
