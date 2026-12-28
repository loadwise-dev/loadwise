package sitefix

import (
	"math/rand"
	"strings"
	"testing"
)

// replaced is the edit that replaces the first occurrence of old in the file.
func replaced(t *testing.T, file *File, old string, replacement string) Edit {
	t.Helper()
	start := strings.Index(file.Text, old)
	if start < 0 {
		t.Fatalf("%q is not in %q", old, file.Text)
	}
	return Edit{Start: start, End: start + len(old), NewText: replacement}
}

func TestEditsOfWholeStatementsAreAnsweredWithoutParsingTheFile(t *testing.T) {
	text := "import { a } from \"./a\";\n\n" +
		"// first\nexport function one(): number {\n  return a(1);\n}\n\n" +
		"export function two(): number {\n  return a(2);\n}\n\n" +
		"export const three = () => a(3)\n\n" +
		"export function four(): number {\n  return a(4);\n}\n// the end\n"
	file := NewFile("a.ts", "/a.ts", text, nil)
	importEnd := strings.Index(text, "\n")
	cases := map[string][]Edit{
		"a removed function":            {replaced(t, file, "export function two(): number {\n  return a(2);\n}\n\n", "")},
		"a rewritten body":              {replaced(t, file, "return a(4);", "return shared(4);")},
		"an added import":               {{Start: importEnd, End: importEnd, NewText: "\nimport { shared } from \"./shared\";"}},
		"a statement after an open one": {replaced(t, file, "export function four(): number {\n  return a(4);\n}", "export const four = 4")},
		"a removal, a rewrite and an import": {
			replaced(t, file, "// first\nexport function one(): number {\n  return a(1);\n}\n\n", ""),
			replaced(t, file, "return a(2);", "return shared(2);"),
			{Start: importEnd, End: importEnd, NewText: "\nimport { shared } from \"./shared\";"},
		},
	}
	for name, edits := range cases {
		if !keepsWholeStatements(file, edits) {
			t.Errorf("%s: not answered", name)
		}
		if errors := ParseErrorCount(file.Absolute, file.ScriptKind, ApplyEdits(file.Text, edits)); errors != 0 {
			t.Errorf("%s: the edited file has %d syntax errors", name, errors)
		}
	}
}

func TestEditsThatCanReadDifferentlyInTheFileAreLeftToTheWholeParse(t *testing.T) {
	cases := []struct {
		name, file, text string
		old, replacement string
		// broken: the edited file has a syntax error, which the edited statements do not show on their own.
		broken bool
	}{
		{name: "the statement before runs on into a regular expression", file: "a.ts",
			text: "const a = b\nfoo();\n", old: "foo();", replacement: "/re/.test(x);", broken: true},
		{name: "the import before takes the edit as its attributes", file: "a.ts",
			text: "import x from \"m\"\nfoo();\n", old: "\nfoo();", replacement: " with (a) { }", broken: true},
		{name: "an overload takes the block as its body", file: "a.ts",
			text: "function f(): { a: 1 }\nfoo();\n", old: "\nfoo();", replacement: " { a }"},
		{name: "a line comment swallows the start of the next statement", file: "a.ts",
			text: "a(); b(\n1);\n", old: "a();", replacement: "c(); //", broken: true},
		{name: "an open statement runs on into the unchanged one", file: "a.ts",
			text: "a();\n(b)();\n", old: "a();", replacement: "c()"},
		{name: "a #! line after the start of the file", file: "a.ts",
			text: "a();\nb();\n", old: "\nb();", replacement: "#!x\nc();", broken: true},
		{name: "a name `await` in a file the edit turns into a module", file: "a.ts",
			text: "foo(await);\nbar();\n", old: "bar();", replacement: "export {};", broken: true},
		{name: "a name `await` added to a module", file: "a.ts",
			text: "foo();\nexport {};\n", old: "foo();", replacement: "foo(await);", broken: true},
		{name: "comments that come to open the file", file: "a.ts",
			text: "foo();\n/// <reference bad />\nbar();\n", old: "foo();", replacement: "", broken: true},
		{name: "an edit of the comments that end the file", file: "a.ts",
			text: "foo();\n// end\n", old: "// end", replacement: "// done"},
		{name: "a file with a syntax error", file: "a.ts",
			text: "foo(;\nbar();\n", old: "bar();", replacement: "baz();"},
		{name: "a JavaScript file with JSDoc", file: "a.js",
			text: "/** @type {number} */ const n = 1;\nbar();\n", old: "bar();", replacement: "baz();"},
		{name: "an edit introducing JSDoc", file: "a.jsx",
			text: "foo();\nbar();\n", old: "bar();", replacement: "/** @type {number} */ const n = 1;"},
		{name: "a declaration file", file: "a.d.ts",
			text: "declare const a: number;\ndeclare const b: number;\n", old: "declare const b: number;", replacement: "declare const c: number;"},
	}
	for _, testCase := range cases {
		file := NewFile(testCase.file, "/"+testCase.file, testCase.text, nil)
		edits := []Edit{replaced(t, file, testCase.old, testCase.replacement)}
		if keepsWholeStatements(file, edits) {
			t.Errorf("%s: answered without the whole parse", testCase.name)
		}
		before := len(file.Source.Diagnostics())
		after := ParseErrorCount(file.Absolute, file.ScriptKind, ApplyEdits(file.Text, edits))
		if testCase.broken != (after > before) {
			t.Errorf("%s: %d syntax errors before, %d after, want broken = %v", testCase.name, before, after, testCase.broken)
		}
		if ValidFix(file, edits) != (after <= before) {
			t.Errorf("%s: ValidFix disagrees with the whole parse", testCase.name)
		}
	}
}

