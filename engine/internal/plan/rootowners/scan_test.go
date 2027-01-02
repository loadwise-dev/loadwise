package rootowners

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestBareImportsKeepDotPrefixedAliasesAndSkipRelativePaths(t *testing.T) {
	const text = `import './local'
import '../sibling'
import '.'
import '..'
import '/absolute'
import '.generated/api'
import(/* webpackChunkName: "service" */ '@svc/runtime')
import(// lazy
  '@svc/lazy')
import(/* unfinished '@svc/ignored')`
	reader := newSources(func(string) (string, bool) { return text, true })
	want := []string{".generated/api", "@svc/runtime", "@svc/lazy"}
	if got := reader.bareImports("shared.ts"); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestImportTextDoesNotHideLaterSpecifiers(t *testing.T) {
	for _, text := range []string{
		`const hint = "import /*"; import svc from "@svc/runtime";`,
		`const hint = "import(/*"; import svc from "@svc/runtime";`,
		`const hint = "import(/*"; import svc from "@svc/runtime"; /* later */`,
		`const hint = "require(//"; import svc from "@svc/runtime";`,
		`const hint = "import(//"; import(/* lazy */ '@svc/runtime');`,
		`const hint = "import(/*"; require(/* lazy */ '@svc/runtime');`,
		"const hint = 'require(/*'; import(// lazy\n'@svc/runtime');",
		"import(/* first */ // lazy\n /* second */ '@svc/runtime')",
		"import(/* lazy */require(/* nested */ '@svc/runtime'))",
		"import\u200b'ignored'; import(/* hint */\u200b'ignored'); import '@svc/runtime'",
		`import(/* hint */ variable); import(/* one */ /* two */ '@svc/runtime')`,
	} {
		if got := importedModules(text); !slices.Equal(got, []string{"@svc/runtime"}) {
			t.Errorf("importedModules(%q) = %q", text, got)
		}
	}
}

func TestRepeatedUnclosedHintsSearchTheTailOnce(t *testing.T) {
	const prefix = "import(/*"
	const repetitions = 4096
	text := strings.Repeat(prefix, repetitions) + `import svc from "@svc/runtime";`
	if got := importedModules(text); !slices.Equal(got, []string{"@svc/runtime"}) {
		t.Errorf("later import was lost: %q", got)
	}
}

func TestLoaderTextInsideHintsDoesNotClaimAnotherLiteral(t *testing.T) {
	for _, text := range []string{
		"import(/* require(// */ 'actual');\n'unrelated';",
		"import(/* require(//\n 'fake' */ 'actual');",
		"require(/* import('fake') */ // require('also-fake')\n 'actual');",
		"require(// import(/*\n 'actual'); /* later */ 'unrelated';",
	} {
		if got := importedModules(text); !slices.Equal(got, []string{"actual"}) {
			t.Errorf("importedModules(%q) = %q", text, got)
		}
	}
	const nextCall = "import(/* require(// */ 'actual'); require(// lazy\n 'later');"
	if got := importedModules(nextCall); !slices.Equal(got, []string{"actual", "later"}) {
		t.Errorf("later hint was lost: %q", got)
	}
}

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
