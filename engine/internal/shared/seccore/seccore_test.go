package seccore

import (
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
)

func TestHasTopLevelAlternation(t *testing.T) {
	cases := map[string]bool{
		`^a|b$`:     true,
		`^(a|b)$`:   false,
		`^[|]$`:     false,
		`^\|$`:      false,
		`^[a-z]+$`:  false,
		`^(a)|(b)$`: true,
	}
	for source, expected := range cases {
		if actual := hasTopLevelAlternation(source); actual != expected {
			t.Errorf("hasTopLevelAlternation(%q) = %v, want %v", source, actual, expected)
		}
	}
}

func TestHasOpenRange(t *testing.T) {
	cases := []struct {
		source    string
		forbidden []string
		expected  bool
	}{
		{`^[A-Z]+$`, openCharacters, false},
		{`^[a-z_]+$`, sqlCharacters, false},
		{`^[ -~]+$`, openCharacters, true},
		{`^[!-~]+$`, openCharacters, true},
		{`^[.]$`, openCharacters, true},
		{`^[\d]+$`, openCharacters, false},
		{`^[a\-z]+$`, openCharacters, false},
		{`^[a\-z]+$`, sqlCharacters, true},
		{`^[a-]$`, openCharacters, false},
		{`^[a-]$`, sqlCharacters, true},
		{`^[+--]$`, sqlCharacters, true},
		{`^\[ab]$`, openCharacters, false},
		{"^[a-z\u00e9]+$", openCharacters, false},
	}
	for _, testCase := range cases {
		if actual := hasOpenRange(testCase.source, testCase.forbidden); actual != testCase.expected {
			t.Errorf("hasOpenRange(%q) = %v, want %v", testCase.source, actual, testCase.expected)
		}
	}
}

func TestSpansOpenCharacter(t *testing.T) {
	if !spansOpenCharacter('!', '~', openCharacters) {
		t.Error("[!-~] covers the dot")
	}
	if spansOpenCharacter('a', 'z', sqlCharacters) {
		t.Error("[a-z] covers no SQL character")
	}
	if spansOpenCharacter('0', '9', sqlCharacters) {
		t.Error("[0-9] covers no SQL character")
	}
}

func TestResolveFile(t *testing.T) {
	cases := [][3]string{
		{"C:/project", "src/a.ts", "C:/project/src/a.ts"},
		{"C:\\project\\", "src\\a.ts", "C:/project/src/a.ts"},
		{"/work", "/other/../x/y.ts", "/x/y.ts"},
		{"/work", "./a.ts", "/work/a.ts"},
		{"C:/project", "D:\\other\\b.ts", "D:/other/b.ts"},
	}
	for _, testCase := range cases {
		if actual := resolveFile(testCase[0], testCase[1]); actual != testCase[2] {
			t.Errorf("resolveFile(%q, %q) = %q, want %q", testCase[0], testCase[1], actual, testCase[2])
		}
	}
}

func TestPatterns(t *testing.T) {
	if !sampleSourcePattern.Test("src/Mocks/user.ts") || !sampleSourcePattern.Test("examples\\a.ts") || sampleSourcePattern.Test("src/examplesx/a.ts") {
		t.Error("sampleSourcePattern")
	}
	if !storySourcePattern.Test("a.Stories.tsx") || storySourcePattern.Test("a.stories.d.ts") {
		t.Error("storySourcePattern")
	}
	if got := ambiguousTestDirectory.Replace("packages/spec/cypress/a", func(match *jsre.Match) string { return "" }); got != "packages/a" {
		t.Errorf("ambiguousTestDirectory = %q", got)
	}
	if !nonProductionNames.Test("isDev") || nonProductionNames.Test("isDevelopmentX") {
		t.Error("nonProductionNames")
	}
	if got := escapedPunctuation.Replace(`^a\.b\-c$`, func(match *jsre.Match) string { return "" }); got != `^abc$` {
		t.Errorf("escapedPunctuation = %q", got)
	}
	if openAlphabet.Test("^[a-z]+$") || !openAlphabet.Test(`^\S+$`) || !openAlphabet.Test("^[^a]$") || !openAlphabet.Test("^a.b$") {
		t.Error("openAlphabet")
	}
}