// wholeStatements each parse on their own: closed by a semicolon or a brace, or left open.
var wholeStatements = []string{
	"const a = 1;", "let b = a", "var c", "x = y", "a", "foo();", "foo()", "f(a, b)",
	"function f() { return 1; }", "function g(): { a: 1 }", "function h(): void", "async function k() { await a; }",
	"class C { m() {} }", "abstract class D {}", "interface I { a: string }", "enum E { A }", "const enum F { B }",
	"namespace N { export const x = 1; }", "declare module \"q\"", "declare module \"r\" { }", "{ let q = 1; }", "{ a }",
	"type T = { a: 1 }", "type U = typeof a", "type V = A | B",
	"if (a) { }", "if (a) b;", "if (a) b", "try { } catch { }", "for (;;) { }", "for (;;);", "do a; while (b)", "while (a) b",
	"import { x } from \"m\";", "import z from \"m\"", "import \"m\"", "import w = require(\"m\")",
	"export const y = 2;", "export { a }", "export * from \"m\"", "export default a", "export default function () { }",
	"export {};", "export = a", "async", "declare", "abstract", "type", "let", "module", "namespace", "interface",
	"accessor", "using", "await z", "await (z)", "foo(await);", "for await (const v of w) { }", "import.meta", "import(\"m\")",
	"@dec class G {}", "\"use strict\"", "\"use strict\";", "debugger", ";", "/re/.test(a);", "const l = <T>(v: T) => v;",
	"/** @type {a} */ var d", "/// <reference path=\"m\" />", "/// <reference bad />", "#!shebang",
}

// statementParts continue the statement before them, start one they do not finish, or are no statement at all.
var statementParts = []string{
	"(1, 2)", "[0]", "`t`", ".foo", "+ 1", "- 1", "++", "/re/g", "<T>(x)", "<div />", "? 1 : 2", "=> 1", "= 1",
	"else { }", "else b;", "finally { }", "catch { }", "while (a)", "from \"m\"", "with { type: \"json\" }", "with (a) { }",
	"as const", "as any", "satisfies T", "extends B", "implements I", "is string", "| B", "& B", "in a", "of a", "instanceof A",
	"yield a", "@dec", "label:", "return", "break", ",", ":", ")", "}", "{", "(", "{ }",
	"// line comment", "/* block comment */", "/* open comment", "/// <amd-module />", "#private", "\uFEFF",
	"'open string", "`open template", "const j = <a>b</a>;", "const k = <T,>(v: T) => v", "</a>",
}

