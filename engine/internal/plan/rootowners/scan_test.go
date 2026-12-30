package rootowners

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestLineContentsSkipsRepeatedWhitespacePrefixes(t *testing.T) {
	const blankLines = 4096
	const statement = "export {}"
	for _, separator := range []string{"\r", "\u2028", "\u2029"} {
		prefix := strings.Repeat(separator+" ", blankLines)
		text := prefix + "const value = 1\n" + prefix + statement
		var visited int
		found := lineContents(text, func(index int) bool {
			visited++
			return strings.HasPrefix(text[index:], statement)
		})
		if !found || visited != 2 {
			t.Errorf("separator %q found export = %v after %d visits, want true after 2", separator, found, visited)
		}
	}
}

// TestScannersMatchNode checks the scanners against the verdicts Node gave for the root-owners.ts patterns on texts
// built from the phrases those patterns look for, with every kind of JavaScript whitespace and line terminator.
func TestScannersMatchNode(t *testing.T) {
	data, err := os.ReadFile("testdata/scan-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text     string   `json:"text"`
		Globals  bool     `json:"globals"`
		Module   bool     `json:"module"`
		CommonJs bool     `json:"commonJs"`
		Imports  []string `json:"imports"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := declaresGlobals(c.Text); got != c.Globals {
			t.Errorf("declaresGlobals(%q) = %v, Node %v", c.Text, got, c.Globals)
		}
		if got := hasModuleSyntax(c.Text); got != c.Module {
			t.Errorf("hasModuleSyntax(%q) = %v, Node %v", c.Text, got, c.Module)
		}
		if got := hasCommonJsSyntax(c.Text); got != c.CommonJs {
			t.Errorf("hasCommonJsSyntax(%q) = %v, Node %v", c.Text, got, c.CommonJs)
		}
		if got := importedModules(c.Text); !slices.Equal(got, c.Imports) {
			t.Errorf("importedModules(%q) = %q, Node %q", c.Text, got, c.Imports)
		}
	}
}
