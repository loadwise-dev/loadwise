package polyglot

import (
	"strings"
	"testing"
)

func TestGoMethodConstraints(t *testing.T) {
	const prefix = "func (client *Client) Read"
	for parameters, recoverable := range map[string]bool{
		"[S ~[]T, T any]":        true,
		"[Item Row[ID], ID any]": true,
		"[T any]":                true,
		"[T 2]":                  false,
		"[R Row[T], T return]":   false,
		"[S ~[]T, T]":            false,
		"[S ~[], T any]":         false,
		"[S ~[]T,, T any]":       false,
	} {
		source := prefix + parameters + "(ctx Context) {}"
		start := len(prefix) + 1
		text := strings.Fields(parameters[1:])[0]
		evidence := match{RuleID: "syntax-error", Text: text}
		evidence.Range.Start = &position{Column: start}
		evidence.Range.ByteOffset.Start, evidence.Range.ByteOffset.End = start, start+len(text)
		updated := applyRewrites("Go", []*match{&evidence}, []byte(source))
		if recoverable {
			if string(updated) != strings.Replace(source, parameters, strings.Repeat(" ", len(parameters)), 1) {
				t.Errorf("unexpected rewrite for %s: %s", parameters, updated)
			}
		} else if updated != nil {
			t.Errorf("unexpected recovery of %s", parameters)
		}
	}
}

func TestGoNewSliceLiterals(t *testing.T) {
	for argument, recoverable := range map[string]bool{
		"[]byte":              false,
		"[]string{}":          true,
		"[]int{,}":            false,
		"[]int{3, 4}[index]":  true,
		"[]string{\"value\"}": true,
		"[]int{3,,4}":         false,
		"[]int{3}, 4":         false,
		"[]int{3}[":           false,
	} {
		evidence := match{RuleID: goNewCandidateID, Text: "new"}
		evidence.Range.ByteOffset.End = len("new")
		source := "new(" + argument + ")"
		updated := applyRewrites("Go", []*match{&evidence}, []byte(source))
		if (updated != nil) != recoverable {
			t.Errorf("unexpected rewrite for %q: %q", source, updated)
		}
	}
}

func TestPHPNulInSingleQuotedLiteral(t *testing.T) {
	const source = "<?php echo 'a\x00field\x00';"
	if string(maskPhpTemplate([]byte(source))) != "      echo 'a_field_';" {
		t.Fatal("expected same-length retry of quoted NUL bytes")
	}
	for _, invalid := range []string{"<?php echo \x00;", "<?php echo 'foo\x00", "<?php /* \x00 */", "<?php echo \"foo\x00\";"} {
		if maskPhpTemplate([]byte(invalid)) != nil {
			t.Errorf("unexpected retry for %q", invalid)
		}
	}
}

func TestWindowsCallingConvention(t *testing.T) {
	const header = "#include <Windows.h>\r\n"
	const declaration = "BOOL WINAPI Dispatch(DWORD key) { return TRUE; }"
	for source, recoverable := range map[string]bool{
		header + declaration:                                   true,
		"\ufeff" + header + declaration:                        true,
		declaration:                                            false,
		header + "#undef WINAPI\n" + declaration:               false,
		"\ufeff#define WINAPI custom\n" + header + declaration: false,
		header + "return WINAPI Dispatch(key);":                false,
		header + "BOOL WINAPI value;":                          false,
	} {
		start := strings.LastIndex(source, "WINAPI")
		evidence := match{RuleID: "syntax-error", Language: "Cpp", Text: "WINAPI"}
		evidence.Range.Start = &position{Column: start - strings.LastIndex(source[:start], "\n") - 1}
		evidence.Range.ByteOffset.Start, evidence.Range.ByteOffset.End = start, start+len(evidence.Text)
		updated := applyRewrites("Cpp", []*match{&evidence}, []byte(source))
		if recoverable {
			if string(updated) != strings.Replace(source, "WINAPI", "      ", 1) {
				t.Errorf("unexpected rewrite for %q: %q", source, updated)
			}
		} else if updated != nil {
			t.Errorf("unexpected recovery of %q", source)
		}
	}
}