var pieceSeparators = []string{"\n", "\n", "\n\n", " ", "", "\r\n", "\t", "\n// note\n", " /* note */ ", " /* two\nlines */ ", " // note\n", "\u2028"}

// partShare is how many pieces in a hundred are parts instead of whole statements.
type partShare int

// piecesText joins count pieces and returns the offsets where a piece starts or ends.
func piecesText(random *rand.Rand, count int, parts partShare) (string, []int) {
	var text strings.Builder
	bounds := []int{0}
	for range count {
		if random.Intn(100) < int(parts) {
			text.WriteString(statementParts[random.Intn(len(statementParts))])
		} else {
			text.WriteString(wholeStatements[random.Intn(len(wholeStatements))])
			// Half of the statements are closed, so that the ones after them are free to be anything.
			if random.Intn(2) == 0 {
				text.WriteString(";")
			}
		}
		bounds = append(bounds, text.Len())
		text.WriteString(pieceSeparators[random.Intn(len(pieceSeparators))])
		bounds = append(bounds, text.Len())
	}
	return text.String(), bounds
}

// randomEdits are up to three edits that do not overlap. Half of the offsets are where a piece starts or ends, the
// others anywhere in the text.
func randomEdits(random *rand.Rand, text string, bounds []int) []Edit {
	offset := func(from int) int {
		if random.Intn(2) == 0 {
			if bound := bounds[random.Intn(len(bounds))]; bound >= from {
				return bound
			}
		}
		return from + random.Intn(len(text)-from+1)
	}
	var edits []Edit
	from := 0
	for range 1 + random.Intn(3) {
		if from > len(text) {
			break
		}
		start := offset(from)
		end := start
		if random.Intn(4) > 0 {
			end = offset(start)
		}
		newText, _ := piecesText(random, random.Intn(4), 25)
		edits = append(edits, Edit{Start: start, End: end, NewText: newText})
		from = end + 1
	}
	return edits
}

// An answer given without the whole parse has to be the answer of the whole parse, for edits that cut statements
// anywhere and put any text in their place.
func TestAnAnswerWithoutTheWholeParseIsTheAnswerOfTheWholeParse(t *testing.T) {
	const rounds = 8_000
	// Answers the edits must reach, so that a change which makes the check refuse everything fails here.
	const wantAnswers = 250
	if answers := answersWithoutTheWholeParse(t, 1, rounds); answers < wantAnswers {
		t.Fatalf("%d edits were answered without the whole parse, want at least %d", answers, wantAnswers)
	}
}

// answersWithoutTheWholeParse edits random files and fails when an edit answered as valid leaves a syntax error.
func answersWithoutTheWholeParse(t *testing.T, seed int64, rounds int) int {
	random := rand.New(rand.NewSource(seed))
	answers := 0
	for round := range rounds {
		name := []string{"a.ts", "a.tsx", "a.mts", "a.js", "a.jsx"}[round%5]
		text, bounds := piecesText(random, 1+random.Intn(8), 5)
		file := NewFile(name, "/"+name, text, nil)
		if len(file.Source.Diagnostics()) != 0 {
			continue
		}
		edits := randomEdits(random, text, bounds)
		if !keepsWholeStatements(file, edits) {
			continue
		}
		answers++
		edited := ApplyEdits(text, edits)
		if errors := ParseErrorCount(file.Absolute, file.ScriptKind, edited); errors != 0 {
			t.Fatalf("seed %d round %d: %s %q with %+v gives %q with %d syntax errors, and was answered as valid", seed, round, name, text, edits, edited, errors)
		}
	}
	return answers
}

func TestPlainJavaScriptWholeStatements(t *testing.T) {
	for _, name := range []string{"a.js", "a.jsx"} {
		file := NewFile(name, "/"+name, "foo();\nconst item = <p>old</p>;\n", nil)
		edits := []Edit{replaced(t, file, "old", "new")}
		if !keepsWholeStatements(file, edits) || ParseErrorCount(file.Absolute, file.ScriptKind, ApplyEdits(file.Text, edits)) != 0 {
			t.Errorf("expected valid local edit in %s", name)
		}
	}
}
