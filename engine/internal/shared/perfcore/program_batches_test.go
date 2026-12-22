package perfcore

import "testing"

// The header pattern is only run on texts this filter passes.
func TestContainsFoldASCIIFindsEveryCaseAndPosition(t *testing.T) {
	const header = "x-content-type-options"
	for text, want := range map[string]bool{
		header:                                   true,
		"res.set('X-Content-Type-Options', 'n')": true,
		"-x-x-content-type-options":              true,
		"a - b; X-CONTENT-TYPE-OPTIONS":          true,
		"x-content-type-option":                  false,
		"content-type-options":                   false,
		"x_content_type_options":                 false,
		"x-content-type-option\u017f":            false,
		"-":                                      false,
		"":                                       false,
	} {
		if got := containsFoldASCII(text, header); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}
