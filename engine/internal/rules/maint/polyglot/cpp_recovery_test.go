package polyglot

import (
	"strings"
	"testing"
)

func cppSyntaxError(source string, text string) *match {
	evidence := &match{RuleID: "syntax-error", Language: "Cpp", Text: text}
	start := strings.Index(source, text)
	evidence.Range.Start = &position{Column: start - strings.LastIndexByte(source[:start], '\n') - 1}
	evidence.Range.ByteOffset.Start, evidence.Range.ByteOffset.End = start, start+len(text)
	return evidence
}

func TestCppGrammarGaps(t *testing.T) {
	const jni = "#include <jni.h>\n"
	for _, test := range []struct {
		source, failing, rewritten string
	}{
		{"void f() { (a->*b)(); }", "->*b", "void f() { (a - b)(); }"},
		{"void f() { a->*b = 1; }", "*", "void f() { a - b = 1; }"},
		{"*a->*b;", "*", ""},
		{"void f() { (a->b)(); }", "a->b", ""},
		{"#if __has_include(<a/b.h>)\n#endif\n", "#if", "#if 1                     \n#endif\n"},
		{"  #elif __has_include(\"x.h\") && X\n", "(", "  #elif 1                    && X\n"},
		{"int x = __has_include(<a.h>);\n", "<a.h>", ""},
		{jni + "extern \"C\" JNIEXPORT void JNICALL\nJava_a_b() {}\n", "void JNICALL",
			jni + "extern \"C\"           void        \nJava_a_b() {}\n"},
		{jni + "JNIEXPORT jstring Java_a_b() {}\n", "jstring", jni + "          jstring Java_a_b() {}\n"},
		{jni + "extern \"C\" JNIEXPORT jstring\r\n\r\nJNICALL\r\nJava_a_b() {}\r\n", "jstring",
			jni + "extern \"C\"           jstring\r\n\r\n       \r\nJava_a_b() {}\r\n"},
		{"JNIEXPORT void JNICALL Java_a_b() {}\n", "void JNICALL", ""},
		{jni + "#define JNICALL weird\nJNIEXPORT void JNICALL Java_a_b() {}\n", "void JNICALL", ""},
		{jni + "int broken( = JNIEXPORT;\n", "(", ""},
	} {
		evidence := []*match{cppSyntaxError(test.source, test.failing)}
		if retryLanguage(evidence) != "Cpp" {
			t.Errorf("no retry for %q", test.source)
		}
		if got := string(applyRewrites("Cpp", evidence, []byte(test.source))); got != test.rewritten {
			t.Errorf("%q: rewritten as %q, want %q", test.source, got, test.rewritten)
		}
	}
}
