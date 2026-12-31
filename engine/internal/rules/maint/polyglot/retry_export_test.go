package polyglot

import (
	"os"
	"strings"
	"testing"
)

func rewritten(language, source, ruleID, text string, start int) string {
	evidence := match{RuleID: ruleID, Text: text}
	evidence.Range.Start = &position{Column: start}
	evidence.Range.ByteOffset.Start, evidence.Range.ByteOffset.End = start, start+len(text)
	return string(applyRewrites(language, []*match{&evidence}, []byte(source)))
}

func TestRewritesMaskAllowsRefStructConstraintsOnly(t *testing.T) {
	for source, want := range map[string]string{
		"class C<T> where T : allows ref struct { }":                   "class C<T> where T : allows_ref_struct { }",
		"class C<T> where T : class, new(), allows  ref\tstruct { }":   "class C<T> where T : class, new(), allows__ref_struct { }",
		"void M<T, U>() where T : struct where U : allows ref struct;": "void M<T, U>() where T : struct where U : allows_ref_struct;",
		"interface I<T>\n    where T :\n        allows ref struct { }": "interface I<T>\n    where T :\n        allows_ref_struct { }",
		"class C : allows ref struct { }":                              "",
		"class C<T> where T : I { void M() { allows ref struct x; } }": "",
		"class C<T> where T : allows\nref struct { }":                  "",
	} {
		if got := rewritten("CSharp", source, "syntax-error", "allows", strings.Index(source, "allows")); got != want {
			t.Errorf("%q: got %q, want %q", source, got, want)
		}
	}
	source := "allows where T : allows ref struct"
	if got := rewritten("CSharp", source, csharpCandidateID, "allows", 0); got != "" {
		t.Errorf("a candidate alone rewrote %q", got)
	}
}

func TestRewritesAcceptOnlySliceValuesInNew(t *testing.T) {
	for argument, recoverable := range map[string]bool{
		"[]byte": false, " []byte": false, " map[string]int": false, "[]string{}": true, " []int{1, 2}": true,
		"[]int{,}": false, "[]int{3, 4}[index]": true, `[]string{"value"}`: true, "[]int{3,,4}": false,
		"[]int{3}, 4": false, "[]int{3}[": false,
	} {
		if got := rewritten("Go", "new("+argument+")", goNewCandidateID, "new", 0); (got != "") != recoverable {
			t.Errorf("%q: got %q", argument, got)
		}
	}
}

func TestRewritesMaskGenericMethodTypeParameters(t *testing.T) {
	const prefix = "func (client *Client) Read"
	for parameters, recoverable := range map[string]bool{
		"[S ~[]T, T any]": true, "[Item Row[ID], ID any]": true, "[T any]": true, "[T 2]": false,
		"[R Row[T], T return]": false, "[S ~[]T, T]": false, "[S ~[], T any]": false, "[S ~[]T,, T any]": false,
	} {
		source := prefix + parameters + "(ctx Context) {}"
		text := strings.Fields(parameters[1:])[0]
		want := ""
		if recoverable {
			want = prefix + strings.Repeat(" ", len(parameters)) + "(ctx Context) {}"
		}
		if got := rewritten("Go", source, "syntax-error", text, len(prefix)+1); got != want {
			t.Errorf("%q: got %q, want %q", parameters, got, want)
		}
	}
}

func TestMaskPhpTemplateMasksNulsInSingleQuotedStringsOnly(t *testing.T) {
	if got := string(maskPhpTemplate([]byte("<?php echo 'a\x00field\x00';"))); got != "      echo 'a_field_';" {
		t.Errorf("got %q", got)
	}
	for _, source := range []string{"<?php echo \x00;", "<?php echo 'foo\x00", "<?php /* \x00 */", "<?php echo \"foo\x00\";"} {
		if got := maskPhpTemplate([]byte(source)); got != nil {
			t.Errorf("%q: got %q", source, got)
		}
	}
}

func TestRetryKeepsTheParseErrorOfAnOversizedSource(t *testing.T) {
	evidence := []*match{{RuleID: "syntax-error", Language: "Kotlin"}}
	filename := t.TempDir() + "/large.kt"
	if err := os.WriteFile(filename, []byte(strings.Repeat(" ", maxComponentSourceBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	answers := Retry(t.Context(), "no-scanner", "", []string{""}, []RetryFile{{Filename: filename, Evidence: evidence}})
	if answers[0].Matches != nil || answers[0].Error != "" {
		t.Fatalf("got %+v", answers[0])
	}
}
