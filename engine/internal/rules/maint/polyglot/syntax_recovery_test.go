package polyglot

import (
	"os"
	"path/filepath"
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
		" []byte":             false,
		" map[string]int":     false,
		"[]string{}":          true,
		" []int{1, 2}":        true,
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
	const callback = "  static LRESULT CALLBACK WindowProc(HWND hwnd, UINT message);"
	const ntapi = "static VOID NTAPI WorkerRoutine(PVOID ctx);"
	for source, recoverable := range map[string]bool{
		header + declaration:                               true,
		header + "static " + declaration:                   true,
		header + callback:                                  true,
		header + "LRESULT CALLBACK Dispatch(HWND hwnd) {}": true,
		header + ntapi:                                     true,
		callback:                                           false,
		ntapi:                                              false,
		header + "#define CALLBACK custom\n" + callback:        false,
		header + "#undef CALLBACK\n" + callback:                false,
		header + "#define NTAPI custom\n" + ntapi:              false,
		header + "#undef NTAPI\n" + ntapi:                      false,
		header + "return CALLBACK Dispatch(hwnd);":             false,
		header + "return NTAPI WorkerRoutine(ctx);":            false,
		header + "static LRESULT CALLBACK value;":              false,
		header + "static VOID NTAPI value;":                    false,
		"\ufeff" + header + declaration:                        true,
		declaration:                                            false,
		header + "#undef WINAPI\n" + declaration:               false,
		"\ufeff#define WINAPI custom\n" + header + declaration: false,
		header + "return WINAPI Dispatch(key);":                false,
		header + "BOOL WINAPI value;":                          false,
	} {
		convention := "WINAPI"
		switch {
		case strings.Contains(source, "CALLBACK"):
			convention = "CALLBACK"
		case strings.Contains(source, "NTAPI"):
			convention = "NTAPI"
		}
		start := strings.LastIndex(source, convention)
		evidence := match{RuleID: "syntax-error", Text: convention}
		evidence.Range.Start = &position{Column: start - strings.LastIndex(source[:start], "\n") - 1}
		evidence.Range.ByteOffset.Start, evidence.Range.ByteOffset.End = start, start+len(evidence.Text)
		for _, language := range []string{"C", "Cpp"} {
			evidence.Language = language
			matches := []*match{&evidence}
			if probe, keep := probePlan(language, matches, []byte(source)); recoverable && (probe || !keep) {
				t.Errorf("%s should retry %q without a grammar probe", language, source)
			}
			updated := applyRewrites(language, matches, []byte(source))
			if recoverable {
				if string(updated) != strings.Replace(source, convention, strings.Repeat(" ", len(convention)), 1) {
					t.Errorf("unexpected %s rewrite for %q: %q", language, source, updated)
				}
			} else if updated != nil {
				t.Errorf("unexpected %s recovery of %q", language, source)
			}
		}
	}
}

func TestWindowsCallbackRetryKeepsOriginalFindingsAndErrors(t *testing.T) {
	root, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	parser := &scan{ctx: t.Context(), binary: resolveAstGrepBinary(root), config: ruleConfig(root, "sgconfig.yml")}
	if parser.binary == "" {
		t.Skip("ast-grep is not installed")
	}
	languageFor, err := (Request{}).languages()
	if err != nil {
		t.Fatal(err)
	}
	const inner = "if (d) { return 0; }"
	const valid = "#include <Windows.h>\r\nstatic LRESULT CALLBACK WindowProc(HWND h, UINT u, WPARAM w, LPARAM l) {\n" +
		"  if (a) { if (b) { if (c) { " + inner + " } } }\n  return 1;\n}\n"
	const broken = "#include <Windows.h>\r\nLRESULT CALLBACK WindowProc(HWND h,, UINT u) { return 0; }\n"
	directory := t.TempDir()
	for _, spec := range []struct {
		language, ext string
	}{
		{"C", ".c"},
		{"Cpp", ".cpp"},
	} {
		var jobs []compatRetryJob
		for _, sample := range []struct {
			label, text string
		}{
			{"valid", valid},
			{"broken", broken},
		} {
			file := sample.label + spec.ext
			filename := filepath.Join(directory, file)
			if err := os.WriteFile(filename, []byte(sample.text), 0o600); err != nil {
				t.Fatal(err)
			}
			start := strings.Index(sample.text, "CALLBACK")
			lineStart := strings.LastIndex(sample.text[:start], "\n") + 1
			evidence := &match{RuleID: "syntax-error", Language: spec.language, Text: "CALLBACK"}
			evidence.Range.Start = &position{Column: start - lineStart}
			evidence.Range.ByteOffset.Start, evidence.Range.ByteOffset.End = start, start+len("CALLBACK")
			jobs = append(jobs, compatRetryJob{
				file:     file,
				filename: filename,
				evidence: []*match{evidence},
			})
		}
		validKey := "valid" + spec.ext
		brokenKey := "broken" + spec.ext

		results := parser.retryCompatibilityBatch(languageFor(validKey).Rules, jobs)
		gotValid := results[validKey]
		if gotValid.err != nil || len(gotValid.matches) != 1 || gotValid.matches[0].RuleID != "deep-control-flow" || gotValid.matches[0].Text != inner {
			t.Fatalf("%s valid CALLBACK recovery mismatch: %+v", spec.language, gotValid)
		}
		if gotBroken, found := results[brokenKey]; !found || gotBroken.err != nil || gotBroken.matches != nil {
			t.Fatalf("%s unexpected recovery of malformed CALLBACK: %+v", spec.language, gotBroken)
		}
	}
}

func TestCSharpAntiConstraints(t *testing.T) {
	syntaxError := match{RuleID: "syntax-error", Text: "allows"}
	for source, want := range map[string]string{
		"class C<T> where T : allows ref struct { }":                   "class C<T> where T : allows_ref_struct { }",
		"class C<T> where T : class, new(), allows  ref\tstruct { }":   "class C<T> where T : class, new(), allows__ref_struct { }",
		"void M<T, U>() where T : struct where U : allows ref struct;": "void M<T, U>() where T : struct where U : allows_ref_struct;",
		"interface I<T>\n    where T :\n        allows ref struct { }": "interface I<T>\n    where T :\n        allows_ref_struct { }",
		// Outside a where clause, or split over lines, the words are left for the parser to reject.
		"class C : allows ref struct { }":                              "",
		"class C<T> where T : I { void M() { allows ref struct x; } }": "",
		"class C<T> where T : allows\nref struct { }":                  "",
	} {
		evidence := syntaxError
		evidence.Range.ByteOffset.Start = strings.Index(source, "allows")
		evidence.Range.ByteOffset.End = evidence.Range.ByteOffset.Start + len("allows")
		updated := applyRewrites("CSharp", []*match{&evidence}, []byte(source))
		if string(updated) != want {
			t.Errorf("rewrite of %q = %q, want %q", source, updated, want)
		}
	}
	candidate := match{RuleID: csharpCandidateID, Text: "allows"}
	candidate.Range.ByteOffset.End = len("allows")
	if applyRewrites("CSharp", []*match{&candidate}, []byte("allows where T : allows ref struct")) != nil {
		t.Error("a file without a syntax error is not rewritten")
	}
}
