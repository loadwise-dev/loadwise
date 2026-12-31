package polyglot

import (
	"bytes"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	goName                = `[A-Za-z_]\w*`
	goMethodTypeParameter = goName + `[ \t]+(?:~\[\]` + goName + `|` + goName + `(?:\[` + goName + `\])?)`
	goLiteralValue        = `(?:0|[1-9][0-9]*|"[^"\\\r\n\x00]*")`
	goSliceValues         = goLiteralValue + `(?:[ \t]*,[ \t]*` + goLiteralValue + `)*`
)

var (
	goGenericMethodCandidate = regexp.MustCompile(`(?m)^func[ \t]+\(` + goName + `[ \t]+\*?` + goName + `\)[ \t]+` + goName +
		`(\[` + goMethodTypeParameter + `(?:,[ \t]*` + goMethodTypeParameter + `)*\])[ \t]*\(`)
	goParameterName = regexp.MustCompile(goName)
	// Retrying new as a regular function is valid for an expression, never a bare slice type.
	goSliceLiteralArgument = regexp.MustCompile(`^\[\]` + goName + `\{[ \t]*(?:` + goSliceValues +
		`[ \t]*)?\}(?:\[` + goName + `\])?[ \t]*\)`)
)

// A Go 1.27 method type parameter list has no bearing on the body or value parameters.
// Mask it only if the parser rejected an identifier inside a complete, recognized list.
func maskGoMethodParameter(parsed *match, original []byte, input []byte) bool {
	start := parsed.Range.ByteOffset.Start
	line := start - parsed.Range.Start.Column
	if line < 0 || line >= len(original) || start-line >= maxRewriteLookaheadBytes {
		return false
	}
	signature := goGenericMethodCandidate.FindSubmatchIndex(original[line:min(len(original), line+maxRewriteLookaheadBytes)])
	if signature == nil || signature[0] != 0 {
		return false
	}
	begin, end := line+signature[2], line+signature[3]
	rejected := false
	for _, span := range goParameterName.FindAllIndex(original[begin:end], -1) {
		name := string(original[begin+span[0] : begin+span[1]])
		if goReserved[name] {
			return false
		}
		if start == begin+span[0] && parsed.Text == name {
			rejected = true
		}
	}
	if rejected {
		fill(input, ' ', begin, end)
	}
	return rejected
}

// NUL is data inside a single-quoted PHP string but ends a parser token.
// Leave interpolated strings alone because they can contain code.
func maskPHPStringNuls(literal []byte) bool {
	if len(literal) < 2 || literal[0] != '\'' || literal[len(literal)-1] != '\'' {
		return false
	}
	changed := false
	for index, value := range literal {
		if value == 0 {
			literal[index] = '_'
			changed = true
		}
	}
	return changed
}

const cppDirective = `(?m)(?:^|\A\x{feff})[ \t]*#[ \t]*`

var windowsHeader = regexp.MustCompile(cppDirective + `include[ \t]*<(?i:windows\.h)>[ \t]*\r?$`)
var windowsConventionOverride = regexp.MustCompile(cppDirective + `(?:define|undef)[ \t]+(?:WINAPI|CALLBACK|NTAPI)\b`)
var windowsSignature = regexp.MustCompile(`^[ \t]*(?:static[ \t]+)?(?:BOOL|DWORD|HRESULT|INT|LONG|LRESULT|UINT|VOID|int|void)[ \t]+(WINAPI|CALLBACK|NTAPI)[ \t]+[A-Za-z_]\w*[ \t]*\(`)

func windowsConventionError(parsed *match) bool {
	return isSyntaxError(parsed) && (parsed.Text == "WINAPI" || parsed.Text == "CALLBACK" || parsed.Text == "NTAPI")
}

// The C and C++ grammars see the calling convention before the SDK preprocessor expands it.
// Retry only if that exact token caused an error between a return type and a function.
func maskWindowsCallingConvention(evidence []*match, source []byte) []byte {
	header := windowsHeader.FindIndex(source)
	if header == nil || windowsConventionOverride.Match(source) {
		return nil
	}
	var input []byte
	for _, parsed := range evidence {
		if !windowsConventionError(parsed) {
			continue
		}
		start := parsed.Range.ByteOffset.Start
		line := start - parsed.Range.Start.Column
		if line < header[1] || line >= len(source) {
			continue
		}
		signature := windowsSignature.FindSubmatchIndex(source[line:min(len(source), line+maxRewriteLookaheadBytes)])
		if signature == nil || line+signature[2] != start || line+signature[3] != parsed.Range.ByteOffset.End {
			continue
		}
		if input == nil {
			input = bytes.Clone(source)
		}
		fill(input, ' ', start, parsed.Range.ByteOffset.End)
	}
	return input
}

// The C# 13 anti-constraint in a where clause, after the parameter name or another constraint.
var csharpAntiConstraint = regexp.MustCompile(`\bwhere\s+@?\w+\s*:[^{};=]*?\ballows([ \t]+)ref([ \t]+)struct\b`)

// The bundled C# grammar predates `allows ref struct`. Joining its words into one type name keeps a constraint of the
// same length and lines, which says nothing more about the body than the anti-constraint did.
func maskCSharpAntiConstraints(source []byte, input []byte) bool {
	found := csharpAntiConstraint.FindAllSubmatchIndex(source, -1)
	for _, span := range found {
		fill(input, '_', span[2], span[3])
		fill(input, '_', span[4], span[5])
	}
	return len(found) > 0
}
