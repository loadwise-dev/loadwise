package system

import "testing"

func TestStderrSafe(t *testing.T) {
	for text, want := range map[string]string{
		"Note: a.ts: skipped.\n":          "Note: a.ts: skipped.\n",
		"line\r\nnext\ttab":               "line\r\nnext\ttab",
		"a\x1b]0;x\x07\x00b\u009bc\u0085": "a\uFFFD]0;x\uFFFD\uFFFDb\uFFFDc\uFFFD",
		"raw \x9b byte":                   "raw \uFFFD byte",
		"Note: a\n::error::owned":         "Note: a\n\uFFFD::error::owned",
		" \t::add-mask::x":                "\uFFFD \t::add-mask::x",
		"Note: ##[error]owned":            "Note: ##\uFFFD[error]owned",
		"Note: std::string":               "Note: std::string",
	} {
		if got := StderrSafe(text); got != want {
			t.Errorf("StderrSafe(%q) = %q, want %q", text, got, want)
		}
	}
}
