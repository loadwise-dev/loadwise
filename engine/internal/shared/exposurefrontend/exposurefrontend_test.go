package exposurefrontend

import "testing"

func TestIsSensitiveKey(t *testing.T) {
	cases := map[string]bool{
		"authToken":     true,
		"auth_token":    true,
		"apiKey":        true,
		"api_key":       true,
		"privateKey":    true,
		"csrfToken":     false,
		"pageToken":     false,
		"themeSetting":  false,
		"tokenizer":     false,
		"jwt":           true,
		"user-password": true,
		"Credentials":   true,
		"":              false,
	}
	for key, want := range cases {
		if got := isSensitiveKey(key); got != want {
			t.Errorf("isSensitiveKey(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestURLControlledPathsOrderAndCount(t *testing.T) {
	if len(urlControlledPaths) != 21 {
		t.Fatalf("got %d paths", len(urlControlledPaths))
	}
	if urlControlledPaths[0] != "location.search" || urlControlledPaths[16] != "document.URL" || urlControlledPaths[20] != "window.name" {
		t.Errorf("unexpected order: %v", urlControlledPaths)
	}
}

func TestMarkupPatterns(t *testing.T) {
	for _, text := range []string{"&lt;", "&LT;", "&#60;", "&#x3c;", "&#0060;", `\u003c`, `\u003C`} {
		if !markupEscapingReplacement.Test(text) {
			t.Errorf("replacement %q should match", text)
		}
	}
	for _, text := range []string{"&amp;", "lt", "&lt"} {
		if markupEscapingReplacement.Test(text) {
			t.Errorf("replacement %q should not match", text)
		}
	}
	for _, text := range []string{"/</g", "/[<]/g", "/</gi", "/</dgu"} {
		if !markupOpenerPattern.Test(text) {
			t.Errorf("pattern %q should match", text)
		}
	}
	for _, text := range []string{"/</", "/>/g", "/<a/g"} {
		if markupOpenerPattern.Test(text) {
			t.Errorf("pattern %q should not match", text)
		}
	}
}
