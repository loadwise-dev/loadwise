package jskit

import "testing"

func TestToNumberPrefixes(t *testing.T) {
	for _, text := range []string{"0b10", "0B10", "0o2", "0O2", "0x2", "0X2", "002", "0.2e1"} {
		if value, ok := ToNumber(text); !ok || value != 2 {
			t.Errorf("ToNumber(%q) = %v,%t", text, value, ok)
		}
	}
	for _, text := range []string{"0b2", "0O8", "0xg", "0p2"} {
		if _, ok := ToNumber(text); ok {
			t.Errorf("accepted %q", text)
		}
	}
}

func BenchmarkToNumberPrefix(b *testing.B) {
	for b.Loop() {
		ToNumber("0.125")
	}
}
