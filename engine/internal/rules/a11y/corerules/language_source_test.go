package corerules

import "testing"

func TestWithoutComments(t *testing.T) {
	for in, want := range map[string]string{
		"a /* b */ c": "a   c", "x = 'https://a.b' // hi\ny": "x = 'https://a.b'  \ny", "accept=\"image/*\" b /* c */ d": "accept=\"image/*\" b   d",
		"/**/a": " a", "// x": " ", "a /* open": "a  ", "a//b": "a//b", "/": "/", "": "", "a /*/ b */ c": "a   c", "// a\n// b\nc": " \n \nc", "{/* a */}": "{ }",
	} {
		if got := withoutComments(in); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
}
