package reviewcomment

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func parse(text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/card.tsx", Path: "/card.tsx"}, text, core.ScriptKindTSX)
}

// dismissedLines lists each directive as `rule@line: the lines it covers (reason)`.
func dismissedLines(source *ast.SourceFile) string {
	var found []string
	for _, comment := range Directives(source) {
		var lines []int
		for line := range len(source.ECMALineMap()) + 1 {
			if comment.Dismisses(line) {
				lines = append(lines, line)
			}
		}
		found = append(found, fmt.Sprintf("%s@%d: %v (%s)", comment.RuleID, comment.Line, lines, comment.Reason))
	}
	return strings.Join(found, "; ")
}

func TestDirectives(t *testing.T) {
	const review = "loadwise-reviewed ab-c -- why"
	children := func(text string) string { return "const card = <div>\n" + text + "\n<img /></div>" }
	for _, test := range []struct{ name, text, want string }{
		{"statement", "// " + review + "\nwork()", "ab-c@1: [2] (why)"},
		{"after code", "work() // " + review + "\nwork()", ""},
		{"block above a statement", "/* " + review + " */\nwork()", ""},
		{"line inside a block", "/*\n// " + review + "\n*/\nwork()", ""},
		{"template literal", "const text = `\n// " + review + "\n`", ""},
		{"string", "const text = '// " + review + "'", ""},
		{"in parentheses", "const card = (\n  // " + review + "\n  <img />\n)", "ab-c@2: [3] (why)"},
		{"container", children("  {/* " + review + " */}"), "ab-c@2: [3] (why)"},
		{"container with CRLF", strings.ReplaceAll(children("  {/* "+review+" */}"), "\n", "\r\n"), "ab-c@2: [3] (why)"},
		{"container in a fragment", "const card = <>\n{/* " + review + " */}\n<img /></>", "ab-c@2: [3] (why)"},
		{"spread container", children("{\n  /**\n   * loadwise-reviewed ab-c --\n   * why * not\n   */\n}"), "ab-c@4: [8] (why * not)"},
		{"line comment in a container", children("{\n  // " + review + "\n}"), "ab-c@3: [5] (why)"},
		{"container beside an element", children("{/* " + review + " */} <img />"), "ab-c@2: [] (why)"},
		{"container without a reason", children("{/* loadwise-reviewed ab-c */}"), ""},
		{"line in text", children("// " + review), ""},
		{"block in text", children("/* " + review + " */"), ""},
		{"line in the tag", "const card = <img\n  // " + review + "\n  src='a'\n/>", "ab-c@2: [1 3] (why)"},
		{"end of the tag's first line", "const card = <img // " + review + "\n  src='a'\n/>", "ab-c@1: [1] (why)"},
		{"after the last attribute", "const card = <div\n  id='a'\n  /* " + review + " */\n></div>", "ab-c@3: [1 4] (why)"},
		{"before a spread", "const card = <img\n  // " + review + "\n  {...rest}\n/>", "ab-c@2: [1 3] (why)"},
		{"in an attribute's code", "const card = <img\n  onLoad={() => {\n    // " + review + "\n    work()\n  }}\n/>", "ab-c@3: [4] (why)"},
		{"address in text", children("<a>https:// " + review + "</a>"), ""},
		{"line in a commented-out block", children("{/* // " + review + " */}"), ""},
		{"string in a container", children("{'/* " + review + " */'}"), ""},
		{"template literal in a container", children("{`\n// " + review + "\n`}"), ""},
		{"nested element", children("<p>\n{/* " + review + " */}\n</p>\n<img />"), "ab-c@3: [4] (why)"},
		{"tag inside an attribute", "const card = <Card\n  icon={<img\n    // " + review + "\n    src='a' />}\n/>", "ab-c@3: [2 4] (why)"},
		{"between type arguments", "const card = <Card<\n  // " + review + "\n  string\n>/>", "ab-c@2: [1 3] (why)"},
		{"line comment with CRLF", "// " + review + "\r\nwork()\r\n", "ab-c@1: [2] (why)"},
		{"empty attribute value", "const card = <img alt={\n/* " + review + " */\n} />", ""},
	} {
		if got := dismissedLines(parse(test.text)); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}

func TestGenericsInTypeScript(t *testing.T) {
	const text = "const pick = <\n  // loadwise-reviewed ab-c -- why\n  T\n>(value: T) => value"
	options := ast.SourceFileParseOptions{FileName: "/pick.ts", Path: "/pick.ts"}
	source := parser.ParseSourceFile(options, text, core.ScriptKindTS)
	if got := dismissedLines(source); got != "ab-c@2: [3] (why)" || BetweenChildren(source, 3) {
		t.Errorf("generics read as JSX: %q", got)
	}
}

func TestInKeepsMalformedCommentsAndText(t *testing.T) {
	comments := In(parse("const card = <div>\n{/* loadwise-reviewed ab-c */}\n// loadwise-reviewed ab-c -- why\n</div>"))
	if len(comments) != 2 || comments[0].Place != Children || comments[0].Words != "loadwise-reviewed ab-c" ||
		comments[1].Place != Text || comments[1].RuleID != "" || comments[1].Dismisses(4) {
		t.Errorf("comments %+v", comments)
	}
}

func TestInMarkup(t *testing.T) {
	comments := InMarkup("<p>loadwise-reviewed ab-c</p>\n<!-- loadwise-reviewed ab-c -- why -->\n<!--\n  loadwise-reviewed ab-c -- two lines -->\n<!-- loadwise-reviewed ab-c -->")
	if len(comments) != 3 || comments[0].RuleID != "ab-c" || comments[0].Reason != "why" || comments[0].Line != 2 ||
		comments[1].RuleID != "" || comments[1].Line != 4 || comments[2].RuleID != "" || comments[2].Line != 5 {
		t.Errorf("comments %+v", comments)
	}
}

func TestBetweenChildren(t *testing.T) {
	source := parse("const card = (\n<div>\n<img />\n  {rows.map((row) =>\n    <img />)}\n  text\n  <img\n    src='a'\n  />\n</div>\n)")
	for line, want := range map[int]bool{0: false, 1: false, 2: false, 3: true, 4: true, 5: false, 6: true, 7: true, 8: false, 9: false, 10: true, 11: false, 99: false} {
		if got := BetweenChildren(source, line); got != want {
			t.Errorf("line %d: %v, want %v", line, got, want)
		}
	}
}
