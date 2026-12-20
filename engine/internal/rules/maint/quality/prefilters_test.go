package quality

import "testing"

func TestHygienePrefiltersMatchExpressions(test *testing.T) {
	texts := []string{
		"", "export const label = '日本語'", "// only one", "fit('one')", "fdescribe('suite')",
		"describe.only()", "benefit", "readonly", "fdescribeMore", "éonly漢", "fIt",
		"@ts-ignore", "/* @ts-expect-error */", "// @ts-nocheck", "// @ts-check", "@TS-ignore",
		"value as unknown as T", "<any>value", "type X = any", "unknown_as", "anywhere",
		"as\n/* comment */ unknown", "as\u00a0any", "x as\u2028unknown", "<未知>foo",
		"Function", "Object", "function fn() {}", "NotAny", "myObject", "notFunction",
		"type Pair = { a: string } | {\t\r\n }", "{ /* comment */ }", "{\u0085}", "{\u180e}",
		"{\uFEFF}", "{\u2028\u2029}", "{\u2005\u00A0}", "{x} {} {y}", "x {", "a { { }",
		"onlyonly", "notfit fitMore", "fdescribeNext\nfit()", "readonly only", "fit", "onlyé",
		"anyany", "Company.any", "AnyObject ObjectResult", "ObjectObject {}", "notFunction Function",
		"asunknown", "as any_2", "has_unknown <any>", "as\u0300 unknown", "as unknown🐚", "🐚only🐚",
		"ãany", "any界", "Object𐐀", "𐐀fit", "as any界 any", "fdescribe\u200D", "typeof {🍪}  {\v}",
	}
	for _, text := range texts {
		if hasFocusedTestHint(text) != focusedTestHint.Test(text) {
			test.Errorf("focused test hint differs for %q", text)
		}
		if hasWatchedDirective(text) != watchedDirective.Test(text) {
			test.Errorf("suppression hint differs for %q", text)
		}
		if hasDoubleAssertionHint(text) != (doubleAssertionOpening.Test(text) && doubleAssertionTypeName.Test(text)) {
			test.Errorf("double assertion hint differs for %q", text)
		}
		if hasEscapeHint(text) != escapeHint.Test(text) {
			test.Errorf("escape hint differs for %q", text)
		}
	}
}

func TestEscapeHintsPreserveLintDirectives(test *testing.T) {
	for _, directive := range []string{
		"// eslint-disable-next-line @typescript-eslint/no-explicit-any",
		"// biome-ignore lint/suspicious/noExplicitAny: wrapped library",
	} {
		source := parseTypeScript(directive+"\nexport const handler = (event: any) => event;\n", "handler.ts")
		disabled := lintDisabledLines(source, escapeRuleExplicitAny)
		if disabled(1) || !disabled(2) || disabled(3) {
			test.Errorf("%q should disable explicit any only on the following line", directive)
		}
		if lintDisabledLines(source, escapeRuleUnsafeWideType)(2) {
			test.Errorf("%q should leave wide types enabled", directive)
		}
	}
}
