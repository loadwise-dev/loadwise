package tsconfig

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSyntaxError(t *testing.T) {
	cases := map[string]string{
		"{\n": "'}' expected.",
		`{ "compilerOptions": { "strict": true, }, "include": ["src" `: "']' expected.",
		`{ "compilerOptions": { "strict": tr`:                          "'}' expected.",
		"// a\n{ /* b */ \"include\": [\"src\",], }":                   "",
		"{ unfinished": "'}' expected.",
		`{ "files"`:    "':' expected.",
		"":             "",
		// A bracket of the wrong kind once kept the parser reading the same token forever.
		`[}`:                              "Expression or comma expected.",
		`[1}]`:                            "',' expected.",
		`{ "files": [}`:                   "Expression or comma expected.",
		`{ "files": ["a" }`:               "',' expected.",
		`{ "references": [{ "path": 1] }`: "',' expected.",
		`{ "include": ["a"]] }`:           "',' expected.",
	}
	for text, want := range cases {
		if got := SyntaxError("tsconfig.json", text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// Millions of nested brackets once overflowed the stack and ended the process.
func TestDeeplyNestedConfigIsReported(t *testing.T) {
	for _, opener := range []string{"[", `{"a":`} {
		text := strings.Repeat(opener, 3_000_000)
		if got := SyntaxError("tsconfig.json", text); got != "The configuration is nested too deeply." {
			t.Errorf("%q: %q", opener, got)
		}
	}
}

func TestUnreadableConfigNamesTheNativePath(t *testing.T) {
	want := filepath.FromSlash("/repo/base.json")
	got := UnreadableConfig("/repo/base.json")
	if got.File != want || got.Reason() != "Invalid compiler configuration "+want+": Cannot read file '"+want+"'." {
		t.Errorf("%+v", got)
	}
}

func TestLostBasePreservesDiagnosticText(t *testing.T) {
	const config = "/repo/tsconfig.json"
	for _, message := range []string{"Cannot read file.", "Cannot read file ''.", "Cannot read file '/repo/owner's/base.json'."} {
		diagnostic := Diagnostic{Code: diagnosticCannotReadFile.code, Text: message, lostBaseOf: config}
		broken, lost := diagnostic.lostContent()
		if !lost || broken.File != filepath.FromSlash(config) || broken.Message != filepath.FromSlash(message) {
			t.Errorf("lostContent(%q) = %+v, %v", message, broken, lost)
		}
	}
}
