package template

import "testing"

// A case of test/security/template-javascript-url.test.ts.
func TestSvelteLiteralURLTextDecodesWhatAffectsTheScheme(t *testing.T) {
	for text, want := range map[string]string{
		"https&colon;&sol;&sol;example.com": "https://example.com",
		"&Unknown;&Tab;&NewLine;":           "&Unknown;\t\n",
	} {
		if got := DecodeSvelteAttributePrefix(text); got != want {
			t.Errorf("DecodeSvelteAttributePrefix(%q) = %q, want %q", text, got, want)
		}
	}
}
