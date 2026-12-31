package polyglot

import (
	"bytes"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// The C++ grammar lacks `->*` and the header operand of __has_include, and it sees the macros of an SDK header before
// the preprocessor expands them. Each rewrite below keeps every line and byte offset.

var (
	preprocessorCondition = regexp.MustCompile(`^(?:\x{feff})?[ \t]*#[ \t]*(?:if|elif)\b`)
	hasIncludeOperand     = regexp.MustCompile(`\b__has_include(?:_next)?[ \t]*\([ \t]*(?:<[^<>\r\n]*>|"[^"\r\n]*")[ \t]*\)`)
	jniHeader             = regexp.MustCompile(cppDirective + `include[ \t]*<jni\.h>`)
	jniMacroOverride      = regexp.MustCompile(cppDirective + `(?:define|undef)[ \t]+(?:JNIEXPORT|JNICALL)\b`)
	// JNIEXPORT, the return type and, usually, JNICALL open an exported native method, on one line or several.
	jniSignature = regexp.MustCompile(`(?m)^[ \t]*(?:extern[ \t]+"C"[ \t]+)?(JNIEXPORT)\s+[A-Za-z_]\w*[\s*]+(?:(JNICALL)\b)?`)
)

// maskCppGrammarGaps returns source rewritten for the constructs the errors point at, or nil when there is none.
func maskCppGrammarGaps(evidence []*match, source []byte) []byte {
	input := maskWindowsCallingConvention(evidence, source)
	if input == nil {
		input = bytes.Clone(source)
	}
	for _, parsed := range evidence {
		if !isSyntaxError(parsed) {
			continue
		}
		start, end := parsed.Range.ByteOffset.Start, parsed.Range.ByteOffset.End
		if start < 0 || start > end || end > len(source) {
			continue
		}
		maskMemberPointerArrow(source, input, start, end)
		maskHasInclude(source, input, start)
	}
	maskJNIMacros(source, input)
	if bytes.Equal(input, source) {
		return nil
	}
	return input
}

// maskMemberPointerArrow reads `object->*member` as a subtraction, which keeps both operands as references. Only a
// short error is rewritten: a long one says too little about where the parser stopped. The error can cover the `*`
// alone, after a parser that took `->` for a plain member access, so the search starts where that arrow would.
func maskMemberPointerArrow(source []byte, input []byte, start int, end int) {
	if end-start > maxRewriteLookaheadBytes {
		return
	}
	arrow := []byte("->*")
	for at := max(0, start-len("->")); at < end; {
		found := bytes.Index(source[at:end], arrow)
		if found < 0 {
			return
		}
		copy(input[at+found:], " - ")
		at += found + len(arrow)
	}
}

// maskHasInclude replaces the test for a header, on the condition line the error is on, with the number it yields.
func maskHasInclude(source []byte, input []byte, start int) {
	line := bytes.LastIndexByte(source[:start], '\n') + 1
	text := source[line:]
	if newline := bytes.IndexByte(text, '\n'); newline >= 0 {
		text = text[:newline]
	}
	if !preprocessorCondition.Match(text) {
		return
	}
	for _, span := range hasIncludeOperand.FindAllIndex(text, -1) {
		fill(input, ' ', line+span[0], line+span[1])
		input[line+span[0]] = '1'
	}
}

// maskJNIMacros blanks the two linkage macros of <jni.h> in the signatures of exported methods.
func maskJNIMacros(source []byte, input []byte) {
	if !jniHeader.Match(source) || jniMacroOverride.Match(source) {
		return
	}
	for _, signature := range jniSignature.FindAllSubmatchIndex(source, -1) {
		fill(input, ' ', signature[2], signature[3])
		fill(input, ' ', signature[4], signature[5])
	}
}
